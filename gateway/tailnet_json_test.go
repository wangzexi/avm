//go:build with_tailscale

package main

import (
	"encoding/json"
	"testing"

	"github.com/sagernet/tailscale/tailcfg"
)

// Go 1.27 的默认 JSON 实现拒绝这版 tailcfg 的标签，netmap 会整个解析失败；
// 网关必须用 GOEXPERIMENT=nojsonv2 编译。
func TestTailnetDecodesSSHPolicy(t *testing.T) {
	var response tailcfg.MapResponse
	data := []byte(`{"SSHPolicy":{"rules":[{"action":{"accept":true,"sessionDuration":1}}]}}`)
	if err := json.Unmarshal(data, &response); err != nil {
		t.Fatal(err)
	}
}
