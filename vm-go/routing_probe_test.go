//go:build darwin && arm64

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"local.avm/vm/internal/plan"
	"local.avm/vm/internal/profile"
)

func TestProbeRunsOnlyWhileTheSavedConfigurationIsApplied(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "singbox.json")
	data := []byte(`{"outbounds":[]}`)
	status := fmt.Sprintf(`{"state":"loaded","applied_hash":"%s","updated":%d,"instance":"test","revision":1}`, profile.Hash(data), time.Now().Unix())
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("singbox.json", string(data))
	write("gateway-status.json", status)
	w := &routingWindow{root: root, gateway: "/gateway", config: path}
	ran := false
	run := func() bool { ran = false; return w.whileApplied(func() { ran = true }) }
	if !run() || !ran {
		t.Fatal("applied configuration was not probed")
	}
	if w.whileApplied(func() {
		write("gateway-status.json", strings.Replace(status, `"revision":1`, `"revision":2`, 1))
	}) {
		t.Fatal("a result from the previous revision was accepted")
	}
	write("singbox.json", `{"changed":true}`)
	if run() || ran {
		t.Fatal("probed an unapplied configuration")
	}
	write("singbox.json", string(data))
	write("gateway-status.json", fmt.Sprintf(`{"state":"blocked","updated":%d,"instance":"test","revision":2}`, time.Now().Unix()))
	if run() || ran {
		t.Fatal("probed a blocked gateway")
	}
}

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

func TestParseSamplesMarksMissingAndRefusedSites(t *testing.T) {
	// Parallel transfers finish out of order; 000 means no answer at all.
	got := parseSamples("2 1 0 403 0.250\n0 0 0 200 0.010\n1 0 0 200 0.040\n0 1 0 200 0.0004\n1 1 28 200 8.001\n3 0 0 200 0.030\n7 1 0 200 1\nnoise\n", 4)
	if fmt.Sprint(got) != "[1 -1 250 -1]" {
		t.Fatal(got)
	}
}

func TestSampleDelayIsTheSecondVisit(t *testing.T) {
	// Both visits of each sample report; the later one is kept.
	if times := parseSamples("0 0 0 200 0.500\n0 1 0 200 0.030\n", 1); times[0] != 30 {
		t.Error(times)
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
