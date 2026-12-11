// Command sign-update makes the files that let installed copies accept a release.
//
//	sign-update keygen                 print a new key pair
//	sign-update <version> <AVM.zip>    write update.json and its signature next to the archive
//
// Signing reads the private key from AVM_UPDATE_PRIVATE_KEY.
package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"local.avm/vm/internal/update"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "sign-update:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	switch {
	case len(args) == 1 && args[0] == "keygen":
		public, private, err := ed25519.GenerateKey(nil)
		if err != nil {
			return err
		}
		fmt.Println("AVM_UPDATE_KEY (repository variable):", base64.StdEncoding.EncodeToString(public))
		fmt.Println("AVM_UPDATE_PRIVATE_KEY (repository secret):", base64.StdEncoding.EncodeToString(private.Seed()))
		return nil
	case len(args) == 2:
		return sign(args[0], args[1], os.Getenv("AVM_UPDATE_PRIVATE_KEY"))
	}
	return errors.New("usage: sign-update keygen | sign-update <version> <AVM.zip>")
}

func sign(version, archive, encoded string) error {
	seed, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("AVM_UPDATE_PRIVATE_KEY is missing or not a key")
	}
	if !update.Newer(version, "0.0.0") {
		return fmt.Errorf("version %q is not of the form 1.2.3", version)
	}
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return err
	}
	manifest, err := json.Marshal(update.Manifest{Version: version, SHA256: hex.EncodeToString(hash.Sum(nil))})
	if err != nil {
		return err
	}
	signature := ed25519.Sign(ed25519.NewKeyFromSeed(seed), manifest)
	path := filepath.Join(filepath.Dir(archive), update.ManifestName)
	if err := os.WriteFile(path, manifest, 0644); err != nil {
		return err
	}
	return os.WriteFile(path+update.SignatureExt, []byte(base64.StdEncoding.EncodeToString(signature)+"\n"), 0644)
}
