package diskgrow

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestResizeUsesOnlyAttachedDevices(t *testing.T) {
	const (
		detach = "/usr/bin/hdiutil detach /dev/disk42"
		resize = "/usr/sbin/diskutil apfs resizeContainer /dev/disk42s2 0"
	)
	for _, tc := range []struct {
		name, response, fail string
		want                 []string
		ok                   bool
	}{
		{"success", `"/dev/disk42s2","/dev/disk42"`, "", []string{resize, detach}, true},
		{"resize fails", `"/dev/disk42","/dev/disk42s2"`, resize, []string{resize, detach}, false},
		{"detach fails", `"/dev/disk42","/dev/disk42s2"`, detach, []string{resize, detach}, false},
		{"foreign slice", `"/dev/disk42","/dev/disk0s2"`, "", []string{detach}, false},
		{"ambiguous whole", `"/dev/disk42","/dev/disk0","/dev/disk42s2"`, "", nil, false},
		{"slice only", `"/dev/disk42s2"`, "", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attach := func(name string, args ...string) ([]byte, error) {
				if name != "/usr/bin/hdiutil" || args[len(args)-1] != "/staged/disk.img" {
					t.Fatalf("unexpected attach: %s %v", name, args)
				}
				var entities []string
				for _, device := range strings.Split(tc.response, ",") {
					hint := ""
					if wholeDisk.MatchString(strings.Trim(device, `"`)) {
						hint = `"content-hint":"GUID_partition_scheme",`
					}
					entities = append(entities, `{`+hint+`"dev-entry":`+device+`}`)
				}
				return []byte(`{"system-entities":[` + strings.Join(entities, ",") + `]}`), nil
			}
			var commands []string
			run := func(name string, args ...string) error {
				command := name + " " + strings.Join(args, " ")
				commands = append(commands, command)
				if command == tc.fail {
					return errors.New("simulated failure")
				}
				return nil
			}
			err := resizeContainer("/staged/disk.img", attach, run)
			if (err == nil) != tc.ok || !reflect.DeepEqual(commands, tc.want) {
				t.Fatalf("commands=%v, err=%v", commands, err)
			}
		})
	}
}
