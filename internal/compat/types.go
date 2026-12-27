// Package compat implements Phase 10 web compatibility, framework reduction,
// denominator integrity, inspector, accessibility, and usability verification.
package compat

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Outcome classifies the result of a single compatibility test case.
type Outcome string

const (
	OutcomePass         Outcome = "pass"
	OutcomeFail         Outcome = "fail"
	OutcomeTimeout      Outcome = "timeout"
	OutcomeCrash        Outcome = "crash"
	OutcomeUnsupported  Outcome = "unsupported"
	OutcomeHarnessError Outcome = "harness-error"
	OutcomeSkipped      Outcome = "skipped"
)

// Valid reports whether o is a known Outcome value.
func (o Outcome) Valid() bool {
	switch o {
	case OutcomePass, OutcomeFail, OutcomeTimeout, OutcomeCrash,
		OutcomeUnsupported, OutcomeHarnessError, OutcomeSkipped:
		return true
	default:
		return false
	}
}

// Sentinel errors returned by manifest and report validation.
var (
	ErrDuplicateID      = errors.New("compat: duplicate test ID")
	ErrEmptyID          = errors.New("compat: empty test ID")
	ErrUnknownID        = errors.New("compat: observation ID not declared in manifest")
	ErrInvalidOutcome   = errors.New("compat: invalid outcome")
	ErrEmptyManifest    = errors.New("compat: manifest has no selected tests")
	ErrIncompleteReport = errors.New("compat: report is incomplete")
)

// RevisionMeta pins the exact WPT corpus revision metadata.
type RevisionMeta struct {
	Tag    string `json:"tag"`
	Commit string `json:"commit"`
	Source string `json:"source"`
	Note   string `json:"note,omitempty"`
}

// BundleRecord documents the provenance and license of a local framework bundle.
type BundleRecord struct {
	Name       string `json:"name"`
	Version    string `json:"version"`
	License    string `json:"license"`
	Path       string `json:"path"`
	Provenance string `json:"provenance"`
}

// TestSpec declares one selected compatibility test in testdata/wpt/manifest.json.
type TestSpec struct {
	ID          string `json:"id"`
	Area        string `json:"area"`
	Kind        string `json:"kind"`
	Fixture     string `json:"fixture"`
	Description string `json:"description"`
	Owner       string `json:"owner"`
}

// ExcludedSpec documents an explicitly excluded test ID and why it is excluded.
type ExcludedSpec struct {
	ID     string `json:"id"`
	Area   string `json:"area"`
	Reason string `json:"reason"`
}

// Manifest is the pinned compatibility corpus definition.
type Manifest struct {
	SchemaVersion  int               `json:"schema_version"`
	Corpus         string            `json:"corpus"`
	Revision       RevisionMeta      `json:"revision"`
	EngineVersions map[string]string `json:"engine_versions"`
	Bundles        []BundleRecord    `json:"bundles"`
	Selected       []TestSpec        `json:"selected"`
	Excluded       []ExcludedSpec    `json:"excluded"`
	BaseDir        string            `json:"-"`
}

// LoadManifest reads and validates a manifest.json file from disk.
func LoadManifest(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("decode manifest: %w", err)
	}
	m.BaseDir = filepath.Dir(path)
	if err := ValidateManifest(&m); err != nil {
		return nil, err
	}
	return &m, nil
}

// ValidateManifest checks that all selected and excluded IDs are non-empty and
// unique before any test execution or percentage computation occurs.
func ValidateManifest(m *Manifest) error {
	if m == nil || len(m.Selected) == 0 {
		return ErrEmptyManifest
	}
	seen := make(map[string]struct{}, len(m.Selected)+len(m.Excluded))
	for _, spec := range m.Selected {
		id := strings.TrimSpace(spec.ID)
		if id == "" {
			return ErrEmptyID
		}
		if _, dup := seen[id]; dup {
			return fmt.Errorf("%w: %s", ErrDuplicateID, id)
		}
		seen[id] = struct{}{}
	}
	for _, exc := range m.Excluded {
		id := strings.TrimSpace(exc.ID)
		if id == "" {
			return ErrEmptyID
		}
		if _, dup := seen[id]; dup {
			return fmt.Errorf("%w: %s", ErrDuplicateID, id)
		}
		seen[id] = struct{}{}
	}
	return nil
}

