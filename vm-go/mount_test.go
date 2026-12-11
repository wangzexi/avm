//go:build darwin && arm64

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runMountScript runs the guest's script with the commands that touch the
// system replaced by ones that only write down what they were asked.
func runMountScript(t *testing.T, home, alreadyMounted string, folders ...string) string {
	t.Helper()
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	for name, body := range map[string]string{
		"mount":     "cat '" + bin + "/table'",
		"mount_nfs": `shift 2; echo "mount $1 $2" >>'` + log + `'`,
		"umount":    `echo "umount $1" >>'` + log + `'`,
		"quiet":     "exit 0",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "table"), []byte(alreadyMounted), 0644); err != nil {
		t.Fatal(err)
	}
	fake := func(name string) string { return "'" + bin + "/" + name + "'" }
	script := strings.NewReplacer(
		"/sbin/mount_nfs", fake("mount_nfs"), "/sbin/umount", fake("umount"), "/sbin/mount", fake("mount"),
		"/usr/bin/defaults", fake("quiet"), "/usr/bin/killall", fake("quiet")).Replace(mountScript)
	command := exec.Command("/bin/sh", append([]string{"-c", script, "avm", "1", "/X"}, folders...)...)
	command.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	if out, err := command.CombinedOutput(); err != nil || len(out) != 0 {
		t.Fatalf("%v: %s", err, out)
	}
	data, _ := os.ReadFile(log)
	return strings.ReplaceAll(string(data), home, "~")
}

func TestGuestNeverHidesItsOwnFiles(t *testing.T) {
	home := t.TempDir()
	for _, file := range []string{"Desktop/.DS_Store", "Desktop/.localized", "Documents/mine.txt", "Downloads/.hidden"} {
		if err := os.MkdirAll(filepath.Join(home, filepath.Dir(file)), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, file), nil, 0644); err != nil {
			t.Fatal(err)
		}
	}
	// The shortcut an earlier version left must not count as the guest's file.
	if err := os.Symlink(home+"/AVMShared", home+"/Desktop/Host"); err != nil {
		t.Fatal(err)
	}
	got := runMountScript(t, home, "", "Desktop", "Desktop", "Documents", "Documents", "Downloads", "Downloads", "work", "code/work", "Disk", "")
	want := `mount host:/X/Desktop ~/Desktop
mount host:/X/Documents ~/AVMShared/Documents
mount host:/X/Downloads ~/AVMShared/Downloads
mount host:/X/work ~/code/work
mount host:/X/Disk ~/AVMShared/Disk
`
	if got != want {
		t.Errorf("got:\n%s", got)
	}
}

func TestGuestUnmountsWhatIsNoLongerShared(t *testing.T) {
	home := t.TempDir()
	table := "host:/X/Desktop on " + home + "/Desktop (nfs, nobrowse)\n" +
		"host:/X/My Photos on " + home + "/My Photos (nfs, nobrowse)\n" +
		"/dev/disk1 on / (apfs)\n"
	if got := runMountScript(t, home, table, "Desktop", "Desktop"); got != "umount ~/My Photos\n" {
		t.Errorf("got:\n%s", got)
	}
}
