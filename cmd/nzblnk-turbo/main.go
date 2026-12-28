// Command nzblnk-turbo turns an NZBLNK link into an NZB file: it searches the Usenet
// headers directly (and optionally NZB search engines) and saves the result to a folder
// or hands it to SABnzbd.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/app"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	// the window closed (SIGHUP) or the system ends the program (SIGTERM): as Ctrl+C, so
	// the connections say goodbye (a server counts a cut one for a while); after 8 s the
	// program ends anyway (the index lets the requests running end first, for 4 s)
	ctx, end := context.WithCancel(ctx)
	defer end()
	gone := make(chan os.Signal, 1)
	signal.Notify(gone, syscall.SIGHUP, syscall.SIGTERM)
	go func() {
		<-gone
		end()
		time.Sleep(8 * time.Second)
		os.Exit(1)
	}()
	env, err := app.DefaultEnv(version)
	if err != nil {
		fmt.Fprintln(os.Stderr, "nzblnk-turbo:", err)
		os.Exit(1)
	}
	profileOnSignal(env.Dirs.Logs) // kill -USR1: a CPU profile of 30 s (not on Windows)
	os.Exit(app.Main(ctx, env, os.Args[1:]))
}
