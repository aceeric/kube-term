package main

import (
	"reflect"
	"strings"
	"testing"
)

// OIDC_ALLOWED_GROUPS: membership in any listed group admits the user; the
// login line records which group did.
func TestAllowedGroups(t *testing.T) {
	allowed := " devops , /project-x-dev,,kube-term-app-dev "
	cases := []struct {
		name      string
		groups    any // the token's groups claim
		admitted  bool
		allowedBy string
	}{
		{"first listed group", []string{"devops"}, true, "devops"},
		{"group listed with a slash, token without", []string{"project-x-dev"}, true, "project-x-dev"},
		{"token with full paths", []string{"/other", "/project-x-dev"}, true, "project-x-dev"},
		{"several matches: the user's first allowed group", []string{"kube-term-app-dev", "devops"}, true, "kube-term-app-dev"},
		{"single string claim", "devops", true, "devops"},
		{"none of them", []string{"other", "project-x-devs", "dev"}, false, ""},
		{"case counts", []string{"DevOps"}, false, ""},
		{"no groups claim", nil, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, "oidc", map[string]string{"OIDC_ALLOWED_GROUPS": allowed, "test:debuglog": "true"})
			if want := []string{"devops", "project-x-dev", "kube-term-app-dev"}; !reflect.DeepEqual(h.cfg.AllowedGroups, want) {
				t.Fatalf("parsed %q, want %q", h.cfg.AllowedGroups, want)
			}
			h.idp.mint = func(g codeGrant) string {
				return h.idp.sign("RS256", h.idp.rsaKid, h.idp.claimsFor(g, map[string]any{"groups": tc.groups}))
			}
			cb := h.login()
			evs := logEvents(t, h.logs.String())
			if !tc.admitted {
				b := body(cb)
				if cb.StatusCode != 403 || sessionFrom(cb) != nil {
					t.Fatalf("admitted: %d", cb.StatusCode)
				}
				if !strings.Contains(b, "one of the groups devops, project-x-dev, kube-term-app-dev") {
					t.Errorf("denial page doesn't list the groups: %s", b)
				}
				e := eventNamed(evs, "login_denied")
				if e == nil || e["reason"] != "not_in_group" || e["allowed_groups"] == nil {
					t.Errorf("login_denied event: %v", e)
				}
				return
			}
			if cb.StatusCode != 302 || sessionFrom(cb) == nil {
				t.Fatalf("not admitted: %d %s", cb.StatusCode, body(cb))
			}
			if e := eventNamed(evs, "login"); e == nil || e["allowed_by"] != tc.allowedBy {
				t.Errorf("login event allowed_by: %v, want %q", e, tc.allowedBy)
			}
		})
	}
}

// One group: the denial page names it without "one of".
func TestSingleAllowedGroupMessage(t *testing.T) {
	h := newHarness(t, "oidc", map[string]string{"OIDC_ALLOWED_GROUPS": "devops"})
	h.idp.mint = func(g codeGrant) string {
		return h.idp.sign("RS256", h.idp.rsaKid, h.idp.claimsFor(g, map[string]any{"groups": []string{"other"}}))
	}
	cb := h.login()
	if b := body(cb); cb.StatusCode != 403 || !strings.Contains(b, "membership in group devops.") {
		t.Fatalf("%d %s", cb.StatusCode, b)
	}
}

func TestAllowedGroupsConfig(t *testing.T) {
	base := map[string]string{
		"KUBE_TERM_AUTH": "oidc", "OIDC_ISSUER_URL": "https://idp.example", "OIDC_CLIENT_ID": "kube-term",
		"OIDC_REDIRECT_URL": "https://dtk.io/terminal/oauth2/callback",
	}
	load := func(over map[string]string) (*Config, error) {
		env := map[string]string{}
		for k, v := range base {
			env[k] = v
		}
		for k, v := range over {
			env[k] = v
		}
		return loadConfig(func(k string) (string, bool) { v, ok := env[k]; return v, ok })
	}
	for name, tc := range map[string]struct {
		value   string
		want    []string
		wantErr string
	}{
		"one":                    {"devops", []string{"devops"}, ""},
		"spaces, slashes, empty": {" a , /b ,, c", []string{"a", "b", "c"}, ""},
		"inner spaces kept":      {"Project X Dev", []string{"Project X Dev"}, ""},
		"unset":                  {"", nil, "OIDC_ALLOWED_GROUPS"},
		"only separators":        {" , / ,", nil, "OIDC_ALLOWED_GROUPS"},
	} {
		over := map[string]string{}
		if tc.value != "" {
			over["OIDC_ALLOWED_GROUPS"] = tc.value
		}
		c, err := load(over)
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("%s: error %v, want one naming %s", name, err, tc.wantErr)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(c.AllowedGroups, tc.want) {
			t.Errorf("%s: %q %v, want %q", name, c.AllowedGroups, err, tc.want)
		}
	}
	// The old single-group variable is refused, not silently ignored.
	_, err := load(map[string]string{"OIDC_ALLOWED_GROUPS": "devops", "OIDC_REQUIRED_GROUP": "devops"})
	if err == nil || !strings.Contains(err.Error(), "replaced by OIDC_ALLOWED_GROUPS") {
		t.Errorf("OIDC_REQUIRED_GROUP: %v", err)
	}
	// Basic mode doesn't need groups.
	if _, err := loadConfig(func(k string) (string, bool) {
		v, ok := map[string]string{"KUBE_TERM_AUTH": "basic", "KUBE_TERM_BASIC_CREDENTIAL": "a:b"}[k]
		return v, ok
	}); err != nil {
		t.Errorf("basic mode: %v", err)
	}
}
