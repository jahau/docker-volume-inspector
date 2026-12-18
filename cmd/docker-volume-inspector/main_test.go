package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jahau/docker-volume-inspector/internal/dockerapi"
	"github.com/jahau/docker-volume-inspector/internal/fixture"
	"github.com/jahau/docker-volume-inspector/internal/model"
)

var update = flag.Bool("update", false, "rewrite golden files")

const ts = "2026-12-01T09:00:00Z"

func TestMain(m *testing.M) {
	// Tests never contact a real daemon: fixture://NAME serves
	// testdata/api/NAME; tcp:// hosts go to mock servers started by tests.
	connect = func(host string) (dockerapi.Reader, string, func(), error) {
		if name, ok := strings.CutPrefix(host, "fixture://"); ok {
			return &fixture.Reader{Dir: filepath.Join("..", "..", "testdata", "api", name)}, "unix", func() {}, nil
		}
		if !strings.HasPrefix(host, "tcp://") && !strings.HasPrefix(host, "ssh://") {
			return nil, "", nil, errors.New("tests only connect to fixture:// or mock tcp:// hosts")
		}
		c, err := dockerapi.Connect(dockerapi.Options{Host: host, Getenv: func(string) string { return "" }, HomeDir: func() (string, error) { return "", nil }})
		if err != nil {
			return nil, "", nil, err
		}
		return c, c.Endpoint(), func() { _ = c.Close() }, nil
	}
	now = func() time.Time { return time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC) }
	os.Unsetenv("SOURCE_DATE_EPOCH")
	os.Exit(m.Run())
}

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(context.Background(), args, &out, &errb)
	return code, out.String(), errb.String()
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	p := filepath.Join("..", "..", "testdata", "golden", name)
	if *update {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("missing golden file %s (run: go test ./cmd/... -update): %v", p, err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from golden file; rerun with -update if the change is intended.\n--- got ---\n%s", name, got)
	}
}

func scanJSON(t *testing.T, args ...string) string {
	t.Helper()
	code, out, errOut := runCLI(t, append([]string{"scan", "--json", "-", "--timestamp", ts}, args...)...)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	return out
}

func TestGoldenReports(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"demo", []string{"--host", "fixture://demo", "--sizes"}},
		{"demo-later", []string{"--host", "fixture://demo-later", "--sizes"}},
		{"demo-nosizes", []string{"--host", "fixture://demo"}},
		{"demo-show-host-paths", []string{"--host", "fixture://demo", "--sizes", "--show-host-paths"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			golden(t, c.name+".json", []byte(scanJSON(t, c.args...)))
			code, out, errOut := runCLI(t, append([]string{"--timestamp", ts, "--no-color"}, c.args...)...)
			if code != 0 {
				t.Fatalf("exit %d: %s", code, errOut)
			}
			golden(t, c.name+".txt", []byte(out))
		})
	}
	code, out, _ := runCLI(t, "--host", "fixture://demo", "--sizes", "--timestamp", ts, "--no-color", "--verbose", "--category", "unreferenced")
	if code != 0 {
		t.Fatal(code)
	}
	golden(t, "demo-verbose-unreferenced.txt", []byte(out))
}

// TestMockEngineAPIMatchesFixtureReader runs the real Docker client against a
// mock Engine API serving the same fixture files and checks that the report is
// identical to the one built from the fixture reader.
func TestMockEngineAPIMatchesFixtureReader(t *testing.T) {
	for _, name := range []string{"demo", "demo-later"} {
		s := &fixture.Server{Dir: filepath.Join("..", "..", "testdata", "api", name)}
		srv := httptest.NewServer(s)
		got := scanJSON(t, "--host", "tcp://"+strings.TrimPrefix(srv.URL, "http://"), "--sizes")
		srv.Close()
		got = strings.Replace(got, `"endpoint": "tcp"`, `"endpoint": "unix"`, 1)
		want := scanJSON(t, "--host", "fixture://"+name, "--sizes")
		if got != want {
			t.Errorf("%s: report via mock Engine API differs from fixture report\n%s", name, got)
		}
		for _, r := range s.Requests() {
			if r.Method != "GET" && r.Method != "HEAD" {
				t.Errorf("non-read request %s %s", r.Method, r.Path)
			}
		}
	}
}

