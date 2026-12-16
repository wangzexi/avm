package main

import (
	"embed"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

// The lists ship inside the binary: letting sing-box fetch them would make the
// gateway dial on its own.
//
//go:embed rules/*.srs
var ruleFiles embed.FS

// avm-geosite-ai is no longer generated, but configs saved by v0.3.1 and before
// name it, and without it the gateway would not load them after an update.
var ruleSets = map[string]string{"avm-geosite-cn": "geosite-cn.srs", "avm-geoip-cn": "geoip-cn.srs", "avm-geosite-ai": "geosite-category-ai-!cn.srs",
	"avm-geosite-openai": "geosite-openai.srs", "avm-geosite-anthropic": "geosite-anthropic.srs", "avm-geosite-gemini": "geosite-google-deepmind.srs", "avm-geosite-xai": "geosite-xai.srs",
	"avm-geosite-google": "geosite-google.srs", "avm-geosite-youtube": "geosite-youtube.srs", "avm-geosite-apple": "geosite-apple.srs", "avm-geosite-microsoft": "geosite-microsoft.srs", "avm-geosite-github": "geosite-github.srs", "avm-geosite-telegram": "geosite-telegram.srs", "avm-geosite-twitter": "geosite-twitter.srs", "avm-geosite-netflix": "geosite-netflix.srs"}

var ruleDirectory = sync.OnceValues(func() (string, error) {
	directory, err := os.MkdirTemp("", "avm-rules-")
	if err != nil {
		return "", err
	}
	for _, name := range ruleSets {
		data, err := ruleFiles.ReadFile("rules/" + name)
		if err == nil {
			err = os.WriteFile(filepath.Join(directory, name), data, 0o600)
		}
		if err != nil {
			return "", err
		}
	}
	return directory, nil
})

// addRuleSets defines the reserved rule sets that route or DNS rules refer to.
// Configurations cannot declare their own.
func addRuleSets(route boxObject, sections ...boxObject) error {
	used := map[string]bool{}
	for _, section := range sections {
		rules, err := readField[[]boxObject](section, "rules")
		if err != nil {
			return err
		}
		for _, rule := range rules {
			if err := walkRule(rule, func(match boxObject) error {
				tags, err := ruleSetTags(match)
				for _, tag := range tags {
					if _, ok := ruleSets[tag]; ok {
						used[tag] = true
					}
				}
				return err
			}); err != nil {
				return err
			}
		}
	}
	if len(used) == 0 {
		return nil
	}
	directory, err := ruleDirectory()
	if err != nil {
		return err
	}
	var tags []string
	for tag := range used {
		tags = append(tags, tag)
	}
	slices.Sort(tags)
	var definitions []map[string]string
	for _, tag := range tags {
		definitions = append(definitions, map[string]string{"type": "local", "tag": tag, "format": "binary", "path": filepath.Join(directory, ruleSets[tag])})
	}
	setField(route, "rule_set", definitions)
	return nil
}
