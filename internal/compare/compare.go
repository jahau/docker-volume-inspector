// Package compare computes the difference between two volume snapshots.
package compare

import (
	"fmt"
	"sort"
	"strconv"

	"github.com/jahau/docker-volume-inspector/internal/model"
)

// Compare returns what changed from old to cur. Volumes are matched by name.
// References are matched by container name, mount destination and kind, so a
// container recreated under the same name (as Compose does) shows up as a
// changed ID rather than as one removed and one added reference.
func Compare(old, cur *model.Report, toolVersion string) *model.Comparison {
	c := &model.Comparison{
		Schema:        model.ComparisonSchema,
		SchemaVersion: model.SchemaVersion,
		Tool:          model.Tool{Name: "docker-volume-inspector", Version: toolVersion},
		Old:           info(old),
		New:           info(cur),
		Added:         []model.VolumeBrief{},
		Removed:       []model.VolumeBrief{},
		Changed:       []model.VolumeChange{},
		Warnings:      []string{},
	}
	if old.Options.HostPathsRedacted != cur.Options.HostPathsRedacted {
		c.Warnings = append(c.Warnings, "one snapshot has redacted host paths and the other does not; mount points, labels and options that contain host paths are not compared")
	}
	if old.Options.SizesRequested != cur.Options.SizesRequested {
		c.Warnings = append(c.Warnings, "sizes were requested in only one snapshot; size changes are reported only where both sizes are available")
	}
	if old.Daemon.ServerVersion != cur.Daemon.ServerVersion {
		c.Warnings = append(c.Warnings, fmt.Sprintf("the daemon version differs (%s -> %s); the snapshots may come from different daemons", old.Daemon.ServerVersion, cur.Daemon.ServerVersion))
	}
	redactionDiffers := old.Options.HostPathsRedacted != cur.Options.HostPathsRedacted

	oldBy, newBy := index(old.Volumes), index(cur.Volumes)
	for _, name := range sortedKeys(oldBy) {
		if _, ok := newBy[name]; !ok {
			c.Removed = append(c.Removed, brief(oldBy[name]))
		}
	}
	for _, name := range sortedKeys(newBy) {
		nv := newBy[name]
		ov, ok := oldBy[name]
		if !ok {
			c.Added = append(c.Added, brief(nv))
			continue
		}
		ch := diffVolume(ov, nv, redactionDiffers)
		if ch == nil {
			c.UnchangedCount++
		} else {
			c.Changed = append(c.Changed, *ch)
		}
	}
	for _, cat := range model.Categories {
		c.CategoryCounts = append(c.CategoryCounts, model.CategoryCount{
			Category: cat, Old: countCat(old.Volumes, cat), New: countCat(cur.Volumes, cat),
		})
	}
	return c
}

func info(r *model.Report) model.SnapshotInfo {
	return model.SnapshotInfo{
		GeneratedAt:       r.GeneratedAt,
		ServerVersion:     r.Daemon.ServerVersion,
		Volumes:           len(r.Volumes),
		SizesRequested:    r.Options.SizesRequested,
		HostPathsRedacted: r.Options.HostPathsRedacted,
	}
}

func index(vs []model.Volume) map[string]model.Volume {
	m := make(map[string]model.Volume, len(vs))
	for _, v := range vs {
		m[v.Name] = v
	}
	return m
}

func sortedKeys(m map[string]model.Volume) []string {
	k := make([]string, 0, len(m))
	for n := range m {
		k = append(k, n)
	}
	sort.Strings(k)
	return k
}

func countCat(vs []model.Volume, cat string) int {
	n := 0
	for _, v := range vs {
		if v.Category == cat {
			n++
		}
	}
	return n
}

func brief(v model.Volume) model.VolumeBrief {
	return model.VolumeBrief{Name: v.Name, Driver: v.Driver, Category: v.Category, References: len(v.References), Size: v.Size}
}

// SizeString renders a size for comparison output.
func SizeString(s model.Size) string {
	if s.Status == model.SizeAvailable && s.Bytes != nil {
		return strconv.FormatInt(*s.Bytes, 10) + " bytes"
	}
	return s.Status
}

func diffVolume(o, n model.Volume, redactionDiffers bool) *model.VolumeChange {
	ch := model.VolumeChange{
		Name:              n.Name,
		Fields:            []model.FieldChange{},
		ReferencesAdded:   []model.Reference{},
		ReferencesRemoved: []model.Reference{},
		ReferencesChanged: []model.RefChange{},
	}
	field := func(name, a, b string) {
		if a != b {
			ch.Fields = append(ch.Fields, model.FieldChange{Field: name, Old: a, New: b})
		}
	}
	field("category", o.Category, n.Category)
	field("driver", o.Driver, n.Driver)
	field("driverSupport", o.DriverSupport, n.DriverSupport)
	field("scope", o.Scope, n.Scope)
	field("createdAt", o.CreatedAt, n.CreatedAt)
	field("anonymous", strconv.FormatBool(o.Anonymous), strconv.FormatBool(n.Anonymous))
	field("composeProject", o.ComposeProject, n.ComposeProject)
	if !redactionDiffers {
		field("mountpoint", o.Mountpoint, n.Mountpoint)
		mapFields("label", o.Labels, n.Labels, field)
		mapFields("option", o.Options, n.Options, field)
	}
	if o.Size.Status != n.Size.Status {
		field("size", SizeString(o.Size), SizeString(n.Size))
	} else if o.Size.Status == model.SizeAvailable && o.Size.Bytes != nil && n.Size.Bytes != nil && *o.Size.Bytes != *n.Size.Bytes {
		field("size", SizeString(o.Size), SizeString(n.Size))
		d := *n.Size.Bytes - *o.Size.Bytes
		ch.SizeDeltaBytes = &d
	}

	type key struct{ name, dest, kind string }
	ok := func(r model.Reference) key { return key{r.ContainerName, r.Destination, r.Kind} }
	om, nm := map[key]model.Reference{}, map[key]model.Reference{}
	for _, r := range o.References {
		om[ok(r)] = r
	}
	for _, r := range n.References {
		nm[ok(r)] = r
	}
	for _, r := range o.References {
		if _, found := nm[ok(r)]; !found {
			ch.ReferencesRemoved = append(ch.ReferencesRemoved, r)
		}
	}
	for _, r := range n.References {
		or, found := om[ok(r)]
		if !found {
			ch.ReferencesAdded = append(ch.ReferencesAdded, r)
			continue
		}
		var fs []model.FieldChange
		add := func(name, a, b string) {
			if a != b {
				fs = append(fs, model.FieldChange{Field: name, Old: a, New: b})
			}
		}
		add("state", or.State, r.State)
		add("containerId", or.ContainerID, r.ContainerID)
		add("readWrite", strconv.FormatBool(or.ReadWrite), strconv.FormatBool(r.ReadWrite))
		if len(fs) > 0 {
			ch.ReferencesChanged = append(ch.ReferencesChanged, model.RefChange{
				ContainerName: r.ContainerName, Destination: r.Destination, Kind: r.Kind, Fields: fs,
			})
		}
	}
	if len(ch.Fields) == 0 && len(ch.ReferencesAdded) == 0 && len(ch.ReferencesRemoved) == 0 && len(ch.ReferencesChanged) == 0 {
		return nil
	}
	return &ch
}

func mapFields(prefix string, a, b map[string]string, field func(name, a, b string)) {
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	for _, k := range sorted {
		av, aok := a[k]
		bv, bok := b[k]
		if !aok {
			av = "(absent)"
		}
		if !bok {
			bv = "(absent)"
		}
		field(prefix+" "+k, av, bv)
	}
}
