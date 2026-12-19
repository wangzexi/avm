package main

import (
	"encoding/binary"
	"errors"
	"io"
	"slices"
)

var errDesktopAuth = errors.New("子电脑没有通过 Apple 屏幕共享认证")

// 认证全程由浏览器和子电脑完成。只检查消息边界和子电脑的结果，
// 避免未认证的浏览器通过分辨率接口改变桌面。
func relayDesktopAuth(browser, guest io.ReadWriter) error {
	var header [12]byte
	if err := desktopAuthStep(browser, guest, header[:]); err != nil {
		return err
	}
	switch string(header[:]) {
	case "RFB 003.889\n", "RFB 003.008\n":
	default:
		return errDesktopAuth
	}
	if err := desktopAuthStep(guest, browser, header[:]); err != nil {
		return err
	}
	if string(header[:]) != "RFB 003.008\n" {
		return errDesktopAuth
	}
	var types [256]byte
	if err := desktopAuthStep(browser, guest, types[:1]); err != nil {
		return err
	}
	count := int(types[0])
	if err := desktopAuthStep(browser, guest, types[:count]); err != nil {
		return err
	}
	if !slices.Contains(types[:count], byte(30)) {
		return errDesktopAuth
	}
	if _, err := io.ReadFull(browser, header[:1]); err != nil {
		return err
	}
	if header[0] != 30 {
		return errDesktopAuth
	}
	if _, err := guest.Write(header[:1]); err != nil {
		return err
	}
	if err := desktopAuthStep(browser, guest, header[:4]); err != nil {
		return err
	}
	keyBytes := int64(binary.BigEndian.Uint16(header[2:4]))
	if keyBytes == 0 {
		return errDesktopAuth
	}
	if _, err := io.CopyN(browser, guest, 2*keyBytes); err != nil {
		return err
	}
	if _, err := io.CopyN(guest, browser, 128+keyBytes); err != nil {
		return err
	}
	if err := desktopAuthStep(browser, guest, header[:4]); err != nil {
		return err
	}
	if binary.BigEndian.Uint32(header[:4]) != 0 {
		// 认证失败后跟随一条原因消息。保留给浏览器，但限制读取长度。
		if err := desktopAuthStep(browser, guest, header[:4]); err == nil {
			if length := binary.BigEndian.Uint32(header[:4]); length <= 4096 {
				_, _ = io.CopyN(browser, guest, int64(length))
			}
		}
		return errDesktopAuth
	}
	return nil
}

func desktopAuthStep(dst io.Writer, src io.Reader, buffer []byte) error {
	if _, err := io.ReadFull(src, buffer); err != nil {
		return err
	}
	_, err := dst.Write(buffer)
	return err
}
