package app

import (
	"context"
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
)

const indexerUsage = `nzblnk-indexer %s - the local index of nzblnk-turbo, with the network

  nzblnk-indexer [--config <file>] [--port <port>] [--debug]

  Runs the index page (the nzblnk GUI) with its jobs, as "nzblnk-turbo --index" does, and
  connects it with the other computers of [network]. It uses the configuration, the index
  and the date points of nzblnk-turbo; only one of the two runs the index at a time.

  --config <file>   the configuration (default: the one of nzblnk-turbo)
  --port <port>     the port of the page (default: as nzblnk-turbo --index)
  --debug           the index writes its log
  --paths           show where the configuration, the index and the logs are
  --version         show the version
`

// IndexerMain is the command line of nzblnk-indexer: the index of nzblnk-turbo with the
// network (env.Network).
func IndexerMain(ctx context.Context, env Env, args []string) int {
	u := env.UI
	fs := flag.NewFlagSet("nzblnk-indexer", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		cfgPath              string
		port                 int
		debug, version, path bool
	)
	fs.StringVar(&cfgPath, "config", "", "")
	fs.IntVar(&port, "port", 0, "")
	fs.IntVar(&port, "index-port", 0, "")
	fs.BoolVar(&debug, "debug", false, "")
	fs.BoolVar(&version, "version", false, "")
	fs.BoolVar(&path, "paths", false, "")
	help := fs.Bool("help", false, "")
	fs.BoolVar(help, "h", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		if err != nil {
			u.Error("%v", err)
		} else {
			u.Error("unexpected argument %q", fs.Arg(0))
		}
		u.Info(indexerUsage, env.Version)
		return 2
	}
	if cfgPath == "" {
		cfgPath = filepath.Join(env.Dirs.Config, "nzblnk-turbo.conf")
	}
	switch {
	case *help:
		u.Info(indexerUsage, env.Version)
		return 0
	case version:
		u.Info("nzblnk-indexer %s", env.Version)
		return 0
	case path:
		env.showPaths(cfgPath)
		return 0
	}
	return env.indexView(ctx, cfgPath, port, debug)
}

// toIndexer: nzblnk-turbo --index (the menu entry "open GUI") hands over to nzblnk-indexer
// when it lies beside the program: then the index runs with the network. ok = it ran.
func (env Env) toIndexer(ctx context.Context, cfgPath string, port int, debug bool) (int, bool) {
	if env.Network != nil || env.Exe == "" {
		return 0, false
	}
	name := "nzblnk-indexer"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe := filepath.Join(filepath.Dir(env.Exe), name)
	if fi, err := os.Stat(exe); err != nil || fi.IsDir() {
		return 0, false
	}
	args := []string{"--config", cfgPath}
	if port != 0 {
		args = append(args, "--port", strconv.Itoa(port))
	}
	if debug {
		args = append(args, "--debug")
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if runtime.GOOS != "windows" {
		// as Ctrl+C: its connections say goodbye before it ends
		cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	}
	cmd.WaitDelay = 10 * time.Second
	env.UI.Info("The index runs as nzblnk-indexer (%s)", exe)
	if err := cmd.Run(); err != nil {
		if x, ok := err.(*exec.ExitError); ok {
			return x.ExitCode(), true
		}
		if ctx.Err() == nil {
			env.UI.Error("Starting %s: %v", exe, err)
			return 1, true
		}
	}
	return 0, true
}
