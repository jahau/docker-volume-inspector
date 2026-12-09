package inspect

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/volume"

	"github.com/jahau/docker-volume-inspector/internal/dockerapi"
	"github.com/jahau/docker-volume-inspector/internal/model"
)

const (
	labelAnonymous      = "com.docker.volume.anonymous"
	labelComposeProject = "com.docker.compose.project"
	labelComposeService = "com.docker.compose.service"
	labelComposeVolume  = "com.docker.compose.volume"
)

var anonymousName = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Run is Collect followed by Build.
func Run(ctx context.Context, r dockerapi.Reader, opt Options) (*model.Report, error) {
	in, err := Collect(ctx, r, opt)
	if err != nil {
		return nil, err
	}
	return Build(in, opt), nil
}

// FormatTime formats a report timestamp.
func FormatTime(t time.Time) string {
	return t.UTC().Truncate(time.Second).Format(time.RFC3339)
}

type volState struct {
	v       volume.Volume
	refs    []model.Reference
	dirs    []string // normalized host directories that hold this volume's data
	listed  bool
	running int
}

// Build turns API responses into a report. It is deterministic: the same
// input and options always produce the same report, independent of the order
// in which the daemon returned objects.
func Build(in *Input, opt Options) *model.Report {
	rep := &model.Report{
		Schema:        model.ReportSchema,
		SchemaVersion: model.SchemaVersion,
		GeneratedAt:   FormatTime(opt.GeneratedAt),
		Tool:          model.Tool{Name: "docker-volume-inspector", Version: opt.ToolVersion},
		Daemon: model.Daemon{
			ServerVersion: in.Version.ServerVersion,
			APIVersion:    in.Version.APIVersion,
			OS:            in.Version.OS,
			Arch:          in.Version.Arch,
			Endpoint:      opt.Endpoint,
		},
		Options: model.Options{SizesRequested: opt.Sizes, HostPathsRedacted: !opt.ShowHostPaths},
		Notice:  model.Notice,
	}
	warnings := append([]string(nil), in.Warnings...)
	for _, w := range in.VolumeWarnings {
		warnings = append(warnings, "daemon: "+w)
	}

	vols := map[string]*volState{}
	var names []string
	for _, v := range in.Volumes {
		if v.Name == "" {
			continue
		}
		if _, dup := vols[v.Name]; dup {
			continue
		}
		st := &volState{v: v, listed: true}
		if mp := normPath(v.Mountpoint); mp != "" {
			st.dirs = append(st.dirs, mp)
			if parent, base := splitPath(mp); base == "_data" && parent != "" {
				st.dirs = append(st.dirs, parent)
			}
		}
		vols[v.Name] = st
		names = append(names, v.Name)
	}
	sort.Strings(names)

	containers := append([]container.Summary(nil), in.Containers...)
	sort.Slice(containers, func(i, j int) bool {
		ni, nj := containerName(containers[i]), containerName(containers[j])
		if ni != nj {
			return ni < nj
		}
		return containers[i].ID < containers[j].ID
	})

	for _, c := range containers {
		name := containerName(c)
		state := string(c.State)
		running := isRunning(state)
		project, service := c.Labels[labelComposeProject], c.Labels[labelComposeService]
		mc := model.Container{
			ID: shortID(c.ID), Name: name, Image: c.Image, State: state,
			ComposeProject: project, ComposeService: service,
		}
		relevant := false
		for _, m := range c.Mounts {
			mt := string(m.Type)
			if mt == "" && m.Name != "" {
				mt = "volume" // very old API versions omit Type
			}
			mm := model.Mount{Type: mt, Destination: m.Destination, ReadWrite: m.RW}
			ref := model.Reference{
				ContainerID: shortID(c.ID), ContainerName: name, State: state, Running: running,
				Destination: m.Destination, ReadWrite: m.RW,
				ComposeProject: project, ComposeService: service,
			}
			switch mt {
			case "volume":
				mm.Volume = m.Name
				relevant = true
				st, ok := vols[m.Name]
				if !ok {
					warnings = append(warnings, fmt.Sprintf("container %s mounts volume %q, which is not in the daemon's volume list (it may have been created or removed during the scan)", name, m.Name))
					break
				}
				ref.Kind = model.RefVolumeMount
				st.refs = append(st.refs, ref)
			case "bind":
				src := normPath(m.Source)
				mm.Source = m.Source
				if !opt.ShowHostPaths {
					mm.Source = model.Redacted
				}
				var inside []string
				covered := 0
				for _, n := range names {
					st := vols[n]
					switch pathRelation(src, st.dirs) {
					case relInside:
						inside = append(inside, n)
					case relAncestor:
						covered++
					}
				}
				for _, n := range inside {
					r := ref
					r.Kind = model.RefBindIntoVolume
					vols[n].refs = append(vols[n].refs, r)
				}
				if len(inside) == 1 {
					mm.Volume = inside[0]
				}
				if len(inside) > 0 {
					relevant = true
				}
				if covered > 0 {
					warnings = append(warnings, fmt.Sprintf("container %s bind-mounts a host directory at %s that contains the data directories of %d volume(s) (for example a backup container); this access is not counted as a reference", name, m.Destination, covered))
				}
			default:
				// tmpfs, npipe, image, cluster: no host path recorded
				mm.Source = ""
			}
			mc.Mounts = append(mc.Mounts, mm)
		}
		if relevant {
			sort.SliceStable(mc.Mounts, func(i, j int) bool {
				a, b := mc.Mounts[i], mc.Mounts[j]
				if a.Destination != b.Destination {
					return a.Destination < b.Destination
				}
				return a.Type < b.Type
			})
			rep.Containers = append(rep.Containers, mc)
		}
	}

	du := map[string]volume.Volume{}
	for _, v := range in.DiskUsage {
		du[v.Name] = v
	}

	sum := model.Summary{
		Volumes:             len(names),
		ContainersInspected: len(in.Containers),
		ContainersWithMount: len(rep.Containers),
		ByCategory:          map[string]int{},
		ByDriverSupport:     map[string]int{},
	}
	for _, c := range model.Categories {
		sum.ByCategory[c] = 0
	}
	for _, d := range []string{model.DriverSupported, model.DriverUnsupported, model.DriverUnknown} {
		sum.ByDriverSupport[d] = 0
	}

	for _, n := range names {
		st := vols[n]
		mv := buildVolume(st, in, du, opt, &warnings)
		sum.ByCategory[mv.Category]++
		sum.ByDriverSupport[mv.DriverSupport]++
		switch mv.Size.Status {
		case model.SizeAvailable:
			sum.SizesAvailable++
			sum.KnownSizeBytes += *mv.Size.Bytes
		case model.SizeUnavailable:
			sum.SizesUnavailable++
		}
		rep.Volumes = append(rep.Volumes, mv)
	}
	rep.Summary = sum
	if rep.Volumes == nil {
		rep.Volumes = []model.Volume{}
	}
	if rep.Containers == nil {
		rep.Containers = []model.Container{}
	}
	rep.Warnings = dedupeSorted(warnings)
	return rep
}

