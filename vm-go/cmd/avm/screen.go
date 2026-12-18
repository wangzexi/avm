//go:build darwin && arm64

package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"local.avm/vm/internal/guestscreen"
)

const screenUsage = `avm screen：在主电脑查看和操作子电脑的屏幕

  avm screen list                 查看子电脑画面的截图像素尺寸
  avm screen shot [文件]          将子电脑窗口内的画面保存为 PNG，默认在 /tmp 创建私有临时文件
  avm screen click X Y            单击
  avm screen double X Y           双击
  avm screen right X Y            右击
  avm screen move X Y             移动指针
  avm screen drag X1 Y1 X2 Y2     拖动
  avm screen scroll N             滚动，正数向上
  avm screen type "文字"          按美式键盘输入 ASCII 文字，最多 4096 字符
  avm screen key cmd+shift+t      按键，也支持 return、esc、tab、方向键和功能键

坐标从最近一张截图的左上角按像素起算，画面尺寸变化后请重新截图。
截图时，子电脑窗口须打开、位于当前空间且未最小化。
在「互联互通 → 主电脑控制子电脑」中开启「查看和操作屏幕」。`

func screenCommand(args []string, out io.Writer, request func([]string) ([]byte, error)) error {
	if len(args) == 0 || len(args) == 1 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		_, err := fmt.Fprintln(out, screenUsage)
		return err
	}
	savePath := ""
	if args[0] == "shot" && len(args) == 2 {
		savePath = args[1]
		if savePath == "" {
			return errors.New("截图文件路径不能为空")
		}
		args = args[:1]
	}
	if _, err := guestscreen.Parse(args); err != nil {
		if args[0] == "shot" {
			return errors.New("用法：avm screen shot [文件]")
		}
		return err
	}
	data, err := request(args)
	if err != nil {
		return err
	}
	switch args[0] {
	case "shot":
		path, err := saveScreenPNG(savePath, data)
		if err != nil {
			return fmt.Errorf("保存截图失败：%w", err)
		}
		_, err = fmt.Fprintln(out, path)
		return err
	case "list":
		_, err = out.Write(data)
		return err
	}
	return nil
}

func saveScreenPNG(path string, data []byte) (string, error) {
	if path != "" {
		return path, os.WriteFile(path, data, 0o600)
	}
	file, err := os.CreateTemp("/tmp", "avm-screen-*.png")
	if err != nil {
		return "", err
	}
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		_ = os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}
