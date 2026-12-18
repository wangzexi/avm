package localunix

import (
	"os"
	"path/filepath"
)

// Path 为路径过长的套接字提供一个短入口，实际套接字仍位于原目录。
func Path(path string, forceShort bool) (string, func(), error) {
	// macOS 的 sun_path 有 104 字节，还要给末尾的 NUL 留一字节。
	if !forceShort && len(path) < 104 {
		return path, func() {}, nil
	}
	dir, err := os.MkdirTemp("/tmp", "avm-unix-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	link := filepath.Join(dir, "d")
	if err := os.Symlink(filepath.Dir(path), link); err != nil {
		cleanup()
		return "", nil, err
	}
	return filepath.Join(link, filepath.Base(path)), cleanup, nil
}
