package main

import (
	"bufio"
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Fake identity provider: discovery, JWKS, token endpoint. Each test decides
// what the ID token contains via fakeIdP.mint.
// ---------------------------------------------------------------------------

type fakeIdP struct {
	t        *testing.T
	srv      *httptest.Server
	issuer   string
	rsaKey   *rsa.PrivateKey
	rsaKid   string
	ecKey    *ecdsa.PrivateKey
	mu       sync.Mutex
	codes    map[string]codeGrant // code -> grant
	mint     func(g codeGrant) string
	jwksHits int
}

type codeGrant struct {
	ClientID, RedirectURI, Challenge, Nonce string
}

func newFakeIdP(t *testing.T) *fakeIdP { return newFakeIdPOpt(t, false) }

// newFakeIdPOpt starts the fake IdP, over HTTPS with a certificate from a
// private CA when useTLS is set.
func newFakeIdPOpt(t *testing.T, useTLS bool) *fakeIdP {
	rk, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ek, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	f := &fakeIdP{t: t, rsaKey: rk, rsaKid: "rsa-1", ecKey: ek, codes: map[string]codeGrant{}}
	mux := http.NewServeMux()
	if useTLS {
		f.srv = httptest.NewTLSServer(mux)
	} else {
		f.srv = httptest.NewServer(mux)
	}
	// Issuer under a path prefix, like mock-oauth2-server behind the gateway.
	f.issuer = f.srv.URL + "/mock-oauth2-server/kube-term"
	base := "/mock-oauth2-server/kube-term"
	mux.HandleFunc(base+"/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{
			"issuer":                 f.issuer,
			"authorization_endpoint": f.issuer + "/authorize",
			"token_endpoint":         f.issuer + "/token",
			"jwks_uri":               f.issuer + "/jwks",
		})
	})
	mux.HandleFunc(base+"/jwks", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.jwksHits++
		rk, kid := f.rsaKey, f.rsaKid
		f.mu.Unlock()
		ex := big.NewInt(int64(rk.E)).Bytes()
		json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{
			{"kty": "RSA", "kid": kid, "use": "sig", "alg": "RS256",
				"n": b64.EncodeToString(rk.N.Bytes()), "e": b64.EncodeToString(ex)},
			{"kty": "EC", "kid": "ec-1", "use": "sig", "crv": "P-256",
				"x": b64.EncodeToString(pad(f.ecKey.X.Bytes(), 32)), "y": b64.EncodeToString(pad(f.ecKey.Y.Bytes(), 32))},
		}})
	})
	mux.HandleFunc(base+"/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		id, secret, ok := r.BasicAuth()
		if !ok || id != "kube-term" || secret != "s3cret" {
			w.WriteHeader(401)
			json.NewEncoder(w).Encode(map[string]string{"error": "invalid_client"})
			return
		}
		f.mu.Lock()
		g, found := f.codes[r.Form.Get("code")]
		delete(f.codes, r.Form.Get("code"))
		f.mu.Unlock()
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if !found || r.Form.Get("grant_type") != "authorization_code" ||
			r.Form.Get("redirect_uri") != g.RedirectURI || b64.EncodeToString(sum[:]) != g.Challenge {
			w.WriteHeader(400)
			json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"id_token": f.mint(g), "access_token": "x", "token_type": "Bearer"})
	})
	t.Cleanup(f.srv.Close)
	return f
}

func pad(b []byte, n int) []byte {
	if len(b) >= n {
		return b
	}
	return append(make([]byte, n-len(b)), b...)
}

// authorize simulates the user logging in at the IdP: it validates the
// authorization request and returns a code bound to it.
func (f *fakeIdP) authorize(t *testing.T, authURL string) (code, state string) {
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if !strings.HasPrefix(authURL, f.issuer+"/authorize?") {
		t.Fatalf("login redirected to %s", authURL)
	}
	for _, k := range []string{"state", "nonce", "code_challenge", "redirect_uri"} {
		if q.Get(k) == "" {
			t.Fatalf("authorization request missing %s", k)
		}
	}
	if q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || q.Get("client_id") != "kube-term" {
		t.Fatalf("bad authorization request: %v", q)
	}
	if !strings.Contains(" "+q.Get("scope")+" ", " openid ") {
		t.Fatalf("scope lacks openid: %q", q.Get("scope"))
	}
	code, _ = randomString(16)
	f.mu.Lock()
	f.codes[code] = codeGrant{ClientID: q.Get("client_id"), RedirectURI: q.Get("redirect_uri"),
		Challenge: q.Get("code_challenge"), Nonce: q.Get("nonce")}
	f.mu.Unlock()
	return code, q.Get("state")
}

