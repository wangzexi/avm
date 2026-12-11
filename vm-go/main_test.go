//go:build darwin && arm64

package main

import (
	"encoding/json"
	"testing"
)

func TestSettingsUseSwiftKeys(t *testing.T) {
	data, err := json.Marshal(settings{
		Hardware: []byte{1}, Machine: []byte{2}, MAC: "02:00:00:00:00:01",
		CPUs: 4, Memory: 4 << 30, RestoredMacOSMajor: 15,
	})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"hardware", "machine", "mac", "cpus", "memory", "restoredMacOSMajor"} {
		if _, ok := fields[key]; !ok {
			t.Errorf("missing Swift settings key %q", key)
		}
	}
}
