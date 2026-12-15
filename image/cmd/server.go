package main

import (
	"bufio"
	"context"
	"crypto/subtle"
	"html"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"
)

// Server authenticates requests (OIDC or basic) and proxies authenticated
// ones to ttyd, adding the user header ttyd's --auth-header trusts.
type Server struct {
	cfg      *Config
	provider *Provider // nil in basic mode
	cookies  *cookieCodec
	proxy    *httputil.ReverseProxy
	sessions *SessionManager // per-session mode only
	log      *slog.Logger
	now      func() time.Time
}

// upstream is where a request is proxied in per-session mode: the user's
// session pod, and the credential its ttyd requires.
type upstream struct {
	url  *url.URL
	auth string
}

type ctxKey int

const (
	userKey ctxKey = iota
	statusKey
	upstreamKey
)

func NewServer(cfg *Config, provider *Provider, log *slog.Logger) (*Server, error) {
	codec, err := newCookieCodec()
	if err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, provider: provider, cookies: codec, log: log, now: time.Now}
	s.proxy = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			up, perSession := pr.In.Context().Value(upstreamKey).(upstream)
			if perSession {
				pr.SetURL(up.url)
			} else {
				pr.SetURL(cfg.Upstream)
			}
			// ttyd's --check-origin compares Origin with Host, so keep the
			// browser's Host rather than the upstream's.
			pr.Out.Host = pr.In.Host
			pr.SetXForwarded()
			// Never pass client-supplied credentials or identity through: the
			// user header is ttyd's only authentication.
			pr.Out.Header.Del(cfg.UserHeader)
			pr.Out.Header.Del("Authorization")
			pr.Out.Header.Del("Cookie")
			if user, ok := pr.In.Context().Value(userKey).(string); ok {
				pr.Out.Header.Set(cfg.UserHeader, user)
			}
			if perSession {
				// A session pod's ttyd requires its own credential instead.
				pr.Out.Header.Set("Authorization", up.auth)
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			if p, ok := resp.Request.Context().Value(statusKey).(*int); ok {
				*p = resp.StatusCode
			}
			return nil
		},
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	return s, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("ok\n"))
	})
	if s.cfg.AuthMode == "oidc" {
		mux.HandleFunc("GET "+s.cfg.LoginPath(), s.handleLogin)
		mux.HandleFunc("GET "+s.cfg.CallbackPath(), s.handleCallback)
		mux.HandleFunc("GET "+s.cfg.LogoutPath(), s.handleLogout)
	}
	mux.HandleFunc(s.cfg.BasePath, s.handleTerminal)
	mux.HandleFunc(s.cfg.BasePath+"/", s.handleTerminal)
	return securityHeaders(s.logRequests(mux))
}

// logRequests logs each request at debug level when it ends: method, path
// (never the query, which carries the login code and state), status,
// duration and client. Probes (/healthz) are skipped.
func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" || !s.log.Enabled(r.Context(), slog.LevelDebug) {
			next.ServeHTTP(w, r)
			return
		}
		rec := &statusRecorder{ResponseWriter: w}
		start := s.now()
		next.ServeHTTP(rec, r)
		status := rec.status
		if status == 0 {
			status = http.StatusOK // nothing written, or a hijacked (WebSocket) connection
			if rec.hijacked {
				status = http.StatusSwitchingProtocols
			}
		}
		s.log.Debug("request", "event", "http_request", "method", r.Method, "path", r.URL.Path,
			"status", status, "duration_ms", s.now().Sub(start).Milliseconds(),
			"websocket", isWebSocket(r), "client", clientAddr(r))
	})
}

