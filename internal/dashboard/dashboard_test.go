package dashboard_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jahau/docker-volume-inspector/internal/backup"
	"github.com/jahau/docker-volume-inspector/internal/dashboard"
	"github.com/jahau/docker-volume-inspector/internal/fixture"
	"github.com/jahau/docker-volume-inspector/internal/inspect"
	"github.com/jahau/docker-volume-inspector/internal/model"
)

func demoReport(t *testing.T) *model.Report {
	t.Helper()
	rep, err := inspect.Run(context.Background(), &fixture.Reader{Dir: "../../testdata/api/demo"},
		inspect.Options{Sizes: true, GeneratedAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), ToolVersion: "test", Endpoint: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func TestValidateListen(t *testing.T) {
	ok := map[string]string{
		"127.0.0.1:7391": "127.0.0.1:7391",
		"127.0.0.1:0":    "127.0.0.1:0",
		"[::1]:7391":     "[::1]:7391",
		"localhost:8080": "127.0.0.1:8080",
		"LOCALHOST:80":   "127.0.0.1:80",
		"127.0.0.2:80":   "127.0.0.2:80",
	}
	for in, want := range ok {
		got, err := dashboard.ValidateListen(in)
		if err != nil || got != want {
			t.Errorf("%s: %q, %v (want %q)", in, got, err, want)
		}
	}
	for _, bad := range []string{"0.0.0.0:7391", ":7391", "[::]:7391", "192.168.1.5:80", "10.0.0.1:7391", "example.com:80", "localhost.example.com:80", "[fe80::1%lo0]:80", "127.0.0.1", "127.0.0.1:99999", "[::ffff:192.168.1.1]:80"} {
		if _, err := dashboard.ValidateListen(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

func newHandler(t *testing.T, src dashboard.Source) http.Handler {
	t.Helper()
	h, err := dashboard.Handler(dashboard.Config{Source: src, Mode: "test"}, dashboard.AllowedHosts("127.0.0.1:7391"))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func do(h http.Handler, method, target, host string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	req.Host = host
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestPageAndHeaders(t *testing.T) {
	rep := demoReport(t)
	h := newHandler(t, func(context.Context) (*model.Report, error) { return rep, nil })
	rec := do(h, "GET", "/", "127.0.0.1:7391")
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"shop_db", "stopped-only", "50.0 MiB", "Not a deletion list", "rexray/ebs", "bind mount of volume dir"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(strings.ToLower(body), "<script") || strings.Contains(body, "http://") || strings.Contains(body, "https://") {
		t.Error("page contains scripts or external URLs")
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "script-src") {
		t.Errorf("CSP %q", csp)
	}
	for _, hdr := range []string{"X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy", "Cache-Control"} {
		if rec.Header().Get(hdr) == "" {
			t.Errorf("missing %s", hdr)
		}
	}
	if do(h, "GET", "/", "localhost:7391").Code != 200 {
		t.Error("localhost Host header refused")
	}
	if r := do(h, "GET", "/?category=unreferenced", "127.0.0.1:7391"); r.Code != 200 || strings.Contains(r.Body.String(), ">shop_db<") || !strings.Contains(r.Body.String(), "legacy_cache") {
		t.Error("category filter failed")
	}
	if do(h, "GET", "/?category=safe", "127.0.0.1:7391").Code != 400 {
		t.Error("bad category accepted")
	}
	js := do(h, "GET", "/report.json", "127.0.0.1:7391")
	if _, err := model.DecodeReport(js.Body); err != nil || js.Code != 200 {
		t.Errorf("report.json: %d %v", js.Code, err)
	}
	css := do(h, "GET", "/static/style.css", "127.0.0.1:7391")
	if css.Code != 200 || !strings.HasPrefix(css.Header().Get("Content-Type"), "text/css") {
		t.Errorf("css: %d %s", css.Code, css.Header().Get("Content-Type"))
	}
	if do(h, "GET", "/etc/passwd", "127.0.0.1:7391").Code != 404 {
		t.Error("unknown path not 404")
	}
	if do(h, "HEAD", "/", "127.0.0.1:7391").Code != 200 {
		t.Error("HEAD refused")
	}
}

func TestBackupCoverage(t *testing.T) {
	rep := demoReport(t)
	h := newHandler(t, func(context.Context) (*model.Report, error) { return rep, nil })
	plain := do(h, "GET", "/", "127.0.0.1:7391").Body.String()
	if strings.Contains(plain, "Backup") {
		t.Error("backup column without a manifest")
	}

	f, err := os.Open("../../examples/backup-manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	m, err := backup.ParseManifest(f)
	if err != nil {
		t.Fatal(err)
	}
	cov, err := backup.Evaluate(rep, m, 48*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	withCov := *rep
	withCov.BackupCoverage = cov
	// A hostile volume name in the manifest is escaped like any other value.
	cov.UnmatchedEntries[0].Volume = `<script>x</script>`
	h = newHandler(t, func(context.Context) (*model.Report, error) { return &withCov, nil })
	rec := do(h, "GET", "/", "127.0.0.1:7391")
	body := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	for _, want := range []string{
		"<th>Backup</th>",
		"declared by the manifest, not verified",
		"stale after 2d",
		`class="badge v-stale"`,
		"2 declared", "1 stale", "4 missing", "3 unknown",
		"does not prove that a backup exists",
		"&lt;script&gt;x&lt;/script&gt;",
		"Backup (unknown, declared, not verified): 2 manifest entries name this volume",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(body, "<script>") {
		t.Error("unescaped manifest value")
	}
	r := do(h, "GET", "/?category=stopped-only", "127.0.0.1:7391").Body.String()
	if !strings.Contains(r, "shop_uploads") || !strings.Contains(r, `class="badge v-declared"`) {
		t.Error("filtered page lacks coverage")
	}
	empty := do(h, "GET", "/?category=unknown", "127.0.0.1:7391")
	if strings.Count(empty.Body.String(), "<td") < 1 {
		t.Error("filtered page broken")
	}
	js := do(h, "GET", "/report.json", "127.0.0.1:7391")
	got, err := model.DecodeReport(js.Body)
	if err != nil || got.BackupCoverage == nil || got.BackupCoverage.Summary["stale"] != 1 {
		t.Errorf("report.json coverage: %v %+v", err, got)
	}
}

func TestRejectsForeignHostsAndWrites(t *testing.T) {
	calls := 0
	h := newHandler(t, func(context.Context) (*model.Report, error) { calls++; return demoReport(t), nil })
	for _, host := range []string{"evil.example:7391", "evil.example", "127.0.0.1:8080", "localhost", "192.168.1.5:7391", ""} {
		if rec := do(h, "GET", "/report.json", host); rec.Code != http.StatusForbidden {
			t.Errorf("Host %q: status %d", host, rec.Code)
		}
	}
	for _, m := range []string{"POST", "PUT", "DELETE", "PATCH", "OPTIONS"} {
		rec := do(h, m, "/", "127.0.0.1:7391")
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
			t.Errorf("%s: status %d", m, rec.Code)
		}
	}
	if calls != 0 {
		t.Errorf("rejected requests queried Docker %d times", calls)
	}
}

func TestEscapesHostileValues(t *testing.T) {
	rep := demoReport(t)
	rep.Volumes[0].Name = `"><script>alert(1)</script>`
	rep.Volumes[0].CategoryReason = `<img src=x onerror=alert(1)>`
	rep.Volumes[0].References = []model.Reference{{ContainerName: `<iframe src="javascript:alert(1)">`, State: "running", Destination: "/x"}}
	rep.Warnings = []string{`<a href="https://evil.example">x</a>`}
	h := newHandler(t, func(context.Context) (*model.Report, error) { return rep, nil })
	body := do(h, "GET", "/", "127.0.0.1:7391").Body.String()
	for _, bad := range []string{"<script", "<img", "<iframe", `<a href="https://evil`} {
		if strings.Contains(body, bad) {
			t.Errorf("unescaped %q in page", bad)
		}
	}
}

func TestSourceErrorIsShown(t *testing.T) {
	h := newHandler(t, func(context.Context) (*model.Report, error) { return nil, errors.New("permission denied <b>") })
	rec := do(h, "GET", "/", "127.0.0.1:7391")
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "permission denied &lt;b&gt;") {
		t.Errorf("status %d body %s", rec.Code, rec.Body.String())
	}
}

func TestServeLoopbackOnly(t *testing.T) {
	if err := dashboard.Serve(context.Background(), "0.0.0.0:0", dashboard.Config{Source: func(context.Context) (*model.Report, error) { return nil, nil }}, nil); err == nil {
		t.Fatal("Serve accepted a non-loopback address")
	}
	rep := demoReport(t)
	ctx, cancel := context.WithCancel(context.Background())
	urls := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- dashboard.Serve(ctx, "127.0.0.1:0", dashboard.Config{Source: func(context.Context) (*model.Report, error) { return rep, nil }}, func(u string) { urls <- u })
	}()
	u := <-urls
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(b), "shop_db") {
		t.Errorf("live server: %d", resp.StatusCode)
	}
	req, _ := http.NewRequest("GET", u, nil)
	req.Host = "rebind.attacker.example"
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("DNS-rebinding Host accepted: %d", resp.StatusCode)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
