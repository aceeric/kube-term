package main

// Per-session mode (KUBE_TERM_MODE=per-session): each user gets a session pod
// running ttyd and the tools, in the front's namespace. The front creates it
// when the user opens the terminal page, proxies the user's terminals to it,
// and deletes it once the last terminal has been closed for the grace period.
//
// A session pod's ttyd listens on the pod network and requires a random
// credential (HTTP basic auth) that only the front knows: it's created per
// pod and handed to the pod in a Secret, never in the pod spec, which every
// user with read access can see. A NetworkPolicy (in the deploy manifests)
// lets only the front connect.
//
// Session pods have no ServiceAccount token. Their kubeconfig points at the
// front's API proxy (apiproxy.go) with a random per-pod token; the proxy
// forwards to the API server as the front, impersonating the session's
// identity. That identity is fixed by the front, never by the pod.
//
// Backstops for when the front can't clean up: session pods and Secrets are
// owned by the front's own pod (Kubernetes deletes them with it), session
// pods carry activeDeadlineSeconds (the login session's end), and the front
// deletes leftovers by label when it starts.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"os"
	"strconv"
	"sync"
	"time"
)

// Session pods are labeled app.kubernetes.io/name=kube-term-session, not
// kube-term: they must never match the front Deployment's selector (its
// ReplicaSet would adopt and delete them) or the kube-term Service's.
const (
	labelName      = "app.kubernetes.io/name"
	labelPartOf    = "app.kubernetes.io/part-of"
	labelComponent = "app.kubernetes.io/component"
	labelSession   = "kube-term.io/session" // hash of user and role
	annotationUser = "kube-term.io/user"
	annotationRole = "kube-term.io/role"

	sessionName     = "kube-term-session"
	sessionSelector = labelName + "=" + sessionName
	sessionMount    = "/etc/kube-term/session"
)

// sessionKey identifies a session pod: one per user and role (the role is
// empty until roles exist).
type sessionKey struct {
	User string
	Role string
}

func (k sessionKey) hash() string {
	sum := sha256.Sum256([]byte(k.User + "\x00" + k.Role))
	return hex.EncodeToString(sum[:])[:12]
}

type podState int

const (
	podStarting podState = iota
	podReady
	podFailed
)

// sessionPod is the front's record of one session pod.
type sessionPod struct {
	key     sessionKey
	name    string
	auth    string // "Basic ..." header for the pod's ttyd
	token   string // the pod's bearer token for the API proxy
	expires time.Time
	state   podState
	podIP   string
	failure string
	created time.Time
	conns   int         // open terminals
	timer   *time.Timer // pending deletion
}

// SessionManager creates, tracks and deletes session pods. One front replica
// owns all session pods: the open-terminal counts live in memory.
type SessionManager struct {
	cfg     *Config
	kube    *kubeClient
	log     *slog.Logger
	now     func() time.Time
	poll    time.Duration // how often a starting pod is checked
	options string        // terminal client options copied into each pod

	// The API proxy's serving certificate (self-signed, made at startup) and
	// its PEM, which session kubeconfigs trust.
	apiCert tls.Certificate
	apiCA   []byte

	mu     sync.Mutex
	pods   map[sessionKey]*sessionPod
	tokens map[string]*sessionPod // by tokenID(token)
}

func NewSessionManager(cfg *Config, kube *kubeClient, log *slog.Logger) (*SessionManager, error) {
	m := &SessionManager{cfg: cfg, kube: kube, log: log, now: time.Now, poll: time.Second,
		pods: map[sessionKey]*sessionPod{}, tokens: map[string]*sessionPod{}}
	u, err := url.Parse(cfg.Session.APIURL)
	if err != nil {
		return nil, err
	}
	if m.apiCert, m.apiCA, err = selfSignedCert(u.Hostname()); err != nil {
		return nil, fmt.Errorf("API proxy certificate: %w", err)
	}
	if f := cfg.Session.TerminalOptionsFile; f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, fmt.Errorf("KUBE_TERM_TERMINAL_OPTIONS_FILE: %w", err)
		}
		m.options = string(b)
	}
	return m, nil
}

// sessionView is a copy of a sessionPod's state, safe to use unlocked.
type sessionView struct {
	Name    string
	State   podState
	Target  *url.URL
	Auth    string
	Failure string
}

func (sp *sessionPod) view(port int) sessionView {
	v := sessionView{Name: sp.name, State: sp.state, Auth: sp.auth, Failure: sp.failure}
	if sp.state == podReady {
		v.Target = &url.URL{Scheme: "http", Host: sp.podIP + ":" + strconv.Itoa(port)}
	}
	return v
}

