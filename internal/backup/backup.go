// Package backup compares the volumes in a report with a user-supplied backup
// manifest.
//
// The manifest is a declaration: someone (or a backup job) states that a
// volume was backed up at some time. This package only reads that declaration
// and classifies each volume as declared, stale, missing or unknown. It never
// reads backups or volume contents, never starts backup jobs, and never treats
// a manifest entry as proof that a backup can be restored.
package backup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jahau/docker-volume-inspector/internal/model"
)

// ManifestVersion is the manifest schema version this build reads.
const ManifestVersion = 1

// Limits that bound the work done on a manifest.
const (
	MaxManifestBytes = 16 << 20
	MaxEntries       = 100_000
	MaxVolumeName    = 255
)

// Statuses an entry may declare. An absent status means "ok".
var Statuses = []string{"ok", "partial", "failed"}

// Manifest is a parsed backup manifest.
type Manifest struct {
	SchemaVersion int
	Entries       []model.ManifestEntry
	// times holds the parsed lastBackupAt of each entry (zero when absent).
	times []time.Time
}

type rawManifest struct {
	Schema        string     `json:"schema"`
	SchemaVersion int        `json:"schemaVersion"`
	Entries       []rawEntry `json:"entries"`
}

type rawEntry struct {
	Volume       string  `json:"volume"`
	LastBackupAt *string `json:"lastBackupAt"`
	Status       *string `json:"status"`
}

