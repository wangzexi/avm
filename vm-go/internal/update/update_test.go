package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		candidate, current string
		want               bool
	}{
		{"1.0.1", "1.0.0", true},
		{"1.10.0", "1.9.9", true},
		{"1.0.0", "1.0.0", false},
		{"0.9.0", "1.0.0", false},
		{"2.0", "1.0.0", false},
		{"../evil", "1.0.0", false},
	} {
		if got := Newer(c.candidate, c.current); got != c.want {
			t.Errorf("Newer(%q, %q) = %v", c.candidate, c.current, got)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// release serves a signed release whose app holds one file saying "new".
func release(t *testing.T, change func(files map[string][]byte)) (Source, string) {
	return releaseNamed(t, "avm.app", change)
}

func releaseNamed(t *testing.T, name string, change func(files map[string][]byte)) (Source, string) {
	t.Helper()
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	f, err := w.Create(name + "/Contents/version")
	if err != nil {
		t.Fatal(err)
	}
	f.Write([]byte("new"))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(archive.Bytes())
	manifest, _ := json.Marshal(Manifest{Version: "1.2.0", SHA256: hex.EncodeToString(sum[:])})
	files := map[string][]byte{
		"/latest/download/update.json":     manifest,
		"/latest/download/update.json.sig": []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(private, manifest))),
		"/download/v1.2.0/avm.zip":         archive.Bytes(),
	}
	if change != nil {
		change(files)
	}
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		data, ok := files[r.URL.Path]
		status := http.StatusOK
		if !ok {
			status = http.StatusNotFound
		}
		return &http.Response{StatusCode: status, Status: http.StatusText(status), Body: io.NopCloser(bytes.NewReader(data)), Header: make(http.Header)}, nil
	})}
	bundle := filepath.Join(t.TempDir(), "avm.app")
	if err := os.MkdirAll(filepath.Join(bundle, "Contents"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, "Contents", "version"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	return Source{Releases: "http://release.test", Key: public, Client: client, Verify: func(string) error { return nil }}, bundle
}

func installed(t *testing.T, bundle string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(bundle, "Contents", "version"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestInstall(t *testing.T) {
	source, bundle := release(t, nil)
	m, err := source.Latest(context.Background())
	if err != nil || m.Version != "1.2.0" {
		t.Fatalf("Latest = %+v, %v", m, err)
	}
	if err := source.Install(context.Background(), m, bundle); err != nil {
		t.Fatal(err)
	}
	if got := installed(t, bundle); got != "new" {
		t.Fatalf("installed %q", got)
	}
}

func TestUpdateOnlyMovesForward(t *testing.T) {
	source, bundle := release(t, nil)
	resources := filepath.Join(bundle, "Contents", "Resources")
	if err := os.MkdirAll(resources, 0700); err != nil {
		t.Fatal(err)
	}
	for _, have := range []string{"1.2.0", "2.0.0"} {
		if err := os.WriteFile(filepath.Join(resources, "version"), []byte(have+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := source.Update(context.Background(), bundle); got != "" || err != nil {
			t.Fatalf("with %s installed: Update = %q, %v", have, got, err)
		}
	}
	os.WriteFile(filepath.Join(resources, "version"), []byte("1.1.0\n"), 0600)
	if got, err := source.Update(context.Background(), bundle); got != "1.2.0" || err != nil {
		t.Fatalf("Update = %q, %v", got, err)
	}
}

func TestRefusesForgedManifest(t *testing.T) {
	source, _ := release(t, func(files map[string][]byte) {
		files["/latest/download/update.json"] = []byte(`{"version":"9.0.0","sha256":""}`)
	})
	if _, err := source.Latest(context.Background()); err == nil {
		t.Fatal("accepted a manifest with a wrong signature")
	}
}

func TestKeepsOldApplicationWhenReleaseIsBad(t *testing.T) {
	for name, damage := range map[string]func(*Source, map[string][]byte){
		"replaced archive": func(_ *Source, files map[string][]byte) { files["/download/v1.2.0/avm.zip"] = []byte("other") },
		"bad code signature": func(s *Source, _ map[string][]byte) {
			s.Verify = func(string) error { return errors.New("unsigned") }
		},
	} {
		t.Run(name, func(t *testing.T) {
			var served map[string][]byte
			source, bundle := release(t, func(files map[string][]byte) { served = files })
			m, err := source.Latest(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			damage(&source, served)
			if err := source.Install(context.Background(), m, bundle); err == nil {
				t.Fatal("installed it")
			}
			if got := installed(t, bundle); got != "old" {
				t.Fatalf("application now holds %q", got)
			}
		})
	}
}
