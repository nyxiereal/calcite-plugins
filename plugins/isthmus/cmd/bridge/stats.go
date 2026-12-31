//go:build isthmus_stats

package main

import (
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"syscall"
)

// A test build exposes no network endpoint and samples only on request.
func init() {
	requests := make(chan os.Signal, 1)
	signal.Notify(requests, syscall.SIGUSR1)
	go func() {
		for range requests {
			runtime.GC()
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			line := fmt.Sprintf("%d %d %d", os.Getpid(), runtime.NumGoroutine(), m.HeapAlloc)
			if os.WriteFile(".isthmus/sample.tmp", []byte(line), 0600) == nil {
				_ = os.Rename(".isthmus/sample.tmp", ".isthmus/sample")
			}
		}
	}()
	if err := os.WriteFile(".isthmus/test-pid", []byte(fmt.Sprint(os.Getpid())), 0600); err != nil {
		panic(err)
	}
}
