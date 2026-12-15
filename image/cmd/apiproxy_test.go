package main

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// sessionKubeconfig is what a session pod gets: the API proxy URL, its CA,
// the pod's token.
type sessionKubeconfig struct {
	server, token string
	ca            *x509.CertPool
}

func (h *sessionHarness) kubeconfigOf(pod string) sessionKubeconfig {
	h.t.Helper()
	kc := h.kube.object("secrets", pod)["stringData"].(map[string]any)["kubeconfig"].(string)
	var cfg struct {
		Clusters []struct {
			Cluster struct {
				Server string `json:"server"`
				CAData string `json:"certificate-authority-data"`
			} `json:"cluster"`
		} `json:"clusters"`
		Users []struct {
			User struct{ Token string } `json:"user"`
		} `json:"users"`
	}
	if err := json.Unmarshal([]byte(kc), &cfg); err != nil {
		h.t.Fatal(err)
	}
	pem, _ := base64.StdEncoding.DecodeString(cfg.Clusters[0].Cluster.CAData)
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		h.t.Fatal("no CA in the kubeconfig")
	}
	return sessionKubeconfig{server: cfg.Clusters[0].Cluster.Server, token: cfg.Users[0].User.Token, ca: pool}
}

// client verifies the proxy's certificate with the kubeconfig's CA only,
// like kubectl.
func (kc sessionKubeconfig) client() *http.Client {
	return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: kc.ca}, ForceAttemptHTTP2: true}}
}

func (kc sessionKubeconfig) get(t *testing.T, path, token string, hdr ...string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", kc.server+path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Add(hdr[i], hdr[i+1])
	}
	resp, err := kc.client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, body(resp)
}

// echoAPI answers proxied requests with what the API server would see.
func echoAPI(w http.ResponseWriter, r *http.Request) {
	imp := map[string][]string{}
	for k, v := range r.Header {
		if strings.HasPrefix(k, "Impersonate-") {
			imp[k] = v
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"path": r.URL.Path, "query": r.URL.RawQuery,
		"auth": r.Header.Get("Authorization"), "impersonate": imp})
}

type echoed struct {
	Path        string              `json:"path"`
	Query       string              `json:"query"`
	Auth        string              `json:"auth"`
	Impersonate map[string][]string `json:"impersonate"`
}

// openSession logs in, opens a terminal in role, and returns the pod's
// kubeconfig.
func (h *sessionHarness) openSession(user, role string, groups ...string) sessionKubeconfig {
	h.t.Helper()
	ck := h.loginAs(user, groups...)
	h.openTerminalAt(ck, "/terminal/"+role+"/")
	for _, name := range h.kube.names("pods") {
		if h.kube.object("pods", name)["metadata"].(map[string]any)["annotations"].(map[string]any)[annotationRole] == role &&
			h.kube.object("pods", name)["metadata"].(map[string]any)["annotations"].(map[string]any)[annotationUser] == user {
			return h.kubeconfigOf(name)
		}
	}
	h.t.Fatalf("no pod for %s/%s", user, role)
	return sessionKubeconfig{}
}

// A session's requests reach the API server with the front's token,
// impersonating kube-term:session, the role's group and the person; the
// pod's own token never goes further. kubectl's TLS check against the
// kubeconfig CA passes.
func TestAPIProxyImpersonates(t *testing.T) {
	h := newSessionHarness(t, map[string]string{"OIDC_ALLOWED_GROUPS": "kube-term-app-dev,devops"})
	h.kube.other = echoAPI
	kc := h.openSession("alice", "devops", "kube-term-app-dev", "devops")
	status, b := kc.get(t, "/apis/apps/v1/namespaces/appdev1/deployments?limit=500", kc.token)
	var e echoed
	if status != 200 || json.Unmarshal([]byte(b), &e) != nil {
		t.Fatalf("%d %s", status, b)
	}
	if e.Path != "/apis/apps/v1/namespaces/appdev1/deployments" || e.Query != "limit=500" {
		t.Errorf("path %s?%s", e.Path, e.Query)
	}
	if e.Auth != "Bearer "+fakeToken {
		t.Errorf("Authorization %q: want the front's token", e.Auth)
	}
	want := map[string][]string{
		"Impersonate-User":                      {"kube-term:session"},
		"Impersonate-Group":                     {"kube-term:devops"},
		"Impersonate-Extra-Kube-Term.io%2fuser": {"alice"},
	}
	if len(e.Impersonate) != len(want) {
		t.Errorf("impersonation headers %v", e.Impersonate)
	}
	for k, v := range want {
		if strings.Join(e.Impersonate[k], ",") != strings.Join(v, ",") {
			t.Errorf("%s = %v, want %v", k, e.Impersonate[k], v)
		}
	}
	if strings.Contains(b, kc.token) {
		t.Error("the session's token reached the API server")
	}
	// The extra key the API server decodes from the header.
	if k, _ := url.PathUnescape(strings.ToLower(strings.TrimPrefix(extraUserHeader, "Impersonate-Extra-"))); k != extraUserKey {
		t.Errorf("extra header decodes to %q", k)
	}
}

