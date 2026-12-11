//go:build darwin && arm64

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"local.avm/vm/internal/guest"
	"local.avm/vm/internal/share"
)

// fileSharing serves the ticked host folders to the guest.
type fileSharing struct {
	root, home string
	files      share.FS
	folders    []share.Folder
}

// startSharing serves the profile's folders and keeps them mounted in the
// guest until done is closed. A broken setup leaves the VM without shared
// files rather than not starting it.
func startSharing(root string, done <-chan struct{}) func() {
	s := &fileSharing{root: root}
	home, err := os.UserHomeDir()
	if err == nil {
		s.home = home
		s.folders, err = share.Load(root, home)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "avm-vm-go: file sharing is off:", err)
		return func() {}
	}
	server, err := share.Serve(&s.files, home)
	if err != nil {
		fmt.Fprintln(os.Stderr, "avm-vm-go: file sharing is off:", err)
		return func() {}
	}
	go mountInGuest(root, home, server, done)
	// Opening a folder such as the desktop can wait for the user to answer a
	// macOS question, which must not hold up the guest.
	go func() {
		if err := s.files.Set(s.folders); err != nil {
			fmt.Fprintln(os.Stderr, "avm-vm-go: a folder cannot be shared:", err)
		}
		s.watch(done)
	}()
	return func() { _ = server.Close() }
}

// mountScript makes the guest's mounts match the shared folders: a folder from
// the host's home at the same place in the guest's, anything else under
// /Users/Shared, the place macOS keeps for sharing. It takes the port, the export path, then a name and a path below
// home (empty for elsewhere) for each folder.
const mountScript = `
port=$1 export=$2
shift 2
other=/Users/Shared
mounted=$(/sbin/mount)
# Earlier versions put this shortcut on the desktop.
case "$(/usr/bin/readlink "$HOME/Desktop/Host" 2>/dev/null)" in "$HOME/AVMShared"*) /bin/rm -f "$HOME/Desktop/Host" ;; esac
# A guest's .DS_Store files do not belong in the host's folders.
/usr/bin/defaults write com.apple.desktopservices DSDontWriteNetworkStores -bool true
wanted="|"
failed=0
finder=
while [ $# -ge 2 ]; do
	name=$1 below=$2
	shift 2
	wanted="$wanted$export/$name|"
	case "$mounted" in *"host:$export/$name on "*) continue ;; esac
	d="$other/$name"
	if [ -n "$below" ]; then
		d="$HOME/$below"
		# Mounting hides what is there, so only an empty place is taken.
		if [ -e "$d" ]; then
			if ! inside=$(/bin/ls -A "$d" 2>/dev/null) ||
				[ -n "$(printf '%s\n' "$inside" | /usr/bin/grep -vxE '\.DS_Store|\.localized')" ]; then
				d="$other/$name"
			fi
		fi
	fi
	/bin/mkdir -p "$d" || { failed=1; continue; }
	# Shared is used by other things too: never cover what is already in a folder there.
	if [ "$d" != "$HOME/$below" ] && inside=$(/bin/ls -A "$d" 2>/dev/null) &&
		[ -n "$(printf '%s\n' "$inside" | /usr/bin/grep -vxE '\.DS_Store|\.localized')" ]; then
		failed=1
		continue
	fi
	if /sbin/mount_nfs -o "vers=3,tcp,port=$port,mountport=$port,locallocks,hard,intr,nobrowse,actimeo=1,rsize=1048576,wsize=1048576" "host:$export/$name" "$d"; then
		[ "$d" = "$HOME/Desktop" ] && finder=1
	else
		failed=1
	fi
done
# Folders switched off since.
printf '%s\n' "$mounted" | /usr/bin/sed -n "s|^host:\($export/.*\) on \(.*\) (nfs.*|\1\\
\2|p" | while read -r source && read -r d; do
	case "$wanted" in *"|$source|"*) ;; *) /sbin/umount "$d" || /sbin/umount -f "$d" ;; esac
done
# Finder only looks at the desktop again when it starts.
[ -n "$finder" ] && /usr/bin/killall Finder
exit $failed`

// mountInGuest keeps trying: the guest agent only answers after login, and a
// restart inside the guest drops the mounts.
func mountInGuest(root, home string, server *share.Server, done <-chan struct{}) {
	wait, reported := 3*time.Second, ""
	for {
		select {
		case <-done:
			return
		case <-time.After(wait):
		}
		wait = 3 * time.Second
		// A new guest that has not been given its permissions yet would ask.
		if _, err := os.Stat(filepath.Join(root, "Guest.vm", grantMarker)); err == nil {
			continue
		}
		folders, err := share.Load(root, home)
		if err != nil {
			continue
		}
		args := []string{"/bin/sh", "-c", mountScript, "avm", strconv.Itoa(server.Port), server.Export}
		for _, m := range share.Mounts(home, folders) {
			args = append(args, m.Name, m.Home)
		}
		reply, err := guest.Exec(root, 60*time.Second, args...)
		switch {
		case err != nil:
		case reply.Status != 0:
			wait = 15 * time.Second
			if message := strings.TrimSpace(string(reply.Output)); message != reported {
				reported = message
				fmt.Fprintln(os.Stderr, "avm-vm-go: mounting shared folders in the guest:", message)
			}
		default:
			wait, reported = 5*time.Second, ""
		}
	}
}

type menuFolder struct {
	Path  string `json:"path"`
	Label string `json:"label"`
	On    bool   `json:"on"`
	// Guest is where the folder is inside the guest.
	Guest string `json:"guest"`
}

// toggleShare ticks or unticks a listed folder.
func toggleShare(root, home, path string) error {
	return changeShares(root, home, func(folders []share.Folder) ([]share.Folder, error) {
		i := slices.IndexFunc(folders, func(f share.Folder) bool { return f.Path == path })
		if i < 0 {
			return nil, errors.New("没有这个文件夹")
		}
		folders[i].On = !folders[i].On
		return folders, nil
	})
}

// addShare shares a folder the user picked.
func addShare(root, home, path string) error {
	path = filepath.Clean(path)
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return errors.New("请选择一个文件夹")
	}
	if !share.Allowed(root, home, path) {
		return errors.New("这个文件夹里有系统和软件的数据，不能共享。请选一个具体的文件夹")
	}
	return changeShares(root, home, func(folders []share.Folder) ([]share.Folder, error) {
		if i := slices.IndexFunc(folders, func(f share.Folder) bool { return f.Path == path }); i >= 0 {
			folders[i].On = true
			return folders, nil
		}
		return append(folders, share.Folder{Path: path, On: true}), nil
	})
}

func changeShares(root, home string, edit func([]share.Folder) ([]share.Folder, error)) error {
	folders, err := share.Load(root, home)
	if err != nil {
		return err
	}
	if folders, err = edit(folders); err != nil {
		return err
	}
	return share.Save(root, folders)
}

// reload serves the folders as they are now saved.
func (s *fileSharing) reload() error {
	folders, err := share.Load(s.root, s.home)
	if err != nil || slices.Equal(folders, s.folders) {
		return err
	}
	s.folders = folders
	if err := s.files.Set(folders); err != nil {
		return fmt.Errorf("a folder cannot be shared: %w", err)
	}
	return nil
}

// watch follows the choices made in the settings window, which runs in
// another process.
func (s *fileSharing) watch(done <-chan struct{}) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return
		case <-tick.C:
		}
		if err := s.reload(); err != nil {
			fmt.Fprintln(os.Stderr, "avm-vm-go:", err)
		}
	}
}
