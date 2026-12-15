package main

// The API proxy (per-session mode). Session pods have no Kubernetes
// credentials of their own: their kubeconfig points here, with a random token
// per pod. For a valid token, the front forwards the request to the API
// server with its own ServiceAccount token, impersonating the session's
// identity:
//
//	user   KUBE_TERM_SESSION_USER          (default kube-term:session)
//	group  KUBE_TERM_GROUP_PREFIX + role   (default kube-term:<role>)
//	extra  kube-term.io/user = the person's login name
//
// RBAC grants the group its rights. The pod can't choose any of this: the
// identity comes from the front's record of the session, and requests that
// try to impersonate anything themselves are refused. The front's own RBAC
// lets it impersonate only that user and the groups of the allowed roles.

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
	"time"
)

// extraUserKey is the user extra carrying the person's login name. In the
// API server's audit log: user.extra["kube-term.io/user"].
const extraUserKey = "kube-term.io/user"

// extraUserHeader is extraUserKey as an impersonation header; the key is
// percent-encoded (Kubernetes decodes it).
const extraUserHeader = "Impersonate-Extra-kube-term.io%2fuser"

type apiIdentityKey struct{}

type apiProxy struct {
	cfg      *Config
	kube     *kubeClient
	sessions *SessionManager
	log      *slog.Logger
	proxy    *httputil.ReverseProxy
}

func newAPIProxy(cfg *Config, kube *kubeClient, sessions *SessionManager, log *slog.Logger) *apiProxy {
	p := &apiProxy{cfg: cfg, kube: kube, sessions: sessions, log: log}
	transport := kube.http.Transport // not the client: it has a timeout, and watches are long
	if transport == nil {
		transport = http.DefaultTransport
	}
	p.proxy = &httputil.ReverseProxy{
		Rewrite:       p.rewrite,
		Transport:     transport,
		FlushInterval: -1, // watches and logs stream
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil {
				p.log.Warn("API proxy error", "event", "api_proxy_error", "path", r.URL.Path, "error", err.Error())
			}
			writeStatus(w, http.StatusBadGateway, "ServiceUnavailable", "kube-term: the Kubernetes API is not reachable")
		},
	}
	return p
}

// ServeHTTP checks the session token, then forwards as the session.
func (p *apiProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	key, ok := p.sessions.Identity(token)
	if !ok {
		p.log.Warn("API request refused", "event", "api_denied", "reason", "invalid_token",
			"method", r.Method, "path", r.URL.Path, "client", r.RemoteAddr)
		writeStatus(w, http.StatusUnauthorized, "Unauthorized", "kube-term: this session has ended; open a new terminal")
		return
	}
	for name := range r.Header {
		if strings.HasPrefix(http.CanonicalHeaderKey(name), "Impersonate-") {
			p.log.Warn("API request refused", "event", "api_denied", "reason", "impersonation",
				"user", key.User, "role", key.Role, "header", name, "method", r.Method, "path", r.URL.Path)
			writeStatus(w, http.StatusForbidden, "Forbidden",
				"kube-term: sessions can't impersonate (--as, --as-group); open a terminal in another role instead")
			return
		}
	}
	p.log.Debug("API request", "event", "api_request", "user", key.User, "role", key.Role,
		"method", r.Method, "path", r.URL.Path, "query", r.URL.RawQuery)
	p.proxy.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), apiIdentityKey{}, key)))
}

func (p *apiProxy) rewrite(pr *httputil.ProxyRequest) {
	key := pr.In.Context().Value(apiIdentityKey{}).(sessionKey)
	pr.SetURL(p.kube.base)
	h := pr.Out.Header
	h.Del("Authorization")
	if token, err := p.kube.bearer(); err == nil && token != "" {
		h.Set("Authorization", "Bearer "+token)
	} else if err != nil {
		p.log.Error("API proxy: no ServiceAccount token", "error", err.Error())
	}
	sc := p.cfg.Session
	h["Impersonate-User"] = []string{sc.User}
	h["Impersonate-Group"] = []string{sc.Group(key.Role)}
	h[extraUserHeader] = []string{key.User}
}