func TestDeterministicOutput(t *testing.T) {
	a := scanJSON(t, "--host", "fixture://demo", "--sizes")
	for i := 0; i < 3; i++ {
		if b := scanJSON(t, "--host", "fixture://demo", "--sizes"); a != b {
			t.Fatal("JSON output differs between runs")
		}
	}
	t.Setenv("SOURCE_DATE_EPOCH", "1764579600")
	code, out, _ := runCLI(t, "--host", "fixture://demo", "--json", "-")
	if code != 0 || !strings.Contains(out, `"generatedAt": "2025-12-01T09:00:00Z"`) {
		t.Errorf("SOURCE_DATE_EPOCH not used: %d", code)
	}
}

func TestCompareGolden(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.json"), filepath.Join(dir, "b.json")
	for _, x := range []struct{ host, file string }{{"fixture://demo", a}, {"fixture://demo-later", b}} {
		if code, _, e := runCLI(t, "--host", x.host, "--sizes", "--timestamp", ts, "--json", x.file, "--quiet"); code != 0 {
			t.Fatal(e)
		}
	}
	code, out, e := runCLI(t, "compare", a, b, "--no-color")
	if code != 0 {
		t.Fatal(e)
	}
	golden(t, "compare.txt", []byte(out))
	code, out, e = runCLI(t, "compare", "--json", "-", a, b)
	if code != 0 {
		t.Fatal(e)
	}
	golden(t, "compare.json", []byte(out))
	code, out, _ = runCLI(t, "compare", "--no-color", a, a)
	if code != 0 || !strings.Contains(out, "Changed (0)") || !strings.Contains(out, "Unchanged: 10 volume(s)") {
		t.Errorf("self-compare: %s", out)
	}
}

func TestShowMatchesScan(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "r.json")
	code, scanOut, _ := runCLI(t, "--host", "fixture://demo", "--sizes", "--timestamp", ts, "--no-color", "--json", p)
	if code != 0 {
		t.Fatal(code)
	}
	scanOut = scanOut[:strings.LastIndex(scanOut, "\nJSON report written to")]
	code, showOut, _ := runCLI(t, "show", "--no-color", p)
	if code != 0 || strings.TrimSpace(showOut) != strings.TrimSpace(scanOut) {
		t.Errorf("show output differs from scan output:\n%s", showOut)
	}
	if st, err := os.Stat(p); err == nil && st.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Errorf("report file is readable by others: %v", st.Mode())
	}
}

func TestUsageAndErrors(t *testing.T) {
	cases := []struct {
		args []string
		code int
		msg  string
	}{
		{[]string{"bogus"}, exitUsage, "unknown command"},
		{[]string{"--nope"}, exitUsage, "flag provided but not defined"},
		{[]string{"--category", "safe-to-delete"}, exitUsage, "unknown --category"},
		{[]string{"--timestamp", "yesterday"}, exitUsage, "RFC 3339"},
		{[]string{"scan", "extra"}, exitUsage, "no positional"},
		{[]string{"show"}, exitUsage, "exactly one"},
		{[]string{"compare", "a.json"}, exitUsage, "two snapshot"},
		{[]string{"show", "does-not-exist.json"}, exitError, "does-not-exist.json"},
		{[]string{"show", "../../testdata/api/demo/volumes.json"}, exitError, "not a docker-volume-inspector report"},
		{[]string{"serve", "--listen", "0.0.0.0:7391"}, exitUsage, "loopback"},
		{[]string{"serve", "--listen", "192.168.1.10:80"}, exitUsage, "loopback"},
		{[]string{"--host", "ssh://me@server"}, exitDocker, "ssh://"},
		{[]string{"--host", "unix:///x"}, exitDocker, "tests only connect"},
	}
	for _, c := range cases {
		code, _, errOut := runCLI(t, c.args...)
		if code != c.code || !strings.Contains(errOut, c.msg) {
			t.Errorf("%v: exit %d (want %d), stderr %q (want %q)", c.args, code, c.code, errOut, c.msg)
		}
	}
	code, out, _ := runCLI(t, "version")
	if code != 0 || !strings.HasPrefix(out, "docker-volume-inspector ") {
		t.Errorf("version: %d %q", code, out)
	}
	code, out, _ = runCLI(t, "help")
	if code != 0 || !strings.Contains(out, "never changes or removes anything") {
		t.Errorf("help: %d", code)
	}
}

const demoManifest = "../../examples/backup-manifest.json"