// Each role's pod gets its own token and group; basic auth uses the basic
// role.
func TestAPIProxyRoles(t *testing.T) {
	h := newSessionHarness(t, map[string]string{"OIDC_ALLOWED_GROUPS": "kube-term-app-dev,devops"})
	h.kube.other = echoAPI
	dev := h.openSession("alice", "kube-term-app-dev", "kube-term-app-dev", "devops")
	ops := h.openSession("alice", "devops", "kube-term-app-dev", "devops")
	if dev.token == ops.token {
		t.Fatal("two sessions share a token")
	}
	for kc, group := range map[sessionKubeconfig]string{dev: "kube-term:kube-term-app-dev", ops: "kube-term:devops"} {
		_, b := kc.get(t, "/api/v1/nodes", kc.token)
		var e echoed
		json.Unmarshal([]byte(b), &e)
		if g := strings.Join(e.Impersonate["Impersonate-Group"], ","); g != group {
			t.Errorf("group %q, want %q", g, group)
		}
	}

	hb := newSessionHarness(t, map[string]string{"test:auth": "basic", "KUBE_TERM_BASIC_ROLE": "app-dev"})
	hb.kube.other = echoAPI
	req, _ := http.NewRequest("GET", hb.front.URL+"/terminal/", nil)
	req.SetBasicAuth("admin", "pw")
	for i := 0; i < 100 && len(hb.kube.names("pods")) == 0; i++ {
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body(resp)
	}
	kc := hb.kubeconfigOf(hb.kube.names("pods")[0])
	waitFor(t, "basic pod ready", func() bool { _, ok := hb.mgr.Identity(kc.token); return ok })
	_, b := kc.get(t, "/api/v1/nodes", kc.token)
	var e echoed
	json.Unmarshal([]byte(b), &e)
	if g := strings.Join(e.Impersonate["Impersonate-Group"], ","); g != "kube-term:app-dev" ||
		strings.Join(e.Impersonate["Impersonate-Extra-Kube-Term.io%2fuser"], "") != "admin" {
		t.Errorf("basic: %v", e.Impersonate)
	}
}

// No token, a wrong token, or a token of an ended session: 401, and nothing
// reaches the API server.
func TestAPIProxyRefusesTokens(t *testing.T) {
	h := newSessionHarness(t, nil)
	h.kube.other = echoAPI
	ck := h.loginAs("alice")
	h.openTerminal(ck)
	kc := h.kubeconfigOf(h.kube.names("pods")[0])
	if status, _ := kc.get(t, "/api/v1/pods", kc.token); status != 200 {
		t.Fatalf("valid token: %d", status)
	}
	h.kube.mu.Lock()
	before := h.kube.seen
	h.kube.mu.Unlock()
	for name, tok := range map[string]string{"none": "", "wrong": "x" + kc.token[1:], "front's own": fakeToken} {
		status, b := kc.get(t, "/api/v1/pods", tok)
		if status != 401 || !strings.Contains(b, `"kind":"Status"`) {
			t.Errorf("%s token: %d %s", name, status, b)
		}
	}
	// A terminal opened and closed: the pod and its token go after the grace.
	conn, br := sessionWS(t, h, ck)
	echo(t, conn, br, "x")
	conn.Close()
	waitFor(t, "pod deleted", func() bool { return len(h.kube.names("pods")) == 0 })
	if status, _ := kc.get(t, "/api/v1/pods", kc.token); status != 401 {
		t.Errorf("ended session's token: %d", status)
	}
	h.kube.mu.Lock()
	defer h.kube.mu.Unlock()
	if h.kube.seen != before {
		t.Errorf("%d refused requests reached the API server", h.kube.seen-before)
	}
	if !strings.Contains(h.logs.String(), `"event":"api_denied"`) {
		t.Error("no api_denied event")
	}
}

