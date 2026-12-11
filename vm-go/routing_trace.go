//go:build darwin && arm64

package main

/*
#include "desktop.h"
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os/exec"
	"strings"
	"time"

	"local.avm/vm/internal/plan"
)

// traced is one site tried against a layout.
type traced struct {
	Site string `json:"site"`
	plan.Journey
	OK bool `json:"ok"`
	MS int  `json:"ms"`
}

// siteURL turns what someone types, usually a bare domain, into a URL.
func siteURL(typed string) (*url.URL, error) {
	typed = strings.TrimSpace(typed)
	if !strings.Contains(typed, "://") {
		typed = "https://" + typed
	}
	parsed, err := url.Parse(typed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || strings.ContainsAny(parsed.Host, " \t") {
		return nil, errors.New("请输入一个网址，比如 youtube.com")
	}
	return &url.URL{Scheme: parsed.Scheme, Host: parsed.Host, Path: "/"}, nil
}

// trace has the gateway binary send one request through rules, on the side
// like try, and report which way it went.
func (w *routingWindow) trace(typed string, rules map[string]plan.Rule) (traced, error) {
	target, err := siteURL(typed)
	if err != nil {
		return traced{}, err
	}
	result := traced{Site: target.Hostname()}
	if w.gateway == "" {
		return result, errors.New("代理网关未启用")
	}
	w.mu.Lock()
	layout := w.body
	layout.Rules = rules
	data, err := layout.Compile()
	w.mu.Unlock()
	if err != nil {
		return result, err
	}
	file, remove, err := w.trialFile(data)
	if err != nil {
		return result, err
	}
	defer remove()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, w.gateway, "trace", file, target.String()).Output()
	var report struct {
		Routed   bool    `json:"routed"`
		Rule     string  `json:"rule"`
		Outbound string  `json:"outbound"`
		Selected string  `json:"selected"`
		Address  string  `json:"address"`
		Code     int     `json:"code"`
		Seconds  float64 `json:"seconds"`
	}
	if err != nil || json.Unmarshal(output, &report) != nil {
		return result, errors.New("没能试这个网址")
	}
	tag := report.Outbound
	if report.Selected != "" {
		tag = report.Selected
	}
	result.Journey = layout.Follow(report.Routed, report.Rule, tag, report.Address)
	if report.Code > 0 {
		result.OK, result.MS = true, max(1, int(report.Seconds*1000))
	}
	return result, nil
}

// follow answers the page's request to try a site.
func (w *routingWindow) follow(input string) {
	var request struct {
		Site  string               `json:"site"`
		Rules map[string]plan.Rule `json:"rules"`
	}
	if len(input) > 64<<10 || json.Unmarshal([]byte(input), &request) != nil {
		return
	}
	result, err := w.trace(request.Site, request.Rules)
	message := ""
	if err != nil {
		message = err.Error()
	}
	send(map[string]any{"action": C.avmActionTrace, "trace": result, "asked": request.Site, "message": message})
}
