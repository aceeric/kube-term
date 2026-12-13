// kube-term-front authenticates browser users (OIDC or basic auth) and
// proxies authenticated requests to ttyd, which runs in the same pod on the
// loopback interface and trusts the user header this front sets
// (ttyd --auth-header). See ../README.md.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	level := new(slog.LevelVar) // info until the configuration is read
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	cfg, err := LoadConfig()
	if err != nil {
		log.Error("configuration error", "error", err.Error())
		os.Exit(2)
	}
	level.Set(cfg.LogLevel)

	var provider *Provider
	if cfg.AuthMode == "oidc" {
		client, err := newHTTPClient(cfg.CAFile)
		if err != nil {
			log.Error("configuration error", "error", err.Error())
			os.Exit(2)
		}
		provider = NewProvider(cfg, client)
		provider.log = log
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if _, err := provider.Metadata(ctx); err != nil {
			// Not fatal: discovery is retried on each login until it works.
			log.Warn("identity provider not reachable yet; will retry at login", "error", err.Error())
		}
		cancel()
	}
	srv, err := NewServer(cfg, provider, log)
	if err != nil {
		log.Error("startup error", "error", err.Error())
		os.Exit(1)
	}
	var apiServer *http.Server
	if cfg.Mode == "per-session" {
		var kube *kubeClient
		if srv.sessions, kube, err = startSessions(cfg, log); err != nil {
			log.Error("startup error", "error", err.Error())
			os.Exit(1)
		}
		apiServer = newAPIServer(cfg, newAPIProxy(cfg, kube, srv.sessions, log), srv.sessions.apiCert)
		go func() {
			log.Info("API proxy listening", "addr", cfg.Session.APIListen, "url", cfg.Session.APIURL)
			if err := apiServer.ListenAndServeTLS("", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Error("API proxy error", "error", err.Error())
				os.Exit(1)
			}
		}()
	}

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Info("kube-term-front listening", "addr", cfg.ListenAddr, "auth", cfg.AuthMode,
		"base_path", cfg.BasePath, "upstream", cfg.Upstream.String(), "issuer", cfg.Issuer,
		"allowed_groups", cfg.AllowedGroups, "ca_file", cfg.CAFile, "session_max", cfg.SessionMax.String(),
		"log_level", cfg.LogLevel.String(), "mode", cfg.Mode)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdown)
		if apiServer != nil {
			_ = apiServer.Shutdown(shutdown)
		}
		if srv.sessions != nil {
			// Every session ends with the front; owner references would
			// delete the pods with the front's pod anyway, but not when only
			// the container restarts.
			if err := srv.sessions.Sweep(shutdown); err != nil {
				log.Warn("deleting session pods at shutdown", "error", err.Error())
			}
		}
	}()
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("server error", "error", err.Error())
		os.Exit(1)
	}
}

// startSessions sets up per-session mode: an in-cluster API client, and a
// sweep of session pods left by a previous run (their sessions can't be
// resumed: the cookie key changes with every start).
func startSessions(cfg *Config, log *slog.Logger) (*SessionManager, *kubeClient, error) {
	kube, err := newInClusterClient()
	if err != nil {
		return nil, nil, err
	}
	m, err := NewSessionManager(cfg, kube, log)
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := m.Sweep(ctx); err != nil {
		// Not fatal: e.g. RBAC not applied yet. Leftovers have owner
		// references and deadlines.
		log.Warn("deleting leftover session pods", "error", err.Error())
	}
	checkImpersonation(ctx, cfg, kube, log)
	log.Info("per-session mode", "namespace", cfg.Session.Namespace, "image", cfg.Session.Image,
		"service_account", cfg.Session.ServiceAccount, "grace", cfg.Session.Grace.String(),
		"session_user", cfg.Session.User, "group_prefix", cfg.Session.GroupPrefix, "roles", sessionRoles(cfg))
	return m, kube, nil
}
