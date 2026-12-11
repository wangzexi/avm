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
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	vz "github.com/Code-Hex/vz/v4"
)

const (
	imageName   = "macOS.ipsw"
	newDiskGiB  = 64
	imageBytes  = 20_000_000_000
	spareBytes  = 20_000_000_000
	storagePane = "x-apple.systempreferences:com.apple.settings.Storage"
)

// setupState is what the first-run page shows.
type setupState struct {
	// Step is welcome, space, downloading, installing, done or failed.
	Step string `json:"step"`
	// Failed is the step that did not finish.
	Failed string `json:"failed,omitempty"`
	// Local means an installer file was chosen, so nothing is downloaded.
	Local    bool  `json:"local"`
	Need     int64 `json:"need,omitempty"`
	Free     int64 `json:"free,omitempty"`
	Received int64 `json:"received,omitempty"`
	Total    int64 `json:"total,omitempty"`
	// Percent is how far the installation is.
	Percent int `json:"percent,omitempty"`
	// Seconds is roughly how long the current step still takes.
	Seconds int `json:"seconds,omitempty"`
}

// creation builds the first guest, one attempt at a time.
type creation struct {
	mu      sync.Mutex
	state   setupState
	cancel  context.CancelFunc
	running sync.WaitGroup
	problem string
}

func (w *routingWindow) show(state setupState) {
	w.creation.mu.Lock()
	w.creation.state = state
	w.creation.mu.Unlock()
	send(map[string]any{"action": C.avmActionSetup, "setup": state})
}

// idle is the page before anything has been started.
func idle(root string, local bool) setupState {
	need := int64(newDiskGiB*gib + spareBytes)
	if !local {
		if _, err := os.Stat(filepath.Join(root, imageName)); err != nil {
			need += imageBytes
		}
	}
	var volume syscall.Statfs_t
	if err := syscall.Statfs(root, &volume); err == nil {
		if free := int64(volume.Bavail) * int64(volume.Bsize); free < need {
			return setupState{Step: "space", Need: need, Free: free, Local: local}
		}
	}
	return setupState{Step: "welcome", Local: local}
}

func (w *routingWindow) setupAction(input string) error {
	var request struct {
		Op string `json:"op"`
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
			state = idle(w.root, false)
		}
		w.show(state)
	case "create":
		w.create("")
	case "cancel":
		w.stopCreating()
		_ = os.Remove(filepath.Join(w.root, imageName+".partial"))
		w.show(idle(w.root, false))
	case "copy":
		return copyText(problem)
	case "storage":
		return exec.Command("/usr/bin/open", storagePane).Run()
	}
	return nil
}

// create downloads macOS unless image names an installer, then installs it.
func (w *routingWindow) create(image string) {
	if check := idle(w.root, image != ""); check.Step != "welcome" {
		w.show(check)
		return
	}
	c := &w.creation
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	c.running.Add(1)
	go func() {
		defer c.running.Done()
		step, err := w.build(ctx, image)
		stopped := ctx.Err() != nil
		cancel()
		c.mu.Lock()
		c.cancel = nil
		if err != nil {
			c.problem = err.Error()
		}
		c.mu.Unlock()
		switch {
		case stopped:
		case err != nil:
			fmt.Fprintln(os.Stderr, "avm-network: creating the guest:", err)
			w.show(setupState{Step: "failed", Failed: step, Local: image != ""})
		default:
			w.show(setupState{Step: "done", Local: image != ""})
		}
	}()
}

// stopCreating ends an attempt and waits for the installer to have exited.
func (w *routingWindow) stopCreating() {
	w.creation.mu.Lock()
	cancel := w.creation.cancel
	w.creation.mu.Unlock()
	if cancel != nil {
		cancel()
		w.creation.running.Wait()
	}
}

// build returns the step it was in, for the page to say what failed.
func (w *routingWindow) build(ctx context.Context, image string) (string, error) {
	downloaded := image == ""
	if downloaded {
		image = filepath.Join(w.root, imageName)
		if _, err := os.Stat(image); err != nil {
			w.show(setupState{Step: "downloading"})
			url, err := vz.GetLatestSupportedMacOSRestoreImageURL()
			if err != nil {
				return "downloading", err
			}
			began, had := time.Now(), int64(-1)
			err = download(ctx, http.DefaultClient, url, image+".partial", func(received, total int64) {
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
		}
	}
	w.show(setupState{Step: "installing", Local: !downloaded})
	if err := w.install(ctx, image, !downloaded); err != nil {
		// A damaged download would fail every time.
		if downloaded && ctx.Err() == nil {
			_ = os.Remove(image)
		}
		return "installing", err
	}
	// The installer stays, so making the guest again does not download it again.
	return "", nil
}

var installProgress = regexp.MustCompile(`installation (\d+)%`)

// install runs the VM program, the only one allowed to use virtualization.
func (w *routingWindow) install(ctx context.Context, image string, local bool) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	command := exec.CommandContext(ctx, filepath.Join(filepath.Dir(executable), "avm-vm-go"), "-root", w.root, "-install", image)
	command.Cancel = func() error { return command.Process.Signal(syscall.SIGTERM) }
	command.WaitDelay = 30 * time.Second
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
		state := setupState{Step: "installing", Local: local, Percent: percent}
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
func download(ctx context.Context, client *http.Client, url, path string, progress func(received, total int64)) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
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
	return file.Close()
}

func seekStart(file *os.File) error {
	_, err := file.Seek(0, io.SeekStart)
	return err
}
