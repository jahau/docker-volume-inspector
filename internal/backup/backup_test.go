package backup

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jahau/docker-volume-inspector/internal/model"
)

func manifest(t *testing.T, entries string) *Manifest {
	t.Helper()
	m, err := ParseManifest(strings.NewReader(`{"schema": "docker-volume-inspector/backup-manifest", "schemaVersion": 1, "entries": [` + entries + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func report(names ...string) *model.Report {
	r := &model.Report{GeneratedAt: "2026-12-01T09:00:00Z"}
	for _, n := range names {
		r.Volumes = append(r.Volumes, model.Volume{Name: n})
	}
	return r
}

func byName(c *model.BackupCoverage) map[string]model.VolumeCoverage {
	out := map[string]model.VolumeCoverage{}
	for _, v := range c.Volumes {
		out[v.Name] = v
	}
	return out
}

func TestClassification(t *testing.T) {
	m := manifest(t, `
		{"volume": "fresh", "lastBackupAt": "2026-12-01T02:00:00Z", "status": "ok"},
		{"volume": "no-status", "lastBackupAt": "2026-11-30T09:00:00Z"},
		{"volume": "boundary", "lastBackupAt": "2026-11-29T09:00:00Z"},
		{"volume": "old", "lastBackupAt": "2026-11-29T08:59:59Z"},
		{"volume": "dup", "lastBackupAt": "2026-12-01T01:00:00Z"},
		{"volume": "dup", "lastBackupAt": "2026-12-01T02:00:00Z"},
		{"volume": "no-time"},
		{"volume": "null-time", "lastBackupAt": null},
		{"volume": "future", "lastBackupAt": "2026-12-01T09:00:01Z"},
		{"volume": "failed", "lastBackupAt": "2026-12-01T02:00:00Z", "status": "failed"},
		{"volume": "partial", "lastBackupAt": "2026-12-01T02:00:00Z", "status": "partial"},
		{"volume": "offset", "lastBackupAt": "2026-12-01T05:00:00+02:00"},
		{"volume": "gone", "lastBackupAt": "2026-11-01T00:00:00Z"}`)
	rep := report("fresh", "no-status", "boundary", "old", "dup", "no-time", "null-time", "future", "failed", "partial", "offset", "absent")
	c, err := Evaluate(rep, m, 48*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"fresh": "declared", "no-status": "declared", "boundary": "declared", "offset": "declared",
		"old": "stale",
		"dup": "unknown", "no-time": "unknown", "null-time": "unknown", "future": "unknown", "failed": "unknown", "partial": "unknown",
		"absent": "missing",
	}
	got := byName(c)
	for name, class := range want {
		if got[name].Coverage != class {
			t.Errorf("%s: got %s (%s), want %s", name, got[name].Coverage, got[name].Reason, class)
		}
	}
	if len(got) != len(want) {
		t.Errorf("got %d volumes, want %d", len(got), len(want))
	}
	if g := c.Summary; g["declared"] != 4 || g["stale"] != 1 || g["unknown"] != 6 || g["missing"] != 1 {
		t.Errorf("summary %v", g)
	}
	if got["dup"].ManifestEntries != 2 || !strings.Contains(got["dup"].Reason, "2 manifest entries") {
		t.Errorf("dup: %+v", got["dup"])
	}
	if !strings.Contains(got["failed"].Reason, `status "failed"`) || got["failed"].Status != "failed" {
		t.Errorf("failed: %+v", got["failed"])
	}
	if got["future"].AgeSeconds != nil || !strings.Contains(got["future"].Reason, "later than the report time") {
		t.Errorf("future: %+v", got["future"])
	}
	if a := got["fresh"].AgeSeconds; a == nil || *a != 7*3600 {
		t.Errorf("fresh age %v", a)
	}
	// Times are normalised to UTC.
	if got["offset"].LastBackupAt != "2026-12-01T03:00:00Z" {
		t.Errorf("offset: %+v", got["offset"])
	}
	if got["old"].Reason != "last declared backup is 2d old, more than the 2d limit" {
		t.Errorf("old reason %q", got["old"].Reason)
	}
	if len(c.UnmatchedEntries) != 1 || c.UnmatchedEntries[0].Volume != "gone" {
		t.Errorf("unmatched %+v", c.UnmatchedEntries)
	}
	if c.ReferenceTime != rep.GeneratedAt || c.MaxAgeSeconds != 172800 || c.ManifestEntries != 13 || c.Notice != model.BackupNotice {
		t.Errorf("header %+v", c)
	}
}

func TestEmptyManifestAndReport(t *testing.T) {
	c, err := Evaluate(report("a", "b"), manifest(t, ""), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if c.Summary["missing"] != 2 || len(c.UnmatchedEntries) != 0 {
		t.Errorf("%+v", c)
	}
	c, err = Evaluate(report(), manifest(t, `{"volume": "x"}`), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	// Empty lists, not null, in JSON.
	b, _ := json.Marshal(c)
	if !strings.Contains(string(b), `"volumes":[]`) || !strings.Contains(string(b), `"unmatchedEntries":[{"volume":"x"}]`) {
		t.Errorf("%s", b)
	}
	if _, err := Evaluate(&model.Report{GeneratedAt: "yesterday"}, manifest(t, ""), time.Hour); err == nil {
		t.Error("invalid generatedAt accepted")
	}
}

func TestInputIsNotModifiedAndResultIsDeterministic(t *testing.T) {
	m := manifest(t, `{"volume": "b", "lastBackupAt": "2026-12-01T00:00:00Z"}, {"volume": "z"}, {"volume": "y"}, {"volume": "a"}`)
	rep := report("b", "a", "c")
	before, _ := json.Marshal(rep)
	first, _ := Evaluate(rep, m, time.Hour)
	for range 3 {
		again, _ := Evaluate(rep, m, time.Hour)
		x, _ := json.Marshal(first)
		y, _ := json.Marshal(again)
		if string(x) != string(y) {
			t.Fatal("results differ")
		}
	}
	after, _ := json.Marshal(rep)
	if string(before) != string(after) {
		t.Error("report modified")
	}
	if first.Volumes[0].Name != "a" || first.UnmatchedEntries[0].Volume != "y" {
		t.Errorf("not sorted: %+v", first)
	}
}

func TestMalformedManifests(t *testing.T) {
	head := `"schema": "docker-volume-inspector/backup-manifest", "schemaVersion": 1`
	cases := []struct{ doc, want string }{
		{``, "not a JSON manifest"},
		{`[]`, "not a JSON manifest"},
		{`{"entries": []}`, `missing "schema"`},
		{`{"schema": "docker-volume-inspector/report", "schemaVersion": 1, "entries": []}`, "unexpected schema"},
		{`{"schema": "docker-volume-inspector/backup-manifest", "schemaVersion": 2, "entries": []}`, "unsupported manifest schemaVersion 2"},
		{`{` + head + `}`, `missing "entries"`},
		{`{` + head + `, "entries": {}}`, "invalid manifest"},
		{`{` + head + `, "entries": [{"volume": ""}]}`, `entries[0]: "volume" is missing`},
		{`{` + head + `, "entries": [{"lastBackupAt": "2026-12-01T00:00:00Z"}]}`, `entries[0]: "volume" is missing`},
		{`{` + head + `, "entries": [{"volume": "a\u001b[31m"}]}`, "control characters"},
		{`{` + head + `, "entries": [{"volume": "` + strings.Repeat("v", 256) + `"}]}`, "at most 255 bytes"},
		{`{` + head + `, "entries": [{"volume": "a", "lastBackupAt": "2026-12-01"}]}`, `entries[0] (volume "a"): "lastBackupAt" must be an RFC 3339 time`},
		{`{` + head + `, "entries": [{"volume": "a", "lastBackupAt": 5}]}`, "invalid manifest"},
		{`{` + head + `, "entries": [{"volume": "a", "status": "done"}]}`, `"status" must be one of ok, partial, failed`},
		{`{` + head + `, "entries": [{"volume": "a", "lastBackup": "2026-12-01T00:00:00Z"}]}`, `unknown field "lastBackup"`},
		{`{` + head + `, "entries": [], "extra": 1}`, `unknown field "extra"`},
		{`{` + head + `, "entries": []} {}`, "after top-level value"},
	}
	for _, c := range cases {
		_, err := ParseManifest(strings.NewReader(c.doc))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", c.doc, err, c.want)
		}
	}
	big := strings.NewReader(`{` + head + `, "entries": [` + strings.Repeat(" ", MaxManifestBytes) + `]}`)
	if _, err := ParseManifest(big); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("oversized: %v", err)
	}
	var sb strings.Builder
	for i := range MaxEntries + 1 {
		if i > 0 {
			sb.WriteString(",")
		}
		fmt.Fprintf(&sb, `{"volume":"v%d"}`, i)
	}
	if _, err := ParseManifest(strings.NewReader(`{` + head + `, "entries": [` + sb.String() + `]}`)); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Errorf("too many entries: %v", err)
	}
}

func TestParseMaxAge(t *testing.T) {
	for in, want := range map[string]time.Duration{"7d": 7 * 24 * time.Hour, "36h": 36 * time.Hour, "90m": 90 * time.Minute, "1d": 24 * time.Hour, "3650d": 3650 * 24 * time.Hour} {
		got, err := ParseMaxAge(in)
		if err != nil || got != want {
			t.Errorf("%s: %v %v", in, got, err)
		}
	}
	for _, in := range []string{"", "0d", "-1d", "1.5d", "3651d", "30s", "0", "-5h", "week", "1y"} {
		if _, err := ParseMaxAge(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

func TestFormatAge(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0: "0m", 59 * time.Second: "0m", 45 * time.Minute: "45m", 7 * time.Hour: "7h",
		7*time.Hour + 30*time.Minute: "7h 30m", 48 * time.Hour: "2d", 76 * time.Hour: "3d 4h",
	} {
		if got := FormatAge(d); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
}
