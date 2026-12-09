package inspect_test

import (
	"bytes"
	"context"
	"errors"
	"math/rand"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/volume"

	"github.com/jahau/docker-volume-inspector/internal/dockerapi"
	"github.com/jahau/docker-volume-inspector/internal/fixture"
	"github.com/jahau/docker-volume-inspector/internal/inspect"
	"github.com/jahau/docker-volume-inspector/internal/model"
)

const demoDir = "../../testdata/api/demo"

var fixedTime = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func opts(sizes, show bool) inspect.Options {
	return inspect.Options{Sizes: sizes, ShowHostPaths: show, GeneratedAt: fixedTime, ToolVersion: "test", Endpoint: "unix"}
}

func runDemo(t *testing.T, r dockerapi.Reader, o inspect.Options) *model.Report {
	t.Helper()
	rep, err := inspect.Run(context.Background(), r, o)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func byName(rep *model.Report) map[string]model.Volume {
	m := map[string]model.Volume{}
	for _, v := range rep.Volumes {
		m[v.Name] = v
	}
	return m
}

const (
	anonLabel   = "3f1c9a7e5b2d4c6a8e0f1b3d5c7a9e2f4b6d8c0a1e3f5b7d9c2a4e6f8b0d1c3e"
	anonPattern = "a0b1c2d3e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a0b1"
)

func TestDemoClassification(t *testing.T) {
	rep := runDemo(t, &fixture.Reader{Dir: demoDir}, opts(true, false))
	want := map[string]string{
		"shop_db":      model.CategoryInUse,
		"shop_uploads": model.CategoryStoppedOnly,
		"legacy_cache": model.CategoryUnreferenced,
		anonLabel:      model.CategoryAnonymousUnreferenced,
		anonPattern:    model.CategoryAnonymousUnreferenced,
		"nfs_media":    model.CategoryInUse,
		"plugin_data":  model.CategoryUnreferenced,
		"ghost_vol":    model.CategoryUnknown,
		"reports_vol":  model.CategoryInUse,
		"odd_labels":   model.CategoryUnreferenced,
	}
	vols := byName(rep)
	if len(vols) != len(want) {
		t.Fatalf("got %d volumes, want %d", len(vols), len(want))
	}
	for name, cat := range want {
		if vols[name].Category != cat {
			t.Errorf("%s: category %s (%s), want %s", name, vols[name].Category, vols[name].CategoryReason, cat)
		}
	}

	db := vols["shop_db"]
	if len(db.References) != 2 || db.References[0].ContainerName != "shop-backup-1" || db.References[0].Running || db.References[0].ReadWrite ||
		db.References[1].ContainerName != "shop-db-1" || !db.References[1].Running || db.References[1].ContainerID != "c0ffee01a1b2" {
		t.Errorf("shop_db references: %+v", db.References)
	}
	if db.ComposeProject != "shop" || db.References[1].ComposeService != "db" {
		t.Errorf("compose metadata missing: %+v", db)
	}
	rv := vols["reports_vol"]
	if len(rv.References) != 1 || rv.References[0].Kind != model.RefBindIntoVolume || !strings.Contains(rv.CategoryReason, "bind mounts") {
		t.Errorf("reports_vol: %+v", rv)
	}
	if !vols[anonLabel].Anonymous || !strings.Contains(vols[anonLabel].AnonymousEvidence, "label") {
		t.Errorf("label-anonymous volume: %+v", vols[anonLabel])
	}
	if !vols[anonPattern].Anonymous || !strings.Contains(vols[anonPattern].AnonymousEvidence, "64-hex") {
		t.Errorf("pattern-anonymous volume: %+v", vols[anonPattern])
	}
	if vols["plugin_data"].DriverSupport != model.DriverUnsupported || vols["shop_db"].DriverSupport != model.DriverSupported {
		t.Error("driver support wrong")
	}

	// Sizes: available only where the daemon measured a plain local volume.
	sizes := map[string]string{
		"shop_db":     "52428800",
		"ghost_vol":   "0",
		anonPattern:   "reported -1",
		"nfs_media":   "mount options (type=nfs)",
		"plugin_data": `driver "rexray/ebs" is not supported`,
		"odd_labels":  "not included",
	}
	for name, want := range sizes {
		s := vols[name].Size
		got := s.Reason
		if s.Status == model.SizeAvailable && s.Bytes != nil {
			got = strconv.FormatInt(*s.Bytes, 10)
		}
		if !strings.Contains(got, want) {
			t.Errorf("%s size: %+v, want %q", name, s, want)
		}
		if s.Status == model.SizeUnavailable && s.Bytes != nil {
			t.Errorf("%s: unavailable size has bytes", name)
		}
	}
	if rep.Summary.SizesAvailable != 6 || rep.Summary.SizesUnavailable != 4 || rep.Summary.KnownSizeBytes != 52428800+1048576+4096+0+0+2097152 {
		t.Errorf("summary sizes: %+v", rep.Summary)
	}

	var names []string
	for _, c := range rep.Containers {
		names = append(names, c.Name)
	}
	if strings.Join(names, ",") != "media-1,reporter,shop-backup-1,shop-db-1,shop-web-1" {
		t.Errorf("containers: %v", names)
	}
	if rep.Summary.ContainersInspected != 7 || rep.Summary.ContainersWithMount != 5 {
		t.Errorf("summary containers: %+v", rep.Summary)
	}
	found := false
	for _, w := range rep.Warnings {
		if strings.Contains(w, "volume-backup") && strings.Contains(w, "9 volume(s)") {
			found = true
		}
	}
	if !found {
		t.Errorf("missing ancestor bind-mount warning: %v", rep.Warnings)
	}
}

func TestNoVolumeIsDeclaredSafeToDelete(t *testing.T) {
	rep := runDemo(t, &fixture.Reader{Dir: demoDir}, opts(true, false))
	if !strings.Contains(rep.Notice, "never marks a volume as safe to delete") {
		t.Fatal("notice missing")
	}
	for _, v := range rep.Volumes {
		if len(v.HumanReview) < 2 {
			t.Errorf("%s: human review list too short: %v", v.Name, v.HumanReview)
		}
		joined := strings.ToLower(strings.Join(v.HumanReview, " ") + " " + v.CategoryReason)
		if strings.Contains(joined, "safe to delete") || strings.Contains(joined, "safe to remove") {
			t.Errorf("%s: wording suggests deletion is safe: %s", v.Name, joined)
		}
		if !strings.Contains(joined, "backed up") || !strings.Contains(joined, "outside") {
			t.Errorf("%s: missing backup / external-use checks", v.Name)
		}
	}
	vols := byName(rep)
	if !strings.Contains(strings.Join(vols["shop_uploads"].HumanReview, " "), `Compose project "shop"`) {
		t.Error("compose check missing")
	}
	if !strings.Contains(strings.Join(vols["plugin_data"].HumanReview, " "), "rexray/ebs") {
		t.Error("driver check missing")
	}
}

func TestDeterministicUnderShuffledInput(t *testing.T) {
	in, err := inspect.Collect(context.Background(), &fixture.Reader{Dir: demoDir}, opts(true, false))
	if err != nil {
		t.Fatal(err)
	}
	var want bytes.Buffer
	if err := model.EncodeJSON(&want, inspect.Build(in, opts(true, false))); err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 20; i++ {
		rng.Shuffle(len(in.Volumes), func(a, b int) { in.Volumes[a], in.Volumes[b] = in.Volumes[b], in.Volumes[a] })
		rng.Shuffle(len(in.Containers), func(a, b int) { in.Containers[a], in.Containers[b] = in.Containers[b], in.Containers[a] })
		rng.Shuffle(len(in.DiskUsage), func(a, b int) { in.DiskUsage[a], in.DiskUsage[b] = in.DiskUsage[b], in.DiskUsage[a] })
		for _, c := range in.Containers {
			rng.Shuffle(len(c.Mounts), func(a, b int) { c.Mounts[a], c.Mounts[b] = c.Mounts[b], c.Mounts[a] })
		}
		var got bytes.Buffer
		if err := model.EncodeJSON(&got, inspect.Build(in, opts(true, false))); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got.Bytes(), want.Bytes()) {
			t.Fatalf("report depends on input order (iteration %d)", i)
		}
	}
}

