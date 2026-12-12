package share

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}

func entries(t *testing.T, f *FS, path string) []string {
	t.Helper()
	list, err := f.ReadDir(path)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range list {
		names = append(names, e.Name())
	}
	return names
}

func TestConfigDefaultsAndRemembersChoices(t *testing.T) {
	root, home := t.TempDir(), "/Users/someone"
	folders, err := Load(root, home)
	if err != nil {
		t.Fatal(err)
	}
	on := names(folders)
	if len(on) != 3 || on["Desktop"] == "" || on["Documents"] == "" || on["Downloads"] == "" {
		t.Fatalf("default shares: %v", on)
	}
	folders[0].On = false
	folders = append(folders, Folder{"/Volumes/x/Documents", true})
	if err := Save(root, folders); err != nil {
		t.Fatal(err)
	}
	again, err := Load(root, home)
	if err != nil || !slices.Equal(again, folders) {
		t.Fatalf("got %v, %v", again, err)
	}
	if on := names(again); on["Desktop"] != "" || on["Documents-2"] != "/Volumes/x/Documents" {
		t.Fatalf("names: %v", on)
	}
}

func TestPrivateFoldersAreNeverShared(t *testing.T) {
	base := t.TempDir()
	home := base + "/home"
	root := home + "/.avm"
	elsewhere := base + "/profile/data"
	for _, dir := range []string{root, elsewhere, home + "/Library", home + "/Projects"} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(home, base+"/link"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(home+"/.avm-dev", 0700); err != nil {
		t.Fatal(err)
	}
	private := []string{"/", base, home, base + "/link", home + "/Library", home + "/.avm-dev", root, base + "/link/Library"}
	for _, dir := range private {
		if Allowed(root, home, dir) {
			t.Errorf("%s may be shared", dir)
		}
	}
	// A profile kept outside the home folder is protected too, and neither it
	// nor any other profile may reach the installed application's data.
	if Allowed(elsewhere, home, root) {
		t.Errorf("%s may be shared by another profile", root)
	}
	for _, dir := range []string{elsewhere, base + "/profile"} {
		if Allowed(elsewhere, home, dir) {
			t.Errorf("%s may be shared", dir)
		}
	}
	if !Allowed(root, home, home+"/Projects") {
		t.Error("an ordinary folder is refused")
	}

	// A list saved by hand or by an older version is not trusted.
	if err := Save(root, []Folder{{home, true}, {home + "/Library", true}, {home + "/Projects", true}}); err != nil {
		t.Fatal(err)
	}
	folders, err := Load(root, home)
	if err != nil || len(folders) != 4 || folders[3].Path != home+"/Projects" {
		t.Fatalf("loaded %v, %v", folders, err)
	}
}

func TestOnlyTickedFoldersAreReachable(t *testing.T) {
	base := t.TempDir()
	write(t, base+"/shared/inside.txt", "in")
	write(t, base+"/private/secret.txt", "out")
	for link, target := range map[string]string{"absolute": base + "/private", "relative": "../private"} {
		if err := os.Symlink(target, base+"/shared/"+link); err != nil {
			t.Fatal(err)
		}
	}
	var f FS
	if err := f.Set([]Folder{{base + "/shared", true}, {base + "/private", false}}); err != nil {
		t.Fatal(err)
	}
	if got := entries(t, &f, ""); !slices.Equal(got, []string{"shared"}) {
		t.Fatalf("top directory: %v", got)
	}
	for _, path := range []string{"private/secret.txt", "shared/../private/secret.txt", "shared/absolute/secret.txt", "shared/relative/secret.txt"} {
		if opened, err := f.Open(path); err == nil {
			opened.Close()
			t.Errorf("%s is readable", path)
		}
	}
	// The link itself is visible; the guest resolves it in its own system.
	if target, err := f.Readlink("shared/relative"); err != nil || target != "../private" {
		t.Errorf("readlink: %q %v", target, err)
	}
	for _, err := range []error{f.Remove("shared"), f.MkdirAll("new", 0755), f.Rename("shared", "other")} {
		if !errors.Is(err, fs.ErrPermission) && !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("top directory was changed: %v", err)
		}
	}
	if err := f.Set(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Open("shared/inside.txt"); err == nil {
		t.Error("still readable after unticking")
	}
}

// Mounts the server with the system's NFS client, which needs no root.
func TestMountedShare(t *testing.T) {
	base := t.TempDir()
	write(t, base+"/shared/a.txt", "first")
	write(t, base+"/extra/b.txt", "extra")
	var f FS
	if err := f.Set([]Folder{{base + "/shared", true}}); err != nil {
		t.Fatal(err)
	}
	server, err := Serve(&f, base)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	port := strconv.Itoa(server.Port)
	options := "vers=3,tcp,port=" + port + ",mountport=" + port + ",locallocks,soft,timeo=30,retrans=2,actimeo=1"
	mnt := t.TempDir()
	if out, err := exec.Command("/sbin/mount_nfs", "-o", options, "127.0.0.1:/wrong", mnt).CombinedOutput(); err == nil {
		exec.Command("/sbin/umount", "-f", mnt).Run()
		t.Fatalf("mounted without the secret path: %s", out)
	}
	if out, err := exec.Command("/sbin/mount_nfs", "-o", options, "127.0.0.1:"+server.Export, mnt).CombinedOutput(); err != nil {
		t.Skipf("cannot mount here: %v %s", err, out)
	}
	defer exec.Command("/sbin/umount", "-f", mnt).Run()
	read := func(path string) string {
		opened, err := os.Open(path)
		if err != nil {
			return err.Error()
		}
		defer opened.Close()
		data, _ := io.ReadAll(opened)
		return string(data)
	}
	eventually := func(path, want string) {
		t.Helper()
		for start := time.Now(); read(path) != want; time.Sleep(100 * time.Millisecond) {
			if time.Since(start) > 5*time.Second {
				t.Fatalf("%s: got %q, want %q", path, read(path), want)
			}
		}
	}
	eventually(mnt+"/shared/a.txt", "first")

	// The case virtio-fs got wrong: the host replaces a file by renaming.
	write(t, base+"/shared/a.tmp", "second")
	if err := os.Rename(base+"/shared/a.tmp", base+"/shared/a.txt"); err != nil {
		t.Fatal(err)
	}
	eventually(mnt+"/shared/a.txt", "second")

	write(t, mnt+"/shared/sub/from-guest.txt", "written")
	if err := os.Chmod(mnt+"/shared/sub/from-guest.txt", 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(mnt+"/shared/sub/from-guest.txt", mnt+"/shared/sub/moved.sh"); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(base + "/shared/sub/moved.sh"); err != nil || info.Mode().Perm() != 0755 {
		t.Fatalf("host view: %v %v", info, err)
	}
	if err := os.Symlink("moved.sh", mnt+"/shared/sub/link"); err != nil {
		t.Fatal(err)
	}
	eventually(mnt+"/shared/sub/link", "written")
	if err := os.RemoveAll(mnt + "/shared/sub"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(base + "/shared/sub"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("not removed on the host: %v", err)
	}

	// Ticking another folder shows up without remounting.
	if err := f.Set([]Folder{{base + "/shared", true}, {base + "/extra", true}}); err != nil {
		t.Fatal(err)
	}
	eventually(mnt+"/extra/b.txt", "extra")
}

func TestGuestMountsHomeFoldersAtTheSamePlace(t *testing.T) {
	got := Mounts("/Users/me", []Folder{
		{"/Users/me/work/project", true},
		{"/Users/me/Desktop", true},
		{"/Users/me/Documents", false},
		{"/Volumes/disk/Photos", true},
		{"/Users/me/work", true},
	})
	want := []Mount{{"work", "work"}, {"Desktop", "Desktop"}, {"Photos", ""}, {"project", "work/project"}}
	if !slices.Equal(got, want) {
		t.Errorf("got %v", got)
	}
	disks := []Folder{{"/Volumes/a/Photos", true}, {"/Volumes/b/Photos", true}}
	for path, want := range map[string]string{"/Users/me/Desktop": "~/Desktop", "/Volumes/b/Photos": "/Users/Shared/Photos-2"} {
		if shown := GuestPath("/Users/me", disks, path); shown != want {
			t.Errorf("%s is shown at %s", path, shown)
		}
	}
}

func TestOneFolderCanBeMountedByItself(t *testing.T) {
	base := t.TempDir()
	write(t, base+"/desk/a.txt", "a")
	write(t, base+"/docs/b.txt", "b")
	var all FS
	if err := all.Set([]Folder{{base + "/desk", true}, {base + "/docs", true}}); err != nil {
		t.Fatal(err)
	}
	desk := all.view("desk")
	if desk == nil || desk != all.view("desk") || all.view("nothing") != nil {
		t.Fatal("views")
	}
	if got := entries(t, desk, ""); !slices.Equal(got, []string{"a.txt"}) {
		t.Fatalf("the folder shows %v", got)
	}
	made, err := desk.Create("new.txt")
	if err != nil {
		t.Fatal(err)
	}
	made.Close()
	if err := desk.Chmod("new.txt", 0600); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(base + "/desk/new.txt"); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("not written to the folder: %v", err)
	}
	// Neither the folder itself nor its neighbours can be reached from it.
	if desk.Remove("") == nil {
		t.Error("removed the shared folder")
	}
	if _, err := desk.Stat("../docs/b.txt"); err == nil {
		t.Error("reached another folder")
	}
	if err := all.Set([]Folder{{base + "/docs", true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := desk.Stat("a.txt"); err == nil {
		t.Error("still readable after being switched off")
	}
}
