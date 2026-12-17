//go:build darwin && arm64

package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestOnlyTheAttachedImageIsEverModified(t *testing.T) {
	listed := []byte(`{"Containers":[
	 {"PhysicalStores":[{"DeviceIdentifier":"disk0s2"}],"Volumes":[
	   {"DeviceIdentifier":"disk3s1","Roles":["System"]},{"DeviceIdentifier":"disk3s5","Roles":["Data"]}]},
	 {"PhysicalStores":[{"DeviceIdentifier":"disk8s1"}],"Volumes":[{"DeviceIdentifier":"disk9s1","Roles":["xART"]}]},
	 {"PhysicalStores":[{"DeviceIdentifier":"disk8s2"}],"Volumes":[
	   {"DeviceIdentifier":"disk10s1","Roles":["System"]},{"DeviceIdentifier":"disk10s5","Roles":["Data"]}]}]}`)
	if got, err := dataVolume(listed, []string{"disk8", "disk8s1", "disk8s2"}); err != nil || got != "disk10s5" {
		t.Errorf("got %q %v", got, err)
	}
	if got, err := dataVolume(listed, []string{"disk8", "disk8s1"}); err == nil {
		t.Errorf("chose %q, which is not on the image", got)
	}
}

func TestReadOnlyDataVolumeCleansUpAfterFailure(t *testing.T) {
	failure := errors.New("模拟失败")
	for _, stage := range []string{"mount", "use"} {
		t.Run(stage, func(t *testing.T) {
			t.Setenv("TMPDIR", t.TempDir())
			image := filepath.Join(t.TempDir(), "disk.img")
			var calls []string
			var mountPoint string
			plist := func(name string, args ...string) ([]byte, error) {
				calls = append(calls, name+" "+strings.Join(args, " "))
				switch name {
				case "/usr/bin/hdiutil":
					return []byte(`{"system-entities":[{"dev-entry":"/dev/disk8s2"},{"dev-entry":"/dev/disk8"}]}`), nil
				case "/usr/sbin/diskutil":
					return []byte(`{"Containers":[{"PhysicalStores":[{"DeviceIdentifier":"disk8s2"}],"Volumes":[{"Roles":["System"]},{"DeviceIdentifier":"disk10s5","Roles":["Data"]}]}]}`), nil
				default:
					t.Fatalf("意外的 plist 命令：%s %v", name, args)
					return nil, nil
				}
			}
			run := func(name string, args ...string) ([]byte, error) {
				calls = append(calls, name+" "+strings.Join(args, " "))
				switch args[0] {
				case "mount":
					if len(args) != 6 {
						t.Fatalf("挂载参数：%v", args)
					}
					mountPoint = args[4]
					if stage == "mount" {
						return []byte("挂载失败"), failure
					}
				case "unmount":
					if _, err := os.Stat(mountPoint); err != nil {
						t.Errorf("卸载前挂载目录已清理：%v", err)
					}
					return []byte("卸载失败"), failure
				case "detach":
					if _, err := os.Stat(mountPoint); !errors.Is(err, os.ErrNotExist) {
						t.Errorf("关闭磁盘前挂载目录应已清理：%v", err)
					}
					return []byte("关闭失败"), failure
				}
				return nil, nil
			}
			err := mountDataVolume(image, true, func(volume string) error {
				calls = append(calls, "使用 "+volume)
				return failure
			}, plist, run)
			want := []string{
				"/usr/bin/hdiutil attach -nomount -noverify -imagekey diskimage-class=CRawDiskImage -plist -readonly " + image,
				"/usr/sbin/diskutil apfs list -plist",
				"/usr/sbin/diskutil mount readOnly nobrowse -mountPoint " + mountPoint + " disk10s5",
			}
			if stage == "use" {
				want = append(want, "使用 "+mountPoint, "/usr/sbin/diskutil unmount "+mountPoint)
				if !errors.Is(err, failure) || !strings.Contains(err.Error(), "卸载子电脑磁盘失败：卸载失败") {
					t.Errorf("应保留使用数据卷和卸载的错误：%v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "挂载子电脑磁盘失败：挂载失败") {
				t.Errorf("应保留挂载错误：%v", err)
			}
			want = append(want, "/usr/bin/hdiutil detach /dev/disk8")
			if !slices.Equal(calls, want) {
				t.Errorf("磁盘命令及清理顺序：\n得到 %q\n期望 %q", calls, want)
			}
			if err == nil || !strings.Contains(err.Error(), "关闭子电脑磁盘失败：关闭失败") {
				t.Errorf("应保留关闭磁盘的错误：%v", err)
			}
		})
	}
}
