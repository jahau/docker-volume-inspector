// Command docker-volume-inspector reports Docker volumes, the containers that
// use them and, on request, their sizes. It only reads from the Docker API:
// it never creates, changes or removes Docker objects, never starts helper
// containers and never reads volume contents.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/jahau/docker-volume-inspector/internal/backup"
	"github.com/jahau/docker-volume-inspector/internal/compare"
	"github.com/jahau/docker-volume-inspector/internal/dashboard"
	"github.com/jahau/docker-volume-inspector/internal/dockerapi"
	"github.com/jahau/docker-volume-inspector/internal/inspect"
	"github.com/jahau/docker-volume-inspector/internal/model"
	"github.com/jahau/docker-volume-inspector/internal/render"
)

// version is set at build time with -ldflags "-X main.version=...". When it
// is not set, the module version recorded by "go install ...@vX.Y.Z" is used.
var version = "dev"

func versionString() string {
	if version != "dev" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		if v := info.Main.Version; v != "" && v != "(devel)" {
			return v
		}
	}
	return version
}

const (
	exitOK     = 0
	exitError  = 1
	exitUsage  = 2
	exitDocker = 3
)

// connect opens a read-only Docker reader. Tests replace it.
var connect = func(host string) (dockerapi.Reader, string, func(), error) {
	c, err := dockerapi.Connect(dockerapi.Options{Host: host})
	if err != nil {
		return nil, "", nil, err
	}
	return c, c.Endpoint(), func() { _ = c.Close() }, nil
}

// now is replaced in tests.
var now = time.Now

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

const usageText = `docker-volume-inspector reports Docker volumes and the containers that use them.
It only reads from the Docker API and never changes or removes anything.

Usage:
  docker-volume-inspector [scan] [flags]                inspect the daemon (default command)
  docker-volume-inspector show [flags] <snapshot.json>  print a saved JSON report
  docker-volume-inspector compare [flags] <old.json> <new.json>
  docker-volume-inspector serve [flags]                 local read-only web dashboard
  docker-volume-inspector version

Scan flags:
  --host HOST            Docker host (default: DOCKER_HOST, then the current docker context)
  --json FILE            also write the JSON report ("-" = stdout instead of the terminal report)
  --sizes                ask the daemon for volume sizes (GET /system/df; can be slow)
  --size-timeout DUR     limit for the size query (default 10m)
  --timeout DUR          limit for all other Docker requests together (default 60s)
  --show-host-paths      do not redact host paths, mount point paths and mount option values
  --timestamp TIME       report time, RFC 3339 (default: SOURCE_DATE_EPOCH, else now)
  --category CAT         list only volumes of this category in the terminal report:
                         in-use, stopped-only, unreferenced, anonymous-unreferenced, unknown
  --verbose              show category reasons and the checks to make before removing a volume
  --no-color / --color   disable / force ANSI colors (NO_COLOR is honoured)
  --quiet                no terminal report (with --json FILE)
  --backup-manifest FILE compare the volumes with a backup manifest (JSON; see README)
  --backup-max-age AGE   backups older than this are "stale", e.g. 36h or 7d (default 48h)

Show flags: --category, --verbose, --no-color, --color, --backup-manifest, --backup-max-age
Compare flags: --json FILE ("-" = stdout), --no-color, --color, --quiet
Serve flags:
  --listen ADDR          loopback address to listen on (default 127.0.0.1:7391)
  --input FILE           serve a saved JSON report instead of querying Docker
  --host, --sizes, --size-timeout, --timeout, --show-host-paths,
  --backup-manifest, --backup-max-age as for scan

Exit status: 0 success, 1 file or report error, 2 usage error,
3 Docker unreachable, permission denied or unsupported API version.
Unused volumes, snapshot differences and backup coverage do not change the exit status.
Backup coverage only reflects what the manifest declares; it never proves that a
backup exists or can be restored.
`

type scanOpts struct {
	host, jsonOut, timestamp, category string
	sizes, showPaths, verbose          bool
	noColor, forceColor, quiet         bool
	sizeTimeout, timeout               time.Duration
	listen, input                      string
	manifest, maxAge                   string
}

func addBackupFlags(fs *flag.FlagSet, o *scanOpts) {
	fs.StringVar(&o.manifest, "backup-manifest", "", "")
	fs.StringVar(&o.maxAge, "backup-max-age", "", "")
}

// coverage holds a parsed backup manifest and the maximum age to apply.
type coverage struct {
	manifest *backup.Manifest
	maxAge   time.Duration
}

const defaultMaxAge = "48h"