func buildVolume(st *volState, in *Input, du map[string]volume.Volume, opt Options, warnings *[]string) model.Volume {
	v := st.v
	mv := model.Volume{
		Name:       v.Name,
		Driver:     v.Driver,
		Scope:      v.Scope,
		CreatedAt:  v.CreatedAt,
		Mountpoint: v.Mountpoint,
		Labels:     redactLabels(v.Labels, opt.ShowHostPaths),
		Options:    redactOptions(v.Options, opt.ShowHostPaths),
	}
	if !opt.ShowHostPaths && mv.Mountpoint != "" {
		mv.Mountpoint = model.Redacted
	}
	switch v.Driver {
	case "local":
		mv.DriverSupport = model.DriverSupported
	case "":
		mv.DriverSupport = model.DriverUnknown
	default:
		mv.DriverSupport = model.DriverUnsupported
	}
	if _, ok := v.Labels[labelAnonymous]; ok {
		mv.Anonymous, mv.AnonymousEvidence = true, "label "+labelAnonymous
	} else if anonymousName.MatchString(v.Name) {
		mv.Anonymous, mv.AnonymousEvidence = true, "64-hex-digit generated name"
	}
	mv.ComposeProject = v.Labels[labelComposeProject]

	refs := st.refs
	sort.Slice(refs, func(i, j int) bool {
		a, b := refs[i], refs[j]
		if a.ContainerName != b.ContainerName {
			return a.ContainerName < b.ContainerName
		}
		if a.ContainerID != b.ContainerID {
			return a.ContainerID < b.ContainerID
		}
		if a.Destination != b.Destination {
			return a.Destination < b.Destination
		}
		return a.Kind < b.Kind
	})
	if refs == nil {
		refs = []model.Reference{}
	}
	mv.References = refs

	var running, stopped, volMounts, bindRefs int
	runningNames, stoppedNames, bindNames := []string{}, []string{}, []string{}
	for _, r := range refs {
		if r.Kind == model.RefVolumeMount {
			volMounts++
		} else {
			bindRefs++
			bindNames = appendUnique(bindNames, r.ContainerName)
		}
		if r.Running {
			running++
			runningNames = appendUnique(runningNames, r.ContainerName)
		} else {
			stopped++
			stoppedNames = appendUnique(stoppedNames, r.ContainerName)
		}
	}
	dangling, checked := false, in.Dangling != nil
	if checked {
		dangling = in.Dangling[v.Name]
	}
	cluster := v.Scope == "global" || v.ClusterVolume != nil

	switch {
	case cluster:
		mv.Category = model.CategoryUnknown
		mv.CategoryReason = "cluster-scoped volume: containers on other nodes are not visible to this daemon"
	case len(runningNames) > 0:
		mv.Category = model.CategoryInUse
		mv.CategoryReason = fmt.Sprintf("mounted by %d running container(s): %s", len(runningNames), strings.Join(runningNames, ", "))
	case len(stoppedNames) > 0:
		mv.Category = model.CategoryStoppedOnly
		mv.CategoryReason = fmt.Sprintf("mounted only by %d stopped container(s): %s; Docker still treats the volume as in use", len(stoppedNames), strings.Join(stoppedNames, ", "))
	case checked && !dangling:
		mv.Category = model.CategoryUnknown
		mv.CategoryReason = "no container on this daemon mounts this volume, but the daemon does not report it as dangling (it may be in use by a container being created or removed, a plugin or a Swarm task)"
	default:
		if mv.Anonymous {
			mv.Category = model.CategoryAnonymousUnreferenced
		} else {
			mv.Category = model.CategoryUnreferenced
		}
		mv.CategoryReason = "no container on this daemon mounts this volume"
		if checked {
			mv.CategoryReason += "; the daemon also reports it as dangling"
		} else {
			mv.CategoryReason += " (not cross-checked with the daemon's dangling filter)"
		}
	}
	if checked && dangling && volMounts > 0 {
		*warnings = append(*warnings, fmt.Sprintf("volume %s: the daemon reports it as dangling although %d container mount(s) reference it (state changed during the scan?)", v.Name, volMounts))
	}
	if bindRefs > 0 && volMounts == 0 && !cluster {
		mv.CategoryReason += "; Docker does not count bind mounts of the volume directory, so it may consider this volume unused"
	}

	mv.Size = sizeFor(v, opt, du, in.DiskUsageError)
	mv.HumanReview = humanReview(mv, runningNames, stoppedNames, bindNames)
	return mv
}

