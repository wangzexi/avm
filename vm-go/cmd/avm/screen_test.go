//go:build darwin && arm64

package main

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"local.avm/vm/internal/guestscreen"
)

func TestScreenCLIDoesNotSaveUnavailableWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "画面.png")
	var out bytes.Buffer
	err := screenCommand([]string{"shot", path}, &out, func([]string) ([]byte, error) {
		return nil, guestscreen.ErrWindowInvisible
	})
	if !errors.Is(err, guestscreen.ErrWindowInvisible) || out.Len() != 0 {
		t.Fatalf("窗口不可见时的命令结果：%q %v", out.String(), err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("截图失败时的输出文件：%v", err)
	}
}

func TestScreenCLIArgumentsAndErrors(t *testing.T) {
	root := t.TempDir()
	request := func(args []string) ([]byte, error) { return guestscreen.Request(root, args) }
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"list", "2"}, "用法"},
		{[]string{"shot", "x", "y"}, "shot [文件]"},
		{[]string{"shot", ""}, "路径不能为空"},
		{[]string{"click", "-1", "0"}, "非负整数"},
		{[]string{"drag", "1", "2", "3"}, "X1 Y1 X2 Y2"},
		{[]string{"scroll", "abc"}, "滚动量"},
		{[]string{"type", "你好"}, "不支持输入字符"},
		{[]string{"key", "hyper+a"}, "无效或重复的修饰键"},
		{[]string{"unknown"}, "未知屏幕命令"},
		{[]string{"list"}, "子电脑没有运行"},
	} {
		var out bytes.Buffer
		if err := screenCommand(tt.args, &out, request); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%v：%v，期望 %q", tt.args, err, tt.want)
		}
	}
	var out bytes.Buffer
	if err := screenCommand(nil, &out, request); err != nil || !strings.Contains(out.String(), "/tmp") {
		t.Errorf("帮助：%v %q", err, out.String())
	}
}

func TestScreenCLISavesPNGAndSendsInput(t *testing.T) {
	var data, out bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 8, 6))); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	var last []string
	request := func(args []string) ([]byte, error) {
		last = slices.Clone(args)
		if args[0] == "shot" {
			return data.Bytes(), nil
		}
		if args[0] == "list" {
			return []byte("1  子电脑屏幕（8 × 6 像素）\n"), nil
		}
		return nil, nil
	}
	for _, args := range [][]string{{"shot"}, {"shot", filepath.Join(root, "带 空格.png")}} {
		out.Reset()
		if err := screenCommand(args, &out, request); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(last, []string{"shot"}) {
			t.Fatalf("发送给桌面进程的参数：%v", last)
		}
		path := strings.TrimSpace(out.String())
		if len(args) == 1 {
			if !strings.HasPrefix(path, "/tmp/avm-screen-") {
				t.Fatalf("默认路径：%s", path)
			}
			defer os.Remove(path)
		} else if path != args[1] {
			t.Fatalf("指定路径：%s", path)
		}
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("文件权限：%v %v", info, err)
		}
		got, err := os.ReadFile(path)
		if err != nil || !slices.Equal(got, data.Bytes()) {
			t.Fatalf("PNG 写入：%v", err)
		}
	}
	out.Reset()
	if err := screenCommand([]string{"list"}, &out, request); err != nil || !strings.Contains(out.String(), "8 × 6") {
		t.Fatalf("屏幕列表：%v %q", err, out.String())
	}
	if err := screenCommand([]string{"scroll", "-3"}, &out, request); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(last, []string{"scroll", "-3"}) {
		t.Errorf("滚动参数：%v", last)
	}
}
