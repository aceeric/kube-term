package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// clockSkew is the tolerance for exp/iat/nbf checks.
const clockSkew = 60 * time.Second

type discovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
	EndSessionEndpoint    string `json:"end_session_endpoint"`
}

// Provider is an OIDC relying party for one issuer and client.
type Provider struct {
	cfg    *Config
	client *http.Client
	now    func() time.Time

	mu          sync.Mutex
	meta        *discovery
	keys        []publicKey
	keysFetched time.Time
}

func NewProvider(cfg *Config, client *http.Client) *Provider {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &Provider{cfg: cfg, client: client, now: time.Now}
}

func (p *Provider) getJSON(ctx context.Context, u string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", u, resp.Status)
	}
	if raw, ok := into.(*[]byte); ok {
		*raw = body
		return nil
	}
	return json.Unmarshal(body, into)
}

// Metadata returns the issuer's discovery document, fetching it on first use
// and retrying on later calls until it succeeds.
func (p *Provider) Metadata(ctx context.Context) (*discovery, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.meta != nil {
		return p.meta, nil
	}
	var d discovery
	if err := p.getJSON(ctx, strings.TrimRight(p.cfg.Issuer, "/")+"/.well-known/openid-configuration", &d); err != nil {
		return nil, fmt.Errorf("discovery: %w", err)
	}
	// OIDC Discovery 4.3: the issuer in the document must be identical to the
	// configured issuer. With mock-oauth2-server this catches http vs https and
	// dtk.io vs a Service name.
	if d.Issuer != p.cfg.Issuer {
		return nil, fmt.Errorf("discovery: issuer is %q, expected %q", d.Issuer, p.cfg.Issuer)
	}
	if d.AuthorizationEndpoint == "" || d.TokenEndpoint == "" || d.JWKSURI == "" {
		return nil, errors.New("discovery: missing authorization_endpoint, token_endpoint or jwks_uri")
	}
	p.meta = &d
	return p.meta, nil
}

// signingKeys returns the cached JWKS, refreshing it when forced (unknown key
// id, e.g. after the issuer rotated keys), at most every 10 seconds.
func (p *Provider) signingKeys(ctx context.Context, meta *discovery, force bool) ([]publicKey, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.keys != nil && (!force || p.now().Sub(p.keysFetched) < 10*time.Second) {
		return p.keys, nil
	}
	var body []byte
	if err := p.getJSON(ctx, meta.JWKSURI, &body); err != nil {
		return nil, fmt.Errorf("jwks: %w", err)
	}
	keys, err := parseJWKS(body)
	if err != nil {
		return nil, err
	}
	p.keys, p.keysFetched = keys, p.now()
	return keys, nil
}

// AuthCodeURL builds the authorization request (authorization code flow with
// PKCE S256, state and nonce).
func (p *Provider) AuthCodeURL(meta *discovery, state, nonce, verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {p.cfg.ClientID},
		"redirect_uri":          {p.cfg.RedirectURL},
		"scope":                 {strings.Join(p.cfg.Scopes, " ")},
		"state":                 {state},
		"nonce":                 {nonce},
		"code_challenge":        {b64.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
	}
	sep := "?"
	if strings.Contains(meta.AuthorizationEndpoint, "?") {
		sep = "&"
	}
	return meta.AuthorizationEndpoint + sep + q.Encode()
}

// Exchange redeems an authorization code and returns the raw ID token.
func (p *Provider) Exchange(ctx context.Context, meta *discovery, code, verifier string) (string, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {p.cfg.RedirectURL},
		"code_verifier": {verifier},
	}
	if p.cfg.ClientSecret == "" {
		form.Set("client_id", p.cfg.ClientID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, meta.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if p.cfg.ClientSecret != "" {
		// client_secret_basic; RFC 6749 2.3.1 requires form-encoding both parts.
		req.SetBasicAuth(url.QueryEscape(p.cfg.ClientID), url.QueryEscape(p.cfg.ClientSecret))
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("token request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("token response: %w", err)
	}
	var tr struct {
		IDToken          string `json:"id_token"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	_ = json.Unmarshal(body, &tr)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token request: %s %s %s", resp.Status, tr.Error, tr.ErrorDescription)
	}
	if tr.IDToken == "" {
		return "", errors.New("token response has no id_token (is the openid scope requested?)")
	}
	return tr.IDToken, nil
}

// Identity is what kube-term takes from a verified ID token.
type Identity struct {
	Username string
	Groups   []string
}

// Verify checks an ID token per OIDC Core 3.1.3.7 and returns the identity.
func (p *Provider) Verify(ctx context.Context, meta *discovery, rawIDToken, expectedNonce string) (*Identity, error) {
	keys, err := p.signingKeys(ctx, meta, false)
	if err != nil {
		return nil, err
	}
	payload, err := verifyJWS(rawIDToken, keys)
	if errors.Is(err, errUnknownKey) {
		if keys, err = p.signingKeys(ctx, meta, true); err != nil {
			return nil, err
		}
		payload, err = verifyJWS(rawIDToken, keys)
	}
	if err != nil {
		return nil, err
	}
	c, err := parseClaims(payload)
	if err != nil {
		return nil, err
	}

	if iss, _ := c.str("iss"); iss != p.cfg.Issuer {
		return nil, fmt.Errorf("token issuer is %q, expected %q", iss, p.cfg.Issuer)
	}
	aud := c.strings("aud")
	if !containsString(aud, p.cfg.ClientID) {
		return nil, fmt.Errorf("token audience %v doesn't include %q", aud, p.cfg.ClientID)
	}
	if azp, ok := c.str("azp"); (len(aud) > 1 || ok) && azp != p.cfg.ClientID {
		return nil, fmt.Errorf("token azp is %q, expected %q", azp, p.cfg.ClientID)
	}
	now := p.now()
	exp, ok := c.unix("exp")
	if !ok {
		return nil, errors.New("token has no exp")
	}
	if now.After(time.Unix(exp, 0).Add(clockSkew)) {
		return nil, fmt.Errorf("token expired at %s", time.Unix(exp, 0).UTC().Format(time.RFC3339))
	}
	if iat, ok := c.unix("iat"); ok && time.Unix(iat, 0).After(now.Add(clockSkew)) {
		return nil, errors.New("token iat is in the future")
	}
	if nbf, ok := c.unix("nbf"); ok && time.Unix(nbf, 0).After(now.Add(clockSkew)) {
		return nil, errors.New("token is not valid yet (nbf)")
	}
	nonce, _ := c.str("nonce")
	if subtle.ConstantTimeCompare([]byte(nonce), []byte(expectedNonce)) != 1 {
		return nil, errors.New("token nonce doesn't match the login request")
	}

	username, _ := c.str(p.cfg.UsernameClaim)
	if username == "" {
		username, _ = c.str("sub")
	}
	if !validUsername(username) {
		return nil, fmt.Errorf("token has no usable %s or sub claim", p.cfg.UsernameClaim)
	}
	return &Identity{Username: username, Groups: c.strings(p.cfg.GroupsClaim)}, nil
}

// validUsername keeps usernames safe to put in an HTTP header and a log line.
func validUsername(s string) bool {
	if s == "" || len(s) > 256 {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// inGroup reports whether groups contains want. Keycloak's group mapper sends
// full paths by default ("/kube-term-app-dev"), so a single leading slash is
// ignored on either side.
func inGroup(groups []string, want string) bool {
	want = strings.TrimPrefix(want, "/")
	for _, g := range groups {
		if strings.TrimPrefix(g, "/") == want {
			return true
		}
	}
	return false
}