func sizeFor(v volume.Volume, opt Options, du map[string]volume.Volume, duErr string) model.Size {
	if !opt.Sizes {
		return model.Size{Status: model.SizeNotRequested, Reason: "sizes were not requested (use --sizes)"}
	}
	un := func(reason string) model.Size { return model.Size{Status: model.SizeUnavailable, Reason: reason} }
	switch {
	case v.Driver == "":
		return un("unknown volume driver: the daemon reports sizes only for the local driver")
	case v.Driver != "local":
		return un(fmt.Sprintf("driver %q is not supported: the daemon reports sizes only for the local driver", v.Driver))
	case mountOptionType(v.Options) != "":
		return un(fmt.Sprintf("local volume with mount options (type=%s): the daemon measures only the local mount point, not the backing storage", mountOptionType(v.Options)))
	case duErr != "":
		return un(duErr)
	}
	d, ok := du[v.Name]
	switch {
	case !ok:
		return un("not included in the daemon's disk-usage response (created or removed during the scan?)")
	case d.UsageData == nil:
		return un("the daemon returned no usage data for this volume")
	case d.UsageData.Size < 0:
		return un("the daemon did not compute a size (reported -1)")
	}
	b := d.UsageData.Size
	return model.Size{Status: model.SizeAvailable, Bytes: &b}
}