// statusRecorder captures the response status. Unwrap lets the proxy reach
// the real ResponseWriter's Hijack and Flush (http.ResponseController).
type statusRecorder struct {
	http.ResponseWriter
	status   int
	hijacked bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (r *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	r.hijacked = true
	return http.NewResponseController(r.ResponseWriter).Hijack()
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func isWebSocket(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

// sameOrigin reports whether a WebSocket handshake comes from a page served
// by this host (the Origin's host:port equals the request's Host), the same
// rule ttyd's --check-origin applies. Browsers always send Origin on
// WebSocket handshakes.
func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return false
	}
	u, err := url.Parse(o)
	return err == nil && u.Host != "" && strings.EqualFold(u.Host, r.Host)
}

func clientAddr(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	return r.RemoteAddr
}

// handleTerminal serves everything under the base path: authenticate, then proxy.
func (s *Server) handleTerminal(w http.ResponseWriter, r *http.Request) {
	var user string
	var roles []string
	deadline := time.Time{}
	switch s.cfg.AuthMode {
	case "basic":
		u, ok := s.checkBasic(r)
		if !ok {
			w.Header().Set("WWW-Authenticate", `Basic realm="kube-term", charset="UTF-8"`)
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		user = u
	case "oidc":
		sd, why := s.sessionOrReason(r)
		if sd == nil {
			s.log.Debug("not logged in", "event", "no_session", "reason", why, "path", r.URL.Path,
				"websocket", isWebSocket(r), "client", clientAddr(r))
			// Browsers navigating to the page get sent to the IdP; the page's
			// own fetches and WebSocket get a plain 401.
			if r.Method == http.MethodGet && !isWebSocket(r) && strings.Contains(r.Header.Get("Accept"), "text/html") {
				http.Redirect(w, r, s.cfg.LoginPath(), http.StatusFound)
				return
			}
			http.Error(w, "not logged in", http.StatusUnauthorized)
			return
		}
		user = sd.User
		roles = sd.Roles
		deadline = time.Unix(sd.Exp, 0)
	}

	if isWebSocket(r) && !sameOrigin(r) {
		s.log.Warn("terminal session refused", "event", "terminal_refused", "reason", "cross_origin",
			"user", user, "origin", r.Header.Get("Origin"), "client", clientAddr(r))
		http.Error(w, "cross-origin WebSocket refused", http.StatusForbidden)
		return
	}

	ctx := context.WithValue(r.Context(), userKey, user)
	if !deadline.IsZero() {
		// Ends the request, and closes an upgraded WebSocket, when the session
		// expires.
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}
	if isWebSocket(r) && s.cfg.IdleTimeout > 0 {
		var stop func()
		ctx, w, stop = withIdleTimeout(ctx, w, s.cfg.IdleTimeout, s.now)
		defer stop()
	}
	if s.sessions != nil {
		s.serveSession(w, r.WithContext(ctx), user, roles, deadline)
		return
	}
	if !isWebSocket(r) {
		s.proxy.ServeHTTP(w, r.WithContext(ctx))
		return
	}
	// ServeHTTP returns when the WebSocket closes; ModifyResponse records
	// whether ttyd accepted the upgrade.
	status := new(int)
	start := s.now()
	s.proxy.ServeHTTP(w, r.WithContext(context.WithValue(ctx, statusKey, status)))
	if *status == http.StatusSwitchingProtocols {
		s.log.Info("terminal session", "event", "terminal_session", "user", user, "client", clientAddr(r),
			"started", start.UTC().Format(time.RFC3339), "duration", s.now().Sub(start).Round(time.Second).String(),
			"ended", endReason(ctx))
	} else {
		s.log.Warn("terminal session refused", "event", "terminal_refused", "reason", "upstream",
			"user", user, "status", *status, "client", clientAddr(r))
	}
}

func (s *Server) checkBasic(r *http.Request) (string, bool) {
	u, p, ok := r.BasicAuth()
	if !ok || !validUsername(u) {
		return "", false
	}
	got := []byte(u + ":" + p)
	if len(s.cfg.BasicUsers) == 0 {
		return u, subtle.ConstantTimeCompare(got, []byte(s.cfg.BasicCredential)) == 1
	}
	// Every user is compared, so the time taken doesn't tell which exist.
	match := 0
	for _, bu := range s.cfg.BasicUsers {
		match |= subtle.ConstantTimeCompare(got, []byte(bu.Username+":"+bu.Password))
	}
	return u, match == 1
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	meta, err := s.provider.Metadata(r.Context())
	if err != nil {
		s.log.Error("identity provider unavailable", "event", "idp_error", "error", err.Error())
		s.page(w, http.StatusBadGateway, "Identity provider unavailable", "kube-term couldn't reach the identity provider. Try again shortly.")
		return
	}
	state, err1 := randomString(32)
	nonce, err2 := randomString(32)
	verifier, err3 := randomString(32) // 43 characters, as PKCE requires at least
	if err1 != nil || err2 != nil || err3 != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	val, err := s.cookies.encode(loginCookie, loginData{
		State: state, Nonce: nonce, Verifier: verifier, Exp: s.now().Add(loginTTL).Unix(),
	})
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	s.setCookie(w, loginCookie, val, s.cfg.BasePath+"/oauth2", loginTTL)
	s.log.Debug("redirecting to the identity provider", "event", "login_start",
		"authorization_endpoint", meta.AuthorizationEndpoint, "client_id", s.cfg.ClientID,
		"redirect_uri", s.cfg.RedirectURL, "scopes", s.cfg.Scopes, "client", clientAddr(r))
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, s.provider.AuthCodeURL(meta, state, nonce, verifier), http.StatusFound)
}

func (s *Server) handleCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		s.log.Warn("login refused by identity provider", "event", "login_denied", "reason", "idp_error",
			"error", e, "description", q.Get("error_description"), "client", clientAddr(r))
		s.page(w, http.StatusForbidden, "Login failed", "The identity provider refused the login: "+e)
		return
	}
	ck, err := r.Cookie(loginCookie)
	var ld loginData
	if err != nil || s.cookies.decode(loginCookie, ck.Value, &ld) != nil || s.now().Unix() >= ld.Exp {
		s.page(w, http.StatusBadRequest, "Login expired", "The login took too long or started elsewhere. Please start again.")
		return
	}
	s.clearCookie(w, loginCookie, s.cfg.BasePath+"/oauth2")
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(ld.State)) != 1 {
		s.log.Warn("login rejected", "event", "login_denied", "reason", "state_mismatch", "client", clientAddr(r))
		s.page(w, http.StatusBadRequest, "Login failed", "The login response didn't match the request. Please start again.")
		return
	}
	code := q.Get("code")
	if code == "" {
		s.page(w, http.StatusBadRequest, "Login failed", "The identity provider returned no authorization code.")
		return
	}
	meta, err := s.provider.Metadata(r.Context())
	if err != nil {
		s.page(w, http.StatusBadGateway, "Identity provider unavailable", "kube-term couldn't reach the identity provider.")
		return
	}
	rawID, err := s.provider.Exchange(r.Context(), meta, code, ld.Verifier)
	if err != nil {
		s.log.Warn("login rejected", "event", "login_denied", "reason", "token_exchange", "error", err.Error(), "client", clientAddr(r))
		s.page(w, http.StatusBadGateway, "Login failed", "kube-term couldn't redeem the login with the identity provider.")
		return
	}
	id, err := s.provider.Verify(r.Context(), meta, rawID, ld.Nonce)
	if err != nil {
		s.log.Warn("login rejected", "event", "login_denied", "reason", "invalid_id_token", "error", err.Error(), "client", clientAddr(r))
		s.page(w, http.StatusForbidden, "Login failed", "The identity provider's token was not valid for kube-term.")
		return
	}
	group := allowedGroup(id.Groups, s.cfg.AllowedGroups)
	if group == "" {
		s.log.Warn("login rejected", "event", "login_denied", "reason", "not_in_group",
			"user", id.Username, "groups", id.Groups, "allowed_groups", s.cfg.AllowedGroups, "client", clientAddr(r))
		need := "group " + s.cfg.AllowedGroups[0]
		if len(s.cfg.AllowedGroups) > 1 {
			need = "one of the groups " + strings.Join(s.cfg.AllowedGroups, ", ")
		}
		s.page(w, http.StatusForbidden, "Not authorized",
			"You're logged in as "+id.Username+", but kube-term requires membership in "+need+".")
		return
	}
	val, err := s.cookies.encode(sessionCookie, sessionData{User: id.Username, Exp: s.now().Add(s.cfg.SessionMax).Unix(),
		Roles: userRoles(id.Groups, s.cfg.AllowedGroups)})
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	s.setCookie(w, sessionCookie, val, s.cfg.BasePath, s.cfg.SessionMax)
	s.log.Info("login", "event", "login", "user", id.Username, "groups", id.Groups, "allowed_by", group, "client", clientAddr(r),
		"session_expires", s.now().Add(s.cfg.SessionMax).UTC().Format(time.RFC3339))
	http.Redirect(w, r, s.cfg.BasePath+"/", http.StatusFound)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if sd, ok := s.currentSession(r); ok {
		s.log.Info("logout", "event", "logout", "user", sd.User, "client", clientAddr(r))
	}
	s.clearCookie(w, sessionCookie, s.cfg.BasePath)
	w.Header().Set("Cache-Control", "no-store")
	s.page(w, http.StatusOK, "Logged out",
		"You're logged out of kube-term. Terminals already open stay open until their session ends.",
		s.cfg.LoginPath(), "Log in again")
}

// page writes a minimal HTML page. title and text are always escaped (text
// can include the username from a token, which the user may control); the
// optional link is built here from trusted values.
func (s *Server) page(w http.ResponseWriter, status int, title, text string, link ...string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	body := html.EscapeString(text)
	if len(link) == 2 {
		body += ` <a href="` + html.EscapeString(link[0]) + `">` + html.EscapeString(link[1]) + `</a>`
	}
	w.Write([]byte("<!DOCTYPE html><html><head><meta charset=\"utf-8\"><title>kube-term: " + html.EscapeString(title) +
		"</title></head><body style=\"font-family:sans-serif;max-width:40em;margin:3em auto\"><h1>" +
		html.EscapeString(title) + "</h1><p>" + body + "</p></body></html>\n"))
}
