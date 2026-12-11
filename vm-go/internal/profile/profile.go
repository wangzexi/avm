// Package profile knows the network files of a VM profile.
package profile

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// ReadConfig reads the gateway configuration at path, falling back to the
// earlier gateway.json name when singbox.json does not exist.
func ReadConfig(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && filepath.Base(path) == "singbox.json" {
		return os.ReadFile(filepath.Join(filepath.Dir(path), "gateway.json"))
	}
	return data, err
}

// Hash identifies configuration contents the way the gateway status does.
func Hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Status is what the gateway publishes about the configuration it runs.
type Status struct {
	State       string `json:"state"`
	AppliedHash string `json:"applied_hash,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Updated     int64  `json:"updated"`
	Instance    string `json:"instance"`
	Revision    uint64 `json:"revision"`
	// Selected maps each automatic route group to the member it uses now.
	Selected map[string]string `json:"selected,omitempty"`
}

// ReadStatus returns the gateway status of the profile directory, rejecting one
// whose heartbeat has stopped.
func ReadStatus(root string) (Status, error) {
	var s Status
	data, err := os.ReadFile(filepath.Join(root, "gateway-status.json"))
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, err
	}
	age := time.Now().Unix() - s.Updated
	if age < -5 || age > 15 || s.Instance == "" || s.Revision == 0 || (s.State != "loaded" && s.State != "blocked") {
		return s, errors.New("网关状态不可用或已过期")
	}
	return s, nil
}
