// Command nzblnk-indexer runs the local index of nzblnk-turbo (the nzblnk GUI) with its
// jobs, and connects it with the other computers of the network. It shares the
// configuration, the index and the date points with nzblnk-turbo.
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
	// the connections say goodbye; after 8 s the program ends anyway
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
		fmt.Fprintln(os.Stderr, "nzblnk-indexer:", err)
		os.Exit(1)
	}
	env.IndexExtras = startNetwork
	profileOnSignal(env.Dirs.Logs) // kill -USR1: a CPU profile of 30 s (not on Windows)
	os.Exit(app.IndexerMain(ctx, env, os.Args[1:]))
}
