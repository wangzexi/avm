package share

import (
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	billy "github.com/go-git/go-billy/v5"
)

// FS is a read-only top directory holding one directory per ticked folder.
// Everything below goes through os.Root, so neither a symlink nor a crafted
// request reaches outside the ticked folders.
type FS struct {
	mu      sync.RWMutex
	roots   map[string]*os.Root
	changed time.Time
	// A view of one folder has the whole share as parent and the folder's name
	// as only; its top directory is that folder.
	parent *FS
	only   string
	views  map[string]*FS
}

// view returns the file system of one shared folder, the same one every time,
// or nil if no folder of that name is shared.
func (f *FS) view(name string) *FS {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.roots[name] == nil {
		return nil
	}
	if f.views == nil {
		f.views = map[string]*FS{}
	}
	if f.views[name] == nil {
		f.views[name] = &FS{parent: f, only: name}
	}
	return f.views[name]
}

// Set replaces the shared folders. A folder that cannot be opened is left out
// and reported.
func (f *FS) Set(folders []Folder) error {
	roots := map[string]*os.Root{}
	var failed error
	for name, dir := range names(folders) {
		root, err := os.OpenRoot(dir)
		if err != nil {
			failed = err
			continue
		}
		roots[name] = root
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	// The old roots are not closed: requests in flight may still use them.
	f.roots, f.changed = roots, time.Now()
	return failed
}

// locate splits a path into the shared folder it is in and the rest. The top
// directory itself has a nil root.
func (f *FS) locate(name string) (*os.Root, string, error) {
	clean := strings.TrimPrefix(path.Clean("/"+name), "/")
	shared := f
	if f.parent != nil {
		shared, clean = f.parent, path.Join(f.only, clean)
	}
	if clean == "" {
		return nil, "", nil
	}
	top, rest, _ := strings.Cut(clean, "/")
	shared.mu.RLock()
	defer shared.mu.RUnlock()
	root := shared.roots[top]
	if root == nil {
		return nil, "", &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	if rest == "" {
		rest = "."
	}
	return root, rest, nil
}

// inside is locate for operations that change something: neither the top
// directory nor a shared folder itself can be replaced.
func (f *FS) inside(name string) (*os.Root, string, error) {
	root, rest, err := f.locate(name)
	if err == nil && (root == nil || rest == ".") {
		err = &fs.PathError{Op: "write", Path: name, Err: fs.ErrPermission}
	}
	return root, rest, err
}

type topInfo struct{ modified time.Time }

func (topInfo) Name() string         { return "/" }
func (topInfo) Size() int64          { return 0 }
func (topInfo) Mode() fs.FileMode    { return fs.ModeDir | 0755 }
func (t topInfo) ModTime() time.Time { return t.modified }
func (topInfo) IsDir() bool          { return true }
func (topInfo) Sys() any             { return nil }

type renamed struct {
	fs.FileInfo
	name string
}

func (r renamed) Name() string { return r.name }

// Lstat never follows a link: the guest resolves links itself.
func (f *FS) Lstat(name string) (os.FileInfo, error) {
	root, rest, err := f.locate(name)
	if err != nil {
		return nil, err
	}
	if root == nil {
		f.mu.RLock()
		defer f.mu.RUnlock()
		return topInfo{f.changed}, nil
	}
	if rest == "." {
		info, err := root.Stat(".")
		if err != nil {
			return nil, err
		}
		return renamed{info, path.Base(name)}, nil
	}
	return inDir(root, rest, func(dir *os.Root, name string) (os.FileInfo, error) { return dir.Lstat(name) })
}

func (f *FS) Stat(name string) (os.FileInfo, error) { return f.Lstat(name) }

func (f *FS) ReadDir(name string) ([]os.FileInfo, error) {
	root, rest, err := f.locate(name)
	if err != nil {
		return nil, err
	}
	var entries []os.FileInfo
	if root == nil {
		f.mu.RLock()
		shared := slices.Sorted(maps.Keys(f.roots))
		f.mu.RUnlock()
		for _, entry := range shared {
			if info, err := f.Lstat(entry); err == nil {
				entries = append(entries, info)
			}
		}
		return entries, nil
	}
	opened, err := root.Open(rest)
	if err != nil {
		return nil, err
	}
	defer opened.Close()
	found, err := opened.Readdirnames(-1)
	if err != nil && err != io.EOF {
		return nil, err
	}
	slices.Sort(found)
	for _, entry := range found {
		// An entry removed since the listing is skipped.
		if info, err := inDir(root, path.Join(rest, entry), func(dir *os.Root, name string) (os.FileInfo, error) { return dir.Lstat(name) }); err == nil {
			entries = append(entries, info)
		}
	}
	return entries, nil
}

type file struct{ *os.File }

func (file) Lock() error   { return nil }
func (file) Unlock() error { return nil }

func (f *FS) OpenFile(name string, flag int, perm os.FileMode) (billy.File, error) {
	root, rest, err := f.inside(name)
	if err != nil {
		return nil, err
	}
	// O_NONBLOCK keeps a named pipe from stalling the server.
	opened, err := inDir(root, rest, func(dir *os.Root, name string) (*os.File, error) {
		return dir.OpenFile(name, flag|syscall.O_NONBLOCK, perm.Perm())
	})
	if err != nil {
		return nil, err
	}
	return file{opened}, nil
}

func (f *FS) Open(name string) (billy.File, error) { return f.OpenFile(name, os.O_RDONLY, 0) }

func (f *FS) Create(name string) (billy.File, error) {
	return f.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0666)
}

func (f *FS) Rename(from, to string) error {
	root, oldName, err := f.inside(from)
	if err != nil {
		return err
	}
	other, newName, err := f.inside(to)
	if err != nil {
		return err
	}
	if root != other {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: syscall.EXDEV}
	}
	// A directory that moves takes the ones below it along.
	dirs.forget(root, oldName)
	dirs.forget(root, newName)
	return root.Rename(oldName, newName)
}

