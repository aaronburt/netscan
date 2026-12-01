package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/aaronburt/netscan/internal/updater"
)

const keyEnv = "NETSCAN_SIGNING_KEY"

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

func run(args []string, getenv func(string) string, out, errOut io.Writer) int {
	if len(args) == 0 {
		usage(errOut)
		return 2
	}
	var err error
	switch args[0] {
	case "keygen":
		err = keygen(out)
	case "sign":
		if len(args) != 2 {
			usage(errOut)
			return 2
		}
		err = sign(args[1], getenv(keyEnv), out, errOut)
	case "verify":
		if len(args) != 2 && len(args) != 3 {
			usage(errOut)
			return 2
		}
		sigPath := args[1] + updater.SignatureSuffix
		if len(args) == 3 {
			sigPath = args[2]
		}
		err = verify(args[1], sigPath, out)
	default:
		usage(errOut)
		return 2
	}
	if err != nil {
		fmt.Fprintln(errOut, "signtool:", err)
		return 1
	}
	return 0
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "usage:")
	fmt.Fprintln(w, "  signtool keygen              make a new release signing key")
	fmt.Fprintln(w, "  signtool sign FILE           write FILE.sig with the key in "+keyEnv)
	fmt.Fprintln(w, "  signtool verify FILE [SIG]   check FILE against the keys built into NetScan")
}

func keygen(out io.Writer) error {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "Public key (add to releaseKeys in internal/updater/signing.go):")
	fmt.Fprintln(out, "  "+base64.StdEncoding.EncodeToString(pub))
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Private key (save as the GitHub Actions secret "+keyEnv+" and keep a backup offline):")
	fmt.Fprintln(out, "  "+base64.StdEncoding.EncodeToString(priv.Seed()))
	return nil
}

func sign(path, key string, out, errOut io.Writer) error {
	trusted := updater.ReleaseKeys()
	if key == "" {
		if len(trusted) > 0 {
			return errors.New(keyEnv + " is empty, but NetScan only installs signed releases")
		}
		fmt.Fprintln(errOut, "signtool: "+keyEnv+" is not set and no release key is built in, so this release is not signed")
		return nil
	}
	priv, err := updater.ParsePrivateKey(key)
	if err != nil {
		return err
	}
	pub := base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))
	if len(trusted) > 0 && !slices.Contains(trusted, pub) {
		return fmt.Errorf("the key in %s (public key %s) is not one NetScan trusts", keyEnv, pub)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	sig := updater.Sign(priv, content)
	if err := updater.VerifySignature([]string{pub}, content, sig); err != nil {
		return err
	}
	if err := os.WriteFile(path+updater.SignatureSuffix, []byte(sig), 0644); err != nil {
		return err
	}
	if len(trusted) == 0 {
		fmt.Fprintln(errOut, "signtool: signed, but no release key is built into NetScan yet, so installs will not check it. Public key: "+pub)
	}
	fmt.Fprintln(out, "signed "+path)
	return nil
}

func verify(path, sigPath string, out io.Writer) error {
	trusted := updater.ReleaseKeys()
	if len(trusted) == 0 {
		return errors.New("no release key is built into NetScan")
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	sig, err := os.ReadFile(sigPath)
	if err != nil {
		return err
	}
	if err := updater.VerifySignature(trusted, content, string(sig)); err != nil {
		return err
	}
	fmt.Fprintln(out, "signature ok")
	return nil
}
