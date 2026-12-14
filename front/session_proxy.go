package main

import (
	"context"
	"errors"
	"html"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"
)

// serveSession proxies an authenticated request to the user's session pod
// (per-session mode).
//
// With OIDC, terminals are opened per role: /terminal/<role>/, where the role
// is one of the user's allowed groups (from the signed session cookie, fixed
// at login). /terminal/ goes to the only role, or lists them. Each user and
// role gets its own session pod. The role is removed from the path before
// the request reaches the pod's ttyd, which serves under /terminal/.
// With basic auth there's no choice: /terminal/ is the terminal, in the
// user's role (KUBE_TERM_BASIC_USERS_FILE, else KUBE_TERM_BASIC_ROLE).
//
//   - The terminal page creates the pod if there's none, and shows a
//     "starting" page that reloads itself until the pod is ready.
//   - Everything else (ttyd's token, the terminal WebSocket) needs a ready
//     pod, and gets 503 otherwise.
//   - Each WebSocket counts as an open terminal; the pod is deleted once the
//     last one has been closed for the grace period.
func (s *Server) serveSession(w http.ResponseWriter, r *http.Request, user string, roles []string, expires time.Time) {
	base := s.cfg.BasePath
	rest := strings.TrimPrefix(r.URL.Path, base) // "", "/", "/<role>/..." (OIDC) or "/..." (basic)
	if rest == "" {
		http.Redirect(w, r, base+"/", http.StatusFound)
		return
	}
	role := s.cfg.basicRoleOf(user) // basic auth: the user's one role
	if s.cfg.AuthMode == "oidc" {
		if rest == "/" {
			s.chooseRole(w, r, user, roles)
			return
		}
		seg, after, hasSlash := strings.Cut(rest[1:], "/")
		if !validRoleName(seg) || !containsString(roles, seg) {
			s.log.Warn("role refused", "event", "role_denied", "user", user, "role", seg, "roles", roles,
				"path", r.URL.Path, "client", clientAddr(r))
			s.page(w, http.StatusForbidden, "Not authorized",
				"You ("+user+") can't open a terminal as "+seg+": it isn't one of your groups.", base+"/", "Choose a role")
			return
		}
		if !hasSlash {
			http.Redirect(w, r, base+"/"+seg+"/", http.StatusFound)
			return
		}
		role, rest = seg, "/"+after
	}
	// No dot segments (e.g. from an encoded "/../"): ttyd's paths are flat.
	if clean := path.Clean(rest); clean != rest && clean+"/" != rest {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	key := sessionKey{User: user, Role: role}

	var sv sessionView
	if rest == "/" && !isWebSocket(r) {
		var err error
		if sv, err = s.sessions.Ensure(r.Context(), key, expires); err != nil {
			var capErr errCapacity
			if errors.As(err, &capErr) && capErr.perUser {
				s.page(w, http.StatusTooManyRequests, "Too many terminals",
					"You have terminals open in as many roles as kube-term allows. Close every tab of one role, wait a few seconds, and reload this page.")
				return
			} else if errors.As(err, &capErr) {
				s.page(w, http.StatusServiceUnavailable, "kube-term is full",
					"kube-term is running as many terminals as it's allowed to. Try again later, or ask your administrator.")
				return
			}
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
			s.startingPage(w, role)
			return
		}
	} else {
		var ok bool
		if sv, ok = s.sessions.Lookup(key); !ok || sv.State != podReady {
			s.log.Debug("no ready session pod", "event", "no_session_pod", "user", user, "role", role, "path", r.URL.Path)
			http.Error(w, "terminal not ready: reload the page", http.StatusServiceUnavailable)
			return
		}
	}

	// The pod's ttyd serves under the base path, without the role.
	r = r.Clone(context.WithValue(r.Context(), upstreamKey, upstream{url: sv.Target, auth: sv.Auth}))
	r.URL.Path, r.URL.RawPath = base+rest, ""
	if !isWebSocket(r) {
		s.proxy.ServeHTTP(w, r)
		return
	}
	if !s.sessions.Connected(key, sv.Name) {
		http.Error(w, "terminal not ready: reload the page", http.StatusServiceUnavailable)
		return
	}
	defer s.sessions.Disconnected(key, sv.Name)
	status := new(int)
	start := s.now()
	s.proxy.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), statusKey, status)))
	if *status == http.StatusSwitchingProtocols {
		s.log.Info("terminal session", "event", "terminal_session", "user", user, "role", role, "pod", sv.Name,
			"client", clientAddr(r), "started", start.UTC().Format(time.RFC3339),
			"duration", s.now().Sub(start).Round(time.Second).String(), "ended", endReason(r.Context()))
	} else {
		s.log.Warn("terminal session refused", "event", "terminal_refused", "reason", "upstream",
			"user", user, "role", role, "pod", sv.Name, "status", *status, "client", clientAddr(r))
	}
}

// validRoleName limits roles to names that are safe as one URL path segment
// and as part of a Kubernetes group name. "oauth2" is the front's own path.
func validRoleName(name string) bool {
	return roleNameRE.MatchString(name) && name != "oauth2"
}

var roleNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

// chooseRole answers /terminal/: straight to the user's only role, or a page
// listing them.
func (s *Server) chooseRole(w http.ResponseWriter, r *http.Request, user string, roles []string) {
	if isWebSocket(r) || r.Method != http.MethodGet {
		http.Error(w, "open a terminal under "+s.cfg.BasePath+"/<role>/", http.StatusNotFound)
		return
	}
	var usable []string
	for _, role := range roles {
		if validRoleName(role) {
			usable = append(usable, role)
		} else {
			s.log.Warn("group can't be used as a role", "event", "role_unusable", "user", user, "role", role)
		}
	}
	switch len(usable) {
	case 0:
		s.page(w, http.StatusForbidden, "No role available",
			"None of your groups can be used as a kube-term role (role names may only contain letters, digits, '.', '_' and '-'). Log out and in again after your groups change.",
			s.cfg.LogoutPath(), "Log out")
		return
	case 1:
		http.Redirect(w, r, s.cfg.BasePath+"/"+usable[0]+"/", http.StatusFound)
		return
	}
	var items strings.Builder
	for _, role := range usable {
		items.WriteString(`<li><a href="` + html.EscapeString(s.cfg.BasePath+"/"+role+"/") + `">` + html.EscapeString(role) + "</a></li>")
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`<!doctype html><html><head><meta charset="utf-8"><title>kube-term: choose a role</title></head>` +
		`<body style="font-family:sans-serif;max-width:40em;margin:3em auto"><h1>Open a terminal as</h1>` +
		`<p>Logged in as ` + html.EscapeString(user) + `. Each role opens in its own session, with that role's permissions; ` +
		`you can have several open in different tabs.</p><ul style="font-size:1.3em;line-height:1.8">` + items.String() +
		`</ul><p><a href="` + html.EscapeString(s.cfg.LogoutPath()) + `">Log out</a></p></body></html>`))
}

// startingPage is shown while the session pod starts; it reloads itself.
func (s *Server) startingPage(w http.ResponseWriter, role string) {
	what := "your terminal"
	if role != "" {
		what = "your " + html.EscapeString(role) + " terminal"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Refresh", "1")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="refresh" content="1">` +
		`<title>kube-term</title></head><body style="font-family:sans-serif;margin:3em">` +
		`<h1>Starting ` + what + `…</h1><p>This takes a few seconds the first time.</p></body></html>`))
}
