package compare_test

import (
	"context"
	"testing"
	"time"

	"github.com/jahau/docker-volume-inspector/internal/compare"
	"github.com/jahau/docker-volume-inspector/internal/fixture"
	"github.com/jahau/docker-volume-inspector/internal/inspect"
	"github.com/jahau/docker-volume-inspector/internal/model"
)

func snap(t *testing.T, dir string, sizes, show bool) *model.Report {
	t.Helper()
	rep, err := inspect.Run(context.Background(), &fixture.Reader{Dir: "../../testdata/api/" + dir},
		inspect.Options{Sizes: sizes, ShowHostPaths: show, GeneratedAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), ToolVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func TestCompareDemo(t *testing.T) {
	c := compare.Compare(snap(t, "demo", true, false), snap(t, "demo-later", true, false), "test")
	if len(c.Added) != 1 || c.Added[0].Name != "shop_cache" {
		t.Errorf("added %+v", c.Added)
	}
	if len(c.Removed) != 1 || c.Removed[0].Name != "legacy_cache" {
		t.Errorf("removed %+v", c.Removed)
	}
	ch := map[string]model.VolumeChange{}
	for _, x := range c.Changed {
		ch[x.Name] = x
	}
	if len(ch) != 2 {
		t.Fatalf("changed %+v", c.Changed)
	}
	db := ch["shop_db"]
	if db.SizeDeltaBytes == nil || *db.SizeDeltaBytes != 10485760 {
		t.Errorf("shop_db delta %v", db.SizeDeltaBytes)
	}
	if len(db.ReferencesChanged) != 1 || db.ReferencesChanged[0].Fields[0].Field != "containerId" || len(db.ReferencesAdded)+len(db.ReferencesRemoved) != 0 {
		t.Errorf("recreated container not matched by name: %+v", db)
	}
	up := ch["shop_uploads"]
	if len(up.Fields) != 1 || up.Fields[0] != (model.FieldChange{Field: "category", Old: "stopped-only", New: "in-use"}) {
		t.Errorf("shop_uploads fields %+v", up.Fields)
	}
	if len(up.ReferencesChanged) != 1 || up.ReferencesChanged[0].Fields[0] != (model.FieldChange{Field: "state", Old: "exited", New: "running"}) {
		t.Errorf("shop_uploads refs %+v", up.ReferencesChanged)
	}
	if c.UnchangedCount != 7 || len(c.Warnings) != 0 {
		t.Errorf("unchanged %d warnings %v", c.UnchangedCount, c.Warnings)
	}
}

func TestCompareWarnsOnMismatchedOptions(t *testing.T) {
	c := compare.Compare(snap(t, "demo", false, false), snap(t, "demo", true, true), "test")
	if len(c.Warnings) != 2 {
		t.Errorf("warnings %v", c.Warnings)
	}
	for _, ch := range c.Changed {
		for _, f := range ch.Fields {
			if f.Field == "mountpoint" || len(f.Field) > 6 && f.Field[:6] == "label " {
				t.Errorf("%s: compared redacted with unredacted field %s", ch.Name, f.Field)
			}
		}
	}
	// Sizes went from not-requested to available or unavailable: reported, without a delta.
	for _, ch := range c.Changed {
		if ch.SizeDeltaBytes != nil {
			t.Errorf("%s: delta computed across a not-requested size", ch.Name)
		}
	}
}
