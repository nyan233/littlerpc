//go:build !windows

package main

import "time"

type benchClock struct{}

var clockBase = time.Now()

func (*benchClock) now() int64 { return time.Since(clockBase).Nanoseconds() }