// writeStatus answers like the API server, so kubectl shows the message.
func writeStatus(w http.ResponseWriter, code int, reason, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]any{
		"kind": "Status", "apiVersion": "v1", "metadata": map[string]any{},
		"status": "Failure", "message": msg, "reason": reason, "code": code,
	})
}

// newAPIServer serves the API proxy over TLS with the session manager's
// certificate.
func newAPIServer(cfg *Config, p *apiProxy, cert tls.Certificate) *http.Server {
	return &http.Server{
		Addr:              cfg.Session.APIListen,
		Handler:           p,
		ReadHeaderTimeout: 10 * time.Second,
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		ErrorLog:          slog.NewLogLogger(p.log.Handler(), slog.LevelDebug),
	}
}

// selfSignedCert makes the API proxy's certificate for host, valid for a
// year (the front restarts long before; every start makes a new one, and
// session pods don't outlive the front). It is its own CA: session
// kubeconfigs trust exactly this certificate.
func selfSignedCert(host string) (tls.Certificate, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: host, Organization: []string{"kube-term"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
	}
	if ip := net.ParseIP(host); ip != nil {
		tmpl.IPAddresses = []net.IP{ip}
	} else {
		tmpl.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	cert, err := tls.X509KeyPair(certPEM, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	return cert, certPEM, err
}

// checkImpersonation asks the API server (SelfSubjectAccessReview) whether
// the front may impersonate what sessions need, and logs what's missing. Not
// fatal: RBAC may be applied after the front starts. Returns the problems.
func checkImpersonation(ctx context.Context, cfg *Config, kube *kubeClient, log *slog.Logger) []string {
	sc := cfg.Session
	type attr struct{ group, resource, sub, name string }
	checks := []attr{{"", "users", "", sc.User}}
	for _, role := range sessionRoles(cfg) {
		checks = append(checks, attr{"", "groups", "", sc.Group(role)})
	}
	checks = append(checks, attr{"authentication.k8s.io", "userextras", extraUserKey, ""})
	var problems []string
	for _, c := range checks {
		ra := map[string]any{"verb": "impersonate", "group": c.group, "resource": c.resource}
		if c.sub != "" {
			ra["subresource"] = c.sub
		}
		if c.name != "" {
			ra["name"] = c.name
		}
		var out struct {
			Status struct {
				Allowed bool `json:"allowed"`
			} `json:"status"`
		}
		what := c.resource + "/" + c.sub + c.name
		err := kube.do(ctx, http.MethodPost, "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews", nil, map[string]any{
			"apiVersion": "authorization.k8s.io/v1", "kind": "SelfSubjectAccessReview",
			"spec": map[string]any{"resourceAttributes": ra},
		}, &out)
		switch {
		case err != nil:
			problems = append(problems, what+": "+err.Error())
		case !out.Status.Allowed:
			problems = append(problems, what)
		}
	}
	if len(problems) > 0 {
		log.Warn("the front can't impersonate everything sessions need: those sessions' kubectl will fail",
			"event", "impersonation_check", "missing", problems)
	} else {
		log.Info("impersonation rights checked", "event", "impersonation_check", "user", sc.User, "roles", sessionRoles(cfg))
	}
	return problems
}

// sessionRoles are the roles sessions can have.
func sessionRoles(cfg *Config) []string {
	if cfg.AuthMode == "basic" {
		var roles []string
		if cfg.needsBasicRole() {
			roles = append(roles, cfg.Session.BasicRole)
		}
		for _, u := range cfg.BasicUsers {
			if u.Role != "" && !containsString(roles, u.Role) {
				roles = append(roles, u.Role)
			}
		}
		return roles
	}
	var roles []string
	for _, g := range cfg.AllowedGroups {
		if r := strings.TrimPrefix(g, "/"); validRoleName(r) && !containsString(roles, r) {
			roles = append(roles, r)
		}
	}
	return roles
}