func TestRedaction(t *testing.T) {
	jsonOf := func(show bool) string {
		var b bytes.Buffer
		_ = model.EncodeJSON(&b, runDemo(t, &fixture.Reader{Dir: demoDir}, opts(true, show)))
		return b.String()
	}
	red := jsonOf(false)
	for _, leak := range []string{"/home/alice", "hunter2", "10.0.0.5", "/var/lib/docker", ":/export/media", "username=svc", "not-collected"} {
		if strings.Contains(red, leak) {
			t.Errorf("redacted report contains %q", leak)
		}
	}
	if !strings.Contains(red, `"type": "nfs"`) || !strings.Contains(red, `"hostPathsRedacted": true`) {
		t.Error("redacted report lost the mount type or the redaction flag")
	}
	shown := jsonOf(true)
	for _, want := range []string{"/home/alice/shop", "10.0.0.5", "/var/lib/docker/volumes/shop_db/_data", "username=<redacted>", "password=<redacted>"} {
		if !strings.Contains(shown, want) {
			t.Errorf("--show-host-paths report lacks %q", want)
		}
	}
	for _, leak := range []string{"hunter2", "username=svc", "not-collected"} {
		if strings.Contains(shown, leak) {
			t.Errorf("--show-host-paths report contains credential or uncollected data %q", leak)
		}
	}
}

func TestSizesNotRequested(t *testing.T) {
	rep := runDemo(t, &fixture.Reader{Dir: demoDir, Errors: map[string]error{"df": errors.New("must not be called")}}, opts(false, false))
	for _, v := range rep.Volumes {
		if v.Size.Status != model.SizeNotRequested || v.Size.Bytes != nil {
			t.Errorf("%s: %+v", v.Name, v.Size)
		}
	}
	if rep.Summary.SizesAvailable != 0 || rep.Summary.SizesUnavailable != 0 || len(rep.Warnings) != 1 {
		t.Errorf("summary %+v warnings %v", rep.Summary, rep.Warnings)
	}
}

