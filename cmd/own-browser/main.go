package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime/debug"

	"github.com/chinmay-sawant/own-browser/internal/shell"
)

func configureGC() {
	// Go's default GOGC=100 triggers GC on every 2x heap growth with no memory
	// limit. Raising GOGC with a 1 GiB soft cap cuts GC frequency during large
	// page layouts while keeping RSS bounded. Respect explicit env overrides.
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(1 << 30)
	}
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(200)
	}
}

func main() {
	configureGC()
	dev := flag.Bool("dev", true, "open the docked DevTools sidebar on startup")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := shell.RunWithOptions(ctx, shell.RunOptions{DevTools: *dev})
	stop()
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "own-browser:", err)
		os.Exit(1)
	}
}
