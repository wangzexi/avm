package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"local.avm/vm/internal/update"
)

// What this tool writes is what installed copies accept.
func TestSignedReleaseIsAccepted(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	archive := filepath.Join(dir, update.Archive)
	if err := os.WriteFile(archive, []byte("archive"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := sign("1.0.0", archive, base64.StdEncoding.EncodeToString(private.Seed())); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.StripPrefix("/latest/download/", http.FileServer(http.Dir(dir))))
	defer server.Close()
	m, err := update.Source{Releases: server.URL, Key: public, Client: server.Client()}.Latest(context.Background())
	if err != nil || m.Version != "1.0.0" {
		t.Fatalf("Latest = %+v, %v", m, err)
	}
}
