package updater

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

const SignatureSuffix = ".sig"

var releaseKeys = []string{}

var ErrUnsigned = errors.New("release is not signed")

func SigningRequired() bool { return len(releaseKeys) > 0 }

func ReleaseKeys() []string { return append([]string(nil), releaseKeys...) }

func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return nil, fmt.Errorf("public key is not base64: %w", err)
	}
	if len(raw) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("public key has %d bytes, want %d", len(raw), ed25519.PublicKeySize)
	}
	return ed25519.PublicKey(raw), nil
}

func ParsePrivateKey(s string) (ed25519.PrivateKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return nil, fmt.Errorf("private key is not base64: %w", err)
	}
	switch len(raw) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(raw), nil
	}
	return nil, fmt.Errorf("private key has %d bytes, want %d", len(raw), ed25519.SeedSize)
}

func Sign(priv ed25519.PrivateKey, content []byte) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, content)) + "\n"
}

func VerifySignature(keys []string, content []byte, sig string) error {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sig))
	if err != nil || len(raw) != ed25519.SignatureSize {
		return errors.New("signature is malformed")
	}
	for _, k := range keys {
		pub, err := ParsePublicKey(k)
		if err != nil {
			continue
		}
		if ed25519.Verify(pub, content, raw) {
			return nil
		}
	}
	return errors.New("signature does not match any trusted NetScan release key")
}

func FindSignatureAsset(assets []ReleaseAsset, checksumName string) (ReleaseAsset, bool) {
	want := strings.ToLower(checksumName + SignatureSuffix)
	for _, a := range assets {
		if strings.ToLower(a.Name) == want {
			return a, true
		}
	}
	return ReleaseAsset{}, false
}
