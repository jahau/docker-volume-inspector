package dockerapi_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"

	"github.com/jahau/docker-volume-inspector/internal/dockerapi"
	"github.com/jahau/docker-volume-inspector/internal/fixture"
)

const demoDir = "../../testdata/api/demo"

func noEnv(string) string { return "" }

func noHome() (string, error) { return "", errors.New("no home in tests") }

func startMock(t *testing.T, s *fixture.Server) *dockerapi.Client {
	t.Helper()
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	c, err := dockerapi.Connect(dockerapi.Options{
		Host:    "tcp://" + strings.TrimPrefix(srv.URL, "http://"),
		Getenv:  noEnv,
		HomeDir: noHome,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestGuardAllowlist(t *testing.T) {
	cases := []struct {
		method, url string
		ok          bool
	}{
		{"HEAD", "/_ping", true},
		{"GET", "/_ping", true},
		{"GET", "/v1.52/version", true},
		{"GET", "/v1.52/volumes", true},
		{"GET", `/v1.52/volumes?filters={"dangling":{"true":true}}`, true},
		{"GET", "/v1.52/containers/json?all=1", true},
		{"GET", "/v1.52/system/df?type=volume&verbose=1", true},
		{"GET", "/v1.41/system/df?type=volume", true},
		{"GET", "/v1.52/system/df", false},                        // would compute image and container sizes too
		{"GET", "/v1.52/system/df?type=volume&type=image", false}, // ditto
		{"GET", "/v1.52/containers/json?all=1&size=1", false},     // expensive, not needed
		{"GET", "/v1.52/volumes/shop_db", false},                  // inspect is not used
		{"GET", "/v1.52/containers/abc/json", false},
		{"GET", "/v1.52/containers/abc/archive?path=/", false}, // would read volume contents
		{"GET", "/v1.52/info", false},
		{"POST", "/v1.52/volumes/create", false},
		{"POST", "/v1.52/volumes/prune", false},
		{"DELETE", "/v1.52/volumes/shop_db", false},
		{"POST", "/v1.52/containers/create", false},
		{"POST", "/v1.52/containers/abc/start", false},
		{"POST", "/v1.52/containers/abc/exec", false},
		{"DELETE", "/v1.52/containers/abc", false},
		{"POST", "/v1.52/volumes", false},
		{"PUT", "/v1.52/volumes", false},
		{"GET", "/v1.52/../volumes", false},
		{"GET", "/volumes/../_ping", false},
	}
	for _, c := range cases {
		req := httptest.NewRequest(c.method, "http://api.moby.localhost"+c.url, nil)
		req.Body = nil
		err := dockerapi.Guard(req)
		if (err == nil) != c.ok {
			t.Errorf("%s %s: allowed=%v, want %v (err=%v)", c.method, c.url, err == nil, c.ok, err)
		}
		if err != nil {
			var b *dockerapi.BlockedError
			if !errors.As(err, &b) {
				t.Errorf("%s %s: error is %T, want *BlockedError", c.method, c.url, err)
			}
		}
	}
	req := httptest.NewRequest("GET", "http://x/v1.52/volumes", strings.NewReader("{}"))
	if dockerapi.Guard(req) == nil {
		t.Error("GET with a body was allowed")
	}
}

func TestReaderInterfaceIsReadOnly(t *testing.T) {
	typ := reflect.TypeOf((*dockerapi.Reader)(nil)).Elem()
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	want := []string{"ListContainers", "ListVolumes", "Ping", "Version", "VolumeDiskUsage"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Reader methods = %v, want %v; any new method needs a read-only endpoint and an update of the allowlist and SECURITY.md", got, want)
	}
	var eps []string
	for _, e := range dockerapi.Endpoints() {
		eps = append(eps, e.Method+" "+e.Path)
	}
	sort.Strings(eps)
	wantEps := []string{"GET /_ping", "GET /containers/json", "GET /system/df", "GET /version", "GET /volumes", "HEAD /_ping"}
	if !reflect.DeepEqual(eps, wantEps) {
		t.Fatalf("allowlist = %v, want %v", eps, wantEps)
	}
}

// TestOnlyReadMethodsOfDockerClientAreCalled parses this package and checks
// every method called on the wrapped client.
func TestOnlyReadMethodsOfDockerClientAreCalled(t *testing.T) {
	allowed := map[string]bool{"Ping": true, "ServerVersion": true, "ClientVersion": true, "VolumeList": true, "ContainerList": true, "DiskUsage": true, "Close": true}
	files, _ := filepath.Glob("*.go")
	seen := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(af, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if inner, ok := sel.X.(*ast.SelectorExpr); ok && inner.Sel.Name == "cli" {
				seen++
				if !allowed[sel.Sel.Name] {
					t.Errorf("%s calls client method %s, which is not on the read-only list", f, sel.Sel.Name)
				}
			}
			return true
		})
	}
	if seen < 6 {
		t.Fatalf("found only %d client calls; the check is not looking at the right code", seen)
	}
}

func TestMutatingCallsAreBlockedBeforeSending(t *testing.T) {
	s := &fixture.Server{Dir: demoDir}
	c := startMock(t, s)
	raw := dockerapi.RawClient(c)
	ctx := context.Background()
	calls := map[string]func() error{
		"VolumeRemove": func() error {
			_, err := raw.VolumeRemove(ctx, "shop_db", client.VolumeRemoveOptions{Force: true})
			return err
		},
		"VolumePrune": func() error {
			_, err := raw.VolumePrune(ctx, client.VolumePruneOptions{})
			return err
		},
		"VolumeCreate": func() error {
			_, err := raw.VolumeCreate(ctx, client.VolumeCreateOptions{Name: "x"})
			return err
		},
		"ContainerCreate": func() error {
			_, err := raw.ContainerCreate(ctx, client.ContainerCreateOptions{Image: "busybox", Name: "helper"})
			return err
		},
		"ContainerStart": func() error {
			_, err := raw.ContainerStart(ctx, "abc", client.ContainerStartOptions{})
			return err
		},
		"ContainerRemove": func() error {
			_, err := raw.ContainerRemove(ctx, "abc", client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
			return err
		},
		"ContainerKill": func() error {
			_, err := raw.ContainerKill(ctx, "abc", client.ContainerKillOptions{})
			return err
		},
		"ExecCreate": func() error {
			_, err := raw.ExecCreate(ctx, "abc", client.ExecCreateOptions{Cmd: []string{"du", "-s", "/data"}})
			return err
		},
	}
	for name, call := range calls {
		err := call()
		var b *dockerapi.BlockedError
		if !errors.As(err, &b) {
			t.Errorf("%s: err = %v, want a BlockedError", name, err)
		}
		if f := dockerapi.Explain(err); f.Kind != dockerapi.KindBlocked {
			t.Errorf("%s: Explain kind = %s, want blocked", name, f.Kind)
		}
	}
	for _, r := range s.Requests() {
		if r.Path != "/_ping" {
			t.Errorf("a blocked call reached the daemon: %s %s", r.Method, r.Path)
		}
	}
}

func TestMockedAPI(t *testing.T) {
	s := &fixture.Server{Dir: demoDir}
	c := startMock(t, s)
	ctx := context.Background()
	p, err := c.Ping(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if p.APIVersion != "1.52" {
		t.Errorf("ping API version %q", p.APIVersion)
	}
	v, err := c.Version(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v.ServerVersion != "29.1.3" || v.APIVersion != "1.52" || v.OS != "linux" {
		t.Errorf("version = %+v", v)
	}
	vl, err := c.ListVolumes(ctx, false)
	if err != nil || len(vl.Volumes) != 10 {
		t.Fatalf("volumes: %d, %v", len(vl.Volumes), err)
	}
	dl, err := c.ListVolumes(ctx, true)
	if err != nil || len(dl.Volumes) != 6 {
		t.Fatalf("dangling: %d, %v", len(dl.Volumes), err)
	}
	cs, err := c.ListContainers(ctx)
	if err != nil || len(cs) != 7 {
		t.Fatalf("containers: %d, %v", len(cs), err)
	}
	if cs[0].Mounts[0].Name != "shop_db" || cs[0].State != "running" {
		t.Errorf("first container decoded as %+v", cs[0])
	}
	du, err := c.VolumeDiskUsage(ctx)
	if err != nil || len(du) != 9 || du[0].UsageData == nil || du[0].UsageData.Size != 52428800 {
		t.Fatalf("disk usage: %+v, %v", du, err)
	}
	if c.Endpoint() != "tcp" {
		t.Errorf("endpoint %q", c.Endpoint())
	}
	for _, r := range s.Requests() {
		req := httptest.NewRequest(r.Method, "http://x"+r.Path+"?"+r.Query, nil)
		req.Body = nil
		if err := dockerapi.Guard(req); err != nil {
			t.Errorf("request reached the server although it is not allowlisted: %v", err)
		}
		switch {
		case strings.HasSuffix(r.Path, "/containers/json") && r.Query != "all=1":
			t.Errorf("containers query %q", r.Query)
		case strings.HasSuffix(r.Path, "/system/df") && !strings.Contains(r.Query, "type=volume"):
			t.Errorf("df query %q", r.Query)
		}
	}
}

func TestLegacyDiskUsageFormat(t *testing.T) {
	s := &fixture.Server{Dir: demoDir, APIVersion: "1.47", Raw: map[string]string{
		"/system/df": `{"Volumes":[{"Name":"a","Driver":"local","Scope":"local","UsageData":{"RefCount":0,"Size":10}}]}`,
	}}
	c := startMock(t, s)
	ctx := context.Background()
	if _, err := c.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	du, err := c.VolumeDiskUsage(ctx)
	if err != nil || len(du) != 1 || du[0].UsageData.Size != 10 {
		t.Fatalf("legacy df: %+v, %v", du, err)
	}
	v, _ := c.Version(ctx)
	if v.APIVersion != "1.47" {
		t.Errorf("negotiated %q, want 1.47", v.APIVersion)
	}
	for _, r := range s.Requests() {
		if r.Path != "/_ping" && !strings.HasPrefix(r.Path, "/v1.47/") {
			t.Errorf("request %s not using negotiated version", r.Path)
		}
	}
}

func TestOldAPIVersionIsExplained(t *testing.T) {
	c := startMock(t, &fixture.Server{Dir: demoDir, APIVersion: "1.24"})
	_, err := c.Ping(context.Background())
	if f := dockerapi.Explain(err); f == nil || f.Kind != dockerapi.KindAPIVersion {
		t.Fatalf("got %v, want api-version failure", err)
	}
}

func TestForbiddenIsExplained(t *testing.T) {
	c := startMock(t, &fixture.Server{Dir: demoDir, Status: map[string]int{"/volumes": http.StatusForbidden}})
	_, err := c.ListVolumes(context.Background(), false)
	f := dockerapi.Explain(err)
	if f == nil || f.Kind != dockerapi.KindForbidden || !strings.Contains(f.Error(), "proxy") {
		t.Fatalf("got %v, want forbidden failure", f)
	}
}

func TestUnreachableIsExplained(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	c, err := dockerapi.Connect(dockerapi.Options{Host: "tcp://" + addr, Getenv: noEnv, HomeDir: noHome})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, err = c.Ping(ctx)
	if f := dockerapi.Explain(err); f == nil || f.Kind != dockerapi.KindUnreachable {
		t.Fatalf("got %v (%v), want unreachable", err, f)
	}
}

func TestPermissionDeniedIsExplained(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket permissions do not apply on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores socket permissions")
	}
	dir, err := os.MkdirTemp("", "dvi")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "docker.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := os.Chmod(sock, 0); err != nil {
		t.Fatal(err)
	}
	c, err := dockerapi.Connect(dockerapi.Options{Host: "unix://" + sock, Getenv: noEnv, HomeDir: noHome})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Ping(context.Background())
	f := dockerapi.Explain(err)
	if f == nil || f.Kind != dockerapi.KindPermissionDenied || !strings.Contains(f.Error(), "root") {
		t.Fatalf("got %v, want permission-denied with guidance", f)
	}
}

func TestTimeoutIsExplained(t *testing.T) {
	f := dockerapi.Explain(context.DeadlineExceeded)
	if f.Kind != dockerapi.KindTimeout {
		t.Fatalf("kind %s", f.Kind)
	}
}

func TestUnsupportedHosts(t *testing.T) {
	for _, h := range []string{"ssh://user@host", "ftp://x"} {
		if _, err := dockerapi.Connect(dockerapi.Options{Host: h, Getenv: noEnv, HomeDir: noHome}); err == nil {
			t.Errorf("%s accepted", h)
		}
	}
}

func TestContextHost(t *testing.T) {
	dir := t.TempDir()
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	id := func(name string) string {
		s := sha256.Sum256([]byte(name))
		return hex.EncodeToString(s[:])
	}
	write(filepath.Join(dir, "config.json"), `{"auths":{"registry.example":{"auth":"c2VjcmV0"}},"currentContext":"desktop-linux"}`)
	write(filepath.Join(dir, "contexts", "meta", id("desktop-linux"), "meta.json"),
		`{"Name":"desktop-linux","Endpoints":{"docker":{"Host":"tcp://127.0.0.1:2375","SkipTLSVerify":false}}}`)
	write(filepath.Join(dir, "contexts", "meta", id("remote"), "meta.json"), `{"Name":"remote","Endpoints":{"docker":{"Host":"tcp://10.0.0.1:2376"}}}`)
	write(filepath.Join(dir, "contexts", "tls", id("remote"), "docker", "ca.pem"), "x")

	env := map[string]string{"DOCKER_CONFIG": dir}
	getenv := func(k string) string { return env[k] }
	h, err := dockerapi.ContextHost(getenv, noHome)
	if err != nil || h != "tcp://127.0.0.1:2375" {
		t.Fatalf("current context: %q, %v", h, err)
	}
	env["DOCKER_CONTEXT"] = "default"
	if h, err := dockerapi.ContextHost(getenv, noHome); err != nil || h != "" {
		t.Fatalf("default context: %q, %v", h, err)
	}
	env["DOCKER_CONTEXT"] = "remote"
	if _, err := dockerapi.ContextHost(getenv, noHome); err == nil || !strings.Contains(err.Error(), "TLS") {
		t.Fatalf("TLS context: %v", err)
	}
	env["DOCKER_CONTEXT"] = "missing"
	if _, err := dockerapi.ContextHost(getenv, noHome); err == nil {
		t.Fatal("missing context accepted")
	}
	if h, err := dockerapi.ContextHost(func(k string) string {
		if k == "DOCKER_CONFIG" {
			return filepath.Join(dir, "nope")
		}
		return ""
	}, noHome); err != nil || h != "" {
		t.Fatalf("no config: %q, %v", h, err)
	}
	// Connect picks the context host when DOCKER_HOST is unset.
	delete(env, "DOCKER_CONTEXT")
	c, err := dockerapi.Connect(dockerapi.Options{Getenv: getenv, HomeDir: noHome})
	if err != nil || c.Endpoint() != "tcp" {
		t.Fatalf("connect via context: %v", err)
	}
}
