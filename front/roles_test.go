package main

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
)

const rolesAllowed = "kube-term-app-dev, devops, /team-a-dev, team a"

func TestUserRoles(t *testing.T) {
	allowed := []string{"devops", "/team-a-dev", "kube-term-app-dev"}
	got := userRoles([]string{"/team-a-dev", "other", "devops", "team-a-dev"}, allowed)
	if !reflect.DeepEqual(got, []string{"devops", "team-a-dev"}) {
		t.Fatalf("roles %v", got)
	}
	if userRoles([]string{"other"}, allowed) != nil {
		t.Fatal("roles for no allowed group")
	}
	for name, ok := range map[string]bool{"devops": true, "team-a-dev": true, "a.b_c": true, "oauth2": false,
		"team a": false, "a/b": false, "": false, "-x": false, "x%2F": false} {
		if validRoleName(name) != ok {
			t.Errorf("validRoleName(%q) = %v", name, !ok)
		}
	}
}

// A user with several roles gets the role page, in the configured order,
// listing only their own usable roles.
func TestRolePage(t *testing.T) {
	h := newSessionHarness(t, map[string]string{"OIDC_ALLOWED_GROUPS": rolesAllowed})
	ck := h.loginAs("jsmith", "/team-a-dev", "devops", "team a", "unrelated")
	status, page, hdr := h.get(ck, "/terminal/")
	if status != 200 || hdr.Get("Cache-Control") != "no-store" {
		t.Fatalf("role page: %d", status)
	}
	iDev, iTeam := strings.Index(page, `href="/terminal/devops/"`), strings.Index(page, `href="/terminal/team-a-dev/"`)
	if iDev < 0 || iTeam < 0 || iDev > iTeam {
		t.Fatalf("role links missing or out of order:\n%s", page)
	}
	if strings.Contains(page, "kube-term-app-dev") || strings.Contains(page, "unrelated") || strings.Contains(page, "team a<") {
		t.Fatalf("role page lists roles the user can't use:\n%s", page)
	}
	if !strings.Contains(h.logs.String(), `"event":"role_unusable"`) {
		t.Error("no role_unusable event for 'team a'")
	}
	if len(h.kube.names("pods")) != 0 {
		t.Fatal("the role page started a pod")
	}
}

// One role: straight to it. A role path without the trailing slash gets one.
func TestSingleRoleRedirect(t *testing.T) {
	h := newSessionHarness(t, map[string]string{"OIDC_ALLOWED_GROUPS": rolesAllowed})
	ck := h.loginAs("jsmith", "devops")
	if status, _, hdr := h.get(ck, "/terminal/"); status != 302 || hdr.Get("Location") != "/terminal/devops/" {
		t.Fatalf("/terminal/: %d %s", status, hdr.Get("Location"))
	}
	if status, _, hdr := h.get(ck, "/terminal/devops"); status != 302 || hdr.Get("Location") != "/terminal/devops/" {
		t.Fatalf("/terminal/devops: %d %s", status, hdr.Get("Location"))
	}
}

// Only groups in the user's verified login: another allowed group, a group
// kube-term doesn't allow, or odd paths all get 403, logged, and no pod.
func TestRoleDenied(t *testing.T) {
	h := newSessionHarness(t, map[string]string{"OIDC_ALLOWED_GROUPS": rolesAllowed})
	ck := h.loginAs("jsmith", "team-a-dev")
	for _, path := range []string{"/terminal/devops/", "/terminal/devops/token", "/terminal/cluster-admins/",
		"/terminal/oauth2/", "/terminal/team%20a/"} {
		status, page, _ := h.get(ck, path)
		if status != 403 {
			t.Errorf("%s: %d %s", path, status, page)
		}
	}
	// An encoded "/../" can't climb out of the user's own role.
	if status, _, _ := h.get(ck, "/terminal/team-a-dev%2F..%2Fdevops/"); status != 400 {
		t.Errorf("dot segments: %d", status)
	}
	conn, _, status := wsDialPath(t, h.front.URL, "/terminal/devops/ws", ck, "", "http://dtk.io")
	conn.Close()
	if status != 403 {
		t.Errorf("WebSocket to another role: %d", status)
	}
	if len(h.kube.names("pods")) != 0 {
		t.Fatal("a refused role started a pod")
	}
	if !strings.Contains(h.logs.String(), `"event":"role_denied"`) || !strings.Contains(h.logs.String(), `"role":"devops"`) {
		t.Error("no role_denied event")
	}
}

// Two roles: two pods, each tab reaching the pod of its own role, ttyd seeing
// its usual /terminal/ paths; closing one role's terminal deletes only that
// pod.
func TestTwoRolesTwoPods(t *testing.T) {
	h := newSessionHarness(t, map[string]string{"OIDC_ALLOWED_GROUPS": rolesAllowed})
	ck := h.loginAs("jsmith", "team-a-dev", "devops")
	if got := h.openTerminalAt(ck, "/terminal/devops/"); got != "session-of:jsmith path:/terminal/" {
		t.Fatalf("devops page: %q", got)
	}
	h.openTerminalAt(ck, "/terminal/team-a-dev/")
	if len(h.kube.names("pods")) != 2 {
		t.Fatalf("pods %v", h.kube.names("pods"))
	}
	roleOf := func(path string) string {
		req, _ := http.NewRequest("GET", h.front.URL+path, nil)
		req.AddCookie(ck)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body(resp)
		return resp.Header.Get("X-Fake-Role")
	}
	if roleOf("/terminal/devops/token") != "devops" || roleOf("/terminal/team-a-dev/token") != "team-a-dev" {
		t.Fatal("requests reached the wrong role's pod")
	}
	cd, brd := sessionWSAt(t, h, ck, "/terminal/devops/")
	ct, brt := sessionWSAt(t, h, ck, "/terminal/team-a-dev/")
	defer ct.Close()
	echo(t, cd, brd, "x")
	echo(t, ct, brt, "y")
	cd.Close()
	waitFor(t, "the devops pod deleted", func() bool { return len(h.kube.names("pods")) == 1 })
	if roleOf("/terminal/team-a-dev/token") != "team-a-dev" {
		t.Fatal("team-a-dev pod gone too")
	}
	if !strings.Contains(h.logs.String(), `"role":"devops"`) {
		t.Error("events don't name the role")
	}
}

// Groups that can't be roles leave nothing to open.
func TestNoUsableRole(t *testing.T) {
	h := newSessionHarness(t, map[string]string{"OIDC_ALLOWED_GROUPS": rolesAllowed})
	ck := h.loginAs("jsmith", "team a")
	if status, page, _ := h.get(ck, "/terminal/"); status != 403 || !strings.Contains(page, "No role available") {
		t.Fatalf("%d %s", status, page)
	}
}

// Basic auth has no roles: /terminal/ is the terminal.
func TestSessionBasicAuthNoRoles(t *testing.T) {
	h := newSessionHarness(t, map[string]string{"test:auth": "basic", "KUBE_TERM_BASIC_ROLE": "kube-term-app-dev"})
	get := func(path string) (int, string) {
		req, _ := http.NewRequest("GET", h.front.URL+path, nil)
		req.SetBasicAuth("admin", "pw")
		resp, err := noRedirect().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, body(resp)
	}
	for i := 0; i < 100; i++ {
		status, b := get("/terminal/")
		if strings.HasPrefix(b, "session-of:admin path:/terminal/") {
			return
		}
		if status != 200 {
			t.Fatalf("%d %s", status, b)
		}
		waitFor(t, "a poll interval", func() bool { return true })
	}
	t.Fatal("never ready")
}
