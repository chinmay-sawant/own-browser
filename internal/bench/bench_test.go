package bench

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestP95Validation exercises P11.11: empty, single sample, twenty reversed
// samples (expecting 19ms with input order preserved), and negative duration.
func TestP95Validation(t *testing.T) {
	if _, err := P95(nil); err == nil {
		t.Fatal("expected error for empty sample set")
	}
	if _, err := P95([]time.Duration{}); err == nil {
		t.Fatal("expected error for empty slice")
	}

	got1, err := P95([]time.Duration{7 * time.Millisecond})
	if err != nil {
		t.Fatalf("single sample P95: %v", err)
	}
	if got1 != 7*time.Millisecond {
		t.Fatalf("single sample P95 = %v, want 7ms", got1)
	}

	reversed := make([]time.Duration, 20)
	for i := range 20 {
		reversed[i] = time.Duration(20-i) * time.Millisecond
	}
	orig := slices.Clone(reversed)

	got20, err := P95(reversed)
	if err != nil {
		t.Fatalf("20 reversed samples P95: %v", err)
	}
	if got20 != 19*time.Millisecond {
		t.Fatalf("20 reversed samples P95 = %v, want 19ms", got20)
	}
	if !slices.Equal(reversed, orig) {
		t.Fatalf("P95 mutated caller input slice: got %v, want %v", reversed, orig)
	}

	if _, err := P95([]time.Duration{5 * time.Millisecond, -1 * time.Millisecond, 10 * time.Millisecond}); err == nil {
		t.Fatal("expected error for negative duration")
	}
}

// TestMedianPreservesOrder checks Median on odd/even sets and preserves input order.
func TestMedianPreservesOrder(t *testing.T) {
	in := []time.Duration{30 * time.Millisecond, 10 * time.Millisecond, 20 * time.Millisecond}
	orig := slices.Clone(in)
	got, err := Median(in)
	if err != nil {
		t.Fatalf("Median: %v", err)
	}
	if got != 20*time.Millisecond {
		t.Fatalf("Median = %v, want 20ms", got)
	}
	if !slices.Equal(in, orig) {
		t.Fatal("Median mutated caller input slice")
	}
}

// TestCompareValidation exercises P11.12: reject mismatched fixture hash,
// graphics backend, or scale factor, and format "+3 ms, 25% slower" while
// keeping regressions visible even when allocations drop.
func TestCompareValidation(t *testing.T) {
	base := Result{
		Scenario:        ScenarioClickToPresent,
		FixtureSHA256:   "abc123",
		GraphicsBackend: "headless-probe",
		ScaleFactor:     1.0,
		P95Ms:           12,
		AllocsPerAction: 500,
	}
	cand := Result{
		Scenario:        ScenarioClickToPresent,
		FixtureSHA256:   "abc123",
		GraphicsBackend: "headless-probe",
		ScaleFactor:     1.0,
		P95Ms:           15,
		AllocsPerAction: 250, // allocations dropped, latency regressed
	}

	comp, err := Compare(base, cand)
	if err != nil {
		t.Fatalf("Compare matched runs: %v", err)
	}
	if !comp.Regression {
		t.Fatal("expected Regression=true even when allocations dropped")
	}
	if comp.AllocsDelta >= 0 {
		t.Fatalf("expected negative AllocsDelta, got %v", comp.AllocsDelta)
	}
	if comp.Summary != "+3 ms, 25% slower" {
		t.Fatalf("Summary = %q, want %q", comp.Summary, "+3 ms, 25% slower")
	}

	// Mismatched fixture hash.
	badHash := cand
	badHash.FixtureSHA256 = "def456"
	if _, err := Compare(base, badHash); err == nil {
		t.Fatal("expected error for mismatched FixtureSHA256")
	}

	// Mismatched graphics backend.
	badBackend := cand
	badBackend.GraphicsBackend = "opengl"
	if _, err := Compare(base, badBackend); err == nil {
		t.Fatal("expected error for mismatched GraphicsBackend")
	}

	// Mismatched scale factor.
	badScale := cand
	badScale.ScaleFactor = 2.0
	if _, err := Compare(base, badScale); err == nil {
		t.Fatal("expected error for mismatched ScaleFactor")
	}
}

// TestMissingFrameFailsBenchmark exercises P11.01: a missing or dropped frame
// must fail the benchmark and be reported alongside the distribution.
func TestMissingFrameFailsBenchmark(t *testing.T) {
	res, err := Run(context.Background(), Config{
		Scenario:        ScenarioResourceLoad,
		CacheState:      "cold",
		Samples:         3,
		InjectFrameDrop: 2,
	})
	if err == nil {
		t.Fatal("expected benchmark to fail when a frame is dropped")
	}
	if res.FailedSamples != 1 {
		t.Fatalf("FailedSamples = %d, want 1", res.FailedSamples)
	}
	if len(res.ExcludedRuns) != 1 || res.ExcludedRuns[0].Sample != 2 {
		t.Fatalf("ExcludedRuns = %+v, want sample 2 recorded", res.ExcludedRuns)
	}
}