// Ensure returns the user's session pod, creating it if there's none.
// expires is the login session's end (zero for basic auth). A pod that
// failed is reported once, then forgotten, so the next call starts a new one.
func (m *SessionManager) Ensure(ctx context.Context, key sessionKey, expires time.Time) (sessionView, error) {
	m.mu.Lock()
	if sp, ok := m.pods[key]; ok {
		v := sp.view(m.cfg.Session.Port)
		if sp.state == podFailed {
			m.forgetLocked(sp)
		}
		m.mu.Unlock()
		return v, nil
	}
	if err := m.capacityLocked(key); err != nil {
		m.mu.Unlock()
		return sessionView{}, err
	}
	sp, err := m.newSessionPod(key)
	if err != nil {
		m.mu.Unlock()
		return sessionView{}, err
	}
	sp.expires = expires
	m.pods[key] = sp
	m.tokens[tokenID(sp.token)] = sp
	// Deleted if no terminal connects in time (e.g. the tab was closed while
	// the pod started).
	m.scheduleDeleteLocked(sp, m.cfg.Session.StartTimeout+m.cfg.Session.Grace)
	m.mu.Unlock()

	if err := m.createObjects(ctx, sp, expires); err != nil {
		m.log.Error("session pod not created", "event", "session_error", "user", key.User, "role", key.Role, "pod", sp.name, "error", err.Error())
		m.mu.Lock()
		m.forgetLocked(sp)
		m.mu.Unlock()
		m.deleteObjects(sp.name)
		return sessionView{}, err
	}
	m.log.Info("session pod created", "event", "session_pod_created", "user", key.User, "role", key.Role, "pod", sp.name)
	go m.watchStart(sp)
	m.mu.Lock()
	defer m.mu.Unlock()
	return sp.view(m.cfg.Session.Port), nil
}

// Lookup returns the user's session pod, if there is one.
func (m *SessionManager) Lookup(key sessionKey) (sessionView, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sp, ok := m.pods[key]
	if !ok {
		return sessionView{}, false
	}
	return sp.view(m.cfg.Session.Port), true
}

// Connected records an open terminal; it cancels a pending deletion.
// It returns false if the pod is gone or isn't the one the caller saw.
func (m *SessionManager) Connected(key sessionKey, name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	sp, ok := m.pods[key]
	if !ok || sp.name != name || sp.state != podReady {
		return false
	}
	sp.conns++
	if sp.timer != nil {
		sp.timer.Stop()
		sp.timer = nil
	}
	return true
}

// Disconnected records a closed terminal; after the last one, the pod is
// deleted when the grace period passes without a new connection.
func (m *SessionManager) Disconnected(key sessionKey, name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sp, ok := m.pods[key]
	if !ok || sp.name != name {
		return
	}
	if sp.conns > 0 {
		sp.conns--
	}
	if sp.conns == 0 {
		m.scheduleDeleteLocked(sp, m.cfg.Session.Grace)
	}
}

func (m *SessionManager) scheduleDeleteLocked(sp *sessionPod, after time.Duration) {
	if sp.timer != nil {
		sp.timer.Stop()
	}
	sp.timer = time.AfterFunc(after, func() { m.expire(sp) })
}

// expire deletes a pod whose deletion timer fired, unless a terminal
// connected in the meantime.
func (m *SessionManager) expire(sp *sessionPod) {
	m.mu.Lock()
	if m.pods[sp.key] != sp || sp.conns > 0 {
		m.mu.Unlock()
		return
	}
	m.forgetLocked(sp)
	m.mu.Unlock()
	m.log.Info("session pod deleted", "event", "session_pod_deleted", "user", sp.key.User, "role", sp.key.Role, "pod", sp.name,
		"lifetime", m.now().Sub(sp.created).Round(time.Second).String())
	m.deleteObjects(sp.name)
}

