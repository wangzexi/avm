package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

type tailnetSettings struct {
	Enabled bool   `json:"tailnetEnabled"`
	Exit    bool   `json:"tailnetExit"`
	Logout  string `json:"tailnetLogout"`
}

type tailnetStatus struct {
	Enabled         bool     `json:"enabled"`
	Exit            bool     `json:"exit"`
	State           string   `json:"state"`
	Name            string   `json:"name,omitempty"`
	IPs             []string `json:"ips,omitempty"`
	WaitingApproval bool     `json:"waitingApproval"`
	LoginURL        string   `json:"loginURL,omitempty"`
	Error           string   `json:"error,omitempty"`
	Updated         int64    `json:"updated"`
}

func readTailnetSettings(root string) (tailnetSettings, error) {
	cfg := tailnetSettings{Exit: true}
	data, err := os.ReadFile(filepath.Join(root, "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	err = json.Unmarshal(data, &cfg)
	return cfg, err
}

func writeTailnetStatus(root string, status tailnetStatus) error {
	status.Updated = time.Now().Unix()
	return writePrivateJSON(root, "tailnet-status.json", status)
}

func readPrivateJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}
