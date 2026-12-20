package share

import (
	"os"
	"path"
	"strings"
	"sync"
	"time"
)

// os.Root keeps a path inside its folder by opening every directory on the
// way, one after the other, for each call. A guest asks about the same few
// directories again and again (git writes thousands of files into 256 of
// them), so the open directory is kept for a short while and the name is
// looked up in it with one call. A directory that the host moves or removes
// is noticed within dirLife; one the guest changes through here is forgotten
// at once.
const (
	dirLife = 300 * time.Millisecond
	dirKeep = 128
)

type dirKey struct {
	root *os.Root
	dir  string
}

type dirEntry struct {
	key  dirKey
	root *os.Root
	made time.Time
	refs int
	dead bool
}

type dirCache struct {
	mu sync.Mutex
	m  map[dirKey]*dirEntry
}

var dirs = &dirCache{m: map[dirKey]*dirEntry{}}

// retire takes an entry out; its directory is closed once nobody uses it.
func (c *dirCache) retire(e *dirEntry) {
	delete(c.m, e.key)
	e.dead = true
	if e.refs == 0 {
		e.root.Close()
	}
}

func (c *dirCache) acquire(root *os.Root, dir string) (*dirEntry, error) {
	key := dirKey{root, dir}
	now := time.Now()
	c.mu.Lock()
	if e := c.m[key]; e != nil {
		if now.Sub(e.made) < dirLife {
			e.refs++
			c.mu.Unlock()
			return e, nil
		}
		c.retire(e)
	}
	c.mu.Unlock()

	opened, err := root.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.m[key]; e != nil && now.Sub(e.made) < dirLife {
		opened.Close()
		e.refs++
		return e, nil
	}
	e := &dirEntry{key: key, root: opened, made: now, refs: 1}
	c.m[key] = e
	if len(c.m) > dirKeep {
		for _, old := range c.m {
			if now.Sub(old.made) >= dirLife {
				c.retire(old)
			}
		}
		for len(c.m) > dirKeep {
			var oldest *dirEntry
			for _, old := range c.m {
				if old != e && (oldest == nil || old.made.Before(oldest.made)) {
					oldest = old
				}
			}
			c.retire(oldest)
		}
	}
	return e, nil
}

func (c *dirCache) release(e *dirEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e.refs--
	if e.dead && e.refs == 0 {
		e.root.Close()
	}
}

// forget drops the directory dir of root and everything below it.
func (c *dirCache) forget(root *os.Root, dir string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, e := range c.m {
		if key.root == root && (key.dir == dir || strings.HasPrefix(key.dir, dir+"/")) {
			c.retire(e)
		}
	}
}

// inDir runs fn on the last name of rest, in the directory that holds it.
func inDir[T any](root *os.Root, rest string, fn func(dir *os.Root, name string) (T, error)) (T, error) {
	dir, name := path.Split(rest)
	dir = strings.TrimSuffix(dir, "/")
	if dir == "" {
		return fn(root, name)
	}
	e, err := dirs.acquire(root, dir)
	if err != nil {
		var zero T
		return zero, err
	}
	defer dirs.release(e)
	return fn(e.root, name)
}
