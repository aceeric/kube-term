package main

// Checks the Helm chart's rendered configuration against the front. Skipped
// unless CHART_CONFIG names a JSON file {"env": {...}, "files": {path:
// content}} made from a rendered chart (the front container's environment
// and the files mounted into it). Files are written under a temporary
// directory and the environment's paths rewritten to match. Writes what the
// front made of it (roles, users, a session pod) to CHART_CONFIG_OUT.

import (
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestChartConfig(t *testing.T) {
	in := os.Getenv("CHART_CONFIG")
	if in == "" {
		t.Skip("CHART_CONFIG not set")
	}
	var cc struct {
		Env   map[string]string `json:"env"`
		Files map[string]string `json:"files"`
	}
	b, err := os.ReadFile(in)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &cc); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for path, content := range cc.Files {
		p := filepath.Join(dir, path)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for k, v := range cc.Env {
		if _, ok := cc.Files[v]; ok {
			cc.Env[k] = filepath.Join(dir, v)
		}
	}
	cfg, err := loadConfig(func(k string) (string, bool) { v, ok := cc.Env[k]; return v, ok })
	out := map[string]any{}
	if err != nil {
		out["error"] = err.Error()
	} else {
		out["mode"], out["auth"], out["allowedGroups"] = cfg.Mode, cfg.AuthMode, cfg.AllowedGroups
		out["redirect"], out["basePath"], out["idle"] = cfg.RedirectURL, cfg.BasePath, cfg.IdleTimeout.String()
		var users []map[string]string
		for _, u := range cfg.BasicUsers {
			users = append(users, map[string]string{"username": u.Username, "role": cfg.basicRoleOf(u.Username)})
		}
		out["users"] = users
		if cfg.Mode == "per-session" {
			roles := sessionRoles(cfg)
			out["roles"] = roles
			groups := map[string]string{}
			nss := map[string][]string{}
			for _, r := range roles {
				groups[r] = cfg.Session.Group(r)
				ns, def := cfg.roleNamespaces(r)
				nss[r] = []string{ns, def}
			}
			out["groups"], out["namespaces"] = groups, nss
			out["apiURL"], out["sessionSA"], out["maxPods"] = cfg.Session.APIURL, cfg.Session.ServiceAccount, cfg.Session.MaxPods
			m, err := NewSessionManager(cfg, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if err != nil {
				t.Fatal(err)
			}
			if len(roles) > 0 {
				sp, err := m.newSessionPod(sessionKey{User: "alice", Role: roles[0]})
				if err != nil {
					t.Fatal(err)
				}
				out["pod"] = m.podManifest(sp, time.Now().Add(time.Hour))
				out["secret"] = m.secretManifest(sp)
			}
		}
	}
	js, _ := json.MarshalIndent(out, "", "  ")
	if p := os.Getenv("CHART_CONFIG_OUT"); p != "" {
		os.WriteFile(p, js, 0o644)
	} else {
		t.Log(strings.TrimSpace(string(js)))
	}
}