func mountOptionType(o map[string]string) string {
	if t := o["type"]; t != "" {
		return t
	}
	if o["device"] != "" || o["o"] != "" {
		return "unspecified"
	}
	return ""
}

func humanReview(v model.Volume, running, stopped, binds []string) []string {
	var out []string
	switch v.Category {
	case model.CategoryInUse:
		out = append(out, "In use by running container(s) "+strings.Join(running, ", ")+"; Docker refuses to remove a volume that a container uses.")
	case model.CategoryStoppedOnly:
		out = append(out, "Mounted by stopped container(s) "+strings.Join(stopped, ", ")+"; they need it if started again, and Docker refuses to remove the volume while they exist.")
	case model.CategoryUnknown:
		out = append(out, "Reference state is uncertain: "+v.CategoryReason+".")
	}
	if len(binds) > 0 {
		out = append(out, "Container(s) "+strings.Join(binds, ", ")+" bind-mount this volume's directory. Docker does not count that as a reference, so `docker volume prune` could remove this volume while they use its data.")
	}
	if v.ComposeProject != "" {
		cv := ""
		if n := v.Labels[labelComposeVolume]; n != "" {
			cv = fmt.Sprintf(" (volume %q)", n)
		}
		out = append(out, fmt.Sprintf("Belongs to Compose project %q%s. `docker compose up` for that project reuses it, and `docker compose down` keeps it on purpose; check the project before removing it.", v.ComposeProject, cv))
	}
	if v.Anonymous {
		out = append(out, "Anonymous volume ("+v.AnonymousEvidence+"), usually created by an image VOLUME instruction or `-v /path`. It can still hold data, for example a database directory.")
	}
	switch v.DriverSupport {
	case model.DriverUnsupported:
		out = append(out, fmt.Sprintf("Driver %q may keep data on remote or shared storage; removing the volume can delete data that other hosts use.", v.Driver))
	case model.DriverUnknown:
		out = append(out, "The daemon reported no driver; where the data lives is unknown.")
	}
	if t := mountOptionType(v.Options); t != "" && v.Driver == "local" {
		out = append(out, fmt.Sprintf("Local volume with mount options (type=%s): the data lives on the mounted device or share, not under Docker's data directory.", t))
	}
	out = append(out,
		"Use outside this daemon's containers (host processes, backup jobs, other tools reading the volume directory) is invisible to Docker and to this tool.",
		"Whether the data is still needed or backed up cannot be known from Docker metadata; this tool never reads volume contents.",
	)
	return out
}

func containerName(c container.Summary) string {
	for _, n := range c.Names {
		n = strings.TrimPrefix(n, "/")
		if n != "" && !strings.Contains(n, "/") {
			return n
		}
	}
	if len(c.Names) > 0 {
		return strings.TrimPrefix(c.Names[0], "/")
	}
	return shortID(c.ID)
}

func isRunning(state string) bool {
	switch state {
	case "running", "paused", "restarting":
		return true
	}
	return false
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func appendUnique(s []string, v string) []string {
	for _, x := range s {
		if x == v {
			return s
		}
	}
	return append(s, v)
}

func dedupeSorted(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}
