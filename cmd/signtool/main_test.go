package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestKeygenSignVerify(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"keygen"}, env(nil), &out, &errOut); code != 0 {
		t.Fatalf("keygen exit %d: %s", code, errOut.String())
	}
	lines := strings.Split(out.String(), "\n")
	pub := strings.TrimSpace(lines[1])
	priv := strings.TrimSpace(lines[4])
	if pub == "" || priv == "" {
		t.Fatalf("keygen output not as expected:\n%s", out.String())
	}

	file := filepath.Join(t.TempDir(), "checksums.txt")
	if err := os.WriteFile(file, []byte("abc  netscan.exe\n"), 0644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"sign", file}, env(map[string]string{keyEnv: priv}), &out, &errOut); code != 0 {
		t.Fatalf("sign exit %d: %s", code, errOut.String())
	}
	if _, err := os.Stat(file + ".sig"); err != nil {
		t.Fatal("no signature written")
	}
	if !strings.Contains(errOut.String(), pub) {
		t.Fatalf("with no key built in, sign should print the public key to add: %s", errOut.String())
	}
}

func TestSignWithoutKeyAndNoBuiltInKeysWarns(t *testing.T) {
	file := filepath.Join(t.TempDir(), "checksums.txt")
	_ = os.WriteFile(file, []byte("x"), 0644)
	var out, errOut bytes.Buffer
	if code := run([]string{"sign", file}, env(nil), &out, &errOut); code != 0 {
		t.Fatalf("want a warning, not a failure, got %d", code)
	}
	if _, err := os.Stat(file + ".sig"); err == nil {
		t.Fatal("nothing should be signed without a key")
	}
}

func TestUsage(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(nil, env(nil), &out, &errOut); code != 2 {
		t.Fatalf("want 2, got %d", code)
	}
	if code := run([]string{"verify"}, env(nil), &out, &errOut); code != 2 {
		t.Fatalf("want 2, got %d", code)
	}
}
