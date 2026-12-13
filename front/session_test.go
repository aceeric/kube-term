package main

import (
	"bufio"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---- a fake Kubernetes API: pods and secrets in any namespace

type fakeKube struct {
	t   *testing.T
	srv *httptest.Server

	mu      sync.Mutex
	objects map[string]map[string]map[string]any // resource -> "ns/name" -> object
	// readyAfter: how many GETs of a pod before it reports ready; failWith:
	// a container waiting reason instead (e.g. ImagePullBackOff).
	readyAfter int
	failWith   string
	gets       map[string]int
	podIP      string
	// other answers every request that isn't for the front's own pods and
	// Secrets (requests that came through the API proxy, access reviews,
	// subresources). Set before use.
	other http.HandlerFunc
	seen  int // requests that reached other
}

const fakeToken = "test-token"

func newFakeKube(t *testing.T, podIP string) *fakeKube {
	k := &fakeKube{t: t, objects: map[string]map[string]map[string]any{"pods": {}, "secrets": {}},
		gets: map[string]int{}, readyAfter: 1, podIP: podIP}
	k.srv = httptest.NewServer(http.HandlerFunc(k.serve))
	t.Cleanup(k.srv.Close)
	return k
}

func (k *fakeKube) client() *kubeClient {
	u, _ := url.Parse(k.srv.URL)
	return &kubeClient{base: u, http: &http.Client{Timeout: 5 * time.Second}, token: fakeToken}
}

func (k *fakeKube) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+fakeToken {
		http.Error(w, `{"reason":"Unauthorized"}`, 401)
		return
	}
	nsParts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/namespaces/"), "/")
	if !strings.HasPrefix(r.URL.Path, "/api/v1/namespaces/") || len(nsParts) > 3 ||
		(len(nsParts) >= 2 && k.objects[nsParts[1]] == nil) {
		k.mu.Lock()
		k.seen++
		other := k.other
		k.mu.Unlock()
		if other == nil {
			http.Error(w, `{"reason":"NotFound"}`, 404)
			return
		}
		other(w, r)
		return
	}
	// /api/v1/namespaces/<ns>/<resource>[/<name>]
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/namespaces/"), "/")
	if len(parts) < 2 || k.objects[parts[1]] == nil {
		http.Error(w, `{"reason":"NotFound"}`, 404)
		return
	}
	ns, res := parts[0], parts[1]
	k.mu.Lock()
	defer k.mu.Unlock()
	store := k.objects[res]
	writeJSON := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
	}
	switch {
	case r.Method == "POST" && len(parts) == 2:
		var obj map[string]any
		json.NewDecoder(r.Body).Decode(&obj)
		name := obj["metadata"].(map[string]any)["name"].(string)
		if _, ok := store[ns+"/"+name]; ok {
			writeJSON(409, map[string]string{"reason": "AlreadyExists"})
			return
		}
		obj["metadata"].(map[string]any)["uid"] = "uid-" + name
		store[ns+"/"+name] = obj
		writeJSON(201, obj)
	case r.Method == "GET" && len(parts) == 2:
		sel := r.URL.Query().Get("labelSelector")
		var items []any
		for key, obj := range store {
			if strings.HasPrefix(key, ns+"/") && matchesSelector(obj, sel) {
				items = append(items, obj)
			}
		}
		writeJSON(200, map[string]any{"items": items})
	case r.Method == "GET" && len(parts) == 3:
		obj, ok := store[ns+"/"+parts[2]]
		if !ok {
			writeJSON(404, map[string]string{"reason": "NotFound"})
			return
		}
		if res == "pods" {
			k.gets[parts[2]]++
			obj["status"] = k.podStatusLocked(parts[2])
		}
		writeJSON(200, obj)
	case r.Method == "DELETE" && len(parts) == 3:
		if _, ok := store[ns+"/"+parts[2]]; !ok {
			writeJSON(404, map[string]string{"reason": "NotFound"})
			return
		}
		delete(store, ns+"/"+parts[2])
		writeJSON(200, map[string]string{"status": "Success"})
	default:
		writeJSON(405, map[string]string{"reason": "MethodNotAllowed"})
	}
}

