package main

import (
	"syscall"
	"unsafe"
)

// time.Now on Windows with Go 1.22 can round individual operations to
// ~0.5 ms. Use the same high resolution counter on both loopback peers.
// Each goroutine owns its scratch counter, allocated once per benchmark.
type benchClock struct{ ticks int64 }

var (
	kernel               = syscall.NewLazyDLL("kernel32.dll")
	qpc                  = kernel.NewProc("QueryPerformanceCounter")
	qpf                  = kernel.NewProc("QueryPerformanceFrequency")
	clockBase, clockFreq = clockOrigin()
)

func clockOrigin() (base, freq int64) {
	if ok, _, _ := qpf.Call(uintptr(unsafe.Pointer(&freq))); ok == 0 {
		panic("QueryPerformanceFrequency failed")
	}
	if ok, _, _ := qpc.Call(uintptr(unsafe.Pointer(&base))); ok == 0 {
		panic("QueryPerformanceCounter failed")
	}
	return
}

func (c *benchClock) now() int64 {
	if ok, _, _ := syscall.Syscall(qpc.Addr(), 1, uintptr(unsafe.Pointer(&c.ticks)), 0, 0); ok == 0 {
		panic("QueryPerformanceCounter failed")
	}
	ticks := c.ticks - clockBase
	return (ticks/clockFreq)*1e9 + (ticks%clockFreq)*1e9/clockFreq
}
