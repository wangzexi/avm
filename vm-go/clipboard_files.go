//go:build darwin && arm64

package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"local.avm/vm/internal/share"
)

const (
	maxClipboardFiles = 2 << 30
	fileTimeout       = 10 * time.Minute
	// guestClipboardCache is below the guest's home folder.
	guestClipboardCache = "Library/Caches/avm-clipboard"
)

// sharedPair is a shared folder as each side names it.
type sharedPair struct{ host, guest string }

// translate maps a path inside a shared folder to the other side's name for it.
func translate(path string, pairs []sharedPair, fromGuest bool) (string, bool) {
	path = filepath.Clean(path)
	best, result := 0, ""
	for _, p := range pairs {
		from, to := p.host, p.guest
		if fromGuest {
			from, to = p.guest, p.host
		}
		rest, ok := strings.CutPrefix(path, from)
		if ok && (rest == "" || rest[0] == '/') && len(from) > best {
			best, result = len(from), to+rest
		}
	}
	return result, best > 0
}

// inside reports whether path, with every link followed, is still in a shared
// folder. The guest can make links in one, so its name for a file proves
// nothing about where the file is.
func inside(path string, pairs []sharedPair) bool {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	for _, p := range pairs {
		dir, err := filepath.EvalSymlinks(p.host)
		if err == nil && (real == dir || strings.HasPrefix(real, dir+"/")) {
			return true
		}
	}
	return false
}

// files moves copied files from one side to the other.
type files struct {
	host, guest *board
	// hostCache is where files from the guest are put.
	hostCache string
	// shared lists the folders both sides already see.
	shared func(guestHome string) ([]sharedPair, error)
}

// sharedFolders is what the profile at root shares, under both names.
func sharedFolders(root, guestHome string) ([]sharedPair, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	folders, err := share.Load(root, home)
	if err != nil {
		return nil, err
	}
	var pairs []sharedPair
	for _, f := range folders {
		if !f.On {
			continue
		}
		path := share.GuestPath(home, folders, f.Path)
		if rest, ok := strings.CutPrefix(path, "~/"); ok {
			path = guestHome + "/" + rest
		}
		pairs = append(pairs, sharedPair{f.Path, path})
	}
	return pairs, nil
}

func output(m machine, argv ...string) (string, error) {
	var out bytes.Buffer
	err := m.pipe(time.Minute, nil, &limited{&out, 1 << 20}, argv...)
	return strings.TrimSpace(out.String()), err
}

// mounted reports whether the guest sees path through a share. A folder that
// failed to mount is the guest's own, with other files under the same names.
func (f *files) mounted(path string) bool {
	out, err := output(f.guest, "/bin/df", "-P", path)
	lines := strings.Split(out, "\n")
	return err == nil && strings.HasPrefix(lines[len(lines)-1], "host:")
}

// send makes paths, which are on one side, available on the other and returns
// their names there. Files in shared folders are not copied.
func (f *files) send(paths []string, fromGuest bool) ([]string, error) {
	guestHome, err := output(f.guest, "/bin/sh", "-c", `printf %s "$HOME"`)
	if err != nil {
		return nil, err
	}
	pairs, err := f.shared(guestHome)
	if err != nil {
		return nil, err
	}
	result := make([]string, len(paths))
	var rest []int
	for i, path := range paths {
		if !filepath.IsAbs(path) || filepath.Clean(path) == "/" {
			return nil, fmt.Errorf("不能复制 %q", path)
		}
		other, ok := translate(path, pairs, fromGuest)
		switch {
		case ok && fromGuest && f.mounted(path) && inside(other, pairs):
			result[i] = other
		case ok && !fromGuest && f.mounted(other):
			result[i] = other
		default:
			rest = append(rest, i)
		}
	}
	if len(rest) == 0 {
		return result, nil
	}
	var source, target machine = f.host, f.guest
	cache := guestHome + "/" + guestClipboardCache
	if fromGuest {
		source, target, cache = f.guest, f.host, f.hostCache
	}
	if err := checkSize(source, paths, rest); err != nil {
		return nil, err
	}
	batch := cache + "/" + rand.Text()
	// Earlier batches may still be on a pasteboard history, so a few are kept.
	if _, err := output(target, "/bin/sh", "-c", `umask 077; mkdir -p "$1" && cd "$2" && ls -t | tail -n +4 | while IFS= read -r old; do rm -rf "./$old"; done`,
		"avm", batch, cache); err != nil {
		return nil, err
	}
	for _, i := range rest {
		// Each item has its own folder, as two may share a name.
		dir, name := batch+"/"+strconv.Itoa(i), filepath.Base(filepath.Clean(paths[i]))
		if err := transfer(source, target, filepath.Dir(filepath.Clean(paths[i])), name, dir); err != nil {
			return nil, err
		}
		result[i] = dir + "/" + name
		if fromGuest {
			if err := distrust(dir, result[i]); err != nil {
				return nil, err
			}
		}
	}
	return result, nil
}

func checkSize(source machine, paths []string, which []int) error {
	argv := []string{"/usr/bin/du", "-skc"}
	for _, i := range which {
		argv = append(argv, paths[i])
	}
	out, err := output(source, argv...)
	if err != nil {
		return err
	}
	lines := strings.Split(out, "\n")
	total, _, _ := strings.Cut(lines[len(lines)-1], "\t")
	kilobytes, err := strconv.ParseInt(total, 10, 64)
	if err != nil {
		return err
	}
	if kilobytes > maxClipboardFiles>>10 {
		return errTooLarge
	}
	return nil
}

// transfer streams one file or folder as a tar archive. The sizes reported by
// a guest are not trusted, so the stream is bounded too.
func transfer(source, target machine, parent, name, dir string) error {
	reader, writer := io.Pipe()
	sent := make(chan error, 1)
	go func() {
		err := source.pipe(fileTimeout, nil, &limited{writer, maxClipboardFiles + maxClipboardFiles/8},
			"/usr/bin/tar", "--no-mac-metadata", "--no-xattrs", "-cf", "-", "-C", parent, "./"+name)
		writer.CloseWithError(err)
		sent <- err
	}()
	// Without -P, tar refuses paths that leave the folder, also through links.
	err := target.pipe(fileTimeout, reader, io.Discard, "/bin/sh", "-c",
		`umask 077; mkdir -p "$1" && exec /usr/bin/tar --no-mac-metadata --no-xattrs --no-acls --no-fflags -xf - -C "$1"`, "avm", dir)
	_ = reader.Close()
	return errors.Join(<-sent, err)
}

// distrust marks files that came from the guest as downloaded, so the host's
// Gatekeeper checks any program among them, and refuses a link as an item.
func distrust(dir, item string) error {
	info, err := os.Lstat(item)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return errors.New("不复制来自子电脑的链接")
	}
	mark := fmt.Sprintf("0081;%x;AVM;", time.Now().Unix())
	_, err = output(hostMachine{}, "/bin/sh", "-c", `/bin/chmod -R u+w "$1" && /usr/bin/xattr -rs -w com.apple.quarantine "$2" "$1"`, "avm", dir, mark)
	return err
}

// copy puts value, just read from the other side, on this one.
func (f *files) copy(to *board, value clipValue) (bool, error) {
	switch value.kind {
	case 't':
		return to.write("write-text", value.data, value)
	case 'i':
		return to.write("write-image", value.data, value)
	}
	paths, err := f.send(value.files, to == f.host)
	if err != nil {
		return false, err
	}
	list, err := json.Marshal(paths)
	if err != nil {
		return false, err
	}
	return to.write("write-files", list, value)
}
