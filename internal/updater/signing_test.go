package updater

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
)

func newKey(t *testing.T) (string, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(pub), priv
}

func trust(t *testing.T, keys ...string) {
	t.Helper()
	old := releaseKeys
	releaseKeys = keys
	t.Cleanup(func() { releaseKeys = old })
}

func assetName() string {
	if runtime.GOOS == "linux" {
		return "netscan-linux-" + runtime.GOARCH + ".tar.gz"
	}
	return "netscan-windows-amd64.zip"
}

func releaseServer(t *testing.T, sums string, sig *string) string {
	t.Helper()
	var base string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/checksums.txt":
			_, _ = w.Write([]byte(sums))
		case "/checksums.txt.sig":
			if sig == nil {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(*sig))
		default:
			assets := []ReleaseAsset{
				{Name: assetName(), DownloadURL: base + "/asset", Size: 10},
				{Name: "checksums.txt", DownloadURL: base + "/checksums.txt"},
			}
			if sig != nil {
				assets = append(assets, ReleaseAsset{Name: "checksums.txt.sig", DownloadURL: base + "/checksums.txt.sig"})
			}
			_ = json.NewEncoder(w).Encode(Release{TagName: "v9.9", Assets: assets})
		}
	}))
	t.Cleanup(ts.Close)
	base = ts.URL
	return ts.URL + "/release"
}

const hash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func sums() string { return hash + "  " + assetName() + "\n" }

func TestSignedReleaseVerifies(t *testing.T) {
	pub, priv := newKey(t)
	trust(t, pub)
	sig := Sign(priv, []byte(sums()))
	rel, err := FetchLatestRelease(context.Background(), nil, releaseServer(t, sums(), &sig))
	if err != nil {
		t.Fatal(err)
	}
	if !rel.Signed || rel.VerifyError != "" || rel.ExpectedHash != hash {
		t.Fatalf("want a signed release with its hash, got %+v", rel)
	}
}

func TestUnsignedReleaseRefusedWhenKeysBuiltIn(t *testing.T) {
	pub, _ := newKey(t)
	trust(t, pub)
	rel, err := FetchLatestRelease(context.Background(), nil, releaseServer(t, sums(), nil))
	if err != nil {
		t.Fatal(err)
	}
	if rel.ExpectedHash != "" || !strings.Contains(rel.VerifyError, "not signed") {
		t.Fatalf("want no hash and an unsigned error, got %+v", rel)
	}
}

func TestWrongKeyOrTamperedChecksumsRefused(t *testing.T) {
	pub, _ := newKey(t)
	_, other := newKey(t)
	trust(t, pub)
	sig := Sign(other, []byte(sums()))
	rel, _ := FetchLatestRelease(context.Background(), nil, releaseServer(t, sums(), &sig))
	if rel.ExpectedHash != "" || rel.VerifyError == "" {
		t.Fatalf("a signature by an unknown key was accepted: %+v", rel)
	}

	_, priv := newKey(t)
	pub2 := base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))
	trust(t, pub2)
	good := Sign(priv, []byte(sums()))
	tampered := strings.Replace(sums(), "0123", "ffff", 1)
	rel, _ = FetchLatestRelease(context.Background(), nil, releaseServer(t, tampered, &good))
	if rel.ExpectedHash != "" || rel.VerifyError == "" {
		t.Fatalf("a tampered checksums file was accepted: %+v", rel)
	}
}

func TestNoKeysKeepsChecksumOnlyBehaviour(t *testing.T) {
	trust(t)
	rel, err := FetchLatestRelease(context.Background(), nil, releaseServer(t, sums(), nil))
	if err != nil {
		t.Fatal(err)
	}
	if rel.ExpectedHash != hash || rel.VerifyError != "" || rel.Signed {
		t.Fatalf("without built-in keys the checksum should still be used: %+v", rel)
	}
}

func TestSecondKeyIsTrustedForRotation(t *testing.T) {
	oldPub, _ := newKey(t)
	newPub, newPriv := newKey(t)
	trust(t, oldPub, newPub)
	if err := VerifySignature(releaseKeys, []byte("x"), Sign(newPriv, []byte("x"))); err != nil {
		t.Fatal(err)
	}
}

func TestParseKeys(t *testing.T) {
	if _, err := ParsePublicKey("not base64!"); err == nil {
		t.Fatal("bad public key accepted")
	}
	if _, err := ParsePublicKey(base64.StdEncoding.EncodeToString([]byte("short"))); err == nil {
		t.Fatal("short public key accepted")
	}
	_, priv := newKey(t)
	for _, enc := range []string{base64.StdEncoding.EncodeToString(priv.Seed()), base64.StdEncoding.EncodeToString(priv)} {
		got, err := ParsePrivateKey(enc)
		if err != nil || !got.Equal(priv) {
			t.Fatalf("private key round trip failed: %v", err)
		}
	}
	if _, err := ParsePrivateKey(base64.StdEncoding.EncodeToString([]byte("short"))); err == nil {
		t.Fatal("short private key accepted")
	}
	if err := VerifySignature([]string{"junk"}, []byte("x"), "!!"); err == nil {
		t.Fatal("malformed signature accepted")
	}
}

func TestManagerApplyRefusesUnverifiedRelease(t *testing.T) {
	m := NewManager("x/y", "0.1", nil)
	m.state = StateAvailable
	m.canApply = true
	m.latestRelease = &Release{Version: "9.9", AssetURL: "https://example.invalid/a", VerifyError: "release is not signed"}
	err := m.Apply(context.Background())
	if err == nil || !strings.Contains(err.Error(), "not signed") {
		t.Fatalf("want a refusal naming the reason, got %v", err)
	}
	if m.Status().State == StateDownloading {
		t.Fatal("a refused update must not start downloading")
	}
}
