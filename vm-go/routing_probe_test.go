//go:build darwin && arm64

package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"local.avm/vm/internal/plan"
)

func TestParseCountry(t *testing.T) {
	for body, want := range map[string]string{
		"fl=1\nip=203.0.113.7\nloc=BE\n": "BE",
		"198.51.100.4\n":                 "",
		"<html>\nloc=<b>":                "",
		`{"ret":"ok","data":{"ip":"203.0.113.7","location":["中国","北京","北京","","电信"]}}`: "CN",
		`{"ret":"ok","data":{"ip":"203.0.113.7","location":["中国","香港","","",""]}}`:     "HK",
		`{"ret":"ok","data":{"ip":"203.0.113.7","location":["比利时","","","",""]}}`:      "BE",
		`{"ret":"ok","data":{"ip":"203.0.113.7","location":["局域网","","","",""]}}`:      "",
	} {
		if got := parseCountry(body); got != want {
			t.Errorf("%q: got %q, want %q", body, got, want)
		}
	}
}

func TestTryRunsTheUnappliedLayoutAndLeavesNothingBehind(t *testing.T) {
	root := t.TempDir()
	gateway := filepath.Join(root, "gateway")
	script := "#!/bin/sh\ncp \"$2\" '" + filepath.Join(root, "seen") + "'\n" +
		`echo '[{"code":403,"seconds":0.25},{"code":0},{"code":200,"seconds":0.1}]'` + "\n"
	if err := os.WriteFile(gateway, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	w := &routingWindow{gateway: gateway, config: filepath.Join(root, "singbox.json")}
	got, err := w.probeDraft("claude", map[string]plan.Rule{"claude": {Stages: [][]string{{plan.Direct}}}})
	want := reading{Sites: []int{250, -1, 100}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v %v", got, err)
	}
	if seen, _ := os.ReadFile(filepath.Join(root, "seen")); !strings.Contains(string(seen), plan.Direct) {
		t.Fatalf("the gateway did not get the new route: %s", seen)
	}
	left, _ := filepath.Glob(filepath.Join(root, "trial-*"))
	if _, err := os.Stat(w.config); !os.IsNotExist(err) || len(left) != 0 {
		t.Fatal("trying a layout saved it or left a file behind", left)
	}
}

// Set AVM_TEST_GATEWAY to the gateway binary to check, from this machine's own
// line, that the gateway counts the domestic lookup as domestic.
func TestDomesticLookupFollowsTheDomesticRule(t *testing.T) {
	gateway := os.Getenv("AVM_TEST_GATEWAY")
	if gateway == "" {
		t.Skip("set AVM_TEST_GATEWAY")
	}
	off := plan.Rule{Disabled: true}
	layout := plan.Plan{Rules: map[string]plan.Rule{"claude": off, "cn": {Stages: [][]string{{plan.Direct}}}, "lan": off, "other": off}}
	data, err := layout.Compile()
	if err != nil {
		t.Fatal(err)
	}
	w := &routingWindow{gateway: gateway, config: filepath.Join(t.TempDir(), "singbox.json")}
	results, err := w.fetchThrough(context.Background(), data, []string{domesticLookup, "https://www.cloudflare.com/cdn-cgi/trace"})
	if err != nil || results[0].Code != 200 || results[1].Code != 0 {
		t.Fatalf("%+v %v", results, err)
	}
	t.Log(parseCountry(results[0].Body))
}

// The direct node is asked about through the real gateway, from this line.
func TestDirectNodeIsAskedDomestically(t *testing.T) {
	gateway := os.Getenv("AVM_TEST_GATEWAY")
	if gateway == "" {
		t.Skip("set AVM_TEST_GATEWAY")
	}
	w := &routingWindow{gateway: gateway, config: filepath.Join(t.TempDir(), "singbox.json")}
	country, ms := w.measureNode(context.Background(), plan.Node{ID: plan.Direct})
	if country == "" {
		t.Fatal("no country")
	}
	t.Log(country, ms)
}
