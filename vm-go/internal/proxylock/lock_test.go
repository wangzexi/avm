//go:build darwin && arm64

package proxylock

import "testing"

func TestOnlyOneWriter(t *testing.T) {
	root := t.TempDir()
	a, err := Acquire(root)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := Acquire(root); err == nil {
		_ = b.Close()
		t.Fatal("second writer acquired lock")
	}
	_ = a.Close()
	b, err := Acquire(root)
	if err != nil {
		t.Fatal(err)
	}
	_ = b.Close()
}