func TestBackupCoverageGolden(t *testing.T) {
	args := []string{"--host", "fixture://demo", "--sizes", "--backup-manifest", demoManifest}
	golden(t, "demo-backup.json", []byte(scanJSON(t, args...)))
	code, out, errOut := runCLI(t, append([]string{"--timestamp", ts, "--no-color"}, args...)...)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	golden(t, "demo-backup.txt", []byte(out))
	code, out, _ = runCLI(t, append([]string{"--timestamp", ts, "--no-color", "--verbose", "--backup-max-age", "14d"}, args...)...)
	if code != 0 {
		t.Fatal(code)
	}
	golden(t, "demo-backup-verbose-14d.txt", []byte(out))
	for _, want := range []string{
		"nfs_media      declared  last 2026-11-20T03:00:00Z: last declared backup is 11d 6h old, within the 14d limit",
		"stale after 14d",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}

	// Without a manifest nothing changes: no backupCoverage key, no BACKUP column.
	plain := scanJSON(t, "--host", "fixture://demo", "--sizes")
	if strings.Contains(plain, "backupCoverage") {
		t.Error("backupCoverage present without a manifest")
	}
	_, text, _ := runCLI(t, "--host", "fixture://demo", "--sizes", "--timestamp", ts, "--no-color")
	if strings.Contains(text, "BACKUP") || strings.Contains(text, "Backup coverage") {
		t.Error("backup column without a manifest")
	}
}

func TestBackupCoverageShowAndManifestUnchanged(t *testing.T) {
	before, err := os.ReadFile(demoManifest)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	plain, withCov := filepath.Join(dir, "plain.json"), filepath.Join(dir, "cov.json")
	if code, _, e := runCLI(t, "--host", "fixture://demo", "--sizes", "--timestamp", ts, "--json", plain, "--quiet"); code != 0 {
		t.Fatal(e)
	}
	if code, _, e := runCLI(t, "--host", "fixture://demo", "--sizes", "--timestamp", ts, "--json", withCov, "--quiet", "--backup-manifest", demoManifest); code != 0 {
		t.Fatal(e)
	}
	// show computes coverage for an old snapshot, from the snapshot's own time,
	// and the result equals what scan stored.
	_, fromShow, _ := runCLI(t, "show", "--no-color", "--backup-manifest", demoManifest, plain)
	_, stored, _ := runCLI(t, "show", "--no-color", withCov)
	if fromShow != stored || !strings.Contains(stored, "Backup coverage") {
		t.Errorf("show with manifest differs from stored coverage:\n%s\n---\n%s", fromShow, stored)
	}
	// A manifest given to show replaces stored coverage.
	_, replaced, _ := runCLI(t, "show", "--no-color", "--backup-max-age", "30d", "--backup-manifest", demoManifest, withCov)
	if !strings.Contains(replaced, "stale after 30d") {
		t.Errorf("stored coverage not replaced:\n%s", replaced)
	}
	// Snapshots with coverage still compare like before.
	if code, out, _ := runCLI(t, "compare", "--no-color", plain, withCov); code != 0 || !strings.Contains(out, "Changed (0)") {
		t.Errorf("compare: %d %s", code, out)
	}
	after, _ := os.ReadFile(demoManifest)
	if !bytes.Equal(before, after) {
		t.Error("manifest modified")
	}
}

func TestBackupManifestErrors(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(bad, []byte(`{"schema": "docker-volume-inspector/backup-manifest", "schemaVersion": 1, "entries": [{"volume": "a", "lastBackupAt": "last night"}]}`), 0o600)
	// A tcp host that would fail proves the manifest is checked before Docker.
	cases := []struct {
		args []string
		code int
		msg  string
	}{
		{[]string{"--host", "unix:///x", "--backup-manifest", bad}, exitError, `entries[0] (volume "a"): "lastBackupAt" must be an RFC 3339 time`},
		{[]string{"--host", "unix:///x", "--backup-manifest", filepath.Join(dir, "missing.json")}, exitError, "backup manifest"},
		{[]string{"--host", "unix:///x", "--backup-manifest", "../../testdata/golden/demo.json"}, exitError, "unexpected schema"},
		{[]string{"--host", "unix:///x", "--backup-manifest", demoManifest, "--backup-max-age", "soon"}, exitUsage, "invalid maximum age"},
		{[]string{"--host", "unix:///x", "--backup-max-age", "7d"}, exitUsage, "--backup-max-age needs --backup-manifest"},
		{[]string{"show", "--backup-manifest", bad, "../../testdata/golden/demo.json"}, exitError, "lastBackupAt"},
		{[]string{"serve", "--backup-manifest", bad}, exitError, "lastBackupAt"},
	}
	for _, c := range cases {
		code, _, errOut := runCLI(t, c.args...)
		if code != c.code || !strings.Contains(errOut, c.msg) {
			t.Errorf("%v: exit %d (want %d), stderr %q (want %q)", c.args, code, c.code, errOut, c.msg)
		}
	}
}