func TestSizeQueryFailureIsReportedNotZero(t *testing.T) {
	rep := runDemo(t, &fixture.Reader{Dir: demoDir, Errors: map[string]error{"df": errors.New("boom")}}, opts(true, false))
	vols := byName(rep)
	if s := vols["shop_db"].Size; s.Status != model.SizeUnavailable || !strings.Contains(s.Reason, "boom") {
		t.Errorf("shop_db size %+v", s)
	}
	if s := vols["plugin_data"].Size; !strings.Contains(s.Reason, "rexray/ebs") {
		t.Errorf("plugin_data size %+v", s)
	}
	if rep.Summary.KnownSizeBytes != 0 || rep.Summary.SizesAvailable != 0 || rep.Summary.SizesUnavailable != 10 {
		t.Errorf("summary %+v", rep.Summary)
	}
	if !strings.Contains(strings.Join(rep.Warnings, "\n"), "sizes unavailable") {
		t.Errorf("warnings %v", rep.Warnings)
	}
}

func TestDanglingCrossCheckFailure(t *testing.T) {
	rep := runDemo(t, &fixture.Reader{Dir: demoDir, Errors: map[string]error{"dangling": errors.New("nope")}}, opts(false, false))
	g := byName(rep)["ghost_vol"]
	if g.Category != model.CategoryUnreferenced || !strings.Contains(g.CategoryReason, "not cross-checked") {
		t.Errorf("ghost_vol: %s (%s)", g.Category, g.CategoryReason)
	}
}

func TestRequiredCallFailures(t *testing.T) {
	for _, k := range []string{"ping", "version", "volumes", "containers"} {
		_, err := inspect.Run(context.Background(), &fixture.Reader{Dir: demoDir, Errors: map[string]error{k: errors.New("down")}}, opts(false, false))
		if err == nil {
			t.Errorf("%s failure ignored", k)
		}
	}
}

func vol(name, mp string) volume.Volume {
	return volume.Volume{Name: name, Driver: "local", Scope: "local", Mountpoint: mp}
}

func ctr(name, state string, mounts ...container.MountPoint) container.Summary {
	return container.Summary{ID: name + "-0123456789abcdef", Names: []string{"/" + name}, State: container.ContainerState(state), Mounts: mounts}
}

func TestStatesClusterAndWindowsPaths(t *testing.T) {
	in := &inspect.Input{
		Version: dockerapi.VersionInfo{ServerVersion: "29.0.0", APIVersion: "1.52", OS: "windows", Arch: "amd64"},
		Volumes: []volume.Volume{
			vol("paused_v", "/var/lib/docker/volumes/paused_v/_data"),
			vol("created_v", "/var/lib/docker/volumes/created_v/_data"),
			{Name: "cluster_v", Driver: "csi", Scope: "global"},
			vol("win_v", `C:\ProgramData\docker\volumes\win_v\_data`),
			{Name: "nodriver", Scope: "local"},
		},
		Dangling: map[string]bool{"cluster_v": true, "win_v": true, "nodriver": true},
		Containers: []container.Summary{
			ctr("p", "paused", container.MountPoint{Type: mount.TypeVolume, Name: "paused_v", Destination: "/d", RW: true}),
			ctr("c", "created", container.MountPoint{Type: mount.TypeVolume, Name: "created_v", Destination: "/d", RW: true}),
			ctr("w", "running", container.MountPoint{Type: mount.TypeBind, Source: `c:\programdata\Docker\volumes\win_v\_data\sub`, Destination: `C:\data`, RW: true}),
			ctr("old", "exited", container.MountPoint{Name: "created_v", Destination: "/legacy", RW: true}), // no Type (old API)
			ctr("gone", "exited", container.MountPoint{Type: mount.TypeVolume, Name: "missing_v", Destination: "/m"}),
		},
	}
	rep := inspect.Build(in, opts(true, false))
	vols := byName(rep)
	check := func(n, cat string) {
		t.Helper()
		if vols[n].Category != cat {
			t.Errorf("%s: %s (%s), want %s", n, vols[n].Category, vols[n].CategoryReason, cat)
		}
	}
	check("paused_v", model.CategoryInUse)
	check("created_v", model.CategoryStoppedOnly)
	check("cluster_v", model.CategoryUnknown)
	check("win_v", model.CategoryInUse)
	check("nodriver", model.CategoryUnreferenced)
	if len(vols["created_v"].References) != 2 {
		t.Errorf("old-API mount without Type not counted: %+v", vols["created_v"].References)
	}
	if vols["nodriver"].DriverSupport != model.DriverUnknown || !strings.Contains(vols["nodriver"].Size.Reason, "unknown volume driver") {
		t.Errorf("nodriver: %+v", vols["nodriver"])
	}
	if !strings.Contains(strings.Join(rep.Warnings, "\n"), `"missing_v"`) {
		t.Errorf("missing volume warning absent: %v", rep.Warnings)
	}
}
