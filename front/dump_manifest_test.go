package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"
)

func TestDumpSessionManifests(t *testing.T) {
	out := os.Getenv("DUMP_SESSION_MANIFESTS")
	if out == "" {
		t.Skip("set DUMP_SESSION_MANIFESTS=<file>")
	}
	cfg := &Config{BasePath: "/terminal", SessionMax: 8 * time.Hour, Session: SessionConfig{Namespace: "kube-term",
		FrontPodName: "kube-term-abc", FrontPodUID: "7d1c", Image: "ghcr.io/aceeric/kube-term:latest",
		ImagePullPolicy: "Always", ServiceAccount: "kube-term-session", Port: 7681, AppNamespaces: "appdev1 appdev2", DefaultNamespace: "appdev1",
		User: "kube-term:session", GroupPrefix: "kube-term:", APIURL: "https://kube-term-api.kube-term.svc:6443"}}
	m, _ := NewSessionManager(cfg, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	m.options = "fontSize=13\n"
	sp, _ := m.newSessionPod(sessionKey{User: "alice", Role: "devops"})
	b, _ := json.MarshalIndent([]any{m.secretManifest(sp), m.podManifest(sp, time.Now().Add(time.Hour))}, "", "  ")
	os.WriteFile(out, b, 0o644)
}