func (k *fakeKube) podStatusLocked(name string) map[string]any {
	if k.failWith != "" {
		return map[string]any{"phase": "Pending", "containerStatuses": []any{map[string]any{
			"ready": false, "state": map[string]any{"waiting": map[string]any{"reason": k.failWith, "message": "no such image"}}}}}
	}
	if k.gets[name] < k.readyAfter {
		return map[string]any{"phase": "Pending"}
	}
	return map[string]any{"phase": "Running", "podIP": k.podIP,
		"containerStatuses": []any{map[string]any{"ready": true, "state": map[string]any{"running": map[string]any{}}}}}
}

func matchesSelector(obj map[string]any, sel string) bool {
	labels, _ := obj["metadata"].(map[string]any)["labels"].(map[string]any)
	for _, term := range strings.Split(sel, ",") {
		if term == "" {
			continue
		}
		kv := strings.SplitN(term, "=", 2)
		if len(kv) != 2 || labels[kv[0]] != kv[1] {
			return false
		}
	}
	return true
}

func (k *fakeKube) names(res string) []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	var out []string
	for key := range k.objects[res] {
		out = append(out, strings.SplitN(key, "/", 2)[1])
	}
	return out
}

func (k *fakeKube) object(res, name string) map[string]any {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.objects[res]["kube-term/"+name]
}

// credentialOwner returns the user of the session whose Secret holds this
// basic credential ("" if none): how the fake session ttyd authenticates.
func (k *fakeKube) credentialOwner(authHeader string) string {
	b, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(authHeader, "Basic "))
	if err != nil || !strings.HasPrefix(authHeader, "Basic ") {
		return ""
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, s := range k.objects["secrets"] {
		data := s["stringData"].(map[string]any)
		if data["credential"] == string(b) {
			return s["metadata"].(map[string]any)["annotations"].(map[string]any)[annotationUser].(string)
		}
	}
	return ""
}

// credentialRole is the role annotation of the session holding this
// credential.
func (k *fakeKube) credentialRole(authHeader string) string {
	b, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(authHeader, "Basic "))
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, s := range k.objects["secrets"] {
		if s["stringData"].(map[string]any)["credential"] == string(b) {
			return s["metadata"].(map[string]any)["annotations"].(map[string]any)[annotationRole].(string)
		}
	}
	return ""
}

// ---- a fake session-pod ttyd: requires a session's credential

func newFakeSessionTTYD(t *testing.T, k *fakeKube) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := k.credentialOwner(r.Header.Get("Authorization"))
		if user == "" {
			http.Error(w, "bad credential", 401)
			return
		}
		w.Header().Set("X-Fake-Role", k.credentialRole(r.Header.Get("Authorization")))
		if !isWebSocket(r) {
			fmt.Fprintf(w, "session-of:%s path:%s", user, r.URL.Path)
			return
		}
		conn, brw, err := http.NewResponseController(w).Hijack()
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
			brw.WriteString(user + ":" + line)
			brw.Flush()
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// ---- harness

type sessionHarness struct {
	*harness
	kube *fakeKube
	mgr  *SessionManager
	api  *httptest.Server // the API proxy
}