// FixtureDigest returns the hex SHA-256 digest of a fixture file under BaseDir.
func (m *Manifest) FixtureDigest(relPath string) (string, error) {
	data, err := os.ReadFile(filepath.Join(m.BaseDir, relPath))
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// Observation records the deterministic outcome of one compatibility test.
type Observation struct {
	ID            string  `json:"id"`
	Area          string  `json:"area"`
	Outcome       Outcome `json:"outcome"`
	Artifact      string  `json:"artifact"`
	Detail        string  `json:"detail,omitempty"`
	Owner         string  `json:"owner,omitempty"`
	FixtureDigest string  `json:"fixture_digest,omitempty"`
	Assertions    int     `json:"assertions,omitempty"`
	DurationMs    int64   `json:"duration_ms,omitempty"`
}

// AreaCounts holds raw outcome counts for an area or total denominator.
// Skipped and Unsupported are always included in Total so percentages never
// hide missing platform capabilities.
type AreaCounts struct {
	Pass             int      `json:"pass"`
	Fail             int      `json:"fail"`
	Timeout          int      `json:"timeout"`
	Crash            int      `json:"crash"`
	Unsupported      int      `json:"unsupported"`
	HarnessError     int      `json:"harness_error"`
	Skipped          int      `json:"skipped"`
	Total            int      `json:"total"`
	CompatibilityPct *float64 `json:"compatibility_pct,omitempty"`
}

func (c *AreaCounts) add(o Outcome) {
	switch o {
	case OutcomePass:
		c.Pass++
	case OutcomeFail:
		c.Fail++
	case OutcomeTimeout:
		c.Timeout++
	case OutcomeCrash:
		c.Crash++
	case OutcomeUnsupported:
		c.Unsupported++
	case OutcomeHarnessError:
		c.HarnessError++
	case OutcomeSkipped:
		c.Skipped++
	}
	c.Total++
}

func (c *AreaCounts) finalize(complete bool) {
	if !complete || c.Total == 0 {
		c.CompatibilityPct = nil
		return
	}
	pct := float64(c.Pass) * 100.0 / float64(c.Total)
	c.CompatibilityPct = &pct
}

// EkumaConformance tracks pure ECMAScript language conformance separately from
// browser DOM/layout/fetch compatibility (P10.04).
type EkumaConformance struct {
	Engine  string `json:"engine"`
	Version string `json:"version"`
	Pass    int    `json:"pass"`
	Fail    int    `json:"fail"`
	Total   int    `json:"total"`
}

// Report is the reproducible JSON report produced by a compatibility run.
type Report struct {
	Corpus           string                `json:"corpus"`
	Revision         RevisionMeta          `json:"revision"`
	EngineVersions   map[string]string     `json:"engine_versions"`
	Complete         bool                  `json:"complete"`
	IncompleteReason string                `json:"incomplete_reason,omitempty"`
	MissingIDs       []string              `json:"missing_ids,omitempty"`
	RawOutput        string                `json:"raw_output,omitempty"`
	Observations     []Observation         `json:"observations"`
	ByArea           map[string]AreaCounts `json:"by_area"`
	Total            AreaCounts            `json:"total"`
	Ekuma            EkumaConformance      `json:"ekuma_language_conformance"`
	Excluded         []ExcludedSpec        `json:"excluded"`
}

// BuildReport validates observations against the manifest, rejects duplicate
// IDs before computing any percentage (P10.13), detects missing results as an
// incomplete run while preserving raw output (P10.14), sorts observations by
// ID, and computes raw denominators per area (P10.04).
func BuildReport(m *Manifest, obs []Observation, ekuma EkumaConformance, rawOutput string) (*Report, error) {
	if err := ValidateManifest(m); err != nil {
		return nil, err
	}

	declared := make(map[string]TestSpec, len(m.Selected))
	for _, s := range m.Selected {
		declared[s.ID] = s
	}

	seen := make(map[string]struct{}, len(obs))
	sorted := make([]Observation, 0, len(obs))
	for _, o := range obs {
		id := strings.TrimSpace(o.ID)
		if id == "" {
			return nil, ErrEmptyID
		}
		if _, dup := seen[id]; dup {
			return nil, fmt.Errorf("%w: %s", ErrDuplicateID, id)
		}
		if !o.Outcome.Valid() {
			return nil, fmt.Errorf("%w: %q for %s", ErrInvalidOutcome, o.Outcome, id)
		}
		spec, ok := declared[id]
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnknownID, id)
		}
		if o.Area == "" {
			o.Area = spec.Area
		}
		if o.Owner == "" {
			o.Owner = spec.Owner
		}
		seen[id] = struct{}{}
		sorted = append(sorted, o)
	}

	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].ID < sorted[j].ID
	})

	var missing []string
	for _, s := range m.Selected {
		if _, ok := seen[s.ID]; !ok {
			missing = append(missing, s.ID)
		}
	}
	sort.Strings(missing)

	complete := len(missing) == 0
	incompleteReason := ""
	if !complete {
		incompleteReason = fmt.Sprintf("missing %d of %d selected test results (possible child crash)", len(missing), len(m.Selected))
	}

	byArea := make(map[string]AreaCounts)
	var total AreaCounts
	for _, o := range sorted {
		ac := byArea[o.Area]
		ac.add(o.Outcome)
		byArea[o.Area] = ac
		total.add(o.Outcome)
	}
	for area, ac := range byArea {
		ac.finalize(complete)
		byArea[area] = ac
	}
	total.finalize(complete)

	rep := &Report{
		Corpus:           m.Corpus,
		Revision:         m.Revision,
		EngineVersions:   m.EngineVersions,
		Complete:         complete,
		IncompleteReason: incompleteReason,
		MissingIDs:       missing,
		RawOutput:        rawOutput,
		Observations:     sorted,
		ByArea:           byArea,
		Total:            total,
		Ekuma:            ekuma,
		Excluded:         m.Excluded,
	}
	return rep, nil
}

