// Package share serves the host folders the user ticked to the guest over NFS.
package share

import (
	"cmp"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"local.avm/vm/internal/profile"
)

// saved is the sharing part of the settings file.
type saved struct {
	Folders []Folder `json:"folders"`
}

// Folder is one entry of the file sharing menu.
type Folder struct {
	Path string `json:"path"`
	On   bool   `json:"on"`
}

// presets are always offered.
func presets(home string) []struct {
	Folder
	Label string
} {
	return []struct {
		Folder
		Label string
	}{
		{Folder{filepath.Join(home, "Desktop"), true}, "桌面"},
		{Folder{filepath.Join(home, "Documents"), true}, "文稿"},
		{Folder{filepath.Join(home, "Downloads"), true}, "下载"},
	}
}

// Allowed reports whether dir may be shared. The home folder's Library, the
// data folders ~/.avm and ~/.avm-dev and the profile at root hold the settings
// that confine a guest and the data of the host's programs: a guest that can
// write there can lift its own limits or run code on the host. So neither they
// nor any folder containing them is shared. Both data folders are named because
// one installation's guest must not reach the other either.
func Allowed(root, home, dir string) bool {
	private := []string{filepath.Join(home, "Library"), filepath.Join(home, ".avm"), filepath.Join(home, ".avm-dev")}
	// The data volume is a second way to the same files that is not a link.
	for _, path := range private {
		private = append(private, filepath.Join("/System/Volumes/Data", path))
	}
	for _, path := range append(private, root) {
		if within(path, dir) || within(dir, path) {
			return false
		}
	}
	return true
}

// within reports whether path is dir or inside it. It compares files rather
// than names, which differ in case or go through links.
func within(path, dir string) bool {
	want, err := os.Stat(dir)
	if err != nil {
		return false
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	for {
		if info, err := os.Stat(path); err == nil && os.SameFile(info, want) {
			return true
		}
		parent := filepath.Dir(path)
		if parent == path {
			return false
		}
		path = parent
	}
}

// Label is how the menu names a folder.
func Label(home, path string) string {
	for _, p := range presets(home) {
		if p.Path == path {
			return p.Label
		}
	}
	if rest, ok := strings.CutPrefix(path, home+"/"); ok {
		return "~/" + rest
	}
	return path
}

// Load returns the folders of the profile at root: the presets, then the ones
// the user added. Saved folders that are not Allowed are dropped.
func Load(root, home string) ([]Folder, error) {
	var folders []Folder
	for _, p := range presets(home) {
		folders = append(folders, p.Folder)
	}
	var stored saved
	if err := profile.LoadSettings(root, &stored); err != nil {
		return nil, err
	}
	for _, f := range stored.Folders {
		if !filepath.IsAbs(f.Path) {
			return nil, errors.New("shared folder paths must be absolute")
		}
		if i := slices.IndexFunc(folders, func(x Folder) bool { return x.Path == f.Path }); i >= 0 {
			folders[i].On = f.On
		} else if Allowed(root, home, f.Path) {
			folders = append(folders, f)
		}
	}
	return folders, nil
}

// Save replaces the profile's folder list.
func Save(root string, folders []Folder) error {
	return profile.SaveSettings(root, saved{folders})
}

// Mount is one ticked folder as the guest mounts it.
type Mount struct {
	// Name is the folder's part of the export path.
	Name string
	// Home is the path below the home folder, where the guest puts it too. It
	// is empty for a folder elsewhere.
	Home string
}

// Mounts lists what the guest should mount, a folder before those inside it.
func Mounts(home string, folders []Folder) []Mount {
	byName := names(folders)
	order := slices.SortedFunc(maps.Keys(byName), func(a, b string) int {
		return cmp.Or(cmp.Compare(len(byName[a]), len(byName[b])), cmp.Compare(a, b))
	})
	var mounts []Mount
	for _, name := range order {
		rest, _ := strings.CutPrefix(byName[name], home+"/")
		if rest == byName[name] {
			rest = ""
		}
		mounts = append(mounts, Mount{name, rest})
	}
	return mounts
}

// GuestPath is where the guest has, or would have, the shared folder at path.
func GuestPath(home string, folders []Folder, path string) string {
	if rest, ok := strings.CutPrefix(path, home+"/"); ok {
		return "~/" + rest
	}
	for name, dir := range names(folders) {
		if dir == path {
			return "/Users/Shared/" + name
		}
	}
	return "/Users/Shared/" + filepath.Base(path)
}

// names gives every ticked folder its name in the export.
func names(folders []Folder) map[string]string {
	result := map[string]string{}
	for _, f := range folders {
		if !f.On {
			continue
		}
		base := filepath.Base(f.Path)
		if base == "/" {
			base = "Mac"
		}
		name := base
		for n := 2; result[name] != ""; n++ {
			name = base + "-" + strconv.Itoa(n)
		}
		result[name] = f.Path
	}
	return result
}