// loadCoverage reads the backup manifest before anything else happens, so a
// bad manifest never costs a Docker scan. It returns nil without a manifest.
func loadCoverage(o scanOpts, stderr io.Writer, usageErr usageFunc) (*coverage, int, bool) {
	if o.manifest == "" {
		if o.maxAge != "" {
			return nil, usageErr("--backup-max-age needs --backup-manifest"), false
		}
		return nil, 0, true
	}
	age := o.maxAge
	if age == "" {
		age = defaultMaxAge
	}
	d, err := backup.ParseMaxAge(age)
	if err != nil {
		return nil, usageErr("--backup-max-age: %v", err), false
	}
	f, err := os.Open(o.manifest)
	if err != nil {
		fmt.Fprintf(stderr, "docker-volume-inspector: backup manifest: %v\n", err)
		return nil, exitError, false
	}
	defer f.Close()
	m, err := backup.ParseManifest(f)
	if err != nil {
		fmt.Fprintf(stderr, "docker-volume-inspector: backup manifest %s: %v\n", o.manifest, err)
		return nil, exitError, false
	}
	return &coverage{manifest: m, maxAge: d}, 0, true
}

// apply adds backup coverage to rep. rep must not be shared: the field is set
// in place.
func (c *coverage) apply(rep *model.Report) error {
	if c == nil {
		return nil
	}
	cov, err := backup.Evaluate(rep, c.manifest, c.maxAge)
	if err != nil {
		return err
	}
	rep.BackupCoverage = cov
	return nil
}

func addDockerFlags(fs *flag.FlagSet, o *scanOpts) {
	fs.StringVar(&o.host, "host", "", "")
	fs.BoolVar(&o.sizes, "sizes", false, "")
	fs.DurationVar(&o.sizeTimeout, "size-timeout", 10*time.Minute, "")
	fs.DurationVar(&o.timeout, "timeout", 60*time.Second, "")
	fs.BoolVar(&o.showPaths, "show-host-paths", false, "")
	fs.StringVar(&o.timestamp, "timestamp", "", "")
}

func addTextFlags(fs *flag.FlagSet, o *scanOpts) {
	fs.StringVar(&o.category, "category", "", "")
	fs.BoolVar(&o.verbose, "verbose", false, "")
	fs.BoolVar(&o.noColor, "no-color", false, "")
	fs.BoolVar(&o.forceColor, "color", false, "")
}

// parseInterspersed lets flags appear before, between or after positionals.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return pos, nil
		}
		if rest[0] == "--" {
			return append(pos, rest[1:]...), nil
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	cmd := "scan"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	usageErr := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "docker-volume-inspector: "+format+"\n\n", a...)
		fmt.Fprint(stderr, usageText)
		return exitUsage
	}
	switch cmd {
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usageText)
		return exitOK
	case "version":
		fmt.Fprintf(stdout, "docker-volume-inspector %s\n", versionString())
		return exitOK
	case "scan":
		return runScan(ctx, args, stdout, stderr, usageErr)
	case "show":
		return runShow(args, stdout, stderr, usageErr)
	case "compare":
		return runCompare(args, stdout, stderr, usageErr)
	case "serve":
		return runServe(ctx, args, stdout, stderr, usageErr)
	}
	return usageErr("unknown command %q", cmd)
}

type usageFunc func(format string, a ...any) int

func parse(fs *flag.FlagSet, args []string, usageErr usageFunc) ([]string, int, bool) {
	pos, err := parseInterspersed(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		return nil, exitOK, false
	}
	if err != nil {
		return nil, usageErr("%v", err), false
	}
	return pos, 0, true
}

func reportTime(flagValue string, getenv func(string) string) (time.Time, error) {
	if flagValue != "" {
		t, err := time.Parse(time.RFC3339, flagValue)
		if err != nil {
			return time.Time{}, fmt.Errorf("invalid --timestamp %q: want RFC 3339, for example 2026-01-02T15:04:05Z", flagValue)
		}
		return t, nil
	}
	if s := getenv("SOURCE_DATE_EPOCH"); s != "" {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return time.Time{}, fmt.Errorf("invalid SOURCE_DATE_EPOCH %q", s)
		}
		return time.Unix(n, 0), nil
	}
	return now(), nil
}

func validCategory(c string) bool {
	if c == "" {
		return true
	}
	for _, x := range model.Categories {
		if x == c {
			return true
		}
	}
	return false
}