// ParseManifest reads and validates a manifest. Errors name the entry and
// field but never echo more than the volume name.
func ParseManifest(r io.Reader) (*Manifest, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxManifestBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxManifestBytes {
		return nil, fmt.Errorf("manifest is larger than %d bytes", MaxManifestBytes)
	}
	var head struct {
		Schema        string `json:"schema"`
		SchemaVersion int    `json:"schemaVersion"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return nil, fmt.Errorf("not a JSON manifest: %w", err)
	}
	if head.Schema != model.BackupManifestSchema {
		if head.Schema == "" {
			return nil, fmt.Errorf("not a backup manifest (missing \"schema\": %q)", model.BackupManifestSchema)
		}
		return nil, fmt.Errorf("unexpected schema %q (want %q)", head.Schema, model.BackupManifestSchema)
	}
	if head.SchemaVersion != ManifestVersion {
		return nil, fmt.Errorf("unsupported manifest schemaVersion %d (this build reads version %d)", head.SchemaVersion, ManifestVersion)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var raw rawManifest
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("invalid manifest: %w", err)
	}
	if raw.Entries == nil {
		return nil, errors.New("invalid manifest: missing \"entries\" array")
	}
	if len(raw.Entries) > MaxEntries {
		return nil, fmt.Errorf("invalid manifest: more than %d entries", MaxEntries)
	}
	m := &Manifest{SchemaVersion: raw.SchemaVersion}
	for i, e := range raw.Entries {
		where := fmt.Sprintf("entries[%d]", i)
		if e.Volume == "" {
			return nil, fmt.Errorf("invalid manifest: %s: \"volume\" is missing or empty", where)
		}
		if len(e.Volume) > MaxVolumeName || !utf8.ValidString(e.Volume) || strings.ContainsFunc(e.Volume, isControl) {
			return nil, fmt.Errorf("invalid manifest: %s: \"volume\" must be at most %d bytes of text without control characters", where, MaxVolumeName)
		}
		where = fmt.Sprintf("entries[%d] (volume %s)", i, strconv.Quote(e.Volume))
		entry := model.ManifestEntry{Volume: e.Volume}
		var t time.Time
		if e.LastBackupAt != nil {
			t, err = time.Parse(time.RFC3339, *e.LastBackupAt)
			if err != nil {
				return nil, fmt.Errorf("invalid manifest: %s: \"lastBackupAt\" must be an RFC 3339 time such as 2026-12-01T02:00:00Z", where)
			}
			entry.LastBackupAt = t.UTC().Format(time.RFC3339)
		}
		if e.Status != nil {
			if !validStatus(*e.Status) {
				return nil, fmt.Errorf("invalid manifest: %s: \"status\" must be one of %s", where, strings.Join(Statuses, ", "))
			}
			entry.Status = *e.Status
		}
		m.Entries = append(m.Entries, entry)
		m.times = append(m.times, t)
	}
	return m, nil
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) }

func validStatus(s string) bool {
	for _, x := range Statuses {
		if s == x {
			return true
		}
	}
	return false
}

// ParseMaxAge parses a maximum backup age: a Go duration ("36h", "90m") or a
// whole number of days ("7d").
func ParseMaxAge(s string) (time.Duration, error) {
	var d time.Duration
	if n, ok := strings.CutSuffix(s, "d"); ok {
		days, err := strconv.Atoi(n)
		if err != nil || days < 1 || days > 3650 {
			return 0, fmt.Errorf("invalid maximum age %q: use whole days from 1d to 3650d, or a duration such as 36h", s)
		}
		d = time.Duration(days) * 24 * time.Hour
	} else {
		var err error
		d, err = time.ParseDuration(s)
		if err != nil {
			return 0, fmt.Errorf("invalid maximum age %q: use a duration such as 36h or a number of days such as 7d", s)
		}
	}
	if d < time.Minute || d > 3650*24*time.Hour {
		return 0, fmt.Errorf("invalid maximum age %q: must be between 1m and 3650d", s)
	}
	return d, nil
}

// Evaluate classifies every volume of rep against m. Ages are measured from
// rep.GeneratedAt, so the result is reproducible. rep is not modified.
func Evaluate(rep *model.Report, m *Manifest, maxAge time.Duration) (*model.BackupCoverage, error) {
	ref, err := time.Parse(time.RFC3339, rep.GeneratedAt)
	if err != nil {
		return nil, fmt.Errorf("report has no valid generatedAt (%q), so backup ages cannot be computed", rep.GeneratedAt)
	}
	byVolume := map[string][]int{}
	for i, e := range m.Entries {
		byVolume[e.Volume] = append(byVolume[e.Volume], i)
	}
	cov := &model.BackupCoverage{
		ManifestSchemaVersion: m.SchemaVersion,
		ManifestEntries:       len(m.Entries),
		ReferenceTime:         ref.UTC().Format(time.RFC3339),
		MaxAgeSeconds:         int64(maxAge / time.Second),
		Summary:               map[string]int{},
		Volumes:               []model.VolumeCoverage{},
		UnmatchedEntries:      []model.ManifestEntry{},
		Notice:                model.BackupNotice,
	}
	for _, c := range model.CoverageClasses {
		cov.Summary[c] = 0
	}
	present := map[string]bool{}
	for _, v := range rep.Volumes {
		present[v.Name] = true
		vc := classify(v.Name, byVolume[v.Name], m, ref, maxAge)
		cov.Summary[vc.Coverage]++
		cov.Volumes = append(cov.Volumes, vc)
	}
	sort.Slice(cov.Volumes, func(i, j int) bool { return cov.Volumes[i].Name < cov.Volumes[j].Name })
	for _, e := range m.Entries {
		if !present[e.Volume] {
			cov.UnmatchedEntries = append(cov.UnmatchedEntries, e)
		}
	}
	sort.SliceStable(cov.UnmatchedEntries, func(i, j int) bool {
		a, b := cov.UnmatchedEntries[i], cov.UnmatchedEntries[j]
		if a.Volume != b.Volume {
			return a.Volume < b.Volume
		}
		return a.LastBackupAt < b.LastBackupAt
	})
	return cov, nil
}

func classify(name string, idx []int, m *Manifest, ref time.Time, maxAge time.Duration) model.VolumeCoverage {
	vc := model.VolumeCoverage{Name: name, ManifestEntries: len(idx)}
	switch {
	case len(idx) == 0:
		vc.Coverage = model.CoverageMissing
		vc.Reason = "no manifest entry names this volume"
		return vc
	case len(idx) > 1:
		vc.Coverage = model.CoverageUnknown
		vc.Reason = fmt.Sprintf("%d manifest entries name this volume; merge them into one", len(idx))
		return vc
	}
	e, t := m.Entries[idx[0]], m.times[idx[0]]
	vc.LastBackupAt = e.LastBackupAt
	vc.Status = e.Status
	switch {
	case e.Status != "" && e.Status != "ok":
		vc.Coverage = model.CoverageUnknown
		vc.Reason = fmt.Sprintf("the manifest declares status %q for the last backup", e.Status)
		return vc
	case e.LastBackupAt == "":
		vc.Coverage = model.CoverageUnknown
		vc.Reason = "the manifest entry has no lastBackupAt"
		return vc
	case t.After(ref):
		vc.Coverage = model.CoverageUnknown
		vc.Reason = "lastBackupAt is later than the report time; the manifest is newer than the report or a clock is wrong"
		return vc
	}
	age := ref.Sub(t)
	secs := int64(age / time.Second)
	vc.AgeSeconds = &secs
	if age > maxAge {
		vc.Coverage = model.CoverageStale
		vc.Reason = fmt.Sprintf("last declared backup is %s old, more than the %s limit", FormatAge(age), FormatAge(maxAge))
		return vc
	}
	vc.Coverage = model.CoverageDeclared
	vc.Reason = fmt.Sprintf("last declared backup is %s old, within the %s limit", FormatAge(age), FormatAge(maxAge))
	return vc
}

// FormatAge formats a non-negative duration compactly: "45m", "7h", "3d 4h".
func FormatAge(d time.Duration) string {
	d = d.Truncate(time.Minute)
	days := int64(d / (24 * time.Hour))
	hours := int64(d%(24*time.Hour)) / int64(time.Hour)
	mins := int64(d%time.Hour) / int64(time.Minute)
	switch {
	case days > 0 && hours > 0:
		return fmt.Sprintf("%dd %dh", days, hours)
	case days > 0:
		return fmt.Sprintf("%dd", days)
	case hours > 0 && mins > 0:
		return fmt.Sprintf("%dh %dm", hours, mins)
	case hours > 0:
		return fmt.Sprintf("%dh", hours)
	}
	return fmt.Sprintf("%dm", mins)
}
