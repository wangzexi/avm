package diskgrow

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestGrowKeepsOriginalAndCanRetryAfterDetachFailure(t *testing.T) {
	image := fixture(t, nil).Name()
	original, err := os.Stat(image)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(image)
	if err != nil {
		t.Fatal(err)
	}
	target := MinimumTarget(original.Size())
	newSize := int64(target) * GiB

	const (
		response = `{"system-entities":[{"content-hint":"GUID_partition_scheme","dev-entry":"/dev/disk42"},{"dev-entry":"/dev/disk42s2"}]}`
		resize   = "/usr/sbin/diskutil apfs resizeContainer /dev/disk42s2 0"
		detach   = "/usr/bin/hdiutil detach /dev/disk42"
	)
	var staged string
	attach := func(name string, args ...string) ([]byte, error) {
		staged = args[len(args)-1]
		if name != "/usr/bin/hdiutil" || args[0] != "attach" ||
			filepath.Dir(filepath.Dir(staged)) != filepath.Dir(image) || staged == image {
			t.Fatalf("unexpected attach: %s %v", name, args)
		}
		checkPreparedDisk(t, staged, newSize)
		return []byte(response), nil
	}
	detachErr := errors.New("simulated detach failure")
	var commands []string
	failDetach := true
	run := func(name string, args ...string) error {
		command := name + " " + strings.Join(args, " ")
		commands = append(commands, command)
		if command == detach && failDetach {
			return detachErr
		}
		return nil
	}
	if err := grow(image, target, attach, run); !errors.Is(err, detachErr) {
		t.Fatalf("Grow = %v, want detach failure", err)
	}
	if !reflect.DeepEqual(commands, []string{resize, detach}) {
		t.Fatalf("commands: %v", commands)
	}
	after, err := os.Stat(image)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(original, after) || after.Size() != original.Size() {
		t.Fatalf("original image changed: size %d, want %d", after.Size(), original.Size())
	}
	got, err := os.ReadFile(image)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("original image contents changed: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(staged)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging directory still present: %v", err)
	}

	failDetach, commands = false, nil
	if err := grow(image, target, attach, run); err != nil {
		t.Fatalf("retry to the same target: %v", err)
	}
	if !reflect.DeepEqual(commands, []string{resize, detach}) {
		t.Fatalf("retry commands: %v", commands)
	}
	checkPreparedDisk(t, image, newSize)
}

func checkPreparedDisk(t *testing.T, image string, size int64) {
	t.Helper()
	f, err := os.Open(image)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != size {
		t.Fatalf("image size = %d, want %d", info.Size(), size)
	}
	if _, err := readLayout(f, size, size+GiB); err != nil {
		t.Fatalf("prepared GPT: %v", err)
	}
}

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
