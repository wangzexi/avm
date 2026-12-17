//go:build darwin && arm64

package main

/*
#include "desktop.h"
*/
import "C"

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	vz "github.com/Code-Hex/vz/v4"
)

const storagePane = "x-apple.systempreferences:com.apple.settings.Storage"

// setupState is what the first-run page shows.
type setupState struct {
	// Step is welcome, space, downloading, installing, done or failed.
	Step string `json:"step"`
	// Failed is the step that did not finish.
	Failed   string `json:"failed,omitempty"`
	Need     int64  `json:"need,omitempty"`
	Free     int64  `json:"free,omitempty"`
	Received int64  `json:"received,omitempty"`
	Total    int64  `json:"total,omitempty"`
	// Percent is how far the installation is.
	Percent int `json:"percent,omitempty"`
	// Seconds is roughly how long the current step still takes.
	Seconds int `json:"seconds,omitempty"`
	// User is the name the new guest's account will have.
	User string `json:"user,omitempty"`
}

// creation builds the first guest, one attempt at a time.
type creation struct {
	mu      sync.Mutex
	state   setupState
	cancel  context.CancelFunc
	done    chan struct{}
	closed  bool
	problem string
}

func (w *routingWindow) show(state setupState) {
	w.creation.mu.Lock()
	w.creation.state = state
	w.creation.mu.Unlock()
	send(map[string]any{"action": C.avmActionSetup, "setup": state})
}

// Installers keep Apple's file name in the user's Downloads folder, where they
// can be seen, deleted, and used again for the next guest.
const installers = "UniversalMac_*_Restore.ipsw"

func installerPath(home, address string) (string, error) {
	parsed, err := url.Parse(address)
	if err != nil {
		return "", err
	}
	name := path.Base(parsed.Path)
	if ok, _ := filepath.Match(installers, name); !ok {
		return "", fmt.Errorf("苹果给的安装文件名不认识: %q", name)
	}
	return filepath.Join(home, "Downloads", name), nil
}

// shortOfSpace is the page for a disk with less than need bytes free at root.
func shortOfSpace(root string, need int64) (setupState, bool) {
	var volume syscall.Statfs_t
	if err := syscall.Statfs(root, &volume); err == nil {
		if free := int64(volume.Bavail) * int64(volume.Bsize); free < need {
			return setupState{Step: "space", Need: need, Free: free}, true
		}
	}
	return setupState{}, false
}

// idle is the page before anything has been started. It does not look for an
// installer: opening Downloads makes macOS ask the user, who has not asked for
// anything yet.
func idle(root string) setupState {
	if state, short := shortOfSpace(root, installationSpaceBytes(false)); short {
		return state
	}
	who, _ := newAccount()
	return setupState{Step: "welcome", User: who.User}
}

func (w *routingWindow) setupAction(input string) error {
	var request struct {
		Op       string `json:"op"`
		Password string `json:"password"`
	}
	if json.Unmarshal([]byte(input), &request) != nil {
		return errors.New("设置请求无效")
	}
	c := &w.creation
	c.mu.Lock()
	state, running, problem := c.state, c.cancel != nil, c.problem
	c.mu.Unlock()
	switch request.Op {
	case "state":
		if !running && state.Step != "done" {
			if check := idle(w.root); state.Step != "failed" || check.Step == "space" {
				state = check
			}
		}
		w.show(state)
	case "create":
		if err := checkPassword(request.Password); err != nil {
			return err
		}
		w.create(request.Password)
	case "cancel":
		w.stopCreating(false)
		w.show(idle(w.root))
	case "copy":
		return copyText(problem)
	case "storage":
		return exec.Command("/usr/bin/open", storagePane).Run()
	}
	return nil
}

// create downloads macOS if need be, then installs it.
func (w *routingWindow) create(password string) <-chan struct{} {
	check := idle(w.root)
	if check.Step != "welcome" {
		w.show(check)
		return nil
	}
	c := &w.creation
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.cancel != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	done := make(chan struct{})
	c.done = done
	// Downloading takes long enough for the user to walk away.
	go askPermissions(w.root)
	go func() {
		defer func() {
			c.mu.Lock()
			c.cancel, c.done = nil, nil
			close(done)
			c.mu.Unlock()
		}()
		step, err := w.build(ctx, password)
		stopped := ctx.Err() != nil
		cancel()
		c.mu.Lock()
		if err != nil {
			c.problem = err.Error()
		}
		c.mu.Unlock()
		var space noSpace
		switch {
		case stopped:
		case errors.As(err, &space):
			w.show(space.state)
		case err != nil:
			fmt.Fprintln(os.Stderr, "avm-network: creating the guest:", err)
			w.show(setupState{Step: "failed", Failed: step, User: check.User})
		default:
			w.show(setupState{Step: "done"})
		}
	}()
	return done
}

// noSpace is what build returns when the installer would not fit.
type noSpace struct{ state setupState }

func (e noSpace) Error() string {
	return fmt.Sprintf("硬盘空间不够：需要 %d GB，剩 %d GB", e.state.Need/1e9, e.state.Free/1e9)
}

// stopCreating ends an attempt and waits for the installer to have exited.
func (w *routingWindow) stopCreating(closing bool) {
	w.creation.mu.Lock()
	if closing {
		w.creation.closed = true
	}
	cancel, done := w.creation.cancel, w.creation.done
	w.creation.mu.Unlock()
	if done != nil {
		cancel()
		<-done
	}
}

