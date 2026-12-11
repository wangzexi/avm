//go:build darwin && arm64

package main

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework AVFoundation -framework Foundation
#include <stdint.h>
int avmMicrophoneStatus(void);
void avmRequestMicrophone(uintptr_t callback);
*/
import "C"

import (
	"runtime/cgo"
	"sync"
)

func requestMicrophone(done func(bool)) func() {
	var once sync.Once
	finish := func(granted bool) { once.Do(func() { done(granted) }) }
	status := C.avmMicrophoneStatus()
	if status != 0 {
		go finish(status == 3)
		return func() { finish(false) }
	}
	token := cgo.NewHandle(finish)
	C.avmRequestMicrophone(C.uintptr_t(token))
	return func() { finish(false) }
}

//export avmMicrophoneFinished
func avmMicrophoneFinished(value C.uintptr_t, granted C.int) {
	token := cgo.Handle(value)
	done := token.Value().(func(bool))
	token.Delete()
	done(granted != 0)
}
