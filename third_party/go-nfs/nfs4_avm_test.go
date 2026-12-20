package nfs

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/osfs"
)

// permFS is a file system on a real directory, where the operating system
// enforces file modes, with the Change operations the server uses.
type permFS struct {
	billy.Filesystem
	dir string
}

// osFile is an *os.File, which has WriteAt, as a billy.File.
type osFile struct{ *os.File }

func (osFile) Lock() error   { return nil }
func (osFile) Unlock() error { return nil }

func (p permFS) OpenFile(name string, flag int, perm os.FileMode) (billy.File, error) {
	f, err := os.OpenFile(filepath.Join(p.dir, name), flag, perm)
	if err != nil {
		return nil, err
	}
	return osFile{f}, nil
}

func (p permFS) Chmod(name string, mode os.FileMode) error {
	return os.Chmod(filepath.Join(p.dir, name), mode)
}
func (permFS) Lchown(string, int, int) error { return nil }
func (permFS) Chown(string, int, int) error  { return nil }
func (p permFS) Chtimes(name string, atime, mtime time.Time) error {
	return os.Chtimes(filepath.Join(p.dir, name), atime, mtime)
}

// A file opened for writing is written through the descriptor the OPEN kept,
// also after the file was made read-only, and only by the open that has it.
func TestNFSv4KeptDescriptorWritesAReadOnlyFile(t *testing.T) {
	dir := t.TempDir()
	handler := newNFSv4TestHandler(permFS{osfs.New(dir), dir})
	srv := &Server{Handler: handler, ID: [8]byte{1}}
	client := nfs4TestCompoundClient(t, srv, handler, "c")

	status, resp := nfs4RunCompound(t, srv, handler, nfs4TestOp{nfs4OpPutRootFH, nil},
		nfs4OpenFile(client, "f", "o", &nfs4CreateHow{Mode: nfs4CreateUnchecked}))
	if status != nfs4OK {
		t.Fatalf("open: status = %d", status)
	}
	nfs4ExpectOp(t, resp, nfs4OpPutRootFH, nfs4OK, nil)
	var opened nfs4OpenRes
	nfs4ExpectOp(t, resp, nfs4OpOpen, nfs4OK, &opened)
	if err := os.Chmod(filepath.Join(dir, "f"), 0444); err != nil {
		t.Fatal(err)
	}

	write := func(id nfs4StateID, data string) nfs4Status {
		status, _ := nfs4RunCompound(t, srv, handler, nfs4TestOp{nfs4OpPutRootFH, nil},
			nfs4TestOp{nfs4OpLookup, nfs4LookupArgs{"f"}},
			nfs4TestOp{nfs4OpWrite, nfs4WriteArgs{StateID: id, Data: []byte(data)}})
		return status
	}
	if status := write(opened.StateID, "data"); status != nfs4OK {
		t.Fatalf("write through the open: status = %d", status)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "f")); err != nil || string(got) != "data" {
		t.Fatalf("content %q, %v", got, err)
	}
	if status := write(nfs4AnonymousStateID, "more"); status == nfs4OK {
		t.Fatal("a write with no open reached a read-only file")
	}

	status, _ = nfs4RunCompound(t, srv, handler, nfs4TestOp{nfs4OpPutRootFH, nil},
		nfs4TestOp{nfs4OpLookup, nfs4LookupArgs{"f"}},
		nfs4TestOp{nfs4OpClose, nfs4CloseArgs{StateID: opened.StateID}})
	if status != nfs4OK {
		t.Fatalf("close: status = %d", status)
	}
	if srv.nfs4State().openFile(opened.StateID) != nil {
		t.Fatal("the descriptor outlived the CLOSE")
	}
}

// Opening a read-only file for writing is refused when it is opened, as
// open(2) does, not at the first WRITE.
func TestNFSv4OpenForWritingChecksPermission(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ro"), []byte("x"), 0444); err != nil {
		t.Fatal(err)
	}
	handler := newNFSv4TestHandler(permFS{osfs.New(dir), dir})
	srv := &Server{Handler: handler, ID: [8]byte{1}}
	client := nfs4TestCompoundClient(t, srv, handler, "c")
	status, _ := nfs4RunCompound(t, srv, handler, nfs4TestOp{nfs4OpPutRootFH, nil}, nfs4OpenFile(client, "ro", "o", nil))
	if status == nfs4OK {
		t.Fatal("opening a read-only file for writing succeeded")
	}
}