func (f *fakeIdP) sign(alg, kid string, cl map[string]any) string {
	h, _ := json.Marshal(map[string]string{"alg": alg, "kid": kid, "typ": "JWT"})
	p, _ := json.Marshal(cl)
	in := b64.EncodeToString(h) + "." + b64.EncodeToString(p)
	var sig []byte
	switch alg {
	case "RS256":
		d := sha256.Sum256([]byte(in))
		sig, _ = rsa.SignPKCS1v15(rand.Reader, f.rsaKey, crypto.SHA256, d[:])
	case "ES256":
		d := sha256.Sum256([]byte(in))
		r, s, _ := ecdsa.Sign(rand.Reader, f.ecKey, d[:])
		sig = append(pad(r.Bytes(), 32), pad(s.Bytes(), 32)...)
	case "none":
		sig = nil
	case "HS256":
		sig = []byte("not-really-hmac")
	}
	return in + "." + b64.EncodeToString(sig)
}

// standard claims for a valid token; mutate overrides them (nil deletes).
func (f *fakeIdP) claimsFor(g codeGrant, mutate map[string]any) map[string]any {
	now := time.Now().Unix()
	c := map[string]any{
		"iss": f.issuer, "sub": "4f3c-uuid", "aud": "kube-term", "azp": "kube-term",
		"exp": now + 300, "iat": now, "nonce": g.Nonce,
		"preferred_username": "alice", "groups": []string{"kube-term-app-dev"},
	}
	for k, v := range mutate {
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
	}
	return c
}

// ---------------------------------------------------------------------------
// Fake ttyd: echoes what it received; /terminal/ws upgrades and echoes lines.
// ---------------------------------------------------------------------------

type seen struct {
	mu      sync.Mutex
	headers http.Header
	host    string
}

func newFakeTTYD(t *testing.T) (*httptest.Server, *seen) {
	s := &seen{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.headers, s.host = r.Header.Clone(), r.Host
		s.mu.Unlock()
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			conn, brw, err := w.(http.Hijacker).Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			brw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
			brw.Flush()
			for {
				line, err := brw.ReadString('\n')
				if err != nil {
					return
				}
				brw.WriteString("echo:" + line)
				brw.Flush()
			}
		}
		fmt.Fprintf(w, "ttyd page for %s", r.Header.Get("X-Kube-Term-User"))
	}))
	t.Cleanup(srv.Close)
	return srv, s
}

// ---------------------------------------------------------------------------
// Harness
// ---------------------------------------------------------------------------

