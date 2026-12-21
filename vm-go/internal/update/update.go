// Package update replaces the installed application with a newer release.
//
// A release is two assets: avm.zip and update.json, which names the version and
// the archive's hash, signed with a key whose public half is built into the
// application. Nothing is installed unless both check out, so neither the
// download host nor anyone between can hand the user other code.
package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// Set when a release is built. A development build has none of these and never
// updates itself.
var (
	version    = "0.0.0"
	repository = ""
	publicKey  = ""
)

const (
	Archive      = "avm.zip"
	ManifestName = "update.json"
	SignatureExt = ".sig"
	maxArchive   = 1 << 30
)

type Manifest struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

type Source struct {
	// Releases is the URL that GitHub serves a repository's releases under.
	Releases string
	Key      ed25519.PublicKey
	Client   *http.Client
	// Verify rejects an unpacked application that macOS would not run.
	Verify func(app string) error
}

func Version() string { return version }

// Installed is the version on disk, which is newer than the running one after
// an update until the process is started again.
func Installed(bundle string) string {
	data, err := os.ReadFile(filepath.Join(bundle, "Contents", "Resources", "version"))
	if err != nil {
		return version
	}
	return strings.TrimSpace(string(data))
}

// Pending is the version waiting on disk when it is newer than the running one,
// which takes effect once the application is opened again, and "" otherwise.
func Pending(bundle string) string {
	if installed := Installed(bundle); Newer(installed, version) {
		return installed
	}
	return ""
}

// Update installs the latest release if it is newer than what is on disk, and
// returns the version it installed.
func (s Source) Update(ctx context.Context, bundle string) (string, error) {
	m, err := s.Latest(ctx)
	if err != nil || !Newer(m.Version, Installed(bundle)) {
		return "", err
	}
	return s.install(ctx, m, bundle)
}

// Release returns the source built into this application, if there is one.
func Release() (Source, bool) {
	key, err := base64.StdEncoding.DecodeString(publicKey)
	if repository == "" || err != nil || len(key) != ed25519.PublicKeySize {
		return Source{}, false
	}
	return Source{
		Releases: "https://github.com/" + repository + "/releases",
		Key:      key,
		Client:   http.DefaultClient,
		Verify: func(app string) error {
			out, err := exec.Command("/usr/bin/codesign", "--verify", "--deep", "--strict", app).CombinedOutput()
			if err != nil {
				return fmt.Errorf("code signature: %w: %s", err, strings.TrimSpace(string(out)))
			}
			return nil
		},
	}, true
}

func parts(v string) ([3]int, bool) {
	var out [3]int
	fields := strings.Split(v, ".")
	if len(fields) != 3 {
		return out, false
	}
	for i, field := range fields {
		n, err := strconv.Atoi(field)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// Newer reports whether candidate is a later version than current. An older
// release is never installed, even when it is properly signed.
func Newer(candidate, current string) bool {
	a, okA := parts(candidate)
	b, okB := parts(current)
	if !okA || !okB {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

func (s Source) get(ctx context.Context, url string) (io.ReadCloser, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	response, err := s.Client.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("%s: %s", url, response.Status)
	}
	return response.Body, nil
}

func (s Source) small(ctx context.Context, url string) ([]byte, error) {
	body, err := s.get(ctx, url)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return io.ReadAll(io.LimitReader(body, 4096))
}

// Latest returns the newest published release.
func (s Source) Latest(ctx context.Context) (Manifest, error) {
	var m Manifest
	base := s.Releases + "/latest/download/" + ManifestName
	data, err := s.small(ctx, base)
	if err != nil {
		return m, err
	}
	encoded, err := s.small(ctx, base+SignatureExt)
	if err != nil {
		return m, err
	}
	signature, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(encoded)))
	if err != nil || !ed25519.Verify(s.Key, data, signature) {
		return m, errors.New("the release is not signed by this application's publisher")
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return Manifest{}, err
	}
	if _, ok := parts(m.Version); !ok {
		return Manifest{}, fmt.Errorf("release has an unusable version %q", m.Version)
	}
	return m, nil
}

func (s Source) install(ctx context.Context, m Manifest, bundle string) (string, error) {
	parent := filepath.Dir(bundle)
	lock, err := os.OpenFile(filepath.Join(parent, ".avm-update.lock"), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return "", errors.New("an update is already being installed")
	}
	// 锁外读到的版本可能已被另一个进程替换。
	if !Newer(m.Version, Installed(bundle)) {
		return "", nil
	}
	// The same volume as the application, so that it can be renamed into place.
	staging, err := os.MkdirTemp(parent, ".avm-update-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(staging)
	archive := filepath.Join(staging, Archive)
	if err := s.download(ctx, s.Releases+"/download/v"+m.Version+"/"+Archive, archive, m.SHA256); err != nil {
		return "", err
	}
	unpacked := filepath.Join(staging, "unpacked")
	if out, err := exec.CommandContext(ctx, "/usr/bin/ditto", "-x", "-k", archive, unpacked).CombinedOutput(); err != nil {
		return "", fmt.Errorf("unpacking: %w: %s", err, strings.TrimSpace(string(out)))
	}
	app := filepath.Join(unpacked, "avm.app")
	if info, err := os.Lstat(app); err != nil || !info.IsDir() {
		return "", errors.New("the release does not contain avm.app")
	}
	if err := s.Verify(app); err != nil {
		return "", err
	}
	previous := filepath.Join(parent, ".avm-previous.app")
	if err := os.RemoveAll(previous); err != nil {
		return "", err
	}
	if err := os.Rename(bundle, previous); err != nil {
		return "", err
	}
	if err := os.Rename(app, bundle); err != nil {
		return "", errors.Join(err, os.Rename(previous, bundle))
	}
	return m.Version, nil
}

func (s Source) download(ctx context.Context, url, path, want string) error {
	body, err := s.get(ctx, url)
	if err != nil {
		return err
	}
	defer body.Close()
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(file, hash), io.LimitReader(body, maxArchive))
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != want {
		return errors.New("the downloaded file does not match the release")
	}
	return nil
}
