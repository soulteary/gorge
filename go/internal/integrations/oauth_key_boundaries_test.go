package integrations

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"strings"
	"testing"
)

func TestOAuthSigningRejectsInvalidAndNonRSAKeys(t *testing.T) {
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		key, want string
	}{
		{"not PEM", "invalid OAuth signing key"},
		{string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("bad DER")})), "invalid OAuth signing key"},
		{encodeOAuthPKCS8(t, private), "OAuth key is not RSA"},
	} {
		target := Target{PrivateKey: test.key, ConsumerKey: "fixture"}
		header, err := oauthHeader(target, "fixture-token", http.MethodGet, "https://provider.example/api")
		if header != "" || err == nil || err.Error() != test.want {
			t.Fatalf("oauthHeader = %q, %v; want %q", header, err, test.want)
		}
	}
}

func TestOAuthPKCS8RSAWorksAndRejectsUnparseableURL(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	target := Target{PrivateKey: encodeOAuthPKCS8(t, key), ConsumerKey: "fixture"}
	if header, err := oauthHeader(target, "", http.MethodGet, "https://[broken"); header != "" || err == nil {
		t.Fatalf("malformed URL = %q, %v", header, err)
	}
	header, err := oauthHeader(target, "", http.MethodGet, "https://provider.example/api")
	if err != nil || !strings.Contains(header, "oauth_signature=") || strings.Contains(header, "oauth_token=") {
		t.Fatalf("header for tokenless signing = %q, %v", header, err)
	}
}

func encodeOAuthPKCS8(t *testing.T, key any) string {
	t.Helper()
	encoded, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: encoded}))
}
