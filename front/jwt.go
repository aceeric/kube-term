package main

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	_ "crypto/sha256" // registers SHA-256 for crypto.SHA256.New
	_ "crypto/sha512" // registers SHA-384/512
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

// Minimal JWS (compact serialization) verification for OIDC ID tokens.
// Only asymmetric algorithms are accepted; "none" and HMAC algorithms are
// rejected outright, whatever the token's header says.

type jwsHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

type jwkSet struct {
	Keys []jwk `json:"keys"`
}

// publicKey is a parsed signing key from the issuer's JWKS.
type publicKey struct {
	kid string
	key crypto.PublicKey
}

var b64 = base64.RawURLEncoding

func decodeSegment(s string) ([]byte, error) {
	// Some issuers pad; RawURLEncoding doesn't accept padding.
	return b64.DecodeString(strings.TrimRight(s, "="))
}

// parseJWKS converts a JWKS document into public keys, skipping keys that
// aren't for signatures or that use unsupported types or weak sizes.
func parseJWKS(body []byte) ([]publicKey, error) {
	var set jwkSet
	if err := json.Unmarshal(body, &set); err != nil {
		return nil, fmt.Errorf("jwks: %w", err)
	}
	var keys []publicKey
	for _, k := range set.Keys {
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		switch k.Kty {
		case "RSA":
			nb, err1 := decodeSegment(k.N)
			eb, err2 := decodeSegment(k.E)
			if err1 != nil || err2 != nil || len(eb) == 0 || len(eb) > 8 {
				continue
			}
			n := new(big.Int).SetBytes(nb)
			if n.BitLen() < 2048 {
				continue
			}
			e := new(big.Int).SetBytes(eb)
			if !e.IsInt64() || e.Int64() < 3 || e.Int64() > 1<<31-1 {
				continue
			}
			keys = append(keys, publicKey{kid: k.Kid, key: &rsa.PublicKey{N: n, E: int(e.Int64())}})
		case "EC":
			var curve elliptic.Curve
			switch k.Crv {
			case "P-256":
				curve = elliptic.P256()
			case "P-384":
				curve = elliptic.P384()
			default:
				continue
			}
			xb, err1 := decodeSegment(k.X)
			yb, err2 := decodeSegment(k.Y)
			if err1 != nil || err2 != nil {
				continue
			}
			pub := &ecdsa.PublicKey{Curve: curve, X: new(big.Int).SetBytes(xb), Y: new(big.Int).SetBytes(yb)}
			if !curve.IsOnCurve(pub.X, pub.Y) {
				continue
			}
			keys = append(keys, publicKey{kid: k.Kid, key: pub})
		}
	}
	return keys, nil
}

var errUnknownKey = errors.New("no matching signing key")

// verifyJWS checks a compact JWS's signature with one of keys and returns its
// payload. errUnknownKey means the key id wasn't found (the caller may
// refresh the JWKS and retry).
func verifyJWS(token string, keys []publicKey) ([]byte, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("token is not a compact JWS")
	}
	hb, err := decodeSegment(parts[0])
	if err != nil {
		return nil, fmt.Errorf("token header: %w", err)
	}
	var h jwsHeader
	if err := json.Unmarshal(hb, &h); err != nil {
		return nil, fmt.Errorf("token header: %w", err)
	}
	hash, isEC, ecSize, err := algParams(h.Alg)
	if err != nil {
		return nil, err
	}
	sig, err := decodeSegment(parts[2])
	if err != nil {
		return nil, fmt.Errorf("token signature: %w", err)
	}
	signed := []byte(parts[0] + "." + parts[1])
	hasher := hash.New()
	hasher.Write(signed)
	digest := hasher.Sum(nil)

	matched := false
	for _, k := range keys {
		if h.Kid != "" && k.kid != h.Kid {
			continue
		}
		switch pub := k.key.(type) {
		case *rsa.PublicKey:
			if isEC {
				continue
			}
			matched = true
			if rsa.VerifyPKCS1v15(pub, hash, digest, sig) == nil {
				return decodeSegment(parts[1])
			}
		case *ecdsa.PublicKey:
			if !isEC || (pub.Curve.Params().BitSize+7)/8 != ecSize {
				continue
			}
			matched = true
			if len(sig) == 2*ecSize {
				r := new(big.Int).SetBytes(sig[:ecSize])
				s := new(big.Int).SetBytes(sig[ecSize:])
				if ecdsa.Verify(pub, digest, r, s) {
					return decodeSegment(parts[1])
				}
			}
		}
	}
	if !matched {
		return nil, errUnknownKey
	}
	return nil, errors.New("token signature is invalid")
}

// algParams maps a JWS alg to its hash and, for ECDSA, the coordinate size.
func algParams(alg string) (hash crypto.Hash, isEC bool, ecSize int, err error) {
	switch alg {
	case "RS256":
		return crypto.SHA256, false, 0, nil
	case "RS384":
		return crypto.SHA384, false, 0, nil
	case "RS512":
		return crypto.SHA512, false, 0, nil
	case "ES256":
		return crypto.SHA256, true, 32, nil
	case "ES384":
		return crypto.SHA384, true, 48, nil
	}
	return 0, false, 0, fmt.Errorf("token alg %q is not allowed", alg)
}

// claims is an ID token's payload, decoded with numbers kept exact.
type claims map[string]any

func parseClaims(payload []byte) (claims, error) {
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.UseNumber()
	var c claims
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("token claims: %w", err)
	}
	return c, nil
}

func (c claims) str(name string) (string, bool) {
	v, ok := c[name].(string)
	return v, ok
}

// unix returns a NumericDate claim in whole seconds.
func (c claims) unix(name string) (int64, bool) {
	n, ok := c[name].(json.Number)
	if !ok {
		return 0, false
	}
	if i, err := n.Int64(); err == nil {
		return i, true
	}
	f, err := n.Float64()
	if err != nil {
		return 0, false
	}
	return int64(f), true
}

// strings returns a claim that may be a single string or a list of strings.
func (c claims) strings(name string) []string {
	switch v := c[name].(type) {
	case string:
		return []string{v}
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}
