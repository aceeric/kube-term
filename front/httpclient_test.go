package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeCAFile(t *testing.T, cert *x509.Certificate) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ca.crt")
	data := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The whole login works against an issuer served over HTTPS by a private CA,
// once OIDC_CA_FILE names that CA.
func TestOIDCLoginOverTLS(t *testing.T) {
	h := newHarness(t, "oidc", map[string]string{"test:tls": "true"})
	if !strings.HasPrefix(h.cfg.Issuer, "https://") || h.cfg.CAFile == "" {
		t.Fatalf("harness not using TLS: issuer %s, CA file %q", h.cfg.Issuer, h.cfg.CAFile)
	}
	cb := h.login()
	if cb.StatusCode != 302 || cb.Header.Get("Location") != "/terminal/" {
		t.Fatalf("callback: %d %s %s", cb.StatusCode, cb.Header.Get("Location"), body(cb))
	}
}

// Without the CA, the issuer's certificate is refused: no fallback to
// skipping verification.
func TestIssuerCertificateVerified(t *testing.T) {
	idp := newFakeIdPOpt(t, true)
	envs := map[string]string{
		"KUBE_TERM_AUTH": "oidc", "OIDC_ISSUER_URL": idp.issuer,
		"OIDC_CLIENT_ID": "kube-term", "OIDC_REDIRECT_URL": "https://dtk.io/terminal/oauth2/callback",
		"OIDC_REQUIRED_GROUP": "g",
	}
	cfg, err := loadConfig(func(k string) (string, bool) { v, ok := envs[k]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	client, err := newHTTPClient("")
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewProvider(cfg, client).Metadata(t.Context())
	if err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("untrusted issuer certificate accepted: %v", err)
	}

	// Nor does trusting an unrelated CA.
	client, err = newHTTPClient(writeCAFile(t, selfSignedCA(t)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = NewProvider(cfg, client).Metadata(t.Context()); err == nil {
		t.Fatal("issuer certificate accepted with an unrelated CA")
	}
}

func TestCAFileErrors(t *testing.T) {
	if _, err := newHTTPClient(filepath.Join(t.TempDir(), "missing.crt")); err == nil || !strings.Contains(err.Error(), "OIDC_CA_FILE") {
		t.Fatalf("missing file: %v", err)
	}
	junk := filepath.Join(t.TempDir(), "junk.crt")
	os.WriteFile(junk, []byte("not a certificate"), 0o600)
	if _, err := newHTTPClient(junk); err == nil || !strings.Contains(err.Error(), "no PEM certificates") {
		t.Fatalf("junk file: %v", err)
	}
}

func selfSignedCA(t *testing.T) *x509.Certificate {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "unrelated CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return cert
}