func useColor(o scanOpts, w io.Writer) bool {
	if o.forceColor {
		return true
	}
	if o.noColor || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

func scanOnce(ctx context.Context, o scanOpts) (*model.Report, error) {
	ts, err := reportTime(o.timestamp, os.Getenv)
	if err != nil {
		return nil, err
	}
	r, endpoint, closeFn, err := connect(o.host)
	if err != nil {
		return nil, &dockerapi.Failure{Kind: dockerapi.KindOther, Err: err}
	}
	defer closeFn()
	opt := inspect.Options{
		Sizes:         o.sizes,
		SizeTimeout:   o.sizeTimeout,
		ShowHostPaths: o.showPaths,
		GeneratedAt:   ts,
		ToolVersion:   versionString(),
		Endpoint:      endpoint,
	}
	opt.Timeout = o.timeout
	return inspect.Run(ctx, r, opt)
}

// dockerExit reports a Docker failure. Every error from scanOnce concerns the
// Docker connection (flags were validated before), so the exit status is 3.
func dockerExit(stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "docker-volume-inspector: %v\n", err)
	return exitDocker
}

func runScan(ctx context.Context, args []string, stdout, stderr io.Writer, usageErr usageFunc) int {
	var o scanOpts
	fs := newFlagSet("scan")
	addDockerFlags(fs, &o)
	addTextFlags(fs, &o)
	fs.StringVar(&o.jsonOut, "json", "", "")
	fs.BoolVar(&o.quiet, "quiet", false, "")
	addBackupFlags(fs, &o)
	pos, code, ok := parse(fs, args, usageErr)
	if !ok {
		if code == exitOK {
			fmt.Fprint(stdout, usageText)
		}
		return code
	}
	if len(pos) > 0 {
		return usageErr("scan takes no positional arguments (got %q)", pos[0])
	}
	if !validCategory(o.category) {
		return usageErr("unknown --category %q", o.category)
	}
	if _, err := reportTime(o.timestamp, os.Getenv); err != nil {
		return usageErr("%v", err)
	}
	cov, code, ok := loadCoverage(o, stderr, usageErr)
	if !ok {
		return code
	}
	rep, err := scanOnce(ctx, o)
	if err != nil {
		return dockerExit(stderr, err)
	}
	if err := cov.apply(rep); err != nil {
		fmt.Fprintf(stderr, "docker-volume-inspector: %v\n", err)
		return exitError
	}
	return emitReport(rep, o, stdout, stderr)
}

func emitReport(rep *model.Report, o scanOpts, stdout, stderr io.Writer) int {
	if o.jsonOut != "" {
		var buf bytes.Buffer
		if err := model.EncodeJSON(&buf, rep); err != nil {
			fmt.Fprintf(stderr, "docker-volume-inspector: %v\n", err)
			return exitError
		}
		if o.jsonOut == "-" {
			_, _ = stdout.Write(buf.Bytes())
			return exitOK
		}
		if err := os.WriteFile(o.jsonOut, buf.Bytes(), 0o600); err != nil {
			fmt.Fprintf(stderr, "docker-volume-inspector: writing JSON report: %v\n", err)
			return exitError
		}
	}
	if !o.quiet {
		if err := render.Report(stdout, rep, render.TextOptions{Color: useColor(o, stdout), Verbose: o.verbose, Category: o.category}); err != nil {
			fmt.Fprintf(stderr, "docker-volume-inspector: %v\n", err)
			return exitError
		}
	}
	if o.jsonOut != "" && o.jsonOut != "-" && !o.quiet {
		fmt.Fprintf(stdout, "\nJSON report written to %s\n", o.jsonOut)
	}
	return exitOK
}

func readReport(path string) (*model.Report, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rep, err := model.DecodeReport(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return rep, nil
}

func runShow(args []string, stdout, stderr io.Writer, usageErr usageFunc) int {
	var o scanOpts
	fs := newFlagSet("show")
	addTextFlags(fs, &o)
	addBackupFlags(fs, &o)
	pos, code, ok := parse(fs, args, usageErr)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		return usageErr("show needs exactly one snapshot file")
	}
	if !validCategory(o.category) {
		return usageErr("unknown --category %q", o.category)
	}
	cov, code, ok := loadCoverage(o, stderr, usageErr)
	if !ok {
		return code
	}
	rep, err := readReport(pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "docker-volume-inspector: %v\n", err)
		return exitError
	}
	// A manifest given here replaces any coverage stored in the snapshot.
	if err := cov.apply(rep); err != nil {
		fmt.Fprintf(stderr, "docker-volume-inspector: %v\n", err)
		return exitError
	}
	if err := render.Report(stdout, rep, render.TextOptions{Color: useColor(o, stdout), Verbose: o.verbose, Category: o.category}); err != nil {
		fmt.Fprintf(stderr, "docker-volume-inspector: %v\n", err)
		return exitError
	}
	return exitOK
}

