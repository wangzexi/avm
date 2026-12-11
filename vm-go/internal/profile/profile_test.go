package profile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadConfigFallsBackOnlyForTheDefaultName(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "gateway.json"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err := ReadConfig(filepath.Join(root, "singbox.json")); err != nil || string(data) != "old" {
		t.Fatalf("%q %v", data, err)
	}
	if _, err := ReadConfig(filepath.Join(root, "other.json")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