func (f *FS) Remove(name string) error {
	root, rest, err := f.inside(name)
	if err != nil {
		return err
	}
	dirs.forget(root, rest)
	_, err = inDir(root, rest, func(dir *os.Root, name string) (struct{}, error) { return struct{}{}, dir.Remove(name) })
	return err
}

func (f *FS) MkdirAll(name string, perm os.FileMode) error {
	root, rest, err := f.inside(name)
	if err != nil {
		return err
	}
	return root.MkdirAll(rest, perm.Perm())
}

func (f *FS) Symlink(target, link string) error {
	root, rest, err := f.inside(link)
	if err != nil {
		return err
	}
	return root.Symlink(target, rest)
}

func (f *FS) Readlink(name string) (string, error) {
	root, rest, err := f.inside(name)
	if err != nil {
		return "", err
	}
	return root.Readlink(rest)
}

func (f *FS) Chmod(name string, mode os.FileMode) error {
	root, rest, err := f.inside(name)
	if err != nil {
		return err
	}
	_, err = inDir(root, rest, func(dir *os.Root, name string) (struct{}, error) { return struct{}{}, dir.Chmod(name, mode) })
	return err
}

// Ownership stays with the host user.
func (f *FS) Chown(string, int, int) error  { return nil }
func (f *FS) Lchown(string, int, int) error { return nil }

func (f *FS) Chtimes(name string, accessed, modified time.Time) error {
	root, rest, err := f.inside(name)
	if err != nil {
		return err
	}
	_, err = inDir(root, rest, func(dir *os.Root, name string) (struct{}, error) {
		return struct{}{}, dir.Chtimes(name, accessed, modified)
	})
	return err
}

func (f *FS) Join(parts ...string) string { return path.Join(parts...) }
func (f *FS) Root() string                { return "/" }

func (f *FS) Chroot(string) (billy.Filesystem, error) { return nil, billy.ErrNotSupported }

func (f *FS) TempFile(string, string) (billy.File, error) { return nil, billy.ErrNotSupported }
