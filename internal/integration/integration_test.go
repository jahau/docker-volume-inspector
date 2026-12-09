// Package integration runs docker-volume-inspector against a real, disposable
// Docker daemon. The tests are skipped unless DVI_INTEGRATION=1.
//
// They create their own containers and volumes, all named
// dvi-it-<random>-... and labelled io.github.jahau.dvi.test=<random>, and
// remove only those (plus the one anonymous volume they create, by its exact
// name) when they finish. Run them only against a throwaway daemon, such as a
// CI runner. The test setup uses the docker CLI; the code under test only
// reads through the Docker API.
package integration

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jahau/docker-volume-inspector/internal/dockerapi"
	"github.com/jahau/docker-volume-inspector/internal/inspect"
	"github.com/jahau/docker-volume-inspector/internal/model"
)

const image = "busybox:1.37"

type env struct {
	t      *testing.T
	id     string
	label  string
	extraV []string // volumes without our label (anonymous), removed by name
}

func docker(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("docker", args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, errb.String())
	}
	return strings.TrimSpace(out.String())
}

func setup(t *testing.T) *env {
	if os.Getenv("DVI_INTEGRATION") != "1" {
		t.Skip("set DVI_INTEGRATION=1 to run against a disposable Docker daemon")
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	e := &env{t: t, id: hex.EncodeToString(b)}
	e.label = "io.github.jahau.dvi.test=" + e.id
	t.Cleanup(e.cleanup)
	docker(t, "pull", "-q", image)
	return e
}

func (e *env) name(s string) string { return "dvi-it-" + e.id + "-" + s }

// cleanup removes only what this test created: containers and volumes with
// this run's label, and the anonymous volume recorded by name.
func (e *env) cleanup() {
	run := func(args ...string) string {
		out, _ := exec.Command("docker", args...).Output()
		return strings.TrimSpace(string(out))
	}
	if ids := run("ps", "-aq", "--filter", "label="+e.label); ids != "" {
		run(append([]string{"rm", "-f"}, strings.Fields(ids)...)...)
	}
	if names := run("volume", "ls", "-q", "--filter", "label="+e.label); names != "" {
		run(append([]string{"volume", "rm"}, strings.Fields(names)...)...)
	}
	for _, v := range e.extraV {
		run("volume", "rm", v)
	}
}

func (e *env) volume(s string) string {
	n := e.name(s)
	docker(e.t, "volume", "create", "--label", e.label, n)
	return n
}

func scan(t *testing.T, sizes bool) *model.Report {
	t.Helper()
	c, err := dockerapi.Connect(dockerapi.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	rep, err := inspect.Run(context.Background(), c, inspect.Options{
		Sizes: sizes, SizeTimeout: 2 * time.Minute, Timeout: time.Minute,
		GeneratedAt: time.Unix(0, 0), ToolVersion: "it", Endpoint: c.Endpoint(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func inventory(t *testing.T) string {
	return docker(t, "ps", "-a", "--no-trunc", "--format", "{{.ID}} {{.State}}") + "\n" + docker(t, "volume", "ls", "-q")
}

func TestAgainstDisposableDaemon(t *testing.T) {
	e := setup(t)
	vRun, vStopped, vFree, vBind := e.volume("running"), e.volume("stopped"), e.volume("free"), e.volume("bind")

	docker(t, "run", "-d", "--label", e.label, "--name", e.name("writer"), "-v", vRun+":/data", image,
		"sh", "-c", "head -c 1048576 /dev/zero > /data/blob && sleep 600")
	docker(t, "create", "--label", e.label, "--name", e.name("created"), "-v", vStopped+":/data:ro", image, "true")
	docker(t, "run", "--label", e.label, "--name", e.name("exited"), "-v", vStopped+":/data", image, "true")

	// An anonymous volume left behind by a removed container.
	cid := docker(t, "create", "--label", e.label, "-v", "/anon", image, "true")
	anon := docker(t, "inspect", "-f", `{{range .Mounts}}{{.Name}}{{end}}`, cid)
	e.extraV = append(e.extraV, anon)
	docker(t, "rm", cid)

	// A container that bind-mounts a volume's directory: Docker does not
	// count this as a reference, the inspector does.
	mp := docker(t, "volume", "inspect", "-f", "{{.Mountpoint}}", vBind)
	docker(t, "run", "-d", "--label", e.label, "--name", e.name("binder"), "-v", mp+":/b", image, "sleep", "600")

	// Wait until the writer has written its file.
	for i := 0; i < 50; i++ {
		if exec.Command("docker", "exec", e.name("writer"), "test", "-s", "/data/blob").Run() == nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}

	before := inventory(t)
	rep := scan(t, true)
	rep2 := scan(t, true)
	if after := inventory(t); after != before {
		t.Fatalf("Docker objects changed during the scan:\nbefore:\n%s\nafter:\n%s", before, after)
	}

	vols := map[string]model.Volume{}
	for _, v := range rep.Volumes {
		vols[v.Name] = v
	}
	want := map[string]string{
		vRun:     model.CategoryInUse,
		vStopped: model.CategoryStoppedOnly,
		vFree:    model.CategoryUnreferenced,
		vBind:    model.CategoryInUse,
		anon:     model.CategoryAnonymousUnreferenced,
	}
	for n, cat := range want {
		v, ok := vols[n]
		if !ok {
			t.Errorf("volume %s missing from report", n)
			continue
		}
		if v.Category != cat {
			t.Errorf("%s: category %s (%s), want %s", n, v.Category, v.CategoryReason, cat)
		}
	}

	r := vols[vRun]
	if len(r.References) != 1 || r.References[0].ContainerName != e.name("writer") || !r.References[0].Running || !r.References[0].ReadWrite || r.References[0].Kind != model.RefVolumeMount {
		t.Errorf("running volume references: %+v", r.References)
	}
	if r.Size.Status != model.SizeAvailable || r.Size.Bytes == nil || *r.Size.Bytes < 1048576 {
		t.Errorf("running volume size: %+v", r.Size)
	}
	s := vols[vStopped]
	var names []string
	for _, ref := range s.References {
		names = append(names, ref.ContainerName+":"+ref.State)
	}
	sort.Strings(names)
	if strings.Join(names, ",") != e.name("created")+":created,"+e.name("exited")+":exited" {
		t.Errorf("stopped volume references: %v", names)
	}
	b := vols[vBind]
	if len(b.References) != 1 || b.References[0].Kind != model.RefBindIntoVolume || b.References[0].ContainerName != e.name("binder") {
		t.Errorf("bind-into-volume reference: %+v", b.References)
	}
	if !vols[anon].Anonymous {
		t.Errorf("anonymous volume not detected: %+v", vols[anon])
	}
	if f := vols[vFree]; f.Size.Status != model.SizeAvailable || len(f.References) != 0 {
		t.Errorf("free volume: %+v", f)
	}
	for _, v := range []model.Volume{vols[vRun], vols[vFree]} {
		if v.Mountpoint != model.Redacted {
			t.Errorf("%s: mountpoint not redacted", v.Name)
		}
	}

	// Deterministic: two scans of an unchanged daemon give identical JSON for
	// the volumes this test owns.
	pick := func(rep *model.Report) string {
		var out []model.Volume
		for _, v := range rep.Volumes {
			if strings.HasPrefix(v.Name, "dvi-it-"+e.id) || v.Name == anon {
				out = append(out, v)
			}
		}
		j, _ := json.Marshal(out)
		return string(j)
	}
	if pick(rep) != pick(rep2) {
		t.Error("two scans of the same state differ")
	}
}

func TestUnreachableDaemonIsReported(t *testing.T) {
	if os.Getenv("DVI_INTEGRATION") != "1" {
		t.Skip("set DVI_INTEGRATION=1")
	}
	c, err := dockerapi.Connect(dockerapi.Options{Host: "unix:///nonexistent/docker.sock"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = inspect.Run(context.Background(), c, inspect.Options{})
	var f *dockerapi.Failure
	if !errors.As(err, &f) || f.Kind != dockerapi.KindUnreachable {
		t.Fatalf("got %v", err)
	}
}
