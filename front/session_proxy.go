package main

import (
	"context"
	"net/http"
	"time"
)

// serveSession proxies an authenticated request to the user's session pod
// (per-session mode).
//
//   - The terminal page (the base path) creates the pod if there's none, and
//     shows a "starting" page that reloads itself until the pod is ready.
//   - Everything else (ttyd's assets, its token, the terminal WebSocket)
//     needs a ready pod, and gets 503 otherwise.
//   - Each WebSocket counts as an open terminal; the pod is deleted once the
//     last one has been closed for the grace period.
func (s *Server) serveSession(w http.ResponseWriter, r *http.Request, user string, expires time.Time) {
	key := sessionKey{User: user}
	base := s.cfg.BasePath
	if r.URL.Path == base {
		http.Redirect(w, r, base+"/", http.StatusFound)
		return
	}

	var sv sessionView
	if r.URL.Path == base+"/" && !isWebSocket(r) {
		var err error
		if sv, err = s.sessions.Ensure(r.Context(), key, expires); err != nil {
			s.page(w, http.StatusServiceUnavailable, "Terminal not available",
				"kube-term couldn't start your terminal. Try again shortly; if it keeps failing, ask your administrator to check the kube-term logs.")
			return
		}
		switch sv.State {
		case podFailed:
			s.page(w, http.StatusServiceUnavailable, "Terminal failed to start",
				"Your terminal didn't start ("+sv.Failure+"). Reload the page to try again.")
			return
		case podStarting:
			s.startingPage(w)
			return
		}
	} else {
		var ok bool
		if sv, ok = s.sessions.Lookup(key); !ok || sv.State != podReady {
			s.log.Debug("no ready session pod", "event", "no_session_pod", "user", user, "path", r.URL.Path)
			http.Error(w, "terminal not ready: reload the page", http.StatusServiceUnavailable)
			return
		}
	}

	ctx := context.WithValue(r.Context(), upstreamKey, upstream{url: sv.Target, auth: sv.Auth})
	if !isWebSocket(r) {
		s.proxy.ServeHTTP(w, r.WithContext(ctx))
		return
	}
	if !s.sessions.Connected(key, sv.Name) {
		http.Error(w, "terminal not ready: reload the page", http.StatusServiceUnavailable)
		return
	}
	defer s.sessions.Disconnected(key, sv.Name)
	status := new(int)
	start := s.now()
	s.proxy.ServeHTTP(w, r.WithContext(context.WithValue(ctx, statusKey, status)))
	if *status == http.StatusSwitchingProtocols {
		s.log.Info("terminal session", "event", "terminal_session", "user", user, "pod", sv.Name,
			"client", clientAddr(r), "started", start.UTC().Format(time.RFC3339),
			"duration", s.now().Sub(start).Round(time.Second).String())
	} else {
		s.log.Warn("terminal session refused", "event", "terminal_refused", "reason", "upstream",
			"user", user, "pod", sv.Name, "status", *status, "client", clientAddr(r))
	}
}

// startingPage is shown while the session pod starts; it reloads itself.
func (s *Server) startingPage(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Refresh", "1")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="refresh" content="1">` +
		`<title>kube-term</title></head><body style="font-family:sans-serif;margin:3em">` +
		`<h1>Starting your terminal…</h1><p>This takes a few seconds the first time.</p></body></html>`))
}
