package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// kubeClient is a minimal Kubernetes API client for the few calls
// per-session mode needs (pods and secrets in one namespace), using the pod's
// ServiceAccount. Standard library only, like the rest of the front.
type kubeClient struct {
	base      *url.URL
	http      *http.Client
	tokenFile string // re-read on every call: projected tokens rotate
	token     string // fixed token (tests); used when tokenFile is empty
}

const (
	saDir = "/var/run/secrets/kubernetes.io/serviceaccount"
)

// newInClusterClient talks to the API server the pod runs under.
func newInClusterClient() (*kubeClient, error) {
	host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
	if host == "" || port == "" {
		return nil, errors.New("not running in a cluster (KUBERNETES_SERVICE_HOST/PORT unset)")
	}
	ca, err := os.ReadFile(saDir + "/ca.crt")
	if err != nil {
		return nil, fmt.Errorf("reading the ServiceAccount CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, errors.New("no certificates in the ServiceAccount ca.crt")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	transport.Proxy = nil
	return &kubeClient{
		base:      &url.URL{Scheme: "https", Host: net.JoinHostPort(host, port)},
		http:      &http.Client{Transport: transport, Timeout: 15 * time.Second},
		tokenFile: saDir + "/token",
	}, nil
}

// apiError is a non-2xx answer from the API server.
type apiError struct {
	Code    int
	Reason  string
	Message string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("kubernetes API: %d %s: %s", e.Code, e.Reason, e.Message)
}

func isNotFound(err error) bool {
	var ae *apiError
	return errors.As(err, &ae) && ae.Code == http.StatusNotFound
}

func isAlreadyExists(err error) bool {
	var ae *apiError
	return errors.As(err, &ae) && ae.Code == http.StatusConflict
}

func (k *kubeClient) bearer() (string, error) {
	if k.tokenFile == "" {
		return k.token, nil
	}
	b, err := os.ReadFile(k.tokenFile)
	if err != nil {
		return "", fmt.Errorf("reading the ServiceAccount token: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

// do sends one request. body (if not nil) is sent as JSON; a 2xx answer is
// decoded into out (if not nil).
func (k *kubeClient) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	u := *k.base
	u.Path = path
	u.RawQuery = query.Encode()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return err
	}
	token, err := k.bearer()
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := k.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		var st struct {
			Reason  string `json:"reason"`
			Message string `json:"message"`
		}
		json.Unmarshal(data, &st)
		if st.Reason == "" {
			st.Reason = http.StatusText(resp.StatusCode)
		}
		return &apiError{Code: resp.StatusCode, Reason: st.Reason, Message: st.Message}
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

func nsPath(ns, resource string) string {
	return "/api/v1/namespaces/" + url.PathEscape(ns) + "/" + resource
}

func (k *kubeClient) create(ctx context.Context, ns, resource string, obj, out any) error {
	return k.do(ctx, http.MethodPost, nsPath(ns, resource), nil, obj, out)
}

func (k *kubeClient) get(ctx context.Context, ns, resource, name string, out any) error {
	return k.do(ctx, http.MethodGet, nsPath(ns, resource)+"/"+url.PathEscape(name), nil, nil, out)
}

// delete removes an object; a missing object isn't an error.
func (k *kubeClient) delete(ctx context.Context, ns, resource, name string) error {
	body := map[string]any{"kind": "DeleteOptions", "apiVersion": "v1", "propagationPolicy": "Background"}
	err := k.do(ctx, http.MethodDelete, nsPath(ns, resource)+"/"+url.PathEscape(name), nil, body, nil)
	if isNotFound(err) {
		return nil
	}
	return err
}

// listNames returns the names of objects matching a label selector.
func (k *kubeClient) listNames(ctx context.Context, ns, resource, selector string) ([]string, error) {
	var list struct {
		Items []struct {
			Metadata objectMeta `json:"metadata"`
		} `json:"items"`
	}
	if err := k.do(ctx, http.MethodGet, nsPath(ns, resource), url.Values{"labelSelector": {selector}}, nil, &list); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(list.Items))
	for _, it := range list.Items {
		names = append(names, it.Metadata.Name)
	}
	return names, nil
}

type objectMeta struct {
	Name        string            `json:"name"`
	UID         string            `json:"uid,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

// podStatus is the part of a Pod the front reads.
type podStatus struct {
	Metadata objectMeta `json:"metadata"`
	Status   struct {
		Phase             string `json:"phase"`
		PodIP             string `json:"podIP"`
		Reason            string `json:"reason"`
		Message           string `json:"message"`
		ContainerStatuses []struct {
			Ready bool `json:"ready"`
			State struct {
				Waiting *struct {
					Reason  string `json:"reason"`
					Message string `json:"message"`
				} `json:"waiting"`
				Terminated *struct {
					Reason   string `json:"reason"`
					ExitCode int    `json:"exitCode"`
				} `json:"terminated"`
			} `json:"state"`
		} `json:"containerStatuses"`
	} `json:"status"`
}

// ready reports whether the pod can take connections.
func (p *podStatus) ready() bool {
	if p.Status.Phase != "Running" || p.Status.PodIP == "" || len(p.Status.ContainerStatuses) == 0 {
		return false
	}
	for _, c := range p.Status.ContainerStatuses {
		if !c.Ready {
			return false
		}
	}
	return true
}

// failure returns why the pod will never become ready, or "".
func (p *podStatus) failure() string {
	switch p.Status.Phase {
	case "Failed", "Succeeded":
		return strings.TrimSpace("pod " + strings.ToLower(p.Status.Phase) + " " + p.Status.Reason + " " + p.Status.Message)
	}
	for _, c := range p.Status.ContainerStatuses {
		if w := c.State.Waiting; w != nil {
			switch w.Reason {
			case "ErrImagePull", "ImagePullBackOff", "InvalidImageName", "CreateContainerConfigError", "CreateContainerError":
				return strings.TrimSpace(w.Reason + ": " + w.Message)
			}
		}
		if t := c.State.Terminated; t != nil {
			return fmt.Sprintf("terminal container exited (%s, code %d)", t.Reason, t.ExitCode)
		}
	}
	return ""
}
