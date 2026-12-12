package profile

import (
	"os"
	"path/filepath"
	"testing"
)

type switches struct {
	Clipboard bool `json:"clipboard"`
}

type folders struct {
	Folders []string `json:"folders"`
}

func TestSettingsKeepWhatAnotherWriterSaved(t *testing.T) {
	root := t.TempDir()
	if err := SaveSettings(root, folders{[]string{"/a"}}); err != nil {
		t.Fatal(err)
	}
	if err := SaveSettings(root, switches{Clipboard: true}); err != nil {
		t.Fatal(err)
	}
	var f folders
	var s switches
	if LoadSettings(root, &f) != nil || LoadSettings(root, &s) != nil || len(f.Folders) != 1 || !s.Clipboard {
		t.Fatalf("%+v %+v", f, s)
	}
}

func TestSettingsReplaceAnUnreadableFile(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, SettingsName), []byte("null nonsense"), 0600); err != nil {
		t.Fatal(err)
	}
	var s switches
	if LoadSettings(root, &s) == nil {
		t.Fatal("read nonsense")
	}
	if err := SaveSettings(root, switches{Clipboard: true}); err != nil {
		t.Fatal(err)
	}
	if err := LoadSettings(root, &s); err != nil || !s.Clipboard {
		t.Fatalf("%+v, %v", s, err)
	}
}
