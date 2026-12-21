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
	"syscall"
	"testing"
	"time"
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

func release(t *testing.T, change func(files map[string][]byte)) (Source, string) {
	return releaseVersion(t, "1.2.0", change)
}

func releaseVersion(t *testing.T, version string, change func(files map[string][]byte)) (Source, string) {
	t.Helper()
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	f, err := w.Create("avm.app/Contents/Resources/version")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte(version)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(archive.Bytes())
	manifest, _ := json.Marshal(Manifest{Version: version, SHA256: hex.EncodeToString(sum[:])})
	files := map[string][]byte{
		"/latest/download/update.json":       manifest,
		"/latest/download/update.json.sig":   []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(private, manifest))),
		"/download/v" + version + "/avm.zip": archive.Bytes(),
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
	if err := os.MkdirAll(filepath.Join(bundle, "Contents", "Resources"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, "Contents", "Resources", "version"), []byte("1.1.0"), 0600); err != nil {
		t.Fatal(err)
	}
	return Source{Releases: "http://release.test", Key: public, Client: client, Verify: func(string) error { return nil }}, bundle
}

func TestInstall(t *testing.T) {
	source, bundle := release(t, nil)
	m, err := source.Latest(context.Background())
	if err != nil || m.Version != "1.2.0" {
		t.Fatalf("Latest = %+v, %v", m, err)
	}
	if got, err := source.install(context.Background(), m, bundle); got != m.Version || err != nil {
		t.Fatalf("install = %q, %v", got, err)
	}
	if got := Installed(bundle); got != "1.2.0" {
		t.Fatalf("installed %q", got)
	}
}

func TestUpdateOnlyMovesForward(t *testing.T) {
	source, bundle := release(t, nil)
	resources := filepath.Join(bundle, "Contents", "Resources")
	for _, have := range []string{"1.2.0", "2.0.0"} {
		if err := os.WriteFile(filepath.Join(resources, "version"), []byte(have+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := source.Update(context.Background(), bundle); got != "" || err != nil {
			t.Fatalf("with %s installed: Update = %q, %v", have, got, err)
		}
	}
	if err := os.WriteFile(filepath.Join(resources, "version"), []byte("1.1.0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := source.Update(context.Background(), bundle); got != "1.2.0" || err != nil {
		t.Fatalf("Update = %q, %v", got, err)
	}
}

func TestConcurrentUpdatesOnlyMoveForward(t *testing.T) {
	older, bundle := release(t, nil)
	newer, _ := releaseVersion(t, "1.3.0", nil)
	path := filepath.Join(bundle, "Contents", "Resources", "version")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	type result struct {
		version string
		err     error
	}
	done := make(chan result, 1)
	go func() {
		version, err := older.Update(ctx, bundle)
		done <- result{version, err}
	}()

	// 用管道固定旧更新读到的版本，让新更新能在它拿锁前完成。
	var writer *os.File
	for {
		var err error
		writer, err = os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.ENXIO) || ctx.Err() != nil {
			t.Fatalf("waiting for the older update to read its version: %v", err)
		}
		time.Sleep(time.Millisecond)
	}
	defer writer.Close()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("1.1.0"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := newer.Update(ctx, bundle); got != "1.3.0" || err != nil {
		t.Fatalf("newer Update = %q, %v", got, err)
	}
	if _, err := writer.WriteString("1.1.0"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-done:
		if got.version != "" || got.err != nil {
			t.Errorf("older Update = %q, %v", got.version, got.err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if got := Installed(bundle); got != "1.3.0" {
		t.Errorf("installed version = %q, want 1.3.0", got)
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
			if _, err := source.install(context.Background(), m, bundle); err == nil {
				t.Fatal("installed it")
			}
			if got := Installed(bundle); got != "1.1.0" {
				t.Fatalf("application now holds %q", got)
			}
		})
	}
}

func TestPendingIsInstalledButNotRunning(t *testing.T) {
	_, bundle := release(t, nil)
	running := version
	t.Cleanup(func() { version = running })
	for _, c := range []struct{ running, installed, want string }{
		{"1.0.0", "1.1.0", "1.1.0"}, // 已更新，进程还是旧的
		{"1.1.0", "1.1.0", ""},      // 正在运行的就是已安装的
		{"1.2.0", "1.1.0", ""},      // 磁盘上更旧时不提示
	} {
		version = c.running
		if err := os.WriteFile(filepath.Join(bundle, "Contents", "Resources", "version"), []byte(c.installed), 0600); err != nil {
			t.Fatal(err)
		}
		if got := Pending(bundle); got != c.want {
			t.Errorf("running %s, installed %s: Pending = %q, want %q", c.running, c.installed, got, c.want)
		}
	}
}
