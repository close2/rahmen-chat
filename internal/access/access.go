// Package access verifies the login that Cloudflare Access performs in front
// of the teacher pages. Cloudflare adds a signed token to every request; this
// package checks it, so the pages stay closed even if Access is misconfigured.
package access

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// Header carries the token.
const Header = "Cf-Access-Jwt-Assertion"

var ErrInvalid = errors.New("access: invalid login token")

const (
	refreshAfter = time.Hour        // look for new keys this often
	retryAfter   = 30 * time.Second // but never ask more often than this
	clockSkew    = time.Minute
)

type Verifier struct {
	issuer   string
	audience string
	client   *http.Client
	now      func() time.Time

	mu      sync.Mutex
	keys    map[string]*rsa.PublicKey
	fetched time.Time // last success
	tried   time.Time // last attempt
}

// New returns a verifier for a team domain such as "myteam.cloudflareaccess.com"
// and the audience tag of the Access application.
func New(teamDomain, audience string) *Verifier {
	return &Verifier{
		issuer:   "https://" + strings.TrimSuffix(strings.TrimPrefix(teamDomain, "https://"), "/"),
		audience: audience,
		client:   &http.Client{Timeout: 10 * time.Second},
		now:      time.Now,
	}
}

// Email returns the verified e-mail address of the person behind the request.
func (v *Verifier) Email(r *http.Request) (string, error) {
	return v.verify(r.Context(), r.Header.Get(Header))
}

func (v *Verifier) verify(ctx context.Context, token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", ErrInvalid
	}
	var head struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	// The algorithm is fixed; a token must not choose how it is checked.
	if decode(parts[0], &head) != nil || head.Alg != "RS256" {
		return "", ErrInvalid
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", ErrInvalid
	}
	key, err := v.key(ctx, head.Kid)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], signature) != nil {
		return "", ErrInvalid
	}
	var claims struct {
		Issuer    string   `json:"iss"`
		Audience  audience `json:"aud"`
		Expires   int64    `json:"exp"`
		NotBefore int64    `json:"nbf"`
		Email     string   `json:"email"`
	}
	if decode(parts[1], &claims) != nil {
		return "", ErrInvalid
	}
	now := v.now()
	if claims.Issuer != v.issuer || !slices.Contains(claims.Audience, v.audience) ||
		now.After(time.Unix(claims.Expires, 0).Add(clockSkew)) ||
		now.Before(time.Unix(claims.NotBefore, 0).Add(-clockSkew)) ||
		claims.Email == "" {
		return "", ErrInvalid
	}
	return claims.Email, nil
}

func (v *Verifier) key(ctx context.Context, id string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.now()
	known := v.keys[id]
	if known != nil && now.Sub(v.fetched) < refreshAfter {
		return known, nil
	}
	if now.Sub(v.tried) >= retryAfter {
		v.tried = now
		keys, err := v.fetch(ctx)
		if err == nil {
			v.keys, v.fetched = keys, now
		} else if known == nil {
			v.tried = time.Time{} // nothing usable: let the next request try again
			return nil, fmt.Errorf("access: fetching keys: %w", err)
		}
		known = v.keys[id]
	}
	if known == nil {
		return nil, ErrInvalid
	}
	return known, nil
}

func (v *Verifier) fetch(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	// Other requests wait for this one, so it must not end with its browser.
	ctx = context.WithoutCancel(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.issuer+"/cdn-cgi/access/certs", nil)
	if err != nil {
		return nil, err
	}
	res, err := v.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", res.StatusCode)
	}
	var set struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&set); err != nil {
		return nil, err
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		n, errN := base64.RawURLEncoding.DecodeString(k.N)
		e, errE := base64.RawURLEncoding.DecodeString(k.E)
		if k.Kty != "RSA" || errN != nil || errE != nil || len(e) > 4 {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	if len(keys) == 0 {
		return nil, errors.New("no usable keys")
	}
	return keys, nil
}

func decode(part string, v any) error {
	data, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// audience accepts a single string or a list, as the standard allows both.
type audience []string

func (a *audience) UnmarshalJSON(data []byte) error {
	var one string
	if json.Unmarshal(data, &one) == nil {
		*a = audience{one}
		return nil
	}
	return json.Unmarshal(data, (*[]string)(a))
}
