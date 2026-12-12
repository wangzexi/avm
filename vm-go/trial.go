//go:build darwin && arm64

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// Running the gateway on the side, to try what is not live.

type fetched struct {
	Code    int     `json:"code"`
	Seconds float64 `json:"seconds"`
	Body    string  `json:"body"`
}

// trialFile saves a configuration for the gateway binary to try. It holds node
// credentials; CreateTemp makes it owner-only.
func (w *routingWindow) trialFile(config []byte) (path string, remove func(), err error) {
	file, err := os.CreateTemp(filepath.Dir(w.config), "trial-*.json")
	if err != nil {
		return "", nil, err
	}
	remove = func() { _ = os.Remove(file.Name()) }
	_, err = file.Write(config)
	if closing := file.Close(); err == nil {
		err = closing
	}
	if err != nil {
		remove()
		return "", nil, err
	}
	return file.Name(), remove, nil
}

// fetchThrough has the gateway binary fetch urls through the routes of a
// configuration that is not live.
func (w *routingWindow) fetchThrough(config []byte, urls []string) ([]fetched, error) {
	file, remove, err := w.trialFile(config)
	if err != nil {
		return nil, err
	}
	defer remove()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, w.gateway, append([]string{"measure", file}, urls...)...).Output()
	var results []fetched
	if err != nil || json.Unmarshal(output, &results) != nil || len(results) != len(urls) {
		return nil, errors.New("这条线路试测失败")
	}
	return results, nil
}
