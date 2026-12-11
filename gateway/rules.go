package main

import (
	"embed"
	"os"
	"path/filepath"
	"sync"
)

// The lists ship inside the binary: letting sing-box fetch them would make the
// gateway dial on its own.
//
//go:embed rules/*.srs
var ruleFiles embed.FS

var ruleSets = map[string]string{"avm-geosite-cn": "geosite-cn.srs", "avm-geoip-cn": "geoip-cn.srs", "avm-geosite-ai": "geosite-category-ai-!cn.srs"}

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
			tags, err := readField[[]string](rule, "rule_set")
			if err != nil {
				return err
			}
			for _, tag := range tags {
				if _, ok := ruleSets[tag]; ok {
					used[tag] = true
				}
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
	var definitions []map[string]string
	for tag := range used {
		definitions = append(definitions, map[string]string{"type": "local", "tag": tag, "format": "binary", "path": filepath.Join(directory, ruleSets[tag])})
	}
	setField(route, "rule_set", definitions)
	return nil
}