// Identity returns the session an API proxy token belongs to. Tokens are
// valid while the front tracks the pod and the login session lasts.
func (m *SessionManager) Identity(token string) (sessionKey, bool) {
	if token == "" {
		return sessionKey{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	sp, ok := m.tokens[tokenID(token)]
	if !ok || sp.state == podFailed || (!sp.expires.IsZero() && !m.now().Before(sp.expires)) {
		return sessionKey{}, false
	}
	return sp.key, true
}

// errCapacity: a new session pod would pass a cap.
type errCapacity struct{ perUser bool }

func (e errCapacity) Error() string {
	if e.perUser {
		return "too many session pods for this user"
	}
	return "too many session pods"
}

// capacityLocked refuses a new pod for key past the caps. Failed pods still
// count until they're forgotten (they hold no resources long).
func (m *SessionManager) capacityLocked(key sessionKey) error {
	sc := m.cfg.Session
	mine := 0
	for k := range m.pods {
		if k.User == key.User {
			mine++
		}
	}
	switch {
	case len(m.pods) >= sc.MaxPods:
		m.log.Warn("session pod refused: at capacity", "event", "session_refused", "reason", "capacity",
			"user", key.User, "role", key.Role, "pods", len(m.pods), "max", sc.MaxPods)
		return errCapacity{}
	case mine >= sc.MaxPodsPerUser:
		m.log.Warn("session pod refused: user at capacity", "event", "session_refused", "reason", "user_capacity",
			"user", key.User, "role", key.Role, "pods", mine, "max", sc.MaxPodsPerUser)
		return errCapacity{perUser: true}
	}
	return nil
}

func tokenID(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (m *SessionManager) forgetLocked(sp *sessionPod) {
	if m.pods[sp.key] == sp {
		delete(m.pods, sp.key)
	}
	if m.tokens[tokenID(sp.token)] == sp {
		delete(m.tokens, tokenID(sp.token))
	}
	if sp.timer != nil {
		sp.timer.Stop()
		sp.timer = nil
	}
}

// watchStart polls a starting pod until it's ready, fails, or runs out of
// time. A failed pod is deleted; its record stays (as failed) until the next
// Ensure reports it.
func (m *SessionManager) watchStart(sp *sessionPod) {
	deadline := m.now().Add(m.cfg.Session.StartTimeout)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		var p podStatus
		err := m.kube.get(ctx, m.cfg.Session.Namespace, "pods", sp.name, &p)
		cancel()
		why := ""
		switch {
		case isNotFound(err):
			why = "pod was deleted"
		case err != nil:
			m.log.Warn("checking session pod", "pod", sp.name, "error", err.Error())
		case p.failure() != "":
			why = p.failure()
		case p.ready():
			m.mu.Lock()
			if m.pods[sp.key] == sp {
				sp.state, sp.podIP = podReady, p.Status.PodIP
			}
			m.mu.Unlock()
			m.log.Info("session pod ready", "event", "session_pod_ready", "user", sp.key.User, "role", sp.key.Role, "pod", sp.name,
				"startup", m.now().Sub(sp.created).Round(100*time.Millisecond).String())
			return
		}
		if why == "" && m.now().After(deadline) {
			why = "not ready after " + m.cfg.Session.StartTimeout.String()
		}
		if why != "" {
			m.mu.Lock()
			current := m.pods[sp.key] == sp
			if current {
				sp.state, sp.failure = podFailed, why
				if sp.timer != nil {
					sp.timer.Stop()
					sp.timer = nil
				}
			}
			m.mu.Unlock()
			m.log.Error("session pod failed", "event", "session_error", "user", sp.key.User, "role", sp.key.Role, "pod", sp.name, "reason", why)
			m.deleteObjects(sp.name)
			return
		}
		time.Sleep(m.poll)
	}
}

func (m *SessionManager) newSessionPod(key sessionKey) (*sessionPod, error) {
	suffix, err := randomHex(3)
	if err != nil {
		return nil, err
	}
	password, err := randomString(32)
	if err != nil {
		return nil, err
	}
	credential := "kube-term:" + password
	token, err := randomString(32)
	if err != nil {
		return nil, err
	}
	return &sessionPod{
		key:     key,
		name:    "kube-term-session-" + key.hash() + "-" + suffix,
		auth:    "Basic " + base64.StdEncoding.EncodeToString([]byte(credential)),
		token:   token,
		created: m.now(),
		state:   podStarting,
	}, nil
}

// credential recovers "user:password" from the stored header.
func (sp *sessionPod) credential() string {
	b, _ := base64.StdEncoding.DecodeString(sp.auth[len("Basic "):])
	return string(b)
}

func (m *SessionManager) createObjects(ctx context.Context, sp *sessionPod, expires time.Time) error {
	ns := m.cfg.Session.Namespace
	if err := m.kube.create(ctx, ns, "secrets", m.secretManifest(sp), nil); err != nil {
		return fmt.Errorf("creating Secret %s: %w", sp.name, err)
	}
	if err := m.kube.create(ctx, ns, "pods", m.podManifest(sp, expires), nil); err != nil {
		return fmt.Errorf("creating Pod %s: %w", sp.name, err)
	}
	return nil
}

// deleteObjects removes a session pod and its Secret, in the background.
func (m *SessionManager) deleteObjects(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, res := range []string{"pods", "secrets"} {
		if err := m.kube.delete(ctx, m.cfg.Session.Namespace, res, name); err != nil {
			m.log.Warn("deleting session object", "resource", res, "name", name, "error", err.Error())
		}
	}
}

// Sweep deletes every session pod and Secret in the namespace: run at
// startup, when no session can be live (session cookies are signed with a
// key that changes with every start).
func (m *SessionManager) Sweep(ctx context.Context) error {
	n := 0
	for _, res := range []string{"pods", "secrets"} {
		names, err := m.kube.listNames(ctx, m.cfg.Session.Namespace, res, sessionSelector)
		if err != nil {
			return fmt.Errorf("listing session %s: %w", res, err)
		}
		for _, name := range names {
			if err := m.kube.delete(ctx, m.cfg.Session.Namespace, res, name); err != nil {
				return fmt.Errorf("deleting %s %s: %w", res, name, err)
			}
			n++
		}
	}
	if n > 0 {
		m.log.Info("deleted leftover session objects", "event", "session_sweep", "count", n)
	}
	return nil
}

// ---- manifests

func (m *SessionManager) metadata(sp *sessionPod) map[string]any {
	sc := m.cfg.Session
	return map[string]any{
		"name": sp.name,
		"labels": map[string]string{
			labelName:      sessionName,
			labelPartOf:    "kube-term",
			labelComponent: "session",
			labelSession:   sp.key.hash(),
		},
		"annotations": map[string]string{
			annotationUser: sp.key.User,
			annotationRole: sp.key.Role,
		},
		// Deleted with the front's pod if the front can't delete it itself.
		// As the controller, so no other controller can adopt it.
		"ownerReferences": []map[string]any{{
			"apiVersion": "v1", "kind": "Pod", "name": sc.FrontPodName, "uid": sc.FrontPodUID, "controller": true,
		}},
	}
}

func (m *SessionManager) secretManifest(sp *sessionPod) map[string]any {
	data := map[string]string{"credential": sp.credential(), "kubeconfig": m.kubeconfig(sp)}
	if m.options != "" {
		data["client-options"] = m.options
	}
	return map[string]any{
		"apiVersion": "v1", "kind": "Secret", "type": "Opaque",
		"metadata":   m.metadata(sp),
		"stringData": data,
	}
}

// kubeconfig is the session pod's: the API proxy, its CA, the pod's token.
// JSON, which kubectl reads as YAML.
func (m *SessionManager) kubeconfig(sp *sessionPod) string {
	_, ns := m.cfg.roleNamespaces(sp.key.Role)
	if ns == "" {
		ns = "default"
	}
	ctx := "kube-term"
	if sp.key.Role != "" {
		ctx = sp.key.Role
	}
	b, _ := json.MarshalIndent(map[string]any{
		"apiVersion": "v1", "kind": "Config",
		"clusters": []any{map[string]any{"name": "kube-term", "cluster": map[string]any{
			"server": m.cfg.Session.APIURL, "certificate-authority-data": base64.StdEncoding.EncodeToString(m.apiCA)}}},
		"users": []any{map[string]any{"name": "kube-term", "user": map[string]any{"token": sp.token}}},
		"contexts": []any{map[string]any{"name": ctx, "context": map[string]any{
			"cluster": "kube-term", "user": "kube-term", "namespace": ns}}},
		"current-context": ctx,
	}, "", "  ")
	return string(b) + "\n"
}

func (m *SessionManager) podManifest(sp *sessionPod, expires time.Time) map[string]any {
	sc := m.cfg.Session
	lifetime := m.cfg.SessionMax
	if !expires.IsZero() {
		lifetime = expires.Sub(m.now())
	}
	// Kubernetes stops the pod at the login session's end, even if the front
	// can't (a minute later, so the front normally ends it first).
	deadline := int64(math.Ceil(lifetime.Seconds())) + 60
	appNamespaces, defaultNamespace := m.cfg.roleNamespaces(sp.key.Role)
	po := sc.Pod
	resources := map[string]any{
		"requests": map[string]string{"cpu": "50m", "memory": "128Mi"},
		"limits":   map[string]string{"memory": "1Gi"},
	}
	if len(po.Resources) > 0 {
		resources = map[string]any{}
		for k, v := range po.Resources {
			resources[k] = v
		}
	}
	homeLimit := "1Gi"
	if po.HomeSizeLimit != "" {
		homeLimit = po.HomeSizeLimit
	}
	// Labels and annotations from the options first: kube-term's own win.
	md := m.metadata(sp)
	for k, v := range po.Labels {
		if _, ours := md["labels"].(map[string]string)[k]; !ours {
			md["labels"].(map[string]string)[k] = v
		}
	}
	for k, v := range po.Annotations {
		if _, ours := md["annotations"].(map[string]string)[k]; !ours {
			md["annotations"].(map[string]string)[k] = v
		}
	}

	env := []map[string]any{
		{"name": "KUBE_TERM_SESSION", "value": "1"},
		{"name": "KUBE_TERM_USER", "value": sp.key.User},
		{"name": "KUBE_TERM_ROLE", "value": sp.key.Role},
		{"name": "KUBE_TERM_GROUP", "value": sc.Group(sp.key.Role)},
		{"name": "KUBE_TERM_KUBECONFIG", "value": sessionMount + "/kubeconfig"},
		{"name": "TTYD_PORT", "value": strconv.Itoa(sc.Port)},
		{"name": "TTYD_BASE_PATH", "value": m.cfg.BasePath},
		{"name": "TTYD_CREDENTIAL_FILE", "value": sessionMount + "/credential"},
		{"name": "KUBE_TERM_NAMESPACES", "value": appNamespaces},
		{"name": "KUBE_TERM_DEFAULT_NAMESPACE", "value": defaultNamespace},
		{"name": "KUBE_TERM_POD_NAMESPACE", "valueFrom": map[string]any{"fieldRef": map[string]any{"fieldPath": "metadata.namespace"}}},
	}
	if m.options != "" {
		env = append(env, map[string]any{"name": "TTYD_CLIENT_OPTIONS_FILE", "value": sessionMount + "/client-options"})
	}
	if po.K9sSkin != "" {
		env = append(env, map[string]any{"name": "KUBE_TERM_K9S_SKIN", "value": po.K9sSkin})
	}
	tcp := map[string]any{"tcpSocket": map[string]any{"port": sc.Port}}
	pod := map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": md,
		"spec": map[string]any{
			"serviceAccountName":            sc.ServiceAccount,
			"automountServiceAccountToken":  false, // the API is reached through the front
			"restartPolicy":                 "Never",
			"activeDeadlineSeconds":         deadline,
			"terminationGracePeriodSeconds": 5,
			"enableServiceLinks":            false,
			"securityContext": map[string]any{
				"runAsNonRoot": true, "runAsUser": 1000, "runAsGroup": 1000, "fsGroup": 1000,
				"seccompProfile": map[string]any{"type": "RuntimeDefault"},
			},
			"containers": []map[string]any{{
				"name":            "terminal",
				"image":           sc.Image,
				"imagePullPolicy": sc.ImagePullPolicy,
				"env":             env,
				"ports":           []map[string]any{{"name": "ttyd", "containerPort": sc.Port}},
				"readinessProbe":  merge(tcp, map[string]any{"periodSeconds": 2}),
				"livenessProbe":   merge(tcp, map[string]any{"periodSeconds": 20}),
				"resources":       resources,
				"securityContext": map[string]any{
					"allowPrivilegeEscalation": false,
					"readOnlyRootFilesystem":   true,
					"capabilities":             map[string]any{"drop": []string{"ALL"}},
				},
				"volumeMounts": []map[string]any{
					{"name": "home", "mountPath": "/home/terminal"},
					{"name": "tmp", "mountPath": "/tmp"},
					{"name": "session", "mountPath": sessionMount, "readOnly": true},
				},
			}},
			"volumes": []map[string]any{
				{"name": "home", "emptyDir": map[string]any{"sizeLimit": homeLimit}},
				{"name": "tmp", "emptyDir": map[string]any{"sizeLimit": "256Mi"}},
				{"name": "session", "secret": map[string]any{"secretName": sp.name, "defaultMode": 0o440}},
			},
		},
	}
	spec := pod["spec"].(map[string]any)
	if len(po.NodeSelector) > 0 {
		spec["nodeSelector"] = po.NodeSelector
	}
	if len(po.Tolerations) > 0 {
		spec["tolerations"] = po.Tolerations
	}
	if len(po.Affinity) > 0 {
		spec["affinity"] = po.Affinity
	}
	if po.PriorityClass != "" {
		spec["priorityClassName"] = po.PriorityClass
	}
	if len(po.ImagePullSecrets) > 0 {
		var refs []map[string]string
		for _, n := range po.ImagePullSecrets {
			refs = append(refs, map[string]string{"name": n})
		}
		spec["imagePullSecrets"] = refs
	}
	return pod
}

func merge(a, b map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