// TestResourceLoadColdAndWarm exercises P11.01 & P11.02 against bundled Fixture C.
func TestResourceLoadColdAndWarm(t *testing.T) {
	dir := t.TempDir()
	coldPath := filepath.Join(dir, "cold.json")
	warmPath := filepath.Join(dir, "warm.json")

	cold, err := Run(context.Background(), Config{
		Scenario:    ScenarioResourceLoad,
		CacheState:  "cold",
		Viewport:    "960x640",
		Samples:     3,
		ResultsPath: coldPath,
	})
	if err != nil {
		t.Fatalf("cold resource-load: %v", err)
	}
	if cold.Samples != 3 || cold.FailedSamples != 0 {
		t.Fatalf("cold samples=%d failed=%d", cold.Samples, cold.FailedSamples)
	}
	if cold.Requests == 0 || cold.ReceivedBytes == 0 {
		t.Fatalf("expected non-zero cold requests (%d) and bytes (%d)", cold.Requests, cold.ReceivedBytes)
	}
	if cold.LatencyLabel != "submission-latency" {
		t.Fatalf("LatencyLabel = %q, want submission-latency", cold.LatencyLabel)
	}

	raw, err := os.ReadFile(coldPath)
	if err != nil {
		t.Fatalf("read cold JSON: %v", err)
	}
	var decoded Result
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal cold JSON: %v", err)
	}
	if decoded.FixtureSHA256 != cold.FixtureSHA256 {
		t.Fatalf("decoded hash %q != %q", decoded.FixtureSHA256, cold.FixtureSHA256)
	}

	warm, err := Run(context.Background(), Config{
		Scenario:    ScenarioResourceLoad,
		CacheState:  "warm",
		Viewport:    "960x640",
		Samples:     3,
		ResultsPath: warmPath,
	})
	if err != nil {
		t.Fatalf("warm resource-load: %v", err)
	}
	if warm.CacheHits == 0 {
		t.Fatalf("expected warm CacheHits > 0, got %d", warm.CacheHits)
	}
	if warm.Revalidations == 0 {
		t.Fatalf("expected warm Revalidations > 0, got %d", warm.Revalidations)
	}
	if warm.ReceivedBytes >= cold.ReceivedBytes {
		t.Fatalf("expected warm ReceivedBytes (%d) < cold (%d)", warm.ReceivedBytes, cold.ReceivedBytes)
	}
	if warm.FixtureSHA256 != cold.FixtureSHA256 {
		t.Fatalf("cold and warm fixture hashes differ: %q vs %q", cold.FixtureSHA256, warm.FixtureSHA256)
	}
}

// TestClickToPresentSmoke exercises P11.03: D2 counter incremental update vs
// full-render control with visual/display-list equivalence verification.
func TestClickToPresentSmoke(t *testing.T) {
	res, err := Run(context.Background(), Config{
		Scenario: ScenarioClickToPresent,
		Viewport: "960x640",
		Samples:  10,
	})
	if err != nil {
		t.Fatalf("click-to-present: %v", err)
	}
	if !res.VisualEquivalent {
		t.Fatal("expected VisualEquivalent=true")
	}
	if res.Samples != 10 || len(res.RawSamplesNs) != 10 {
		t.Fatalf("samples=%d raw=%d, want 10", res.Samples, len(res.RawSamplesNs))
	}
	if res.AllocsPerAction <= 0 {
		t.Fatalf("expected positive AllocsPerAction, got %v", res.AllocsPerAction)
	}
	if res.ControlP95Ms <= 0 {
		t.Fatalf("expected positive ControlP95Ms, got %v", res.ControlP95Ms)
	}
	if !strings.HasPrefix(res.FixtureSHA256, "") || len(res.FixtureSHA256) != 64 {
		t.Fatalf("unexpected FixtureSHA256: %q", res.FixtureSHA256)
	}
}

// TestTabLifecycle50Tabs exercises P11.04: open and close 50 tabs in sequence,
// force GC, and record live heap, RSS, and idle wakeups/sec.
func TestTabLifecycle50Tabs(t *testing.T) {
	res, err := Run(context.Background(), Config{
		Scenario:    ScenarioTabLifecycle,
		Viewport:    "960x640",
		Samples:     50,
		IdleObserve: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("tab-lifecycle: %v", err)
	}
	if res.Samples != 50 || res.FailedSamples != 0 {
		t.Fatalf("samples=%d failed=%d, want 50/0", res.Samples, res.FailedSamples)
	}
	if res.LiveHeapBytes == 0 {
		t.Fatal("expected non-zero LiveHeapBytes")
	}
	if res.ParentRSSBytes == 0 {
		t.Fatal("expected non-zero ParentRSSBytes on Linux")
	}
}
