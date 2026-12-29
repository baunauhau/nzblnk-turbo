//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"syscall"
	"time"
)

// profileOnSignal: SIGUSR1 writes a CPU profile of the next 30 seconds to the log folder
// (profile-<time>.pprof), SIGUSR2 a profile of the memory in use now (heap-<time>.pprof),
// for "go tool pprof"; it opens nothing and costs nothing until a signal comes.
func profileOnSignal(logs string) {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGUSR1, syscall.SIGUSR2)
	go func() {
		for s := range sig {
			if err := os.MkdirAll(logs, 0o700); err != nil {
				continue
			}
			name := "profile-"
			if s == syscall.SIGUSR2 {
				name = "heap-"
			}
			p := filepath.Join(logs, name+time.Now().Format("20060102-150405")+".pprof")
			f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				continue
			}
			if s == syscall.SIGUSR2 {
				runtime.GC() // (the profile shows the memory in use after the last collection)
				pprof.Lookup("heap").WriteTo(f, 0)
				f.Close()
				fmt.Fprintln(os.Stderr, "nzblnk-turbo: memory profile written:", p)
				continue
			}
			if err := pprof.StartCPUProfile(f); err != nil {
				f.Close()
				continue
			}
			time.Sleep(30 * time.Second)
			pprof.StopCPUProfile()
			f.Close()
			fmt.Fprintln(os.Stderr, "nzblnk-turbo: CPU profile written:", p)
		}
	}()
}