// FirstDifference identifies the earliest observable divergence between Own
// Browser and a reference browser (P10.07).
type FirstDifference string

const (
	DiffParsedChildren FirstDifference = "different-parsed-children"
	DiffGeometry       FirstDifference = "same-tree-different-geometry"
	DiffPaintImage     FirstDifference = "same-operations-different-image"
	DiffEventDispatch  FirstDifference = "right-target-absent-listener"
)

// FailureRoute maps a confirmed compatibility divergence to its owning subsystem
// and the next diagnostic artifact to collect.
type FailureRoute struct {
	Owner        string `json:"owner"`
	NextEvidence string `json:"next_evidence"`
}

// RouteFailure routes a confirmed compatibility failure to Blinkless, Skialess,
// OwnFrame, or Own Browser bindings per the Phase 10 triage table (P10.07).
func RouteFailure(diff FirstDifference) FailureRoute {
	switch diff {
	case DiffParsedChildren:
		return FailureRoute{
			Owner:        "blinkless (document parser)",
			NextEvidence: "Matching input bytes and tree dump",
		}
	case DiffGeometry:
		return FailureRoute{
			Owner:        "blinkless (adapter or layout)",
			NextEvidence: "Resolved styles and boxes",
		}
	case DiffPaintImage:
		return FailureRoute{
			Owner:        "skialess (replay backend)",
			NextEvidence: "Native crop and backend version",
		}
	case DiffEventDispatch:
		return FailureRoute{
			Owner:        "own-browser/script (event dispatch or bindings) / ownframe (input)",
			NextEvidence: "Capture, target and bubble trace",
		}
	default:
		return FailureRoute{
			Owner:        "own-browser",
			NextEvidence: "Minimal HTML reproduction and console/event trace",
		}
	}
}
