package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/pprof"
	"os"
	"os/signal"
	"runtime/debug"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/bench"
	"github.com/chinmay-sawant/own-browser/internal/renderer"
	"github.com/chinmay-sawant/own-browser/internal/shell"
)

func configureGC() {
	// The soft limit only guards against runaway growth. Set it close to the
	// live heap and the collector runs continuously, stalling the window.
	// Respect explicit env overrides.
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(2 << 30)
	}
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(100)
	}
}

func startPprof(ctx context.Context, addr string) {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()
	go func() {
		_ = srv.ListenAndServe()
	}()
}

func isRendererProcess(args []string) bool {
	for _, arg := range args {
		if arg == renderer.RendererFlag || arg == "-renderer" {
			return true
		}
	}
	return false
}

func main() {
	if isRendererProcess(os.Args[1:]) {
		if err := renderer.Run(os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "own-browser renderer:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}

	configureGC()
	dev := flag.Bool("dev", false, "open the developer tools dock at startup")
	perf := flag.Bool("perf", true, "enable pipeline sampling for the devtools Frame tab")
	addr := flag.String("addr", "127.0.0.1:8145", "debug server listen address when -dev and -perf are set")
	fps := flag.Int("fps", 0, "desktop present cap: 60/120/144/240, -1/0 uncapped (default)")
	windowControl := flag.Bool("window-control", true, "draw custom minimize, maximize, and close controls in the titlebar")
	benchmark := flag.String("benchmark", "", "run a release benchmark scenario: resource-load, click-to-present, tab-lifecycle")
	fixture := flag.String("fixture", "", "HTML fixture path for -benchmark")
	cacheState := flag.String("cache", "", "cache state for -benchmark: cold or warm")
	viewport := flag.String("viewport", "960x640", "viewport WxH for -benchmark")
	samples := flag.Int("samples", 0, "sample count for -benchmark (0 uses scenario default)")
	resultsPath := flag.String("results", "", "JSON output path for -benchmark (stdout if empty)")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	if *benchmark != "" {
		res, err := bench.Run(ctx, bench.Config{
			Scenario:    *benchmark,
			FixturePath: *fixture,
			CacheState:  *cacheState,
			Viewport:    *viewport,
			Samples:     *samples,
			ResultsPath: *resultsPath,
		})
		stop()
		if err != nil {
			fmt.Fprintln(os.Stderr, "own-browser benchmark:", err)
			os.Exit(1)
		}
		if *resultsPath == "" {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			if err := enc.Encode(res); err != nil {
				fmt.Fprintln(os.Stderr, "own-browser benchmark:", err)
				os.Exit(1)
			}
		}
		return
	}

	opts := shell.RunOptions{
		DevTools:      *dev,
		Perf:          *perf,
		MaxFPS:        *fps,
		WindowControl: *windowControl,
	}
	if *dev && *perf && *addr != "" {
		startPprof(ctx, *addr)
	}

	err := shell.RunWithOptions(ctx, opts)
	stop()
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "own-browser:", err)
		os.Exit(1)
	}
}
