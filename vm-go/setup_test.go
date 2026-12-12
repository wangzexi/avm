//go:build darwin && arm64

package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInstallationSpaceBudget(t *testing.T) {
	if newDiskGiB != 50 {
		t.Errorf("default virtual disk = %d GiB, want 50 GiB", newDiskGiB)
	}
	for _, tc := range []struct {
		needsDownload bool
		wantBytes     int64
	}{
		{false, 30_000_000_000},
		{true, 50_000_000_000},
	} {
		if got := installationSpaceBytes(tc.needsDownload); got != tc.wantBytes {
			t.Errorf("needsDownload=%v: space budget = %d bytes, want %d", tc.needsDownload, got, tc.wantBytes)
		}
	}
}

func TestDownloadCarriesOn(t *testing.T) {
	content := bytes.Repeat([]byte("macos"), 100_000)
	var asked []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Header.Get("Range"))
		http.ServeContent(w, r, "image", time.Time{}, bytes.NewReader(content))
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "image.partial")
	if err := os.WriteFile(path, content[:1234], 0600); err != nil {
		t.Fatal(err)
	}
	var received, total int64
	err := download(context.Background(), server.Client(), server.URL, path, func(r, n int64) { received, total = r, n })
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("file differs (%d bytes), %v", len(got), err)
	}
	if len(asked) != 1 || asked[0] != "bytes=1234-" || received != total || total != int64(len(content)) {
		t.Fatalf("asked %q, progress %d/%d", asked, received, total)
	}
}

// A server that ignores the range sends the whole file, which must replace the
// partial one rather than follow it.
func TestDownloadStartsOverWithoutRanges(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("whole"))
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "image.partial")
	os.WriteFile(path, []byte("leftover from before"), 0600)
	if err := download(context.Background(), server.Client(), server.URL, path, func(int64, int64) {}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "whole" {
		t.Fatalf("file holds %q", got)
	}
}

func TestInstallersGoToDownloads(t *testing.T) {
	got, err := installerPath("/Users/a", "https://updates.cdn-apple.com/x/y/UniversalMac_26.6.2_25G80_Restore.ipsw")
	if err != nil || got != "/Users/a/Downloads/UniversalMac_26.6.2_25G80_Restore.ipsw" {
		t.Fatalf("%q, %v", got, err)
	}
	// Nothing but an installer is written there.
	for _, address := range []string{"https://example.com/", "https://example.com/notes.txt", "https://example.com/.."} {
		if got, err := installerPath("/Users/a", address); err == nil {
			t.Errorf("%s: saved as %s", address, got)
		}
	}
}

func TestDownloadRejectsInvalidResumeRanges(t *testing.T) {
	for _, header := range []string{"", "bytes 2-4/5", "bytes 3-5/7", "bytes 3-6/7", "bytes 3-5/*"} {
		t.Run(header, func(t *testing.T) {
			client := &http.Client{Transport: testRoundTrip(func(_ *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusPartialContent, ContentLength: 3,
					Header: http.Header{"Content-Range": {header}},
					Body:   io.NopCloser(strings.NewReader("def")),
				}, nil
			})}
			path := filepath.Join(t.TempDir(), "image.partial")
			if err := os.WriteFile(path, []byte("abc"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := download(context.Background(), client, "http://127.0.0.1", path, func(int64, int64) {}); err == nil {
				t.Fatal("accepted invalid Content-Range")
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != "abc" {
				t.Fatalf("partial changed: %q, %v", got, err)
			}
		})
	}
}

func TestCancelledDownloadRemovesOnlyItsNewPartial(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "existing.partial")
	newPath := filepath.Join(dir, "new.partial")
	if err := os.WriteFile(existing, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{existing, newPath} {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := download(ctx, http.DefaultClient, "http://127.0.0.1:1", path, func(int64, int64) {}); err == nil {
			t.Fatal("cancelled download succeeded")
		}
	}
	if _, err := os.Stat(newPath); !os.IsNotExist(err) {
		t.Fatalf("owned partial still exists: %v", err)
	}
	if got, err := os.ReadFile(existing); err != nil || string(got) != "keep" {
		t.Fatalf("existing partial changed: %q, %v", got, err)
	}
}

type testRoundTrip func(*http.Request) (*http.Response, error)

func (f testRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
