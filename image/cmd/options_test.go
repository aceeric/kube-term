package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func loadEnv(env map[string]string) (*Config, error) {
	return loadConfig(func(k string) (string, bool) { v, ok := env[k]; return v, ok })
}

func perSessionEnv(over map[string]string) map[string]string {
	env := map[string]string{"KUBE_TERM_AUTH": "basic", "KUBE_TERM_MODE": "per-session",
		"KUBE_TERM_POD_NAMESPACE": "kube-term", "KUBE_TERM_POD_NAME": "front", "KUBE_TERM_POD_UID": "u",
		"KUBE_TERM_SESSION_IMAGE": "img"}
	for k, v := range over {
		env[k] = v
	}
	return env
}

func TestBasicUsersFile(t *testing.T) {
	good := `[{"username":"sally","password":"Gw&6Zw#4Mi(7Aq@-","role":"user-sally"},{"username":"bob","password":"p"}]`
	users, err := loadBasicUsers(writeFile(t, "u.json", good))
	if err != nil || len(users) != 2 || users[0].Role != "user-sally" || users[1].Role != "" {
		t.Fatalf("%v %+v", err, users)
	}
	for name, content := range map[string]string{
		"empty list":    `[]`,
		"not a list":    `{"username":"a"}`,
		"no password":   `[{"username":"a","password":""}]`,
		"colon":         `[{"username":"a:b","password":"p"}]`,
		"no username":   `[{"password":"p"}]`,
		"twice":         `[{"username":"a","password":"p"},{"username":"a","password":"q"}]`,
		"bad role":      `[{"username":"a","password":"p","role":"a/b"}]`,
		"unknown field": `[{"username":"a","password":"p","namespaces":["x"]}]`,
	} {
		if _, err := loadBasicUsers(writeFile(t, "u.json", content)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	f := writeFile(t, "u.json", good)
	// Single-pod mode: roles don't matter.
	if c, err := loadEnv(map[string]string{"KUBE_TERM_AUTH": "basic", "KUBE_TERM_BASIC_USERS_FILE": f}); err != nil || len(c.BasicUsers) != 2 {
		t.Fatalf("single: %v", err)
	}
	if _, err := loadEnv(map[string]string{"KUBE_TERM_AUTH": "basic", "KUBE_TERM_BASIC_USERS_FILE": f,
		"KUBE_TERM_BASIC_CREDENTIAL": "a:b"}); err == nil {
		t.Error("file and credential both accepted")
	}
	// Per-session: bob has no role, so KUBE_TERM_BASIC_ROLE is needed.
	if _, err := loadEnv(perSessionEnv(map[string]string{"KUBE_TERM_BASIC_USERS_FILE": f})); err == nil {
		t.Error("a user without a role and no basic role accepted")
	}
	c, err := loadEnv(perSessionEnv(map[string]string{"KUBE_TERM_BASIC_USERS_FILE": f, "KUBE_TERM_BASIC_ROLE": "app-dev"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.basicRoleOf("sally") != "user-sally" || c.basicRoleOf("bob") != "app-dev" {
		t.Error("roles")
	}
	if got := strings.Join(sessionRoles(c), ","); got != "app-dev,user-sally" {
		t.Errorf("roles to impersonate: %s", got)
	}
	// Everyone with a role: no basic role needed.
	all := writeFile(t, "u.json", `[{"username":"sally","password":"p","role":"user-sally"}]`)
	if c, err := loadEnv(perSessionEnv(map[string]string{"KUBE_TERM_BASIC_USERS_FILE": all})); err != nil ||
		strings.Join(sessionRoles(c), ",") != "user-sally" {
		t.Errorf("all roles: %v", err)
	}
}

func TestRolesAndPodFiles(t *testing.T) {
	roles := writeFile(t, "r.json", `{"team-a":{"namespaces":["appdev1","project-x"]},"devops":{"namespaces":[]}}`)
	c, err := loadEnv(perSessionEnv(map[string]string{"KUBE_TERM_BASIC_CREDENTIAL": "a:b", "KUBE_TERM_BASIC_ROLE": "x",
		"KUBE_TERM_ROLES_FILE": roles, "KUBE_TERM_NAMESPACES": "g1 g2", "KUBE_TERM_DEFAULT_NAMESPACE": "g1"}))
	if err != nil {
		t.Fatal(err)
	}
	for role, want := range map[string][2]string{
		"team-a": {"appdev1 project-x", "appdev1"},
		"devops": {"", ""},
		"other":  {"g1 g2", "g1"},
	} {
		if ns, def := c.roleNamespaces(role); ns != want[0] || def != want[1] {
			t.Errorf("%s: %q %q", role, ns, def)
		}
	}
	for name, content := range map[string]string{
		"bad role":      `{"a/b":{"namespaces":[]}}`,
		"bad namespace": `{"a":{"namespaces":["Bad_NS"]}}`,
		"unknown field": `{"a":{"ns":[]}}`,
	} {
		if _, err := loadRoles(writeFile(t, "r.json", content)); err == nil {
			t.Errorf("roles %s: accepted", name)
		}
	}
	for name, content := range map[string]string{
		"unknown field":    `{"replicas":2}`,
		"unknown resource": `{"resources":{"claims":{}}}`,
		"not json":         `nodeSelector: x`,
	} {
		if _, err := loadPodOptions(writeFile(t, "p.json", content)); err == nil {
			t.Errorf("pod options %s: accepted", name)
		}
	}
}

// Per-session basic auth with a users file: each user's pod acts as their
// own role's group, with that role's namespaces; another user's password
// doesn't work.
func TestSessionBasicUsers(t *testing.T) {
	users := writeFile(t, "u.json", `[{"username":"sally","password":"s3cret","role":"user-sally"},
		{"username":"bob","password":"hunter2","role":"user-bob"}]`)
	roles := writeFile(t, "r.json", `{"user-sally":{"namespaces":["appdev1","project-x"]},"user-bob":{"namespaces":[]}}`)
	h := newSessionHarness(t, map[string]string{"test:auth": "basic", "KUBE_TERM_BASIC_CREDENTIAL": "",
		"KUBE_TERM_BASIC_USERS_FILE": users, "KUBE_TERM_ROLES_FILE": roles})
	h.kube.other = echoAPI
	get := func(user, pw string) int {
		req, _ := http.NewRequest("GET", h.front.URL+"/terminal/", nil)
		req.SetBasicAuth(user, pw)
		resp, err := noRedirect().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body(resp)
		return resp.StatusCode
	}
	for _, bad := range [][2]string{{"sally", "hunter2"}, {"bob", "s3cret"}, {"eve", "s3cret"}, {"sally", ""}} {
		if s := get(bad[0], bad[1]); s != 401 {
			t.Errorf("%v: %d", bad, s)
		}
	}
	if get("sally", "s3cret") != 200 || get("bob", "hunter2") != 200 {
		t.Fatal("valid logins refused")
	}
	pods := h.kube.names("pods")
	if len(pods) != 2 {
		t.Fatalf("pods %v", pods)
	}
	for _, name := range pods {
		pod := h.kube.object("pods", name)
		user := pod["metadata"].(map[string]any)["annotations"].(map[string]any)[annotationUser].(string)
		env := map[string]string{}
		for _, e := range pod["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)["env"].([]any) {
			em := e.(map[string]any)
			if v, ok := em["value"].(string); ok {
				env[em["name"].(string)] = v
			}
		}
		want := map[string][3]string{"sally": {"kube-term:user-sally", "appdev1 project-x", "appdev1"},
			"bob": {"kube-term:user-bob", "", ""}}[user]
		if env["KUBE_TERM_GROUP"] != want[0] || env["KUBE_TERM_NAMESPACES"] != want[1] || env["KUBE_TERM_DEFAULT_NAMESPACE"] != want[2] {
			t.Errorf("%s: %v", user, env)
		}
		kc := h.kubeconfigOf(name)
		waitFor(t, user+"'s pod ready", func() bool { _, ok := h.mgr.Identity(kc.token); return ok })
		_, b := kc.get(t, "/api/v1/nodes", kc.token)
		var e echoed
		json.Unmarshal([]byte(b), &e)
		if g := strings.Join(e.Impersonate["Impersonate-Group"], ","); g != want[0] {
			t.Errorf("%s impersonates %q", user, g)
		}
	}
}

// Scheduling options reach the session pod; kube-term's labels win.
func TestSessionPodOptions(t *testing.T) {
	podFile := writeFile(t, "p.json", `{
		"resources":{"requests":{"cpu":"100m","memory":"256Mi"},"limits":{"memory":"2Gi"}},
		"nodeSelector":{"pool":"terminals"},
		"tolerations":[{"key":"dedicated","operator":"Equal","value":"terminals","effect":"NoSchedule"}],
		"affinity":{"nodeAffinity":{"requiredDuringSchedulingIgnoredDuringExecution":{"nodeSelectorTerms":[{"matchExpressions":[{"key":"pool","operator":"In","values":["terminals"]}]}]}}},
		"labels":{"team":"platform","app.kubernetes.io/name":"hijack"},
		"annotations":{"cost-center":"42","kube-term.io/user":"mallory"},
		"imagePullSecrets":["regcred"],
		"homeSizeLimit":"2Gi",
		"priorityClassName":"low",
		"k9sSkin":"dracula"}`)
	h := newSessionHarness(t, map[string]string{"KUBE_TERM_SESSION_POD_FILE": podFile})
	ck := h.loginAs("alice")
	h.openTerminal(ck)
	pod := h.kube.object("pods", h.kube.names("pods")[0])
	md := pod["metadata"].(map[string]any)
	spec := pod["spec"].(map[string]any)
	js := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	checks := map[string][2]string{
		"labels":      {js(md["labels"]), `"team":"platform"`},
		"name label":  {js(md["labels"]), `"app.kubernetes.io/name":"kube-term-session"`},
		"annotation":  {js(md["annotations"]), `"cost-center":"42"`},
		"user":        {js(md["annotations"]), `"kube-term.io/user":"alice"`},
		"nodeSel":     {js(spec["nodeSelector"]), `{"pool":"terminals"}`},
		"tolerations": {js(spec["tolerations"]), `"dedicated"`},
		"affinity":    {js(spec["affinity"]), `"terminals"`},
		"pull":        {js(spec["imagePullSecrets"]), `[{"name":"regcred"}]`},
		"priority":    {js(spec["priorityClassName"]), `"low"`},
		"resources":   {js(spec["containers"].([]any)[0].(map[string]any)["resources"]), `{"limits":{"memory":"2Gi"},"requests":{"cpu":"100m","memory":"256Mi"}}`},
		"home":        {js(spec["volumes"].([]any)[0]), `"sizeLimit":"2Gi"`},
		"k9s skin":    {js(spec["containers"].([]any)[0].(map[string]any)["env"]), `{"name":"KUBE_TERM_K9S_SKIN","value":"dracula"}`},
	}
	for name, c := range checks {
		if !strings.Contains(c[0], c[1]) {
			t.Errorf("%s: %s lacks %s", name, c[0], c[1])
		}
	}
}

// Single-pod mode with a users file: each user logs in with their own
// password, and the terminal sees their name.
func TestSinglePodBasicUsers(t *testing.T) {
	users := writeFile(t, "u.json", `[{"username":"sally","password":"s3cret"},{"username":"bob","password":"hunter2"}]`)
	h := newHarness(t, "basic", map[string]string{"KUBE_TERM_BASIC_CREDENTIAL": "", "KUBE_TERM_BASIC_USERS_FILE": users})
	for _, c := range []struct {
		user, pw string
		status   int
	}{{"sally", "s3cret", 200}, {"bob", "hunter2", 200}, {"sally", "hunter2", 401}, {"admin", "pw", 401}} {
		req, _ := http.NewRequest("GET", h.front.URL+"/terminal/", nil)
		req.SetBasicAuth(c.user, c.pw)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b := body(resp)
		if resp.StatusCode != c.status {
			t.Errorf("%s/%s: %d", c.user, c.pw, resp.StatusCode)
		}
		if c.status == 200 && b != "ttyd page for "+c.user {
			t.Errorf("terminal saw %q, want %s", b, c.user)
		}
	}
}