func TestDockerFailuresExitThree(t *testing.T) {
	s := &fixture.Server{Dir: "../../testdata/api/demo", APIVersion: "1.20"}
	srv := httptest.NewServer(s)
	defer srv.Close()
	code, _, errOut := runCLI(t, "--host", "tcp://"+strings.TrimPrefix(srv.URL, "http://"))
	if code != exitDocker || !strings.Contains(errOut, "API version") {
		t.Errorf("old API: exit %d, %s", code, errOut)
	}
	s2 := &fixture.Server{Dir: "../../testdata/api/demo", Status: map[string]int{"/containers/json": 403}}
	srv2 := httptest.NewServer(s2)
	defer srv2.Close()
	code, _, errOut = runCLI(t, "--host", "tcp://"+strings.TrimPrefix(srv2.URL, "http://"))
	if code != exitDocker || !strings.Contains(errOut, "refused this read-only request") {
		t.Errorf("forbidden: exit %d, %s", code, errOut)
	}
	// A refused size query is not fatal: sizes are reported as unavailable.
	s3 := &fixture.Server{Dir: "../../testdata/api/demo", Status: map[string]int{"/system/df": 403}}
	srv3 := httptest.NewServer(s3)
	defer srv3.Close()
	code, out, _ := runCLI(t, "--host", "tcp://"+strings.TrimPrefix(srv3.URL, "http://"), "--sizes", "--json", "-")
	if code != 0 || !strings.Contains(out, "refused by the daemon or an API proxy") || strings.Contains(out, `"status": "available"`) {
		t.Errorf("df forbidden: exit %d\n%s", code, out)
	}
}

func TestTerminalOutputIsInert(t *testing.T) {
	rep, err := model.DecodeReport(strings.NewReader(scanJSON(t, "--host", "fixture://demo")))
	if err != nil {
		t.Fatal(err)
	}
	rep.Volumes[0].Name = "evil\x1b]0;pwned\x07\u202e"
	rep.Volumes[0].References = []model.Reference{{ContainerName: "c\x1b[2J", State: "running", Destination: "/d\r"}}
	rep.Warnings = append(rep.Warnings, "w\x1b[31m")
	p := filepath.Join(t.TempDir(), "hostile.json")
	var b bytes.Buffer
	_ = model.EncodeJSON(&b, rep)
	_ = os.WriteFile(p, b.Bytes(), 0o600)
	code, out, _ := runCLI(t, "show", "--no-color", "--verbose", p)
	if code != 0 {
		t.Fatal(code)
	}
	if strings.ContainsAny(out, "\x1b\x07\r\u202e") {
		t.Errorf("control characters reached the terminal output: %q", out)
	}
}

// TestReadOnlyArchitecture checks the source tree for the structural
// read-only guarantees described in SECURITY.md.
func TestReadOnlyArchitecture(t *testing.T) {
	root := filepath.Join("..", "..")
	forbidden := map[string]bool{"os/exec": true, "syscall": true, "unsafe": true, "plugin": true, "net/rpc": true}
	checked := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "testdata" || d.Name() == ".git" || d.Name() == "integration") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, src, parser.ImportsOnly)
		if err != nil {
			return err
		}
		checked++
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if forbidden[path] {
				t.Errorf("%s imports %s", rel, path)
			}
			if path == "github.com/moby/moby/client" && !strings.HasPrefix(rel, "internal/dockerapi/") {
				t.Errorf("%s imports the Docker client directly; only internal/dockerapi may (it exposes read-only methods)", rel)
			}
			if strings.HasSuffix(path, "/internal/fixture") {
				t.Errorf("%s imports the test fixture package", rel)
			}
		}
		s := string(src)
		if strings.Contains(s, "net.Listen(") && rel != "internal/dashboard/dashboard.go" {
			t.Errorf("%s opens a listener; only the loopback dashboard may", rel)
		}
		for _, w := range []string{"os.Create(", "os.OpenFile(", "os.Remove(", "os.RemoveAll(", "os.Rename(", "os.Mkdir", "os.Chmod(", "os.Truncate("} {
			if strings.Contains(s, w) {
				t.Errorf("%s calls %s", rel, w)
			}
		}
		if strings.Contains(s, "os.WriteFile(") && rel != "cmd/docker-volume-inspector/main.go" {
			t.Errorf("%s writes files; only the CLI writes the reports the user asked for", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 10 {
		t.Fatalf("checked only %d files", checked)
	}
}