// build returns the step it was in, for the page to say what failed.
func (w *routingWindow) build(ctx context.Context, password string) (string, error) {
	w.show(setupState{Step: "downloading"})
	address, err := vz.GetLatestSupportedMacOSRestoreImageURL()
	if err != nil {
		return "downloading", err
	}
	image, err := installerPath(w.home, address)
	if err != nil {
		return "downloading", err
	}
	downloaded := false
	if _, err := os.Stat(image); err != nil {
		if state, short := shortOfSpace(w.root, installationSpaceBytes(true)); short {
			return "downloading", noSpace{state}
		}
		began, had := time.Now(), int64(-1)
		err = download(ctx, http.DefaultClient, address, image+".partial", func(received, total int64) {
			if had < 0 {
				had = received
			}
			state := setupState{Step: "downloading", Received: received, Total: total}
			if spent := time.Since(began).Seconds(); spent > 5 && received > had {
				state.Seconds = int(float64(total-received) * spent / float64(received-had))
			}
			w.show(state)
		})
		if err == nil {
			err = os.Rename(image+".partial", image)
		}
		if err != nil {
			return "downloading", err
		}
		downloaded = true
	}
	w.show(setupState{Step: "installing"})
	if err := w.install(ctx, image, password); err != nil {
		// A download that arrived damaged would fail every time. One that was
		// there before is the user's to delete.
		if downloaded && ctx.Err() == nil {
			_ = os.Remove(image)
		}
		return "installing", err
	}
	return "", nil
}

var installProgress = regexp.MustCompile(`installation (\d+)%`)

// install runs the VM program, the only one allowed to use virtualization.
func (w *routingWindow) install(ctx context.Context, image, password string) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	command := exec.CommandContext(ctx, filepath.Join(filepath.Dir(executable), "avm-vm-go"), "-root", w.root, "-install", image)
	command.Cancel = func() error { return command.Process.Signal(syscall.SIGTERM) }
	command.WaitDelay = 30 * time.Second
	command.Stdin = strings.NewReader(password + "\n")
	output, err := command.StderrPipe()
	if err != nil {
		return err
	}
	if err := command.Start(); err != nil {
		return err
	}
	began, last := time.Now(), ""
	lines := bufio.NewScanner(output)
	for lines.Scan() {
		match := installProgress.FindStringSubmatch(lines.Text())
		if match == nil {
			last = strings.TrimSpace(lines.Text())
			fmt.Fprintln(os.Stderr, lines.Text())
			continue
		}
		percent, _ := strconv.Atoi(match[1])
		state := setupState{Step: "installing", Percent: percent}
		if percent > 5 {
			state.Seconds = int(time.Since(began).Seconds()) * (100 - percent) / percent
		}
		w.show(state)
	}
	if err := command.Wait(); err != nil {
		return fmt.Errorf("%w: %s", err, last)
	}
	return nil
}

// download fetches url into path, carrying on from what is already there.
func download(ctx context.Context, client *http.Client, url, path string, progress func(received, total int64)) (result error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0600)
	owned := err == nil
	if errors.Is(err, os.ErrExist) {
		file, err = os.OpenFile(path, os.O_WRONLY|syscall.O_NOFOLLOW, 0600)
	}
	if err != nil {
		return err
	}
	defer func() {
		var original os.FileInfo
		if owned && ctx.Err() != nil {
			original, _ = file.Stat()
		}
		if err := file.Close(); result == nil {
			result = err
		}
		if original != nil {
			if current, err := os.Lstat(path); err == nil && os.SameFile(original, current) {
				_ = os.Remove(path)
			}
		}
	}()
	have, err := file.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if have > 0 {
		request.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusPartialContent:
		var start, end, size int64
		value := response.Header.Get("Content-Range")
		if _, err := fmt.Sscanf(value, "bytes %d-%d/%d", &start, &end, &size); err != nil ||
			value != fmt.Sprintf("bytes %d-%d/%d", start, end, size) ||
			start != have || size <= start || end != size-1 || response.ContentLength != size-start {
			return fmt.Errorf("download: invalid Content-Range %q", value)
		}
	case http.StatusOK:
		// The server sends everything again.
		have = 0
		if err := errors.Join(file.Truncate(0), seekStart(file)); err != nil {
			return err
		}
	case http.StatusRequestedRangeNotSatisfiable:
		return errors.Join(fmt.Errorf("the partial download does not fit the file"), os.Remove(path))
	default:
		return fmt.Errorf("download: %s", response.Status)
	}
	if response.ContentLength < 0 {
		return errors.New("download: the server did not say how large the file is")
	}
	total := have + response.ContentLength
	buffer := make([]byte, 1<<20)
	var told time.Time
	for {
		n, readErr := response.Body.Read(buffer)
		if n > 0 {
			if _, err := file.Write(buffer[:n]); err != nil {
				return err
			}
			have += int64(n)
			if time.Since(told) > time.Second {
				told = time.Now()
				progress(have, total)
			}
		}
		if readErr == io.EOF {
			break
		} else if readErr != nil {
			return readErr
		}
	}
	if have != total {
		return fmt.Errorf("download ended at %d of %d bytes", have, total)
	}
	progress(have, total)
	return ctx.Err()
}

func seekStart(file *os.File) error {
	_, err := file.Seek(0, io.SeekStart)
	return err
}