type harness struct {
	t     *testing.T
	idp   *fakeIdP
	front *httptest.Server
	srv   *Server
	ttyd  *seen
	cfg   *Config
	logs  *lockedBuffer // the front's log output with "test:debuglog"
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// newHarness starts a fake IdP, a fake ttyd and the front. extra overrides
// environment variables; the pseudo-variable "test:tls"="true" serves the IdP
// over HTTPS and points OIDC_CA_FILE at its CA; "test:debuglog"="true"
// captures the front's JSON log in h.logs at KUBE_TERM_LOG_LEVEL.
func newHarness(t *testing.T, mode string, extra map[string]string) *harness {
	useTLS := extra["test:tls"] == "true"
	idp := newFakeIdPOpt(t, useTLS)
	ttyd, seenBy := newFakeTTYD(t)
	h := &harness{t: t, idp: idp, ttyd: seenBy}
	// The redirect URL must point at the front, which isn't listening yet:
	// reserve a listener first.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	frontURL := "http://" + ln.Addr().String()
	envs := map[string]string{
		"KUBE_TERM_AUTH":             mode,
		"KUBE_TERM_UPSTREAM":         ttyd.URL,
		"KUBE_TERM_BASIC_CREDENTIAL": "admin:pw",
		"OIDC_ISSUER_URL":            idp.issuer,
		"OIDC_CLIENT_ID":             "kube-term",
		"OIDC_CLIENT_SECRET":         "s3cret",
		"OIDC_REDIRECT_URL":          frontURL + "/terminal/oauth2/callback",
		"OIDC_ALLOWED_GROUPS":        "kube-term-app-dev",
	}
	if useTLS {
		envs["OIDC_CA_FILE"] = writeCAFile(t, idp.srv.Certificate())
	}
	for k, v := range extra {
		if !strings.HasPrefix(k, "test:") {
			envs[k] = v
		}
	}
	cfg, err := loadConfig(func(k string) (string, bool) { v, ok := envs[k]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	h.cfg = cfg
	var p *Provider
	if mode == "oidc" {
		client, err := newHTTPClient(cfg.CAFile)
		if err != nil {
			t.Fatal(err)
		}
		p = NewProvider(cfg, client)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if extra["test:debuglog"] == "true" {
		h.logs = &lockedBuffer{}
		log = slog.New(slog.NewJSONHandler(h.logs, &slog.HandlerOptions{Level: cfg.LogLevel}))
		if p != nil {
			p.log = log
		}
	}
	h.srv, err = NewServer(cfg, p, log)
	if err != nil {
		t.Fatal(err)
	}
	h.front = &httptest.Server{Listener: ln, Config: &http.Server{Handler: h.srv.Handler()}}
	h.front.Start()
	t.Cleanup(h.front.Close)
	idp.mint = func(g codeGrant) string { return idp.sign("RS256", idp.rsaKid, idp.claimsFor(g, nil)) }
	return h
}

func noRedirect() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// login runs the whole browser flow and returns the callback response.
func (h *harness) login() *http.Response {
	c := noRedirect()
	resp, err := c.Get(h.front.URL + "/terminal/oauth2/login")
	if err != nil {
		h.t.Fatal(err)
	}
	if resp.StatusCode != 302 {
		h.t.Fatalf("login: status %d", resp.StatusCode)
	}
	var loginCk *http.Cookie
	for _, ck := range resp.Cookies() {
		if ck.Name == loginCookie {
			loginCk = ck
		}
	}
	if loginCk == nil || !loginCk.HttpOnly || loginCk.SameSite != http.SameSiteLaxMode {
		h.t.Fatalf("login cookie missing or not HttpOnly/Lax: %+v", loginCk)
	}
	code, state := h.idp.authorize(h.t, resp.Header.Get("Location"))
	req, _ := http.NewRequest("GET", h.front.URL+"/terminal/oauth2/callback?code="+url.QueryEscape(code)+"&state="+url.QueryEscape(state), nil)
	req.AddCookie(loginCk)
	cb, err := c.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	return cb
}

func sessionFrom(resp *http.Response) *http.Cookie {
	for _, ck := range resp.Cookies() {
		if ck.Name == sessionCookie && ck.Value != "" {
			return ck
		}
	}
	return nil
}

func body(resp *http.Response) string {
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return string(b)
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

func TestOIDCLoginAndProxy(t *testing.T) {
	h := newHarness(t, "oidc", nil)
	cb := h.login()
	if cb.StatusCode != 302 || cb.Header.Get("Location") != "/terminal/" {
		t.Fatalf("callback: %d %s %s", cb.StatusCode, cb.Header.Get("Location"), body(cb))
	}
	sess := sessionFrom(cb)
	if sess == nil || !sess.HttpOnly || sess.Path != "/terminal" || sess.Secure {
		t.Fatalf("session cookie: %+v", sess)
	}

	// Authenticated request: proxied with the user header; client-supplied
	// identity and credentials are not passed through; Host is preserved.
	req, _ := http.NewRequest("GET", h.front.URL+"/terminal/", nil)
	req.AddCookie(sess)
	req.Header.Set("X-Kube-Term-User", "mallory")
	req.Header.Set("Authorization", "Basic Zm9vOmJhcg==")
	req.Host = "dtk.io"
	resp, err := noRedirect().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if got := body(resp); resp.StatusCode != 200 || got != "ttyd page for alice" {
		t.Fatalf("proxy: %d %q", resp.StatusCode, got)
	}
	h.ttyd.mu.Lock()
	defer h.ttyd.mu.Unlock()
	if vals := h.ttyd.headers.Values("X-Kube-Term-User"); len(vals) != 1 || vals[0] != "alice" {
		t.Fatalf("user header at ttyd: %v", vals)
	}
	if h.ttyd.headers.Get("Authorization") != "" || h.ttyd.headers.Get("Cookie") != "" {
		t.Fatalf("credentials leaked to ttyd: %v", h.ttyd.headers)
	}
	if h.ttyd.host != "dtk.io" {
		t.Fatalf("Host at ttyd = %q, want dtk.io", h.ttyd.host)
	}
}

func TestUnauthenticated(t *testing.T) {
	h := newHarness(t, "oidc", nil)
	c := noRedirect()
	// A browser navigation is sent to login ...
	req, _ := http.NewRequest("GET", h.front.URL+"/terminal/", nil)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	resp, _ := c.Do(req)
	if resp.StatusCode != 302 || resp.Header.Get("Location") != "/terminal/oauth2/login" {
		t.Fatalf("navigation: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	// ... while API-ish requests, the token endpoint and WebSockets get 401.
	for _, path := range []string{"/terminal/token", "/terminal/ws"} {
		req, _ := http.NewRequest("GET", h.front.URL+path, nil)
		if strings.HasSuffix(path, "/ws") {
			req.Header.Set("Upgrade", "websocket")
			req.Header.Set("Connection", "Upgrade")
		}
		req.Header.Set("X-Kube-Term-User", "mallory") // forged identity alone gets nothing
		resp, _ := c.Do(req)
		if resp.StatusCode != 401 {
			t.Fatalf("%s: status %d", path, resp.StatusCode)
		}
	}
	h.ttyd.mu.Lock()
	defer h.ttyd.mu.Unlock()
	if h.ttyd.headers != nil {
		t.Fatal("an unauthenticated request reached ttyd")
	}
	// Outside the base path: nothing.
	resp, _ = c.Get(h.front.URL + "/other")
	if resp.StatusCode != 404 {
		t.Fatalf("/other: %d", resp.StatusCode)
	}
	resp, _ = c.Get(h.front.URL + "/healthz")
	if resp.StatusCode != 200 {
		t.Fatalf("/healthz: %d", resp.StatusCode)
	}
}

func TestTokenRejections(t *testing.T) {
	cases := []struct {
		name   string
		mint   func(f *fakeIdP, g codeGrant) string
		status int
	}{
		{"not in required group", func(f *fakeIdP, g codeGrant) string {
			return f.sign("RS256", f.rsaKid, f.claimsFor(g, map[string]any{"groups": []string{"other"}}))
		}, 403},
		{"no groups claim", func(f *fakeIdP, g codeGrant) string {
			return f.sign("RS256", f.rsaKid, f.claimsFor(g, map[string]any{"groups": nil}))
		}, 403},
		{"wrong audience", func(f *fakeIdP, g codeGrant) string {
			return f.sign("RS256", f.rsaKid, f.claimsFor(g, map[string]any{"aud": "someone-else", "azp": nil}))
		}, 403},
		{"several audiences, wrong azp", func(f *fakeIdP, g codeGrant) string {
			return f.sign("RS256", f.rsaKid, f.claimsFor(g, map[string]any{"aud": []string{"kube-term", "x"}, "azp": "x"}))
		}, 403},
		{"wrong issuer", func(f *fakeIdP, g codeGrant) string {
			return f.sign("RS256", f.rsaKid, f.claimsFor(g, map[string]any{"iss": "http://evil.example"}))
		}, 403},
		{"expired", func(f *fakeIdP, g codeGrant) string {
			return f.sign("RS256", f.rsaKid, f.claimsFor(g, map[string]any{"exp": 1}))
		}, 403},
		{"no exp", func(f *fakeIdP, g codeGrant) string {
			return f.sign("RS256", f.rsaKid, f.claimsFor(g, map[string]any{"exp": nil}))
		}, 403},
		{"issued in the future", func(f *fakeIdP, g codeGrant) string {
			return f.sign("RS256", f.rsaKid, f.claimsFor(g, map[string]any{"iat": time.Now().Unix() + 3600}))
		}, 403},
		{"wrong nonce", func(f *fakeIdP, g codeGrant) string {
			return f.sign("RS256", f.rsaKid, f.claimsFor(g, map[string]any{"nonce": "replayed"}))
		}, 403},
		{"alg none", func(f *fakeIdP, g codeGrant) string {
			return f.sign("none", f.rsaKid, f.claimsFor(g, nil))
		}, 403},
		{"alg HS256", func(f *fakeIdP, g codeGrant) string {
			return f.sign("HS256", f.rsaKid, f.claimsFor(g, nil))
		}, 403},
		{"tampered payload", func(f *fakeIdP, g codeGrant) string {
			tok := f.sign("RS256", f.rsaKid, f.claimsFor(g, map[string]any{"groups": []string{"other"}}))
			parts := strings.Split(tok, ".")
			p, _ := json.Marshal(f.claimsFor(g, nil)) // swap in a payload with the right group
			return parts[0] + "." + b64.EncodeToString(p) + "." + parts[2]
		}, 403},
		{"unknown key id", func(f *fakeIdP, g codeGrant) string {
			return f.sign("RS256", "no-such-key", f.claimsFor(g, nil))
		}, 403},
		{"username with a newline", func(f *fakeIdP, g codeGrant) string {
			return f.sign("RS256", f.rsaKid, f.claimsFor(g, map[string]any{"preferred_username": "alice\r\nX-Evil: 1", "sub": nil}))
		}, 403},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, "oidc", nil)
			h.idp.mint = func(g codeGrant) string { return tc.mint(h.idp, g) }
			cb := h.login()
			if cb.StatusCode != tc.status || sessionFrom(cb) != nil {
				t.Fatalf("status %d (want %d), session cookie %v: %s", cb.StatusCode, tc.status, sessionFrom(cb) != nil, body(cb))
			}
		})
	}
}

func TestTokenAcceptance(t *testing.T) {
	cases := []struct {
		name     string
		mint     func(f *fakeIdP, g codeGrant) string
		wantUser string
	}{
		{"ES256 key", func(f *fakeIdP, g codeGrant) string {
			return f.sign("ES256", "ec-1", f.claimsFor(g, nil))
		}, "alice"},
		{"Keycloak full-path group", func(f *fakeIdP, g codeGrant) string {
			return f.sign("RS256", f.rsaKid, f.claimsFor(g, map[string]any{"groups": []string{"/kube-term-app-dev"}}))
		}, "alice"},
		{"group as a single string", func(f *fakeIdP, g codeGrant) string {
			return f.sign("RS256", f.rsaKid, f.claimsFor(g, map[string]any{"groups": "kube-term-app-dev"}))
		}, "alice"},
		{"no preferred_username: falls back to sub", func(f *fakeIdP, g codeGrant) string {
			return f.sign("RS256", f.rsaKid, f.claimsFor(g, map[string]any{"preferred_username": nil, "sub": "bob"}))
		}, "bob"},
		{"azp absent, single audience as list", func(f *fakeIdP, g codeGrant) string {
			return f.sign("RS256", f.rsaKid, f.claimsFor(g, map[string]any{"azp": nil, "aud": []string{"kube-term"}}))
		}, "alice"},
		{"float exp", func(f *fakeIdP, g codeGrant) string {
			return f.sign("RS256", f.rsaKid, f.claimsFor(g, map[string]any{"exp": float64(time.Now().Unix()) + 300.5}))
		}, "alice"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, "oidc", nil)
			h.idp.mint = func(g codeGrant) string { return tc.mint(h.idp, g) }
			cb := h.login()
			sess := sessionFrom(cb)
			if cb.StatusCode != 302 || sess == nil {
				t.Fatalf("status %d: %s", cb.StatusCode, body(cb))
			}
			var sd sessionData
			if err := h.srv.cookies.decode(sessionCookie, sess.Value, &sd); err != nil || sd.User != tc.wantUser {
				t.Fatalf("session user %q, want %q (%v)", sd.User, tc.wantUser, err)
			}
		})
	}
}

func TestKeyRotation(t *testing.T) {
	h := newHarness(t, "oidc", nil)
	if cb := h.login(); sessionFrom(cb) == nil {
		t.Fatal("first login failed")
	}
	// The IdP restarts with a new key (mock-oauth2-server does on restart).
	nk, _ := rsa.GenerateKey(rand.Reader, 2048)
	h.idp.mu.Lock()
	h.idp.rsaKey, h.idp.rsaKid = nk, "rsa-2"
	h.idp.mu.Unlock()
	h.srv.provider.now = func() time.Time { return time.Now().Add(time.Minute) } // past the refresh throttle
	if cb := h.login(); sessionFrom(cb) == nil {
		t.Fatalf("login after key rotation failed: %d %s", cb.StatusCode, body(cb))
	}
	if h.idp.jwksHits != 2 {
		t.Fatalf("jwks fetched %d times, want 2", h.idp.jwksHits)
	}
}

func TestCallbackStateAndCookie(t *testing.T) {
	h := newHarness(t, "oidc", nil)
	c := noRedirect()
	resp, _ := c.Get(h.front.URL + "/terminal/oauth2/login")
	var loginCk *http.Cookie
	for _, ck := range resp.Cookies() {
		if ck.Name == loginCookie {
			loginCk = ck
		}
	}
	code, state := h.idp.authorize(t, resp.Header.Get("Location"))

	// No login cookie (e.g. a link from elsewhere): rejected.
	r1, _ := c.Get(h.front.URL + "/terminal/oauth2/callback?code=" + code + "&state=" + url.QueryEscape(state))
	if r1.StatusCode != 400 || sessionFrom(r1) != nil {
		t.Fatalf("no login cookie: %d", r1.StatusCode)
	}
	// Wrong state: rejected (CSRF).
	req, _ := http.NewRequest("GET", h.front.URL+"/terminal/oauth2/callback?code="+code+"&state=forged", nil)
	req.AddCookie(loginCk)
	r2, _ := c.Do(req)
	if r2.StatusCode != 400 || sessionFrom(r2) != nil {
		t.Fatalf("forged state: %d", r2.StatusCode)
	}
	// IdP error: rejected, and the description is not reflected unescaped.
	r3, _ := c.Get(h.front.URL + "/terminal/oauth2/callback?error=%3Cscript%3Ex%3C/script%3E")
	if b := body(r3); r3.StatusCode != 403 || strings.Contains(b, "<script>") {
		t.Fatalf("idp error page: %d %q", r3.StatusCode, b)
	}
}

func TestForgedAndCrossUsedCookies(t *testing.T) {
	h := newHarness(t, "oidc", nil)
	c := noRedirect()
	try := func(ck *http.Cookie) int {
		req, _ := http.NewRequest("GET", h.front.URL+"/terminal/token", nil)
		req.AddCookie(ck)
		resp, _ := c.Do(req)
		return resp.StatusCode
	}
	// A cookie signed with another key.
	other, _ := newCookieCodec()
	v, _ := other.encode(sessionCookie, sessionData{User: "alice", Exp: time.Now().Add(time.Hour).Unix()})
	if st := try(&http.Cookie{Name: sessionCookie, Value: v}); st != 401 {
		t.Fatalf("foreign-key cookie: %d", st)
	}
	// A valid login cookie presented as a session cookie.
	v, _ = h.srv.cookies.encode(loginCookie, sessionData{User: "alice", Exp: time.Now().Add(time.Hour).Unix()})
	if st := try(&http.Cookie{Name: sessionCookie, Value: v}); st != 401 {
		t.Fatalf("login cookie as session: %d", st)
	}
	// An expired session.
	v, _ = h.srv.cookies.encode(sessionCookie, sessionData{User: "alice", Exp: time.Now().Add(-time.Second).Unix()})
	if st := try(&http.Cookie{Name: sessionCookie, Value: v}); st != 401 {
		t.Fatalf("expired session: %d", st)
	}
	// A valid one works.
	v, _ = h.srv.cookies.encode(sessionCookie, sessionData{User: "alice", Exp: time.Now().Add(time.Hour).Unix()})
	if st := try(&http.Cookie{Name: sessionCookie, Value: v}); st != 200 {
		t.Fatalf("valid session: %d", st)
	}
}

// wsDial opens a WebSocket-style upgrade through the front with a raw conn.
func wsDial(t *testing.T, frontURL string, ck *http.Cookie, basic string) (net.Conn, *bufio.Reader, int) {
	return wsDialOrigin(t, frontURL, ck, basic, "http://dtk.io")
}

func wsDialOrigin(t *testing.T, frontURL string, ck *http.Cookie, basic, origin string) (net.Conn, *bufio.Reader, int) {
	return wsDialPath(t, frontURL, "/terminal/ws", ck, basic, origin)
}

func wsDialPath(t *testing.T, frontURL, path string, ck *http.Cookie, basic, origin string) (net.Conn, *bufio.Reader, int) {
	u, _ := url.Parse(frontURL)
	conn, err := net.Dial("tcp", u.Host)
	if err != nil {
		t.Fatal(err)
	}
	req := "GET " + path + " HTTP/1.1\r\nHost: dtk.io\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n"
	if origin != "" {
		req += "Origin: " + origin + "\r\n"
	}
	if ck != nil {
		req += "Cookie: " + ck.Name + "=" + ck.Value + "\r\n"
	}
	if basic != "" {
		req += "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(basic)) + "\r\n"
	}
	conn.Write([]byte(req + "\r\n"))
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	return conn, br, resp.StatusCode
}

func TestWebSocketProxyAndSessionExpiry(t *testing.T) {
	h := newHarness(t, "oidc", map[string]string{"KUBE_TERM_SESSION_MAX": "2s"})
	sess := sessionFrom(h.login())
	if sess == nil {
		t.Fatal("login failed")
	}
	conn, br, status := wsDial(t, h.front.URL, sess, "")
	defer conn.Close()
	if status != 101 {
		t.Fatalf("upgrade status %d", status)
	}
	conn.Write([]byte("hello\n"))
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if line, err := br.ReadString('\n'); err != nil || line != "echo:hello\n" {
		t.Fatalf("echo through proxy: %q %v", line, err)
	}
	h.ttyd.mu.Lock()
	if h.ttyd.headers.Get("X-Kube-Term-User") != "alice" || h.ttyd.host != "dtk.io" {
		t.Fatalf("ws at ttyd: user %q host %q", h.ttyd.headers.Get("X-Kube-Term-User"), h.ttyd.host)
	}
	h.ttyd.mu.Unlock()
	// The session lasts 2s (cookie exp has 1s resolution): the front must
	// close the open terminal when it ends.
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	start := time.Now()
	_, err := br.ReadString('\n')
	if err == nil || time.Since(start) > 4*time.Second {
		t.Fatalf("connection not closed at session expiry (err=%v after %s)", err, time.Since(start))
	}
}

func TestBasicMode(t *testing.T) {
	h := newHarness(t, "basic", nil)
	c := noRedirect()
	resp, _ := c.Get(h.front.URL + "/terminal/")
	if resp.StatusCode != 401 || !strings.HasPrefix(resp.Header.Get("WWW-Authenticate"), "Basic") {
		t.Fatalf("no credentials: %d", resp.StatusCode)
	}
	for cred, want := range map[string]int{"admin:wrong": 401, "admin:pw": 200, "admin:pwx": 401, "": 401} {
		req, _ := http.NewRequest("GET", h.front.URL+"/terminal/", nil)
		if cred != "" {
			u, p, _ := strings.Cut(cred, ":")
			req.SetBasicAuth(u, p)
		}
		resp, _ := c.Do(req)
		if got := body(resp); resp.StatusCode != want || (want == 200 && got != "ttyd page for admin") {
			t.Fatalf("%q: %d %q", cred, resp.StatusCode, got)
		}
	}
	// OIDC endpoints don't exist in basic mode.
	resp, _ = c.Get(h.front.URL + "/terminal/oauth2/login")
	if resp.StatusCode == 302 {
		t.Fatal("oidc login served in basic mode")
	}
	conn, _, status := wsDial(t, h.front.URL, nil, "admin:pw")
	conn.Close()
	if status != 101 {
		t.Fatalf("basic ws upgrade: %d", status)
	}
	h.ttyd.mu.Lock()
	defer h.ttyd.mu.Unlock()
	if h.ttyd.headers.Get("Authorization") != "" || h.ttyd.headers.Get("X-Kube-Term-User") != "admin" {
		t.Fatalf("basic: headers at ttyd %v", h.ttyd.headers)
	}
}

func TestDiscoveryIssuerMismatch(t *testing.T) {
	idp := newFakeIdP(t)
	envs := map[string]string{
		"KUBE_TERM_AUTH": "oidc", "OIDC_ISSUER_URL": idp.issuer + "/", // trailing slash: not identical
		"OIDC_CLIENT_ID": "kube-term", "OIDC_REDIRECT_URL": "http://dtk.io/terminal/oauth2/callback",
		"OIDC_ALLOWED_GROUPS": "g",
	}
	cfg, err := loadConfig(func(k string) (string, bool) { v, ok := envs[k]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewProvider(cfg, nil).Metadata(t.Context()); err == nil || !strings.Contains(err.Error(), "issuer") {
		t.Fatalf("issuer mismatch not detected: %v", err)
	}
}

func TestConfigValidation(t *testing.T) {
	base := map[string]string{
		"KUBE_TERM_AUTH": "oidc", "OIDC_ISSUER_URL": "http://dtk.io/mock-oauth2-server/kube-term",
		"OIDC_CLIENT_ID": "kube-term", "OIDC_REDIRECT_URL": "http://dtk.io/terminal/oauth2/callback",
		"OIDC_ALLOWED_GROUPS": "kube-term-app-dev",
	}
	load := func(over map[string]string) (*Config, error) {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for k, v := range over {
			m[k] = v
		}
		return loadConfig(func(k string) (string, bool) { v, ok := m[k]; return v, ok })
	}
	c, err := load(nil)
	if err != nil || c.CookieSecure || c.Scopes[0] != "openid" {
		t.Fatalf("valid config: %v %+v", err, c)
	}
	if c, _ := load(map[string]string{"OIDC_REDIRECT_URL": "https://dtk.io/terminal/oauth2/callback"}); !c.CookieSecure {
		t.Fatal("https redirect should make cookies Secure")
	}
	if c, _ := load(map[string]string{"OIDC_SCOPES": "profile"}); c.Scopes[0] != "openid" {
		t.Fatal("openid scope not added")
	}
	for name, over := range map[string]map[string]string{
		"missing group":      {"OIDC_ALLOWED_GROUPS": ""},
		"only commas":        {"OIDC_ALLOWED_GROUPS": " , ,"},
		"old variable":       {"OIDC_REQUIRED_GROUP": "x"},
		"missing issuer":     {"OIDC_ISSUER_URL": ""},
		"wrong callback":     {"OIDC_REDIRECT_URL": "http://dtk.io/elsewhere"},
		"bad mode":           {"KUBE_TERM_AUTH": "none"},
		"basic without cred": {"KUBE_TERM_AUTH": "basic"},
		"bad session max":    {"KUBE_TERM_SESSION_MAX": "forever"},
	} {
		if _, err := load(over); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestWebSocketOrigin(t *testing.T) {
	h := newHarness(t, "oidc", nil)
	sess := sessionFrom(h.login())
	for origin, want := range map[string]int{
		"http://dtk.io":       101,
		"http://evil.example": 403,
		"http://dtk.io:8443":  403,
		"":                    403,
	} {
		conn, _, status := wsDialOrigin(t, h.front.URL, sess, "", origin)
		conn.Close()
		if status != want {
			t.Errorf("origin %q: status %d, want %d", origin, status, want)
		}
	}
}
