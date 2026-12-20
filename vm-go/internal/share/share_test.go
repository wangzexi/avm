package share

import (
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/willscott/go-nfs-client/nfs"
	"github.com/willscott/go-nfs-client/nfs/rpc"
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

func TestMountedShare(t *testing.T) {
	base := t.TempDir()
	write(t, base+"/shared/a.txt", "first")
	write(t, base+"/private/b.txt", "private")
	var f FS
	if err := f.Set([]Folder{{base + "/shared", true}}); err != nil {
		t.Fatal(err)
	}
	server, err := Serve(&f, base)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client, err := rpc.DialTCP("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(server.Port)), false)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	mount := nfs.Mount{Client: client}
	for _, path := range []string{server.Export, "/wrong/shared", server.Export + "/private"} {
		if _, err := mount.Mount(path, rpc.AuthNull); err == nil || err.Error() != "MNT3ERR_ACCES" {
			t.Fatalf("mount %q: got %v, want MNT3ERR_ACCES", path, err)
		}
	}
	folder, err := mount.Mount(server.Export+"/shared", rpc.AuthNull)
	if err != nil {
		t.Fatal(err)
	}
	read := func(path, want string) *nfs.File {
		t.Helper()
		opened, err := folder.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(opened)
		if err != nil || string(data) != want {
			t.Fatalf("%s: got %q, %v, want %q", path, data, err, want)
		}
		return opened
	}
	read("a.txt", "first")

	// 编辑器可能通过重命名来替换文件。
	write(t, base+"/shared/a.tmp", "second")
	if err := os.Rename(base+"/shared/a.tmp", base+"/shared/a.txt"); err != nil {
		t.Fatal(err)
	}
	oldHandle := read("a.txt", "second")

	if _, err := folder.Mkdir("sub", 0755); err != nil {
		t.Fatal(err)
	}
	file, err := folder.OpenFile("sub/from-guest.txt", 0644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(file, "written"); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	_, handle, err := folder.Lookup("sub/from-guest.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := folder.SetAttr(handle, nfs.Sattr3{Mode: nfs.SetMode{SetIt: true, Mode: 0755}}); err != nil {
		t.Fatal(err)
	}
	if err := folder.Rename("sub/from-guest.txt", "sub/moved.txt"); err != nil {
		t.Fatal(err)
	}
	moved := base + "/shared/sub/moved.txt"
	if info, err := os.Stat(moved); err != nil || info.Mode().Perm() != 0755 {
		t.Fatalf("host file mode: %v, %v", info, err)
	}
	if data, err := os.ReadFile(moved); err != nil || string(data) != "written" {
		t.Fatalf("host view: got %q, %v", data, err)
	}
	if err := folder.Symlink("moved.txt", "sub/link"); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(base + "/shared/sub/link"); err != nil || target != "moved.txt" {
		t.Fatalf("host link: %q, %v", target, err)
	}
	if err := folder.Remove("sub/link"); err != nil {
		t.Fatal(err)
	}
	if err := folder.Remove("sub/moved.txt"); err != nil {
		t.Fatal(err)
	}
	if err := folder.RmDir("sub"); err != nil {
		t.Fatal(err)
	}

	if err := f.Set(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := folder.Open("a.txt"); !nfs.IsNotDirError(err) {
		t.Errorf("lookup through revoked mount: got %v, want NFS3ERR_NOTDIR", err)
	}
	if n, err := oldHandle.ReadAt(make([]byte, 16), 0); n != 0 || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("read through revoked handle: got %d bytes, %v, want not found", n, err)
	}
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

// An NFSv4 client starts at "/": nothing is listed there and only the export
// exists, so the export stays the password it is for v3.
func TestV4RootShowsOnlyTheExport(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "docs", "a.txt"), "a")
	f := &FS{}
	if err := f.Set([]Folder{{filepath.Join(dir, "docs"), true}}); err != nil {
		t.Fatal(err)
	}
	g := gate{f, "/secret"}
	if list, err := g.ReadDir("/"); err != nil || len(list) != 0 {
		t.Fatalf("root lists %v, %v", list, err)
	}
	if _, err := g.Lstat("/guess"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a wrong name: %v", err)
	}
	if _, err := g.Lstat("/guess/docs/a.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a wrong export: %v", err)
	}
	if list, err := g.ReadDir("/secret"); err != nil || len(list) != 1 || list[0].Name() != "docs" {
		t.Fatalf("export lists %v, %v", list, err)
	}
	if info, err := g.Lstat("/secret/docs/a.txt"); err != nil || info.Size() != 1 {
		t.Fatalf("file: %v, %v", info, err)
	}
	if err := g.Remove("/secret"); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("removing the export: %v", err)
	}
	if _, err := g.OpenFile("/secret/docs/b.txt", os.O_RDWR|os.O_CREATE, 0644); err != nil {
		t.Fatal(err)
	}
}

// Looking a name up in a directory that was opened a moment ago must still
// show what changed: at once for what the guest does through here, within
// dirLife for what happens on the host.
func TestKeptDirectoriesFollowChanges(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "docs", "sub", "a.txt"), "a")
	f := &FS{}
	if err := f.Set([]Folder{{filepath.Join(dir, "docs"), true}}); err != nil {
		t.Fatal(err)
	}
	view := f.view("docs")
	if _, err := view.Lstat("sub/a.txt"); err != nil {
		t.Fatal(err)
	}
	if err := view.Rename("sub", "moved"); err != nil {
		t.Fatal(err)
	}
	if _, err := view.Lstat("moved/a.txt"); err != nil {
		t.Fatalf("after the guest renamed the directory: %v", err)
	}
	if _, err := view.Lstat("sub/a.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("old name after the guest renamed the directory: %v", err)
	}
	if err := view.Remove("moved/a.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := view.Lstat("moved/a.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("after the guest removed the file: %v", err)
	}
	// The host renames a directory the guest has just looked into.
	write(t, filepath.Join(dir, "docs", "moved", "b.txt"), "b")
	if _, err := view.Lstat("moved/b.txt"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "docs", "moved"), filepath.Join(dir, "docs", "host")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(dirLife + 50*time.Millisecond)
	if _, err := view.Lstat("host/b.txt"); err != nil {
		t.Fatalf("host renamed directory: %v", err)
	}
	if _, err := view.Lstat("moved/b.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("old name after the host renamed the directory: %v", err)
	}
}

// Many goroutines using, retiring and closing kept directories at the same
// time must not race or use a closed one.
func TestKeptDirectoriesAreSafeToShare(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < dirKeep+20; i++ {
		write(t, filepath.Join(dir, "docs", strconv.Itoa(i), "f"), "x")
	}
	f := &FS{}
	if err := f.Set([]Folder{{filepath.Join(dir, "docs"), true}}); err != nil {
		t.Fatal(err)
	}
	view := f.view("docs")
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 600; n++ {
				i := (n*7 + g*13) % (dirKeep + 20)
				if _, err := view.Lstat(strconv.Itoa(i) + "/f"); err != nil {
					t.Error(err)
					return
				}
				if n%100 == 0 {
					time.Sleep(dirLife)
				}
			}
		}()
	}
	wg.Wait()
}
