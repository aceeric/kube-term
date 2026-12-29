package main

// Configuration files the Helm chart mounts (JSON), for settings that don't
// fit environment variables:
//
//	KUBE_TERM_BASIC_USERS_FILE   basic-auth users, each with a role (a Secret)
//	KUBE_TERM_ROLES_FILE         per role: its app namespaces (per-session)
//	KUBE_TERM_SESSION_POD_FILE   session pods' scheduling and resources
//
// Each is read once at startup; the chart restarts the front when one
// changes. Unknown fields are refused, so a typo fails loudly.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
)

// basicUser is one basic-auth login. Role, in per-session mode, is the role
// (and so the group kube-term:<role>) the user's terminal acts as; empty
// means KUBE_TERM_BASIC_ROLE.
type basicUser struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Role     string `json:"role,omitempty"`
}

// roleOptions: what the shell is told about a role.
type roleOptions struct {
	// Namespaces the role manages (`appns`, the banner); the first is the
	// terminal's default namespace. Empty: none, default namespace "default".
	Namespaces []string `json:"namespaces"`
}

// podOptions: session pods' scheduling and resources. Resources replace
// kube-term's defaults; labels and annotations are added (kube-term's own
// keys win).
type podOptions struct {
	Resources        map[string]map[string]string `json:"resources,omitempty"`
	NodeSelector     map[string]string            `json:"nodeSelector,omitempty"`
	Tolerations      []map[string]any             `json:"tolerations,omitempty"`
	Affinity         map[string]any               `json:"affinity,omitempty"`
	Labels           map[string]string            `json:"labels,omitempty"`
	Annotations      map[string]string            `json:"annotations,omitempty"`
	ImagePullSecrets []string                     `json:"imagePullSecrets,omitempty"`
	HomeSizeLimit    string                       `json:"homeSizeLimit,omitempty"`
	PriorityClass    string                       `json:"priorityClassName,omitempty"`
	// The k9s skin terminals start with (KUBE_TERM_K9S_SKIN).
	K9sSkin string `json:"k9sSkin,omitempty"`
}

func readJSONFile(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func loadBasicUsers(path string) ([]basicUser, error) {
	var users []basicUser
	if err := readJSONFile(path, &users); err != nil {
		return nil, err
	}
	if len(users) == 0 {
		return nil, fmt.Errorf("%s: no users", path)
	}
	seen := map[string]bool{}
	for i, u := range users {
		switch {
		case !validUsername(u.Username) || strings.Contains(u.Username, ":"):
			return nil, fmt.Errorf("%s: user %d: invalid username %q", path, i+1, u.Username)
		case u.Password == "":
			return nil, fmt.Errorf("%s: user %q: empty password", path, u.Username)
		case seen[u.Username]:
			return nil, fmt.Errorf("%s: user %q listed twice", path, u.Username)
		case u.Role != "" && !validRoleName(u.Role):
			return nil, fmt.Errorf("%s: user %q: invalid role %q", path, u.Username, u.Role)
		}
		seen[u.Username] = true
	}
	return users, nil
}

var namespaceName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

func loadRoles(path string) (map[string]roleOptions, error) {
	roles := map[string]roleOptions{}
	if err := readJSONFile(path, &roles); err != nil {
		return nil, err
	}
	for role, ro := range roles {
		if !validRoleName(role) {
			return nil, fmt.Errorf("%s: invalid role %q", path, role)
		}
		for _, ns := range ro.Namespaces {
			if !namespaceName.MatchString(ns) {
				return nil, fmt.Errorf("%s: role %q: invalid namespace %q", path, role, ns)
			}
		}
	}
	return roles, nil
}

func loadPodOptions(path string) (podOptions, error) {
	var po podOptions
	if err := readJSONFile(path, &po); err != nil {
		return po, err
	}
	for kind := range po.Resources {
		if kind != "requests" && kind != "limits" {
			return po, fmt.Errorf("%s: resources: unknown %q", path, kind)
		}
	}
	return po, nil
}

// roleNamespaces: a role's app namespaces (space-separated, as the shell
// takes them) and its default namespace. Roles not in the roles file get
// KUBE_TERM_NAMESPACES and KUBE_TERM_DEFAULT_NAMESPACE.
func (c *Config) roleNamespaces(role string) (string, string) {
	if ro, ok := c.Roles[role]; ok {
		if len(ro.Namespaces) == 0 {
			return "", ""
		}
		return strings.Join(ro.Namespaces, " "), ro.Namespaces[0]
	}
	return c.Session.AppNamespaces, c.Session.DefaultNamespace
}
