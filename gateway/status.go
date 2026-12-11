package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

type gatewayStatus struct {
	State       string `json:"state"`
	AppliedHash string `json:"applied_hash,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Updated     int64  `json:"updated"`
	Instance    string `json:"instance"`
	Revision    uint64 `json:"revision"`
	// Selected maps each automatic route group to the member it uses now.
	Selected map[string]string `json:"selected,omitempty"`
}

func configSnapshot(path string) (*Config, string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	cfg, err := ParseConfig(data)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(data)
	return cfg, hex.EncodeToString(sum[:]), nil
}

func writeStatus(configPath string, status gatewayStatus) error {
	status.Updated = time.Now().Unix()
	root := filepath.Dir(configPath)
	f, err := os.CreateTemp(root, ".gateway-status-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = errors.Join(json.NewEncoder(f).Encode(status), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(root, "gateway-status.json"))
}