func newSessionHarness(t *testing.T, extra map[string]string) *sessionHarness {
	kube := newFakeKube(t, "127.0.0.1")
	ttyd := newFakeSessionTTYD(t, kube)
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(ttyd.URL, "http://"))
	env := map[string]string{
		"KUBE_TERM_MODE":                  "per-session",
		"KUBE_TERM_POD_NAMESPACE":         "kube-term",
		"KUBE_TERM_POD_NAME":              "kube-term-front-abc",
		"KUBE_TERM_POD_UID":               "front-uid",
		"KUBE_TERM_SESSION_IMAGE":         "ghcr.io/aceeric/kube-term:test",
		"KUBE_TERM_SESSION_PORT":          port,
		"KUBE_TERM_SESSION_GRACE":         "300ms",
		"KUBE_TERM_SESSION_START_TIMEOUT": "5s",
		"KUBE_TERM_NAMESPACES":            "appdev1 appdev2",
		"KUBE_TERM_DEFAULT_NAMESPACE":     "appdev1",
		"test:debuglog":                   "true",
		"KUBE_TERM_LOG_LEVEL":             "debug",
	}
	for k, v := range extra {
		env[k] = v
	}
	// The API proxy: its URL (and so its certificate) must be known before
	// the config is loaded.
	apiLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	env["KUBE_TERM_API_URL"] = "https://" + apiLn.Addr().String()
	auth := "oidc"
	if env["test:auth"] != "" {
		auth = env["test:auth"]
	}
	h := newHarness(t, auth, env)
	mgr, err := NewSessionManager(h.cfg, kube.client(), slog.New(slog.NewJSONHandler(h.logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	mgr.poll = 20 * time.Millisecond
	h.srv.sessions = mgr
	api := httptest.NewUnstartedServer(newAPIProxy(h.cfg, kube.client(), mgr, slog.New(slog.NewJSONHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))))
	api.Listener.Close()
	api.Listener = apiLn
	api.TLS = &tls.Config{Certificates: []tls.Certificate{mgr.apiCert}}
	api.StartTLS()
	t.Cleanup(api.Close)
	return &sessionHarness{harness: h, kube: kube, mgr: mgr, api: api}
}

// loginAs logs in as a user (in the allowed group, or the given groups) and
// returns the cookie.
func (h *sessionHarness) loginAs(user string, groups ...string) *http.Cookie {
	claims := map[string]any{"preferred_username": user}
	if groups != nil {
		claims["groups"] = groups
	}
	h.idp.mint = func(g codeGrant) string {
		return h.idp.sign("RS256", h.idp.rsaKid, h.idp.claimsFor(g, claims))
	}
	ck := sessionFrom(h.login())
	if ck == nil {
		h.t.Fatalf("login as %s failed", user)
	}
	return ck
}

func (h *sessionHarness) get(ck *http.Cookie, path string) (int, string, http.Header) {
	req, _ := http.NewRequest("GET", h.front.URL+path, nil)
	req.Header.Set("Accept", "text/html")
	req.AddCookie(ck)
	resp, err := noRedirect().Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	return resp.StatusCode, body(resp), resp.Header
}

// The harness users' only allowed group, and so their only role.
const roleBase = "/terminal/kube-term-app-dev/"

// openTerminal loads the page until the session pod is ready, as the
// browser's reloads would, and returns the proxied page.
func (h *sessionHarness) openTerminal(ck *http.Cookie) string {
	return h.openTerminalAt(ck, roleBase)
}

func (h *sessionHarness) openTerminalAt(ck *http.Cookie, path string) string {
	for i := 0; i < 100; i++ {
		status, b, _ := h.get(ck, path)
		if status == 200 && strings.HasPrefix(b, "session-of:") {
			return b
		}
		if status != 200 || !strings.Contains(b, "Starting your") {
			h.t.Fatalf("terminal page: %d %s", status, b)
		}
		time.Sleep(30 * time.Millisecond)
	}
	h.t.Fatal("session pod never became ready")
	return ""
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func sessionWS(t *testing.T, h *sessionHarness, ck *http.Cookie) (net.Conn, *bufio.Reader) {
	return sessionWSAt(t, h, ck, roleBase)
}

func sessionWSAt(t *testing.T, h *sessionHarness, ck *http.Cookie, base string) (net.Conn, *bufio.Reader) {
	conn, br, status := wsDialPath(t, h.front.URL, base+"ws", ck, "", "http://dtk.io")
	if status != 101 {
		conn.Close()
		t.Fatalf("WebSocket upgrade: %d", status)
	}
	return conn, br
}

func echo(t *testing.T, conn net.Conn, br *bufio.Reader, msg string) string {
	conn.Write([]byte(msg + "\n"))
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	line, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("echo: %v", err)
	}
	return strings.TrimSuffix(line, "\n")
}

// ---- tests

// The whole lifecycle: the page creates the pod (with a starting page while
// it starts), terminals reach the user's pod through its credential, and the
// pod and Secret are deleted once the last terminal has been closed for the
// grace period.
func TestSessionLifecycle(t *testing.T) {
	h := newSessionHarness(t, map[string]string{"KUBE_TERM_SESSION_MAX": "1h"})
	h.kube.readyAfter = 3
	alice := h.loginAs("alice")

	status, page, hdr := h.get(alice, roleBase)
	if status != 200 || !strings.Contains(page, "Starting your kube-term-app-dev terminal") || hdr.Get("Cache-Control") != "no-store" {
		t.Fatalf("first load: %d %q", status, page)
	}
	if got := h.openTerminal(alice); got != "session-of:alice path:/terminal/" {
		t.Fatalf("proxied page: %q", got)
	}
	pods := h.kube.names("pods")
	if len(pods) != 1 || len(h.kube.names("secrets")) != 1 || !strings.HasPrefix(pods[0], "kube-term-session-") {
		t.Fatalf("objects: pods %v secrets %v", pods, h.kube.names("secrets"))
	}
	// Assets and the token come from the pod too.
	if status, b, _ := h.get(alice, roleBase+"token"); status != 200 || b != "session-of:alice path:/terminal/token" {
		t.Fatalf("token: %d %q", status, b)
	}
	conn, br := sessionWS(t, h, alice)
	if got := echo(t, conn, br, "hi"); got != "alice:hi" {
		t.Fatalf("terminal: %q", got)
	}
	// A second tab shares the pod; closing one keeps it.
	conn2, br2 := sessionWS(t, h, alice)
	echo(t, conn2, br2, "two")
	conn.Close()
	time.Sleep(600 * time.Millisecond) // > grace
	if len(h.kube.names("pods")) != 1 {
		t.Fatal("pod deleted while a terminal was still open")
	}
	conn2.Close()
	waitFor(t, "pod and secret deletion", func() bool {
		return len(h.kube.names("pods")) == 0 && len(h.kube.names("secrets")) == 0
	})
	for _, ev := range []string{"session_pod_created", "session_pod_ready", "terminal_session", "session_pod_deleted"} {
		if !strings.Contains(h.logs.String(), `"event":"`+ev+`"`) {
			t.Errorf("no %s event in the log", ev)
		}
	}
}

// Reloading the page closes the terminal and opens a new one within the
// grace period: same pod, nothing deleted.
func TestSessionReloadWithinGrace(t *testing.T) {
	h := newSessionHarness(t, map[string]string{"KUBE_TERM_SESSION_GRACE": "1s"})
	alice := h.loginAs("alice")
	h.openTerminal(alice)
	pod := h.kube.names("pods")[0]
	conn, br := sessionWS(t, h, alice)
	echo(t, conn, br, "x")
	conn.Close()
	time.Sleep(200 * time.Millisecond)
	h.openTerminal(alice)
	conn, br = sessionWS(t, h, alice)
	echo(t, conn, br, "y")
	time.Sleep(1500 * time.Millisecond) // past the first grace period
	if pods := h.kube.names("pods"); len(pods) != 1 || pods[0] != pod {
		t.Fatalf("pods after reload: %v, want [%s]", pods, pod)
	}
	conn.Close()
	waitFor(t, "deletion", func() bool { return len(h.kube.names("pods")) == 0 })
}

// Each user gets their own pod, and a user's cookie only ever reaches their
// own pod.
func TestSessionPerUser(t *testing.T) {
	h := newSessionHarness(t, nil)
	alice, bob := h.loginAs("alice"), h.loginAs("bob")
	if got := h.openTerminal(alice); !strings.HasPrefix(got, "session-of:alice") {
		t.Fatal(got)
	}
	if got := h.openTerminal(bob); !strings.HasPrefix(got, "session-of:bob") {
		t.Fatal(got)
	}
	if len(h.kube.names("pods")) != 2 {
		t.Fatalf("pods: %v", h.kube.names("pods"))
	}
	ca, bra := sessionWS(t, h, alice)
	defer ca.Close()
	cb, brb := sessionWS(t, h, bob)
	defer cb.Close()
	if echo(t, ca, bra, "a") != "alice:a" || echo(t, cb, brb, "b") != "bob:b" {
		t.Fatal("terminals reached the wrong pods")
	}
	// The pods' names don't reveal the users, but carry them as annotations.
	for _, name := range h.kube.names("pods") {
		if strings.Contains(name, "alice") || strings.Contains(name, "bob") {
			t.Errorf("pod name contains the user: %s", name)
		}
	}
}

// Before the pod is ready, and without a pod, everything but the page is 503;
// nothing reaches a pod without a login.
func TestSessionNotReady(t *testing.T) {
	h := newSessionHarness(t, nil)
	h.kube.readyAfter = 1 << 30
	alice := h.loginAs("alice")
	if status, _, _ := h.get(alice, roleBase+"token"); status != 503 {
		t.Fatalf("token without a pod: %d", status)
	}
	h.get(alice, roleBase)
	if status, _, _ := h.get(alice, roleBase+"token"); status != 503 {
		t.Fatalf("token while starting: %d", status)
	}
	conn, _, status := wsDialPath(t, h.front.URL, roleBase+"ws", alice, "", "http://dtk.io")
	conn.Close()
	if status != 503 {
		t.Fatalf("WebSocket while starting: %d", status)
	}
	if status, _, hdr := h.get(&http.Cookie{Name: "x", Value: "y"}, "/terminal/"); status != 302 || !strings.HasSuffix(hdr.Get("Location"), "/oauth2/login") {
		t.Fatalf("no login: %d", status)
	}
	if status, _, hdr := h.get(alice, "/terminal"); status != 302 || hdr.Get("Location") != "/terminal/" {
		t.Fatalf("base path without slash: %d %s", status, hdr.Get("Location"))
	}
}

// A pod that can't start (e.g. image pull) is reported on the page and
// deleted; reloading starts a new one.
func TestSessionStartFailure(t *testing.T) {
	h := newSessionHarness(t, nil)
	h.kube.failWith = "ImagePullBackOff"
	alice := h.loginAs("alice")
	h.get(alice, roleBase)
	waitFor(t, "failed pod deleted", func() bool { return len(h.kube.names("pods")) == 0 })
	status, page, _ := h.get(alice, roleBase)
	if status != 503 || !strings.Contains(page, "ImagePullBackOff") {
		t.Fatalf("failure page: %d %q", status, page)
	}
	h.kube.failWith = ""
	if got := h.openTerminal(alice); !strings.HasPrefix(got, "session-of:alice") {
		t.Fatalf("after fixing: %q", got)
	}
}

// A pod that no terminal ever connects to (the tab was closed while it
// started) is deleted after the start timeout plus the grace period.
func TestSessionUnusedPodDeleted(t *testing.T) {
	h := newSessionHarness(t, map[string]string{"KUBE_TERM_SESSION_START_TIMEOUT": "1s", "KUBE_TERM_SESSION_GRACE": "200ms"})
	alice := h.loginAs("alice")
	h.openTerminal(alice)
	if len(h.kube.names("pods")) != 1 {
		t.Fatal("no pod")
	}
	waitFor(t, "unused pod deleted", func() bool { return len(h.kube.names("pods")) == 0 })
}

// When the login session expires, the front closes the terminal, and the
// pod goes after the grace period.
func TestSessionExpiryEndsTerminal(t *testing.T) {
	h := newSessionHarness(t, map[string]string{"KUBE_TERM_SESSION_MAX": "2s"})
	alice := h.loginAs("alice")
	h.openTerminal(alice)
	conn, br := sessionWS(t, h, alice)
	defer conn.Close()
	echo(t, conn, br, "x")
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := br.ReadString('\n'); err == nil {
		t.Fatal("terminal still open after the session expired")
	}
	waitFor(t, "pod deleted after expiry", func() bool { return len(h.kube.names("pods")) == 0 })
}

// The objects the front creates: owned by the front's pod, labeled for the
// sweep and the NetworkPolicy, restricted Pod Security, the credential only
// in the Secret, the deadline at the session's end.
func TestSessionManifests(t *testing.T) {
	h := newSessionHarness(t, map[string]string{"KUBE_TERM_SESSION_MAX": "1h"})
	h.mgr.options = "fontSize=15\n"
	alice := h.loginAs("alice")
	h.openTerminal(alice)
	name := h.kube.names("pods")[0]
	pod, secret := h.kube.object("pods", name), h.kube.object("secrets", name)
	podJSON, _ := json.Marshal(pod)
	cred := secret["stringData"].(map[string]any)["credential"].(string)
	if !strings.HasPrefix(cred, "kube-term:") || len(cred) < 40 {
		t.Fatalf("credential %q", cred)
	}
	if strings.Contains(string(podJSON), strings.TrimPrefix(cred, "kube-term:")) {
		t.Fatal("the credential is in the pod spec")
	}
	if secret["stringData"].(map[string]any)["client-options"] != "fontSize=15\n" {
		t.Error("terminal options not copied into the Secret")
	}
	md := pod["metadata"].(map[string]any)
	labels := md["labels"].(map[string]any)
	// Never the front's app.kubernetes.io/name=kube-term: the Deployment's
	// ReplicaSet would adopt and delete the pod.
	if labels[labelComponent] != "session" || labels[labelName] != "kube-term-session" || labels[labelPartOf] != "kube-term" ||
		labels[labelSession] != (sessionKey{User: "alice", Role: "kube-term-app-dev"}).hash() {
		t.Errorf("labels %v", labels)
	}
	if md["annotations"].(map[string]any)[annotationUser] != "alice" || md["annotations"].(map[string]any)[annotationRole] != "kube-term-app-dev" {
		t.Error("user annotation")
	}
	owner := md["ownerReferences"].([]any)[0].(map[string]any)
	if owner["kind"] != "Pod" || owner["name"] != "kube-term-front-abc" || owner["uid"] != "front-uid" || owner["controller"] != true {
		t.Errorf("owner %v", owner)
	}
	spec := pod["spec"].(map[string]any)
	if d := spec["activeDeadlineSeconds"].(float64); d < 3600 || d > 3600+61 {
		t.Errorf("activeDeadlineSeconds %v", d)
	}
	if spec["serviceAccountName"] != "kube-term-session" || spec["restartPolicy"] != "Never" || spec["automountServiceAccountToken"] != false {
		t.Errorf("spec %v %v %v", spec["serviceAccountName"], spec["restartPolicy"], spec["automountServiceAccountToken"])
	}
	// The API token is in the Secret's kubeconfig, never in the pod spec.
	kc := secret["stringData"].(map[string]any)["kubeconfig"].(string)
	var cfg struct {
		Users []struct {
			User struct{ Token string } `json:"user"`
		} `json:"users"`
		Contexts []struct {
			Name    string                     `json:"name"`
			Context struct{ Namespace string } `json:"context"`
		} `json:"contexts"`
		CurrentContext string `json:"current-context"`
	}
	if err := json.Unmarshal([]byte(kc), &cfg); err != nil || len(cfg.Users) != 1 || len(cfg.Users[0].User.Token) < 40 {
		t.Fatalf("kubeconfig %v: %s", err, kc)
	}
	if strings.Contains(string(podJSON), cfg.Users[0].User.Token) {
		t.Fatal("the API token is in the pod spec")
	}
	if cfg.CurrentContext != "kube-term-app-dev" || cfg.Contexts[0].Context.Namespace != "appdev1" {
		t.Errorf("kubeconfig context %+v", cfg)
	}
	psc := spec["securityContext"].(map[string]any)
	c := spec["containers"].([]any)[0].(map[string]any)
	csc := c["securityContext"].(map[string]any)
	if psc["runAsNonRoot"] != true || psc["seccompProfile"].(map[string]any)["type"] != "RuntimeDefault" ||
		csc["allowPrivilegeEscalation"] != false || csc["readOnlyRootFilesystem"] != true ||
		csc["capabilities"].(map[string]any)["drop"].([]any)[0] != "ALL" {
		t.Errorf("security contexts %v %v", psc, csc)
	}
	if c["image"] != "ghcr.io/aceeric/kube-term:test" {
		t.Error("image")
	}
	env := map[string]string{}
	for _, e := range c["env"].([]any) {
		e := e.(map[string]any)
		v, _ := e["value"].(string)
		env[e["name"].(string)] = v
	}
	for k, want := range map[string]string{"KUBE_TERM_USER": "alice", "KUBE_TERM_ROLE": "kube-term-app-dev", "TTYD_BASE_PATH": "/terminal",
		"TTYD_CREDENTIAL_FILE": sessionMount + "/credential", "TTYD_CLIENT_OPTIONS_FILE": sessionMount + "/client-options",
		"KUBE_TERM_NAMESPACES": "appdev1 appdev2", "KUBE_TERM_SESSION": "1",
		"KUBE_TERM_GROUP": "kube-term:kube-term-app-dev", "KUBE_TERM_KUBECONFIG": sessionMount + "/kubeconfig"} {
		if env[k] != want {
			t.Errorf("env %s=%q, want %q", k, env[k], want)
		}
	}
}

// At startup the front deletes session objects left by a previous run, and
// nothing else.
func TestSessionSweep(t *testing.T) {
	h := newSessionHarness(t, nil)
	h.kube.mu.Lock()
	sessionLabels := map[string]any{labelName: "kube-term-session", labelComponent: "session"}
	h.kube.objects["pods"]["kube-term/old-session"] = map[string]any{"metadata": map[string]any{"name": "old-session", "labels": sessionLabels}}
	h.kube.objects["secrets"]["kube-term/old-session"] = map[string]any{"metadata": map[string]any{"name": "old-session", "labels": sessionLabels}}
	h.kube.objects["pods"]["kube-term/kube-term-front-abc"] = map[string]any{"metadata": map[string]any{"name": "kube-term-front-abc",
		"labels": map[string]any{labelName: "kube-term", labelComponent: "front"}}}
	h.kube.objects["pods"]["other/session-elsewhere"] = map[string]any{"metadata": map[string]any{"name": "session-elsewhere", "labels": sessionLabels}}
	h.kube.mu.Unlock()
	if err := h.mgr.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(h.kube.names("pods"), ","); got != "kube-term-front-abc,session-elsewhere" && got != "session-elsewhere,kube-term-front-abc" {
		t.Fatalf("pods left: %s", got)
	}
	if len(h.kube.names("secrets")) != 0 {
		t.Fatal("secret left")
	}
}

func TestSessionConfig(t *testing.T) {
	base := map[string]string{
		"KUBE_TERM_AUTH": "basic", "KUBE_TERM_BASIC_CREDENTIAL": "a:b", "KUBE_TERM_MODE": "per-session",
		"KUBE_TERM_POD_NAMESPACE": "kube-term", "KUBE_TERM_POD_NAME": "front", "KUBE_TERM_POD_UID": "u",
		"KUBE_TERM_SESSION_IMAGE": "img", "KUBE_TERM_BASIC_ROLE": "app-dev",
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
	c, err := load(nil)
	if err != nil {
		t.Fatal(err)
	}
	sc := c.Session
	if sc.Grace != 15*time.Second || sc.StartTimeout != 90*time.Second || sc.Port != 7681 ||
		sc.ServiceAccount != "kube-term-session" || sc.ImagePullPolicy != "IfNotPresent" ||
		sc.User != "kube-term:session" || sc.Group("x") != "kube-term:x" || sc.APIListen != ":6443" ||
		sc.APIURL != "https://kube-term-api.kube-term.svc:6443" || sc.MaxPods != 50 || sc.MaxPodsPerUser != 3 {
		t.Errorf("defaults: %+v", sc)
	}
	if c, err := load(map[string]string{"KUBE_TERM_SESSION_GRACE": "0s"}); err != nil || c.Session.Grace != 0 {
		t.Errorf("grace 0: %v", err)
	}
	for name, over := range map[string]map[string]string{
		"no image":       {"KUBE_TERM_SESSION_IMAGE": ""},
		"no pod name":    {"KUBE_TERM_POD_NAME": ""},
		"no pod uid":     {"KUBE_TERM_POD_UID": ""},
		"bad mode":       {"KUBE_TERM_MODE": "multi"},
		"bad policy":     {"KUBE_TERM_SESSION_IMAGE_PULL_POLICY": "sometimes"},
		"bad port":       {"KUBE_TERM_SESSION_PORT": "70000"},
		"bad grace":      {"KUBE_TERM_SESSION_GRACE": "-1s"},
		"tiny start":     {"KUBE_TERM_SESSION_START_TIMEOUT": "10ms"},
		"grace not time": {"KUBE_TERM_SESSION_GRACE": "soon"},
		"no basic role":  {"KUBE_TERM_BASIC_ROLE": ""},
		"zero max pods":  {"KUBE_TERM_MAX_SESSION_PODS": "0"},
		"bad per user":   {"KUBE_TERM_MAX_SESSION_PODS_PER_USER": "x"},
		"bad basic role": {"KUBE_TERM_BASIC_ROLE": "a/b"},
		"http API URL":   {"KUBE_TERM_API_URL": "http://x:6443"},
		"API URL path":   {"KUBE_TERM_API_URL": "https://x:6443/api"},
		"system user":    {"KUBE_TERM_SESSION_USER": "system:admin"},
		"system groups":  {"KUBE_TERM_GROUP_PREFIX": "system:"},
	} {
		if _, err := load(over); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if c, err := load(map[string]string{"KUBE_TERM_API_URL": "https://10.0.0.1:443/"}); err != nil || c.Session.APIURL != "https://10.0.0.1:443" {
		t.Errorf("API URL: %v", err)
	}
	// OIDC sessions take their roles from the groups: no basic role needed.
	if _, err := load(map[string]string{"KUBE_TERM_AUTH": "oidc", "KUBE_TERM_BASIC_ROLE": "", "OIDC_ISSUER_URL": "https://i",
		"OIDC_CLIENT_ID": "c", "OIDC_CLIENT_SECRET": "s", "OIDC_REDIRECT_URL": "https://x/terminal/oauth2/callback",
		"OIDC_ALLOWED_GROUPS": "g"}); err != nil {
		t.Errorf("oidc without a basic role: %v", err)
	}
	if c, err := load(map[string]string{"KUBE_TERM_MODE": ""}); err != nil || c.Mode != "single" {
		t.Errorf("default mode: %v", err)
	}
}

// The API client: bearer token, errors decoded, missing objects tolerated
// on delete.
func TestKubeClient(t *testing.T) {
	k := newFakeKube(t, "127.0.0.1")
	c := k.client()
	ctx := t.Context()
	if err := c.create(ctx, "ns", "secrets", map[string]any{"metadata": map[string]any{"name": "s"}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.create(ctx, "ns", "secrets", map[string]any{"metadata": map[string]any{"name": "s"}}, nil); !isAlreadyExists(err) {
		t.Fatalf("duplicate: %v", err)
	}
	var out map[string]any
	if err := c.get(ctx, "ns", "secrets", "missing", &out); !isNotFound(err) {
		t.Fatalf("missing: %v", err)
	}
	if err := c.delete(ctx, "ns", "secrets", "missing"); err != nil {
		t.Fatalf("deleting a missing object: %v", err)
	}
	bad := *c
	bad.token = "wrong"
	if err := bad.get(ctx, "ns", "secrets", "s", &out); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("bad token: %v", err)
	}
}
