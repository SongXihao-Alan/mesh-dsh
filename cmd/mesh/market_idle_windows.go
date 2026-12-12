package main

import (
	"context"
	"syscall"
	"time"
	"unsafe"
)

var lastInputInfo = syscall.NewLazyDLL("user32.dll").NewProc("GetLastInputInfo")
var tickCount = syscall.NewLazyDLL("kernel32.dll").NewProc("GetTickCount")

func computerIsIdle(_ context.Context) bool {
	input := struct{ size, tick uint32 }{}
	input.size = uint32(unsafe.Sizeof(input))
	ok, _, _ := lastInputInfo.Call(uintptr(unsafe.Pointer(&input)))
	if ok == 0 {
		return false
	}
	now, _, _ := tickCount.Call()
	return uint32(now)-input.tick >= uint32((5 * time.Minute).Milliseconds())
}
