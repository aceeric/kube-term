package main

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// logEvents parses the captured JSON log into its lines.
func logEvents(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var out []map[string]any
	sc := bufio.NewScanner(strings.NewReader(raw))
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("log line isn't JSON: %q", sc.Text())
		}
		out = append(out, m)
	}
	return out
}

func eventNamed(evs []map[string]any, name string) map[string]any {
	for _, e := range evs {
		if e["event"] == name {
			return e
		}
	}
	return nil
}

// At debug level the login is traced step by step, and every request is
// logged, but nothing replayable appears: not the code, state, nonce, ID
// token, cookies or client secret.
func TestDebugLogging(t *testing.T) {
	h := newHarness(t, "oidc", map[string]string{"test:debuglog": "true", "KUBE_TERM_LOG_LEVEL": "debug"})
	var idToken, nonce string
	mint := h.idp.mint
	h.idp.mint = func(g codeGrant) string { idToken, nonce = mint(g), g.Nonce; return idToken }

	c := noRedirect()
	// A browser navigation without a session: logged with the reason.
	req, _ := http.NewRequest("GET", h.front.URL+"/terminal/", nil)
	req.Header.Set("Accept", "text/html")
	if resp, err := c.Do(req); err != nil || resp.StatusCode != 302 {
		t.Fatalf("unauthenticated navigation: %v %v", resp, err)
	}
	// The login, done by hand to keep the code and state.
	resp, err := c.Get(h.front.URL + "/terminal/oauth2/login")
	if err != nil {
		t.Fatal(err)
	}
	var loginCk *http.Cookie
	for _, ck := range resp.Cookies() {
		if ck.Name == loginCookie {
			loginCk = ck
		}
	}
	code, state := h.idp.authorize(t, resp.Header.Get("Location"))
	req, _ = http.NewRequest("GET", h.front.URL+"/terminal/oauth2/callback?code="+url.QueryEscape(code)+"&state="+url.QueryEscape(state), nil)
	req.AddCookie(loginCk)
	cb, err := c.Do(req)
	if err != nil || cb.StatusCode != 302 {
		t.Fatalf("callback: %v %v", cb, err)
	}
	session := sessionFrom(cb)
	req, _ = http.NewRequest("GET", h.front.URL+"/terminal/", nil)
	req.AddCookie(session)
	if resp, err := c.Do(req); err != nil || resp.StatusCode != 200 {
		t.Fatalf("terminal page: %v %v", resp, err)
	}
	http.Get(h.front.URL + "/healthz")

	raw := h.logs.String()
	evs := logEvents(t, raw)
	for _, name := range []string{"no_session", "login_start", "oidc_discovery", "oidc_jwks", "oidc_token", "oidc_claims", "login", "http_request"} {
		if eventNamed(evs, name) == nil {
			t.Errorf("no %q event in the debug log", name)
		}
	}
	if e := eventNamed(evs, "no_session"); e != nil && e["reason"] != "no session cookie" {
		t.Errorf("no_session reason: %v", e["reason"])
	}
	if e := eventNamed(evs, "oidc_claims"); e != nil {
		if e["preferred_username"] != "alice" || !strings.Contains(raw, `"groups":["kube-term-app-dev"]`) {
			t.Errorf("claims event lacks username or groups: %v", e)
		}
	}
	var paths []string
	for _, e := range evs {
		if e["event"] == "http_request" {
			p, _ := e["path"].(string)
			paths = append(paths, p)
			if strings.Contains(p, "?") {
				t.Errorf("request path logged with its query: %s", p)
			}
		}
	}
	if strings.Contains(strings.Join(paths, " "), "/healthz") {
		t.Error("probe requests are logged")
	}
	if !strings.Contains(strings.Join(paths, " "), "/terminal/oauth2/callback") {
		t.Errorf("callback request not logged: %v", paths)
	}
	for what, secret := range map[string]string{
		"code": code, "state": state, "ID token": idToken, "session cookie": session.Value,
		"login cookie": loginCk.Value, "client secret": h.cfg.ClientSecret, "nonce": nonce,
	} {
		if secret == "" {
			t.Fatalf("test setup: empty %s", what)
		}
		if strings.Contains(raw, secret) {
			t.Errorf("the debug log contains the %s", what)
		}
	}
	// Each JWS part on its own must not appear either (e.g. a logged payload).
	for _, part := range strings.Split(idToken, ".") {
		if len(part) > 16 && strings.Contains(raw, part) {
			t.Error("the debug log contains part of the ID token")
		}
	}
}

// At the default level nothing debug is logged; the login line still is.
func TestInfoLoggingDefault(t *testing.T) {
	h := newHarness(t, "oidc", map[string]string{"test:debuglog": "true"})
	if h.cfg.LogLevel.String() != "INFO" {
		t.Fatalf("default level %s", h.cfg.LogLevel)
	}
	if cb := h.login(); cb.StatusCode != 302 {
		t.Fatalf("login: %d", cb.StatusCode)
	}
	evs := logEvents(t, h.logs.String())
	for _, e := range evs {
		if e["level"] == "DEBUG" {
			t.Errorf("debug line at info level: %v", e)
		}
	}
	if eventNamed(evs, "login") == nil {
		t.Error("no login event at info level")
	}
}

// WebSocket upgrades still work through the request logger (it must pass
// Hijack through), and are logged as 101.
func TestDebugLoggingWebSocket(t *testing.T) {
	h := newHarness(t, "oidc", map[string]string{"test:debuglog": "true", "KUBE_TERM_LOG_LEVEL": "debug"})
	session := sessionFrom(h.login())
	conn, br, status := wsDial(t, h.front.URL, session, "")
	if status != 101 {
		t.Fatalf("upgrade through the request logger: %d", status)
	}
	conn.Write([]byte("ping\n")) // the fake ttyd echoes
	if line, err := br.ReadString('\n'); err != nil || line != "echo:ping\n" {
		t.Fatalf("echo through the upgraded connection: %q %v", line, err)
	}
	conn.Close()
	found := false
	// The request is logged when the handler returns, after the connection closes.
	for deadline := time.Now().Add(3 * time.Second); !found && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		for _, e := range logEvents(t, h.logs.String()) {
			if e["event"] == "http_request" && e["websocket"] == true && e["status"] == float64(101) {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("WebSocket request not logged as 101:\n%s", h.logs.String())
	}
}

func TestLogLevelConfig(t *testing.T) {
	for in, want := range map[string]string{"debug": "DEBUG", "INFO": "INFO", "warn": "WARN", "error": "ERROR"} {
		cfg, err := loadConfig(func(k string) (string, bool) {
			v, ok := map[string]string{"KUBE_TERM_AUTH": "basic", "KUBE_TERM_BASIC_CREDENTIAL": "a:b", "KUBE_TERM_LOG_LEVEL": in}[k]
			return v, ok
		})
		if err != nil || cfg.LogLevel.String() != want {
			t.Errorf("%s: %v %v", in, cfg, err)
		}
	}
	_, err := loadConfig(func(k string) (string, bool) {
		v, ok := map[string]string{"KUBE_TERM_AUTH": "basic", "KUBE_TERM_BASIC_CREDENTIAL": "a:b", "KUBE_TERM_LOG_LEVEL": "verbose"}[k]
		return v, ok
	})
	if err == nil || !strings.Contains(err.Error(), "KUBE_TERM_LOG_LEVEL") {
		t.Errorf("invalid level accepted: %v", err)
	}
}
