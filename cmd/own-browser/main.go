package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"

	"github.com/chinmay-sawant/own-browser/internal/shell"
)

func main() {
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
