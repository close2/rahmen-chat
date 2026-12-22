package access

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

var b64 = base64.RawURLEncoding

func sign(t *testing.T, key *rsa.PrivateKey, head, claims map[string]any) string {
	t.Helper()
	h, _ := json.Marshal(head)
	c, _ := json.Marshal(claims)
	text := b64.EncodeToString(h) + "." + b64.EncodeToString(c)
	sum := sha256.Sum256([]byte(text))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return text + "." + b64.EncodeToString(sig)
}

func TestVerify(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	fetches, up := 0, true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches++
		if !up || r.URL.Path != "/cdn-cgi/access/certs" {
			w.WriteHeader(500)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kid": "k1", "kty": "RSA", "n": b64.EncodeToString(key.N.Bytes()), "e": b64.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	}))
	defer srv.Close()
	now := time.Now()
	v := New("team.example", "app")
	v.issuer = srv.URL
	v.now = func() time.Time { return now }

	head := map[string]any{"alg": "RS256", "kid": "k1"}
	claims := func(name string, value any) map[string]any {
		c := map[string]any{"iss": srv.URL, "aud": []string{"app"}, "email": "a@example.org", "exp": now.Add(time.Hour).Unix(), "nbf": now.Unix()}
		if name != "" {
			c[name] = value
		}
		return c
	}
	good := sign(t, key, head, claims("", nil))
	check := func(name, token string, ok bool) {
		t.Helper()
		email, err := v.verify(t.Context(), token)
		if ok && (err != nil || email != "a@example.org") {
			t.Errorf("%s: %q, %v", name, email, err)
		}
		if !ok && (err == nil || email != "") {
			t.Errorf("%s: accepted", name)
		}
	}
	check("good", good, true)
	check("audience as string", sign(t, key, head, claims("aud", "app")), true)
	check("empty", "", false)
	check("other audience", sign(t, key, head, claims("aud", []string{"x"})), false)
	check("other issuer", sign(t, key, head, claims("iss", "https://evil.example")), false)
	check("expired", sign(t, key, head, claims("exp", now.Add(-time.Hour).Unix())), false)
	check("not yet valid", sign(t, key, head, claims("nbf", now.Add(time.Hour).Unix())), false)
	check("no e-mail", sign(t, key, head, claims("email", "")), false)
	check("wrong key", sign(t, other, head, claims("", nil)), false)
	check("alg none", sign(t, key, map[string]any{"alg": "none", "kid": "k1"}, claims("", nil)), false)
	check("alg HS256", sign(t, key, map[string]any{"alg": "HS256", "kid": "k1"}, claims("", nil)), false)
	check("unknown key", sign(t, key, map[string]any{"alg": "RS256", "kid": "k2"}, claims("", nil)), false)
	check("changed claims", good[:len(good)/2]+"A"+good[len(good)/2+1:], false)
	if fetches != 1 {
		t.Errorf("keys fetched %d times", fetches)
	}

	// Cloudflare being briefly unreachable must not lock anyone out.
	up = false
	now = now.Add(2 * refreshAfter)
	check("known key while Cloudflare is down", sign(t, key, head, claims("", nil)), true)
	if _, err := New(srv.Listener.Addr().String(), "app").verify(t.Context(), good); err == nil || errors.Is(err, ErrInvalid) {
		t.Errorf("no keys at all should be reported as a failure, got %v", err)
	}
}
