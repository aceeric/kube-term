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

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Info("kube-term-front listening", "addr", cfg.ListenAddr, "auth", cfg.AuthMode,
		"base_path", cfg.BasePath, "upstream", cfg.Upstream.String(), "issuer", cfg.Issuer,
		"required_group", cfg.RequiredGroup, "ca_file", cfg.CAFile, "session_max", cfg.SessionMax.String(),
		"log_level", cfg.LogLevel.String())

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdown)
	}()
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("server error", "error", err.Error())
		os.Exit(1)
	}
}