func runCompare(args []string, stdout, stderr io.Writer, usageErr usageFunc) int {
	var o scanOpts
	fs := newFlagSet("compare")
	fs.StringVar(&o.jsonOut, "json", "", "")
	fs.BoolVar(&o.noColor, "no-color", false, "")
	fs.BoolVar(&o.forceColor, "color", false, "")
	fs.BoolVar(&o.quiet, "quiet", false, "")
	pos, code, ok := parse(fs, args, usageErr)
	if !ok {
		return code
	}
	if len(pos) != 2 {
		return usageErr("compare needs two snapshot files: <old.json> <new.json>")
	}
	oldR, err := readReport(pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "docker-volume-inspector: %v\n", err)
		return exitError
	}
	newR, err := readReport(pos[1])
	if err != nil {
		fmt.Fprintf(stderr, "docker-volume-inspector: %v\n", err)
		return exitError
	}
	cmp := compare.Compare(oldR, newR, versionString())
	if o.jsonOut != "" {
		var buf bytes.Buffer
		if err := model.EncodeJSON(&buf, cmp); err != nil {
			fmt.Fprintf(stderr, "docker-volume-inspector: %v\n", err)
			return exitError
		}
		if o.jsonOut == "-" {
			_, _ = stdout.Write(buf.Bytes())
			return exitOK
		}
		if err := os.WriteFile(o.jsonOut, buf.Bytes(), 0o600); err != nil {
			fmt.Fprintf(stderr, "docker-volume-inspector: writing JSON comparison: %v\n", err)
			return exitError
		}
	}
	if !o.quiet {
		if err := render.Comparison(stdout, cmp, useColor(o, stdout)); err != nil {
			fmt.Fprintf(stderr, "docker-volume-inspector: %v\n", err)
			return exitError
		}
	}
	return exitOK
}

func runServe(ctx context.Context, args []string, stdout, stderr io.Writer, usageErr usageFunc) int {
	var o scanOpts
	fs := newFlagSet("serve")
	addDockerFlags(fs, &o)
	fs.StringVar(&o.listen, "listen", "127.0.0.1:7391", "")
	fs.StringVar(&o.input, "input", "", "")
	addBackupFlags(fs, &o)
	pos, code, ok := parse(fs, args, usageErr)
	if !ok {
		return code
	}
	if len(pos) > 0 {
		return usageErr("serve takes no positional arguments (got %q)", pos[0])
	}
	if _, err := dashboard.ValidateListen(o.listen); err != nil {
		return usageErr("%v", err)
	}
	if _, err := reportTime(o.timestamp, os.Getenv); err != nil {
		return usageErr("%v", err)
	}
	cov, code, ok := loadCoverage(o, stderr, usageErr)
	if !ok {
		return code
	}
	cfg := dashboard.Config{RequestTimeout: o.timeout + o.sizeTimeout}
	if o.input != "" {
		rep, err := readReport(o.input)
		if err != nil {
			fmt.Fprintf(stderr, "docker-volume-inspector: %v\n", err)
			return exitError
		}
		if err := cov.apply(rep); err != nil {
			fmt.Fprintf(stderr, "docker-volume-inspector: %v\n", err)
			return exitError
		}
		cfg.Mode = "snapshot file, generated " + rep.GeneratedAt
		cfg.Source = func(context.Context) (*model.Report, error) { return rep, nil }
	} else {
		cfg.Mode = "live: every page load queries the Docker API"
		if o.sizes {
			cfg.Mode += " (with sizes)"
		}
		cfg.Source = func(rctx context.Context) (*model.Report, error) {
			oo := o
			if oo.timestamp == "" && os.Getenv("SOURCE_DATE_EPOCH") == "" {
				oo.timestamp = inspect.FormatTime(now())
			}
			rep, err := scanOnce(rctx, oo)
			if err != nil {
				return nil, err
			}
			if err := cov.apply(rep); err != nil {
				return nil, err
			}
			return rep, nil
		}
	}
	err := dashboard.Serve(ctx, o.listen, cfg, func(url string) {
		fmt.Fprintf(stdout, "Dashboard (read-only) on %s - press Ctrl+C to stop.\n", url)
	})
	if err != nil {
		fmt.Fprintf(stderr, "docker-volume-inspector: %v\n", err)
		return exitError
	}
	return exitOK
}
