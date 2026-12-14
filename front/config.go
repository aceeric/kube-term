package main

import (
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config is read from environment variables. See README.md for the full list.
type Config struct {
	ListenAddr string        // KUBE_TERM_LISTEN, default ":8080"
	Upstream   *url.URL      // KUBE_TERM_UPSTREAM, default "http://127.0.0.1:7681" (ttyd)
	BasePath   string        // KUBE_TERM_BASE_PATH, default "/terminal"
	UserHeader string        // KUBE_TERM_USER_HEADER, default "X-Kube-Term-User" (ttyd --auth-header)
	AuthMode   string        // KUBE_TERM_AUTH: "oidc" or "basic"
	SessionMax time.Duration // KUBE_TERM_SESSION_MAX, default 8h
	// IdleTimeout (KUBE_TERM_IDLE_TIMEOUT): close a terminal after this long
	// without keyboard input. 0 (the default) never does.
	IdleTimeout time.Duration
	// CookieSecure marks cookies Secure (HTTPS only). KUBE_TERM_COOKIE_SECURE;
	// default true when OIDC_REDIRECT_URL is https.
	CookieSecure bool

	// basic mode
	BasicCredential string // KUBE_TERM_BASIC_CREDENTIAL, "user:password" (one user)
	// BasicUsers (KUBE_TERM_BASIC_USERS_FILE): several users, each with a
	// role. Instead of BasicCredential.
	BasicUsers []basicUser
	// Roles (KUBE_TERM_ROLES_FILE, per-session mode): per role, its app
	// namespaces. Optional.
	Roles map[string]roleOptions

	// oidc mode
	Issuer        string   // OIDC_ISSUER_URL, exact issuer (no trailing slash added or removed)
	ClientID      string   // OIDC_CLIENT_ID
	ClientSecret  string   // OIDC_CLIENT_SECRET (empty = public client)
	RedirectURL   string   // OIDC_REDIRECT_URL, must end in <base path>/oauth2/callback
	Scopes        []string // OIDC_SCOPES, default "openid profile"
	UsernameClaim string   // OIDC_USERNAME_CLAIM, default "preferred_username" (falls back to "sub")
	GroupsClaim   string   // OIDC_GROUPS_CLAIM, default "groups"
	// AllowedGroups (OIDC_ALLOWED_GROUPS, comma-separated): a user must be in
	// at least one. Spaces around names are ignored, and so is a leading "/"
	// (Keycloak's full group path), here and in the token.
	AllowedGroups []string
	// CAFile is a PEM bundle of extra CAs to trust, on top of the system's,
	// when calling the issuer (OIDC_CA_FILE). Needed when the issuer's
	// certificate comes from a private CA.
	CAFile string
	// LogLevel is the minimum level logged (KUBE_TERM_LOG_LEVEL: debug, info,
	// warn or error; default info). debug adds a line per request and the
	// details of each login, never tokens, codes, cookies or secrets.
	LogLevel slog.Level

	// Mode (KUBE_TERM_MODE): "single" (default) proxies every user to the
	// ttyd beside the front in the same pod; "per-session" starts a session
	// pod per user and proxies to it. See sessions.go.
	Mode    string
	Session SessionConfig // per-session mode only
}

// SessionConfig configures session pods (KUBE_TERM_MODE=per-session).
type SessionConfig struct {
	Namespace       string        // KUBE_TERM_POD_NAMESPACE (Downward API): where session pods run
	FrontPodName    string        // KUBE_TERM_POD_NAME (Downward API): owner of session pods
	FrontPodUID     string        // KUBE_TERM_POD_UID (Downward API)
	Image           string        // KUBE_TERM_SESSION_IMAGE, required
	ImagePullPolicy string        // KUBE_TERM_SESSION_IMAGE_PULL_POLICY, default IfNotPresent
	ServiceAccount  string        // KUBE_TERM_SESSION_SERVICEACCOUNT, default "kube-term-session" (no token is mounted)
	Port            int           // KUBE_TERM_SESSION_PORT, default 7681 (ttyd in the session pod)
	Grace           time.Duration // KUBE_TERM_SESSION_GRACE, default 15s: delay before deleting an unused pod
	StartTimeout    time.Duration // KUBE_TERM_SESSION_START_TIMEOUT, default 90s
	// Passed through to the session pod's environment.
	AppNamespaces    string // KUBE_TERM_NAMESPACES
	DefaultNamespace string // KUBE_TERM_DEFAULT_NAMESPACE
	// TerminalOptionsFile (KUBE_TERM_TERMINAL_OPTIONS_FILE): ttyd client
	// options (fonts, colors) copied into each session pod. Optional.
	TerminalOptionsFile string

	// Identity. Session pods reach the Kubernetes API only through the
	// front's API proxy, which impersonates User, the group GroupPrefix+role,
	// and the person's name as the user extra "kube-term.io/user".
	User        string // KUBE_TERM_SESSION_USER, default "kube-term:session"
	GroupPrefix string // KUBE_TERM_GROUP_PREFIX, default "kube-term:"
	// BasicRole (KUBE_TERM_BASIC_ROLE): the role of every basic-auth user,
	// who has no groups. Required with KUBE_TERM_AUTH=basic.
	BasicRole string
	APIListen string // KUBE_TERM_API_LISTEN, default ":6443": the API proxy (TLS)
	// APIURL (KUBE_TERM_API_URL): the API proxy as session pods reach it,
	// default https://kube-term-api.<namespace>.svc:6443. Its host goes in
	// the proxy's certificate.
	APIURL string

	// Caps on session pods: at most MaxPods in all
	// (KUBE_TERM_MAX_SESSION_PODS, default 50) and MaxPodsPerUser for one
	// person (KUBE_TERM_MAX_SESSION_PODS_PER_USER, default 3: one per role
	// open at once). A terminal past either cap is refused.
	MaxPods        int
	MaxPodsPerUser int

	// Pod (KUBE_TERM_SESSION_POD_FILE): scheduling and resources.
	Pod podOptions
}

// needsBasicRole: some basic-auth user has no role of their own.
func (c *Config) needsBasicRole() bool {
	if len(c.BasicUsers) == 0 {
		return true
	}
	for _, u := range c.BasicUsers {
		if u.Role == "" {
			return true
		}
	}
	return false
}

// basicRoleOf is a basic-auth user's role.
func (c *Config) basicRoleOf(user string) string {
	for _, u := range c.BasicUsers {
		if u.Username == user && u.Role != "" {
			return u.Role
		}
	}
	return c.Session.BasicRole
}

// Group is the Kubernetes group a role's sessions impersonate.
func (sc SessionConfig) Group(role string) string { return sc.GroupPrefix + role }

// LoadConfig reads and validates the configuration from the environment.
func LoadConfig() (*Config, error) {
	return loadConfig(os.LookupEnv)
}

func loadConfig(lookup func(string) (string, bool)) (*Config, error) {
	get := func(name, def string) string {
		if v, ok := lookup(name); ok && v != "" {
			return v
		}
		return def
	}
	c := &Config{
		ListenAddr:      get("KUBE_TERM_LISTEN", ":8080"),
		BasePath:        strings.TrimRight(get("KUBE_TERM_BASE_PATH", "/terminal"), "/"),
		UserHeader:      get("KUBE_TERM_USER_HEADER", "X-Kube-Term-User"),
		AuthMode:        get("KUBE_TERM_AUTH", "oidc"),
		BasicCredential: get("KUBE_TERM_BASIC_CREDENTIAL", ""),
		Issuer:          get("OIDC_ISSUER_URL", ""),
		ClientID:        get("OIDC_CLIENT_ID", ""),
		ClientSecret:    get("OIDC_CLIENT_SECRET", ""),
		RedirectURL:     get("OIDC_REDIRECT_URL", ""),
		Scopes:          strings.Fields(get("OIDC_SCOPES", "openid profile")),
		UsernameClaim:   get("OIDC_USERNAME_CLAIM", "preferred_username"),
		GroupsClaim:     get("OIDC_GROUPS_CLAIM", "groups"),
		CAFile:          get("OIDC_CA_FILE", ""),
	}
	if err := c.LogLevel.UnmarshalText([]byte(get("KUBE_TERM_LOG_LEVEL", "info"))); err != nil {
		return nil, fmt.Errorf("KUBE_TERM_LOG_LEVEL must be debug, info, warn or error: %v", err)
	}
	if !strings.HasPrefix(c.BasePath, "/") {
		return nil, fmt.Errorf("KUBE_TERM_BASE_PATH must start with /: %q", c.BasePath)
	}
	up, err := url.Parse(get("KUBE_TERM_UPSTREAM", "http://127.0.0.1:7681"))
	if err != nil || up.Host == "" {
		return nil, fmt.Errorf("KUBE_TERM_UPSTREAM is not a URL: %v", err)
	}
	c.Upstream = up
	if c.SessionMax, err = time.ParseDuration(get("KUBE_TERM_SESSION_MAX", "8h")); err != nil || c.SessionMax <= 0 {
		return nil, fmt.Errorf("KUBE_TERM_SESSION_MAX must be a positive duration like 8h: %v", err)
	}
	if c.IdleTimeout, err = time.ParseDuration(get("KUBE_TERM_IDLE_TIMEOUT", "0s")); err != nil || c.IdleTimeout < 0 {
		return nil, fmt.Errorf("KUBE_TERM_IDLE_TIMEOUT must be a duration like 30m, or 0s for none: %v", err)
	}

	for _, g := range strings.Split(get("OIDC_ALLOWED_GROUPS", ""), ",") {
		if g = strings.TrimPrefix(strings.TrimSpace(g), "/"); g != "" {
			c.AllowedGroups = append(c.AllowedGroups, g)
		}
	}
	if _, set := lookup("OIDC_REQUIRED_GROUP"); set {
		return nil, fmt.Errorf("OIDC_REQUIRED_GROUP was replaced by OIDC_ALLOWED_GROUPS (a comma-separated list)")
	}

	switch c.AuthMode {
	case "basic":
		if f := get("KUBE_TERM_BASIC_USERS_FILE", ""); f != "" {
			if c.BasicCredential != "" {
				return nil, fmt.Errorf("set KUBE_TERM_BASIC_USERS_FILE or KUBE_TERM_BASIC_CREDENTIAL, not both")
			}
			var err error
			if c.BasicUsers, err = loadBasicUsers(f); err != nil {
				return nil, fmt.Errorf("KUBE_TERM_BASIC_USERS_FILE: %w", err)
			}
		} else if !strings.Contains(c.BasicCredential, ":") {
			return nil, fmt.Errorf("basic mode needs KUBE_TERM_BASIC_CREDENTIAL=user:password or KUBE_TERM_BASIC_USERS_FILE")
		}
	case "oidc":
		for name, v := range map[string]string{
			"OIDC_ISSUER_URL": c.Issuer, "OIDC_CLIENT_ID": c.ClientID,
			"OIDC_REDIRECT_URL": c.RedirectURL,
		} {
			if v == "" {
				return nil, fmt.Errorf("oidc mode needs %s", name)
			}
		}
		if len(c.AllowedGroups) == 0 {
			return nil, fmt.Errorf("oidc mode needs OIDC_ALLOWED_GROUPS (one or more groups, comma-separated)")
		}
		ru, err := url.Parse(c.RedirectURL)
		if err != nil || ru.Host == "" || (ru.Scheme != "http" && ru.Scheme != "https") {
			return nil, fmt.Errorf("OIDC_REDIRECT_URL is not an http(s) URL: %q", c.RedirectURL)
		}
		if ru.Path != c.CallbackPath() {
			return nil, fmt.Errorf("OIDC_REDIRECT_URL path must be %s, got %s", c.CallbackPath(), ru.Path)
		}
		if !containsString(c.Scopes, "openid") {
			c.Scopes = append([]string{"openid"}, c.Scopes...)
		}
		c.CookieSecure = ru.Scheme == "https"
	default:
		return nil, fmt.Errorf("KUBE_TERM_AUTH must be oidc or basic, got %q", c.AuthMode)
	}
	if v, ok := lookup("KUBE_TERM_COOKIE_SECURE"); ok && v != "" {
		c.CookieSecure = v == "true"
	}

	c.Mode = get("KUBE_TERM_MODE", "single")
	switch c.Mode {
	case "single":
	case "per-session":
		if err := c.loadSessionConfig(get); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("KUBE_TERM_MODE must be single or per-session, got %q", c.Mode)
	}
	return c, nil
}

func (c *Config) loadSessionConfig(get func(string, string) string) error {
	sc := SessionConfig{
		Namespace:           get("KUBE_TERM_POD_NAMESPACE", ""),
		FrontPodName:        get("KUBE_TERM_POD_NAME", ""),
		FrontPodUID:         get("KUBE_TERM_POD_UID", ""),
		Image:               get("KUBE_TERM_SESSION_IMAGE", ""),
		ImagePullPolicy:     get("KUBE_TERM_SESSION_IMAGE_PULL_POLICY", "IfNotPresent"),
		ServiceAccount:      get("KUBE_TERM_SESSION_SERVICEACCOUNT", "kube-term-session"),
		AppNamespaces:       get("KUBE_TERM_NAMESPACES", ""),
		DefaultNamespace:    get("KUBE_TERM_DEFAULT_NAMESPACE", ""),
		TerminalOptionsFile: get("KUBE_TERM_TERMINAL_OPTIONS_FILE", ""),
		User:                get("KUBE_TERM_SESSION_USER", "kube-term:session"),
		GroupPrefix:         get("KUBE_TERM_GROUP_PREFIX", "kube-term:"),
		BasicRole:           get("KUBE_TERM_BASIC_ROLE", ""),
		APIListen:           get("KUBE_TERM_API_LISTEN", ":6443"),
	}
	sc.APIURL = get("KUBE_TERM_API_URL", "https://kube-term-api."+sc.Namespace+".svc:6443")
	if u, err := url.Parse(sc.APIURL); err != nil || u.Scheme != "https" || u.Hostname() == "" || (u.Path != "" && u.Path != "/") {
		return fmt.Errorf("KUBE_TERM_API_URL must be an https URL without a path, got %q", sc.APIURL)
	}
	sc.APIURL = strings.TrimSuffix(sc.APIURL, "/")
	if strings.TrimSpace(sc.User) == "" || strings.HasPrefix(sc.User, "system:") {
		return fmt.Errorf("KUBE_TERM_SESSION_USER must be set and not a system: name")
	}
	if sc.GroupPrefix == "" || strings.HasPrefix(sc.GroupPrefix, "system:") {
		return fmt.Errorf("KUBE_TERM_GROUP_PREFIX must be set and not start with system:")
	}
	if c.AuthMode == "basic" && c.needsBasicRole() && !validRoleName(sc.BasicRole) {
		return fmt.Errorf("per-session mode with basic auth needs KUBE_TERM_BASIC_ROLE (or a role for every user), a role name (letters, digits, '.', '_', '-')")
	}
	if f := get("KUBE_TERM_ROLES_FILE", ""); f != "" {
		var err error
		if c.Roles, err = loadRoles(f); err != nil {
			return fmt.Errorf("KUBE_TERM_ROLES_FILE: %w", err)
		}
	}
	if f := get("KUBE_TERM_SESSION_POD_FILE", ""); f != "" {
		var err error
		if sc.Pod, err = loadPodOptions(f); err != nil {
			return fmt.Errorf("KUBE_TERM_SESSION_POD_FILE: %w", err)
		}
	}
	for name, v := range map[string]string{"KUBE_TERM_POD_NAMESPACE": sc.Namespace, "KUBE_TERM_POD_NAME": sc.FrontPodName,
		"KUBE_TERM_POD_UID": sc.FrontPodUID, "KUBE_TERM_SESSION_IMAGE": sc.Image} {
		if v == "" {
			return fmt.Errorf("per-session mode needs %s", name)
		}
	}
	switch sc.ImagePullPolicy {
	case "Always", "IfNotPresent", "Never":
	default:
		return fmt.Errorf("KUBE_TERM_SESSION_IMAGE_PULL_POLICY must be Always, IfNotPresent or Never, got %q", sc.ImagePullPolicy)
	}
	var err error
	if sc.Port, err = strconv.Atoi(get("KUBE_TERM_SESSION_PORT", "7681")); err != nil || sc.Port < 1 || sc.Port > 65535 {
		return fmt.Errorf("KUBE_TERM_SESSION_PORT must be a port number")
	}
	if sc.MaxPods, err = strconv.Atoi(get("KUBE_TERM_MAX_SESSION_PODS", "50")); err != nil || sc.MaxPods < 1 {
		return fmt.Errorf("KUBE_TERM_MAX_SESSION_PODS must be a number of pods, at least 1")
	}
	if sc.MaxPodsPerUser, err = strconv.Atoi(get("KUBE_TERM_MAX_SESSION_PODS_PER_USER", "3")); err != nil || sc.MaxPodsPerUser < 1 {
		return fmt.Errorf("KUBE_TERM_MAX_SESSION_PODS_PER_USER must be a number of pods, at least 1")
	}
	for _, d := range []struct {
		name, def string
		dst       *time.Duration
		min       time.Duration
	}{
		{"KUBE_TERM_SESSION_GRACE", "15s", &sc.Grace, 0},
		{"KUBE_TERM_SESSION_START_TIMEOUT", "90s", &sc.StartTimeout, time.Second},
	} {
		if *d.dst, err = time.ParseDuration(get(d.name, d.def)); err != nil || *d.dst < d.min {
			return fmt.Errorf("%s must be a duration like %s", d.name, d.def)
		}
	}
	c.Session = sc
	return nil
}

func (c *Config) LoginPath() string    { return c.BasePath + "/oauth2/login" }
func (c *Config) CallbackPath() string { return c.BasePath + "/oauth2/callback" }
func (c *Config) LogoutPath() string   { return c.BasePath + "/oauth2/logout" }

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