// Tokens end with the login session, and with a failed pod.
func TestSessionIdentityExpiry(t *testing.T) {
	now := time.Now()
	m := &SessionManager{now: func() time.Time { return now }, pods: map[sessionKey]*sessionPod{}, tokens: map[string]*sessionPod{}}
	key := sessionKey{User: "alice", Role: "devops"}
	sp := &sessionPod{key: key, token: "tok", expires: now.Add(time.Minute), state: podReady}
	m.pods[key], m.tokens[tokenID("tok")] = sp, sp
	if k, ok := m.Identity("tok"); !ok || k != key {
		t.Fatal("valid token refused")
	}
	if _, ok := m.Identity(""); ok {
		t.Fatal("empty token accepted")
	}
	now = now.Add(time.Minute)
	if _, ok := m.Identity("tok"); ok {
		t.Fatal("token valid after the login session's end")
	}
	sp.expires = time.Time{} // basic auth: no end
	if _, ok := m.Identity("tok"); !ok {
		t.Fatal("basic session refused")
	}
	sp.state = podFailed
	if _, ok := m.Identity("tok"); ok {
		t.Fatal("failed pod's token accepted")
	}
	m.forgetLocked(sp)
	if len(m.tokens) != 0 {
		t.Fatal("token kept after the pod was forgotten")
	}
}

// kubectl --as / --as-group (or any Impersonate-* header) is refused, never
// passed on.
func TestAPIProxyRefusesImpersonation(t *testing.T) {
	h := newSessionHarness(t, map[string]string{"OIDC_ALLOWED_GROUPS": "kube-term-app-dev,devops"})
	h.kube.other = echoAPI
	kc := h.openSession("alice", "kube-term-app-dev", "kube-term-app-dev")
	h.kube.mu.Lock()
	before := h.kube.seen
	h.kube.mu.Unlock()
	for _, hdr := range [][]string{
		{"Impersonate-User", "admin"},
		{"Impersonate-Group", "kube-term:devops"},
		{"Impersonate-Group", "system:masters"},
		{"impersonate-extra-kube-term.io%2fuser", "bob"},
		{"Impersonate-Uid", "1"},
	} {
		status, b := kc.get(t, "/api/v1/secrets", kc.token, hdr...)
		if status != 403 || !strings.Contains(b, "can't impersonate") {
			t.Errorf("%v: %d %s", hdr, status, b)
		}
	}
	h.kube.mu.Lock()
	defer h.kube.mu.Unlock()
	if h.kube.seen != before {
		t.Error("an impersonation attempt reached the API server")
	}
}

