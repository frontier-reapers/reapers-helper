package updater

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"testing"
)

var testReleasePub, testReleasePriv = func() (ed25519.PublicKey, ed25519.PrivateKey) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	return pub, priv
}()

func signSums(sums []byte) []byte { return ed25519.Sign(testReleasePriv, sums) }

func TestEmbeddedReleaseKeyIsWellFormed(t *testing.T) {
	if k := embeddedReleasePublicKey(); len(k) != ed25519.PublicKeySize {
		t.Fatalf("embedded release public key invalid: %d bytes", len(k))
	}
}

func TestFetchChecksumRejectsUnverifiedReleases(t *testing.T) {
	sums := []byte("0000000000000000000000000000000000000000000000000000000000000000  release-assets/app\n")
	_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	tampered := append([]byte(nil), sums...)
	tampered[0] = '1'

	cases := map[string]struct {
		sums, sig []byte
		pub       ed25519.PublicKey
		wantOK    bool
	}{
		"valid signature":     {sums, signSums(sums), testReleasePub, true},
		"signature by other":  {sums, ed25519.Sign(otherPriv, sums), testReleasePub, false},
		"tampered checksums":  {tampered, signSums(sums), testReleasePub, false},
		"truncated signature": {sums, signSums(sums)[:10], testReleasePub, false},
		"no trusted key":      {sums, signSums(sums), nil, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/sums" {
					_, _ = w.Write(tc.sums)
					return
				}
				_, _ = w.Write(tc.sig)
			}))
			defer srv.Close()
			_, err := fetchChecksum(context.Background(), srv.Client(), srv.URL+"/sums", srv.URL+"/sig", "app", tc.pub, "v0.1.0", true)
			if (err == nil) != tc.wantOK {
				t.Fatalf("err = %v, wantOK = %v", err, tc.wantOK)
			}
		})
	}
}
