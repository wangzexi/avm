package share

import (
	"os"
	"path"
	"strings"
	"time"

	billy "github.com/go-git/go-billy/v5"
)

// gate is the root NFSv4 starts from: a v4 client does not ask to mount a
// path, it walks down from "/". Nothing is listed there, and the only name
// that exists is the export, so as with v3 the unguessable name is the
// password. Below the export are the shared folders.
type gate struct {
	files  *FS
	export string // with its leading slash
}

// inner turns a path under the gate into one of the shared folders' file
// system, or fails for any name other than the export.
func (g gate) inner(name string) (string, bool, error) {
	clean := path.Clean("/" + name)
	switch {
	case clean == "/":
		return "/", true, nil
	case clean == g.export:
		return "/", false, nil
	case strings.HasPrefix(clean, g.export+"/"):
		return strings.TrimPrefix(clean, g.export), false, nil
	}
	return "", false, &os.PathError{Op: "open", Path: name, Err: os.ErrNotExist}
}

func (g gate) Lstat(name string) (os.FileInfo, error) {
	inner, top, err := g.inner(name)
	if err != nil {
		return nil, err
	}
	if top {
		return topInfo{time.Time{}}, nil
	}
	info, err := g.files.Lstat(inner)
	if err == nil && inner == "/" {
		info = renamed{info, path.Base(g.export)}
	}
	return info, err
}

func (g gate) Stat(name string) (os.FileInfo, error) { return g.Lstat(name) }

func (g gate) ReadDir(name string) ([]os.FileInfo, error) {
	inner, top, err := g.inner(name)
	if err != nil {
		return nil, err
	}
	if top {
		return nil, nil
	}
	return g.files.ReadDir(inner)
}

// open runs an operation on the file system below the export; the top and the
// export itself cannot be changed.
func (g gate) below(name string) (string, error) {
	inner, top, err := g.inner(name)
	if err != nil {
		return "", err
	}
	if top {
		return "", &os.PathError{Op: "write", Path: name, Err: os.ErrPermission}
	}
	return inner, nil
}

func (g gate) OpenFile(name string, flag int, perm os.FileMode) (billy.File, error) {
	inner, err := g.below(name)
	if err != nil {
		return nil, err
	}
	return g.files.OpenFile(inner, flag, perm)
}

func (g gate) Open(name string) (billy.File, error) { return g.OpenFile(name, os.O_RDONLY, 0) }

func (g gate) Create(name string) (billy.File, error) {
	return g.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0666)
}

func (g gate) Rename(from, to string) error {
	a, err := g.below(from)
	if err != nil {
		return err
	}
	b, err := g.below(to)
	if err != nil {
		return err
	}
	return g.files.Rename(a, b)
}

func (g gate) Remove(name string) error {
	inner, err := g.below(name)
	if err != nil {
		return err
	}
	return g.files.Remove(inner)
}

func (g gate) MkdirAll(name string, perm os.FileMode) error {
	inner, err := g.below(name)
	if err != nil {
		return err
	}
	return g.files.MkdirAll(inner, perm)
}

func (g gate) Symlink(target, link string) error {
	inner, err := g.below(link)
	if err != nil {
		return err
	}
	return g.files.Symlink(target, inner)
}

func (g gate) Readlink(name string) (string, error) {
	inner, err := g.below(name)
	if err != nil {
		return "", err
	}
	return g.files.Readlink(inner)
}

func (g gate) Chmod(name string, mode os.FileMode) error {
	inner, err := g.below(name)
	if err != nil {
		return err
	}
	return g.files.Chmod(inner, mode)
}

func (g gate) Chtimes(name string, accessed, modified time.Time) error {
	inner, err := g.below(name)
	if err != nil {
		return err
	}
	return g.files.Chtimes(inner, accessed, modified)
}

func (gate) Chown(string, int, int) error  { return nil }
func (gate) Lchown(string, int, int) error { return nil }

func (gate) Join(parts ...string) string                 { return path.Join(parts...) }
func (gate) Root() string                                { return "/" }
func (gate) Chroot(string) (billy.Filesystem, error)     { return nil, billy.ErrNotSupported }
func (gate) TempFile(string, string) (billy.File, error) { return nil, billy.ErrNotSupported }