// Watches and logs stream: the first event arrives before the response ends.
func TestAPIProxyStreams(t *testing.T) {
	h := newSessionHarness(t, nil)
	release := make(chan struct{})
	h.kube.other = func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"type":"ADDED"}` + "\n"))
		w.(http.Flusher).Flush()
		<-release
		w.Write([]byte(`{"type":"DELETED"}` + "\n"))
	}
	defer close(release)
	ck := h.loginAs("alice")
	h.openTerminal(ck)
	kc := h.kubeconfigOf(h.kube.names("pods")[0])
	req, _ := http.NewRequest("GET", kc.server+"/api/v1/pods?watch=1", nil)
	req.Header.Set("Authorization", "Bearer "+kc.token)
	resp, err := kc.client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || !strings.Contains(line, "ADDED") {
		t.Fatalf("first event: %q %v", line, err)
	}
}

// exec, attach and port-forward upgrade the connection (SPDY or
// WebSocket): the proxy passes the upgrade through, both ways.
func TestAPIProxyUpgrade(t *testing.T) {
	h := newSessionHarness(t, nil)
	h.kube.other = func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "SPDY/3.1" || r.Header.Get("Impersonate-Group") != "kube-term:kube-term-app-dev" {
			http.Error(w, "no upgrade", 400)
			return
		}
		conn, brw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		brw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: SPDY/3.1\r\n\r\n")
		brw.Flush()
		line, _ := brw.ReadString('\n')
		brw.WriteString("exec:" + line)
		brw.Flush()
	}
	ck := h.loginAs("alice")
	h.openTerminal(ck)
	kc := h.kubeconfigOf(h.kube.names("pods")[0])
	u, _ := url.Parse(kc.server)
	conn, err := tls.Dial("tcp", u.Host, &tls.Config{RootCAs: kc.ca, ServerName: u.Hostname(), NextProtos: []string{"http/1.1"}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(conn, "POST /api/v1/namespaces/appdev1/pods/p/exec?command=sh HTTP/1.1\r\nHost: "+u.Host+
		"\r\nAuthorization: Bearer "+kc.token+"\r\nConnection: Upgrade\r\nUpgrade: SPDY/3.1\r\nContent-Length: 0\r\n\r\n")
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != 101 {
		t.Fatalf("upgrade: %v %v", resp, err)
	}
	io.WriteString(conn, "ls\n")
	if line, err := br.ReadString('\n'); err != nil || line != "exec:ls\n" {
		t.Fatalf("after upgrade: %q %v", line, err)
	}
}

// At startup the front checks it may impersonate what every role needs,
// and names what's missing.
func TestCheckImpersonation(t *testing.T) {
	h := newSessionHarness(t, map[string]string{"OIDC_ALLOWED_GROUPS": "kube-term-app-dev, /devops, team a"})
	var asked []string
	h.kube.other = func(w http.ResponseWriter, r *http.Request) {
		var rev struct {
			Spec struct {
				RA map[string]string `json:"resourceAttributes"`
			} `json:"spec"`
		}
		json.NewDecoder(r.Body).Decode(&rev)
		ra := rev.Spec.RA
		asked = append(asked, ra["verb"]+" "+ra["group"]+"/"+ra["resource"]+"/"+ra["subresource"]+"/"+ra["name"])
		allowed := ra["name"] != "kube-term:devops"
		json.NewEncoder(w).Encode(map[string]any{"status": map[string]any{"allowed": allowed}})
	}
	var logs strings.Builder
	problems := checkImpersonation(t.Context(), h.cfg, h.kube.client(), slog.New(slog.NewJSONHandler(&logs, nil)))
	wantAsked := "impersonate /users//kube-term:session|impersonate /groups//kube-term:kube-term-app-dev|" +
		"impersonate /groups//kube-term:devops|impersonate authentication.k8s.io/userextras/kube-term.io/user/"
	if strings.Join(asked, "|") != wantAsked {
		t.Errorf("asked:\n%s\nwant:\n%s", strings.Join(asked, "|"), wantAsked)
	}
	if len(problems) != 1 || problems[0] != "groups/kube-term:devops" || !strings.Contains(logs.String(), "impersonation_check") {
		t.Errorf("problems %v, log %s", problems, logs.String())
	}
}

// The proxy's certificate verifies for the Service's DNS name, as the only
// trusted certificate (the kubeconfig's CA), and not for other names.
func TestSelfSignedCert(t *testing.T) {
	host := "kube-term-api.kube-term.svc"
	cert, caPEM, err := selfSignedCert(host)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	leaf, _ := x509.ParseCertificate(cert.Certificate[0])
	if _, err := leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: pool}); err != nil {
		t.Fatal(err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{DNSName: "kubernetes.default.svc", Roots: pool}); err == nil {
		t.Fatal("verifies for another name")
	}
	other, _, _ := selfSignedCert(host)
	otherLeaf, _ := x509.ParseCertificate(other.Certificate[0])
	if _, err := otherLeaf.Verify(x509.VerifyOptions{DNSName: host, Roots: pool}); err == nil {
		t.Fatal("another front's certificate is trusted")
	}
}
