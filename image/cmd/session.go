package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

// Cookies are "<base64url(JSON payload)>.<base64url(HMAC-SHA256)>". The MAC
// covers the cookie's name too, so one kind of cookie can't be replayed as
// another. The key is random per process: restarting the front ends all
// sessions, which is acceptable for a single-pod deployment.

const (
	sessionCookie = "kube_term_session"
	loginCookie   = "kube_term_login"
	loginTTL      = 10 * time.Minute
)

type sessionData struct {
	User string `json:"u"`
	Exp  int64  `json:"exp"`
	// Roles are the user's groups that are in OIDC_ALLOWED_GROUPS, fixed at
	// login, in the order of OIDC_ALLOWED_GROUPS. Per-session mode lets the
	// user open terminals in each of them (/terminal/<role>/).
	Roles []string `json:"r,omitempty"`
}

type loginData struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Exp      int64  `json:"exp"`
}

type cookieCodec struct {
	key []byte
}

func newCookieCodec() (*cookieCodec, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	return &cookieCodec{key: key}, nil
}

func (c *cookieCodec) mac(name, payload string) []byte {
	m := hmac.New(sha256.New, c.key)
	m.Write([]byte(name))
	m.Write([]byte{0})
	m.Write([]byte(payload))
	return m.Sum(nil)
}

func (c *cookieCodec) encode(name string, v any) (string, error) {
	j, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	payload := b64.EncodeToString(j)
	return payload + "." + b64.EncodeToString(c.mac(name, payload)), nil
}

var errBadCookie = errors.New("invalid cookie")

func (c *cookieCodec) decode(name, value string, into any) error {
	payload, sig, ok := strings.Cut(value, ".")
	if !ok {
		return errBadCookie
	}
	got, err := b64.DecodeString(sig)
	if err != nil || !hmac.Equal(got, c.mac(name, payload)) {
		return errBadCookie
	}
	j, err := b64.DecodeString(payload)
	if err != nil {
		return errBadCookie
	}
	if err := json.Unmarshal(j, into); err != nil {
		return errBadCookie
	}
	return nil
}

func randomString(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return b64.EncodeToString(b), nil
}

func (s *Server) setCookie(w http.ResponseWriter, name, value, path string, maxAge time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     path,
		MaxAge:   int(maxAge.Seconds()),
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		// Lax: sent on the top-level redirect back from the IdP, not on
		// cross-site subrequests (including WebSocket handshakes).
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearCookie(w http.ResponseWriter, name, path string) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: "", Path: path, MaxAge: -1,
		HttpOnly: true, Secure: s.cfg.CookieSecure, SameSite: http.SameSiteLaxMode,
	})
}

// currentSession returns the valid session in the request, if any.
func (s *Server) currentSession(r *http.Request) (*sessionData, bool) {
	sd, why := s.sessionOrReason(r)
	return sd, why == ""
}

// sessionOrReason returns the valid session in the request, or why there's
// none (for debug logging).
func (s *Server) sessionOrReason(r *http.Request) (*sessionData, string) {
	ck, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil, "no session cookie"
	}
	var sd sessionData
	if s.cookies.decode(sessionCookie, ck.Value, &sd) != nil {
		return nil, "session cookie invalid (forged, or signed before the front restarted)"
	}
	if !validUsername(sd.User) {
		return nil, "session cookie has an invalid user"
	}
	if s.now().Unix() >= sd.Exp {
		return nil, "session expired"
	}
	return &sd, ""
}
