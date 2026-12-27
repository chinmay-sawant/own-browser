// Package bench implements the Phase 11 measurement and benchmark harness.
package bench

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"time"
)

// ExcludedRun records a sample excluded from summary statistics along with
// the reason for exclusion.
type ExcludedRun struct {
	Sample int    `json:"sample"`
	Reason string `json:"reason"`
}

// Result captures the structured output of one benchmark scenario run.
type Result struct {
	Scenario          string        `json:"scenario"`
	Revision          string        `json:"revision"`
	GoVersion         string        `json:"go_version"`
	OS                string        `json:"os"`
	Arch              string        `json:"arch"`
	GraphicsBackend   string        `json:"graphics_backend"`
	ScaleFactor       float64       `json:"scale_factor"`
	Viewport          string        `json:"viewport"`
	CacheState        string        `json:"cache_state"`
	FixturePath       string        `json:"fixture_path"`
	FixtureSHA256     string        `json:"fixture_sha256"`
	Samples           int           `json:"samples"`
	RequestedSamples  int           `json:"requested_samples"`
	FailedSamples     int           `json:"failed_samples"`
	MedianMs          float64       `json:"median_ms"`
	P95Ms             float64       `json:"p95_ms"`
	ControlMedianMs   float64       `json:"control_median_ms,omitempty"`
	ControlP95Ms      float64       `json:"control_p95_ms,omitempty"`
	LatencyLabel      string        `json:"latency_label"`
	ReceivedBytes     int64         `json:"received_bytes"`
	Requests          int64         `json:"requests"`
	CacheHits         int64         `json:"cache_hits"`
	Revalidations     int64         `json:"revalidations"`
	AllocsPerAction   float64       `json:"allocs_per_action"`
	BytesPerAction    float64       `json:"bytes_per_action,omitempty"`
	FullRedrawCount   int           `json:"full_redraw_count"`
	ParentRSSBytes    uint64        `json:"parent_rss_bytes"`
	ChildRSSBytes     uint64        `json:"child_rss_bytes"`
	LiveHeapBytes     uint64        `json:"live_heap_bytes"`
	IdleWakeupsPerSec float64       `json:"idle_wakeups_per_sec"`
	RawSamplesNs      []int64       `json:"raw_samples_ns"`
	ExcludedRuns      []ExcludedRun `json:"excluded_runs,omitempty"`
	VisualEquivalent  bool          `json:"visual_equivalent"`
}

// Comparison reports a matched baseline-vs-candidate latency comparison.
type Comparison struct {
	BaselineMs    float64 `json:"baseline_ms"`
	CandidateMs   float64 `json:"candidate_ms"`
	DeltaMs       float64 `json:"delta_ms"`
	PercentChange float64 `json:"percent_change"`
	AllocsDelta   float64 `json:"allocs_delta"`
	Regression    bool    `json:"regression"`
	Summary       string  `json:"summary"`
}

// P95 computes the nearest-rank 95th percentile of samples without mutating
// the caller's slice. It rejects empty slices and negative durations.
func P95(samples []time.Duration) (time.Duration, error) {
	if len(samples) == 0 {
		return 0, errors.New("empty sample set")
	}
	ordered := slices.Clone(samples)
	slices.Sort(ordered)
	if ordered[0] < 0 {
		return 0, errors.New("negative latency")
	}
	rank := len(ordered) - len(ordered)/20
	return ordered[rank-1], nil
}

// Median computes the median of samples without mutating the caller's slice.
// It rejects empty slices and negative durations.
func Median(samples []time.Duration) (time.Duration, error) {
	if len(samples) == 0 {
		return 0, errors.New("empty sample set")
	}
	ordered := slices.Clone(samples)
	slices.Sort(ordered)
	if ordered[0] < 0 {
		return 0, errors.New("negative latency")
	}
	n := len(ordered)
	if n%2 == 1 {
		return ordered[n/2], nil
	}
	return (ordered[n/2-1] + ordered[n/2]) / 2, nil
}

// Compare validates that baseline and candidate were collected under matching
// fixture digest, graphics backend, and display scale factor, then computes
// the latency delta and direction. A latency regression remains flagged even
// when allocations per action decrease.
func Compare(baseline, candidate Result) (Comparison, error) {
	if baseline.FixtureSHA256 == "" || candidate.FixtureSHA256 == "" || baseline.FixtureSHA256 != candidate.FixtureSHA256 {
		return Comparison{}, fmt.Errorf("fixture hash mismatch: baseline %q vs candidate %q", baseline.FixtureSHA256, candidate.FixtureSHA256)
	}
	if baseline.GraphicsBackend != candidate.GraphicsBackend {
		return Comparison{}, fmt.Errorf("graphics backend mismatch: baseline %q vs candidate %q", baseline.GraphicsBackend, candidate.GraphicsBackend)
	}
	if baseline.ScaleFactor != candidate.ScaleFactor {
		return Comparison{}, fmt.Errorf("scale factor mismatch: baseline %g vs candidate %g", baseline.ScaleFactor, candidate.ScaleFactor)
	}

	baseMs := baseline.P95Ms
	candMs := candidate.P95Ms
	if baseMs == 0 && candMs == 0 {
		baseMs = baseline.MedianMs
		candMs = candidate.MedianMs
	}
	delta := candMs - baseMs
	var pct float64
	if baseMs > 0 {
		pct = (delta / baseMs) * 100
	}

	comp := Comparison{
		BaselineMs:    baseMs,
		CandidateMs:   candMs,
		DeltaMs:       delta,
		PercentChange: pct,
		AllocsDelta:   candidate.AllocsPerAction - baseline.AllocsPerAction,
		Regression:    delta > 0,
		Summary:       formatDeltaSummary(delta, pct),
	}
	return comp, nil
}

func formatDeltaSummary(deltaMs, pct float64) string {
	switch {
	case deltaMs > 0:
		return fmt.Sprintf("+%s ms, %s%% slower", formatCompact(deltaMs, 2), formatCompact(pct, 1))
	case deltaMs < 0:
		return fmt.Sprintf("-%s ms, %s%% faster", formatCompact(-deltaMs, 2), formatCompact(-pct, 1))
	default:
		return "0 ms, 0% change"
	}
}

func formatCompact(v float64, decimals int) string {
	if math.Abs(v-math.Round(v)) < 1e-9 {
		return fmt.Sprintf("%.0f", math.Round(v))
	}
	return fmt.Sprintf("%.*f", decimals, v)
}
