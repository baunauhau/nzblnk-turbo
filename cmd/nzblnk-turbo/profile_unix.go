//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/pprof"
	"syscall"
	"time"
)

// profileOnSignal: SIGUSR1 writes a CPU profile of the next 30 seconds to the log folder
// (profile-<time>.pprof), for "go tool pprof"; it opens nothing and costs nothing until
// the signal comes.
func profileOnSignal(logs string) {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGUSR1)
	go func() {
		for range sig {
			if err := os.MkdirAll(logs, 0o700); err != nil {
				continue
			}
			p := filepath.Join(logs, "profile-"+time.Now().Format("20060102-150405")+".pprof")
			f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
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
