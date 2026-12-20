package share

import (
	"context"
	"crypto/rand"
	"net"
	"strings"
	"syscall"

	billy "github.com/go-git/go-billy/v5"
	nfs "github.com/willscott/go-nfs"
	"github.com/willscott/go-nfs/helpers"
)

// Server is an NFS server on the host's loopback. The guest reaches it by the
// name "host".
type Server struct {
	Port int
	// Export is the path to mount. NFS here has no passwords, so the path is
	// unguessable to keep other users of the host out.
	Export   string
	listener net.Listener
}

type handler struct {
	nfs.Handler
	files  *FS
	export string
	disk   string
	// v4 is where an NFSv4 client starts, whatever path it is mounting.
	v4 gate
}

func (h handler) Mount(_ context.Context, _ net.Conn, request nfs.MountRequest) (nfs.MountStatus, billy.Filesystem, []nfs.AuthFlavor) {
	if string(request.Dirpath) == "/" {
		return nfs.MountStatusOk, h.v4, []nfs.AuthFlavor{nfs.AuthFlavorNull}
	}
	// The guest mounts each folder separately, at <export>/<name>.
	if name, ok := strings.CutPrefix(string(request.Dirpath), h.export+"/"); ok {
		if view := h.files.view(name); view != nil {
			return nfs.MountStatusOk, view, []nfs.AuthFlavor{nfs.AuthFlavorNull}
		}
	}
	// The library crashes on a nil filesystem even when refusing.
	return nfs.MountStatusErrAcces, &FS{}, nil
}

// Change must act on the folder the request is about; the embedded handler
// would always use the whole share.
func (h handler) Change(files billy.Filesystem) billy.Change {
	change, _ := files.(billy.Change)
	return change
}

// FSStat reports the host disk's space; without it the guest sees a full disk.
func (h handler) FSStat(_ context.Context, _ billy.Filesystem, stat *nfs.FSStat) error {
	var volume syscall.Statfs_t
	if err := syscall.Statfs(h.disk, &volume); err != nil {
		return err
	}
	size := uint64(volume.Bsize)
	stat.TotalSize = volume.Blocks * size
	stat.FreeSize = volume.Bfree * size
	stat.AvailableSize = volume.Bavail * size
	stat.TotalFiles, stat.FreeFiles, stat.AvailableFiles = volume.Files, volume.Ffree, volume.Ffree
	return nil
}

// Serve shares files until Close. disk is a path on the volume whose free
// space the guest is told.
func Serve(files *FS, disk string) (*Server, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	export := "/" + rand.Text()
	h := handler{helpers.NewNullAuthHandler(files), files, export, disk, gate{files, export}}
	go nfs.Serve(listener, helpers.NewCachingHandler(h, 1<<20))
	return &Server{listener.Addr().(*net.TCPAddr).Port, export, listener}, nil
}

// Close stops accepting connections.
func (s *Server) Close() error { return s.listener.Close() }
