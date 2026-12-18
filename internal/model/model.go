// Package model defines the versioned JSON documents written by
// docker-volume-inspector: the volume report (also used as a snapshot) and the
// comparison of two snapshots.
//
// Field names and enum values are part of the public schema. Changing or
// removing one requires a new SchemaVersion; adding an optional field does not.
package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

const (
	// ReportSchema identifies a volume report / snapshot document.
	ReportSchema = "docker-volume-inspector/report"
	// ComparisonSchema identifies a snapshot comparison document.
	ComparisonSchema = "docker-volume-inspector/comparison"
	// SchemaVersion is the current version of both documents.
	SchemaVersion = 1

	// Redacted replaces host paths and sensitive option values.
	Redacted = "<redacted>"
)

// Notice is included in every report. The tool never decides that a volume can
// be deleted.
const Notice = "This report never marks a volume as safe to delete. \"unreferenced\" only " +
	"means that no container on this daemon references the volume. Before removing a volume, " +
	"verify the checks listed under humanReview (backups, Compose projects, use outside Docker)."

// Usage categories. A volume has exactly one.
const (
	// CategoryInUse: referenced by at least one running, paused or restarting container.
	CategoryInUse = "in-use"
	// CategoryStoppedOnly: referenced only by containers that are not running
	// (created, exited, dead, removing). Docker still treats the volume as in use.
	CategoryStoppedOnly = "stopped-only"
	// CategoryUnreferenced: a named volume that no container references.
	CategoryUnreferenced = "unreferenced"
	// CategoryAnonymousUnreferenced: an anonymous volume that no container references.
	CategoryAnonymousUnreferenced = "anonymous-unreferenced"
	// CategoryUnknown: references cannot be determined reliably (see CategoryReason).
	CategoryUnknown = "unknown"
)

// Categories lists all categories in report order.
var Categories = []string{
	CategoryInUse,
	CategoryStoppedOnly,
	CategoryUnreferenced,
	CategoryAnonymousUnreferenced,
	CategoryUnknown,
}

// CategoryTitle returns a short human description of a category.
func CategoryTitle(c string) string {
	switch c {
	case CategoryInUse:
		return "in use (running container)"
	case CategoryStoppedOnly:
		return "referenced only by stopped containers"
	case CategoryUnreferenced:
		return "unreferenced (named)"
	case CategoryAnonymousUnreferenced:
		return "unreferenced (anonymous)"
	case CategoryUnknown:
		return "reference state unknown"
	}
	return c
}

// Driver support states.
const (
	DriverSupported   = "supported"   // the "local" driver
	DriverUnsupported = "unsupported" // any other driver: sizes and data location are not known
	DriverUnknown     = "unknown"     // the daemon reported no driver name
)

// Size states.
const (
	SizeAvailable    = "available"
	SizeUnavailable  = "unavailable"
	SizeNotRequested = "not-requested"
)

// Reference kinds.
const (
	// RefVolumeMount: the container mounts the volume by name (Docker counts this).
	RefVolumeMount = "volume-mount"
	// RefBindIntoVolume: the container bind-mounts the volume's directory on the
	// host. Docker does not count this as a reference, so "docker volume prune"
	// would still remove the volume.
	RefBindIntoVolume = "bind-into-volume-dir"
)

// Report is a full inspection of one daemon. It doubles as a snapshot for
// "compare".
type Report struct {
	Schema        string      `json:"schema"`
	SchemaVersion int         `json:"schemaVersion"`
	GeneratedAt   string      `json:"generatedAt"`
	Tool          Tool        `json:"tool"`
	Daemon        Daemon      `json:"daemon"`
	Options       Options     `json:"options"`
	Summary       Summary     `json:"summary"`
	Volumes       []Volume    `json:"volumes"`
	Containers    []Container `json:"containers"`
	Warnings      []string    `json:"warnings"`
	Notice        string      `json:"notice"`
	// BackupCoverage is set only when a backup manifest was given
	// (--backup-manifest); reports without one are unchanged.
	BackupCoverage *BackupCoverage `json:"backupCoverage,omitempty"`
}

// BackupManifestSchema identifies a user-supplied backup manifest.
const BackupManifestSchema = "docker-volume-inspector/backup-manifest"

// Backup coverage classes. They describe what a manifest declares, never
// whether a backup exists or can be restored.
const (
	// CoverageDeclared: exactly one manifest entry, status absent or "ok",
	// with a backup time within the maximum age.
	CoverageDeclared = "declared"
	// CoverageStale: the entry's backup time is older than the maximum age.
	CoverageStale = "stale"
	// CoverageMissing: no manifest entry names the volume.
	CoverageMissing = "missing"
	// CoverageUnknown: the manifest does not allow a clear answer (several
	// entries, no backup time, a time after the report, or a status other
	// than "ok"); see Reason.
	CoverageUnknown = "unknown"
)

// CoverageClasses lists the coverage classes in report order.
var CoverageClasses = []string{CoverageDeclared, CoverageStale, CoverageMissing, CoverageUnknown}

// BackupNotice is included with every coverage result.
const BackupNotice = "Backup coverage is declared by a user-supplied manifest. A manifest entry " +
	"does not prove that a backup exists, is complete or can be restored; only a restore test shows that. " +
	"This tool never reads backups or volume contents."

// BackupCoverage compares the report's volumes with a backup manifest.
type BackupCoverage struct {
	ManifestSchemaVersion int `json:"manifestSchemaVersion"`
	ManifestEntries       int `json:"manifestEntries"`
	// ReferenceTime is the time ages are measured from: the report's
	// generatedAt, so results are reproducible.
	ReferenceTime    string           `json:"referenceTime"`
	MaxAgeSeconds    int64            `json:"maxAgeSeconds"`
	Summary          map[string]int   `json:"summary"`
	Volumes          []VolumeCoverage `json:"volumes"`
	UnmatchedEntries []ManifestEntry  `json:"unmatchedEntries"`
	Notice           string           `json:"notice"`
}

// VolumeCoverage is the coverage class of one volume.
type VolumeCoverage struct {
	Name     string `json:"name"`
	Coverage string `json:"coverage"`
	Reason   string `json:"reason"`
	// ManifestEntries is the number of manifest entries naming the volume.
	ManifestEntries int    `json:"manifestEntries"`
	LastBackupAt    string `json:"lastBackupAt,omitempty"`
	// AgeSeconds is set when the volume has exactly one entry with a backup
	// time not after the reference time.
	AgeSeconds *int64 `json:"ageSeconds,omitempty"`
	Status     string `json:"status,omitempty"`
}

// ManifestEntry is one entry of a backup manifest.
type ManifestEntry struct {
	Volume       string `json:"volume"`
	LastBackupAt string `json:"lastBackupAt,omitempty"`
	Status       string `json:"status,omitempty"`
}

// Tool identifies the program that wrote a document.
type Tool struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Daemon describes the inspected Docker daemon.
type Daemon struct {
	ServerVersion string `json:"serverVersion"`
	APIVersion    string `json:"apiVersion"`
	OS            string `json:"os"`
	Arch          string `json:"arch"`
	// Endpoint is the connection scheme only (unix, npipe, tcp); the address
	// itself is not recorded.
	Endpoint string `json:"endpoint"`
}

// Options records how the report was produced.
type Options struct {
	SizesRequested    bool `json:"sizesRequested"`
	HostPathsRedacted bool `json:"hostPathsRedacted"`
}

// Summary holds counts over all volumes.
type Summary struct {
	Volumes             int            `json:"volumes"`
	ContainersInspected int            `json:"containersInspected"`
	ContainersWithMount int            `json:"containersWithVolumeMounts"`
	ByCategory          map[string]int `json:"byCategory"`
	ByDriverSupport     map[string]int `json:"byDriverSupport"`
	SizesAvailable      int            `json:"sizesAvailable"`
	SizesUnavailable    int            `json:"sizesUnavailable"`
	// KnownSizeBytes is the sum of available sizes only. Unavailable sizes are
	// never counted as zero; see SizesUnavailable.
	KnownSizeBytes int64 `json:"knownSizeBytes"`
}

// Volume is one Docker volume.
type Volume struct {
	Name              string            `json:"name"`
	Driver            string            `json:"driver"`
	DriverSupport     string            `json:"driverSupport"`
	Scope             string            `json:"scope"`
	CreatedAt         string            `json:"createdAt,omitempty"`
	Mountpoint        string            `json:"mountpoint"`
	Labels            map[string]string `json:"labels"`
	Options           map[string]string `json:"options"`
	Anonymous         bool              `json:"anonymous"`
	AnonymousEvidence string            `json:"anonymousEvidence,omitempty"`
	ComposeProject    string            `json:"composeProject,omitempty"`
	Category          string            `json:"category"`
	CategoryReason    string            `json:"categoryReason"`
	References        []Reference       `json:"references"`
	Size              Size              `json:"size"`
	HumanReview       []string          `json:"humanReview"`
}

// Reference links a container to a volume.
type Reference struct {
	ContainerID    string `json:"containerId"`
	ContainerName  string `json:"containerName"`
	State          string `json:"state"`
	Running        bool   `json:"running"`
	Kind           string `json:"kind"`
	Destination    string `json:"destination"`
	ReadWrite      bool   `json:"readWrite"`
	ComposeProject string `json:"composeProject,omitempty"`
	ComposeService string `json:"composeService,omitempty"`
}

// Size is a volume size with its availability. Bytes is only set when Status
// is "available".
type Size struct {
	Status string `json:"status"`
	Bytes  *int64 `json:"bytes,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// Container is a container that mounts at least one volume (or bind-mounts a
// volume directory).
type Container struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Image          string  `json:"image"`
	State          string  `json:"state"`
	ComposeProject string  `json:"composeProject,omitempty"`
	ComposeService string  `json:"composeService,omitempty"`
	Mounts         []Mount `json:"mounts"`
}

// Mount is one mount of a container.
type Mount struct {
	Type        string `json:"type"`
	Volume      string `json:"volume,omitempty"`
	Source      string `json:"source,omitempty"`
	Destination string `json:"destination"`
	ReadWrite   bool   `json:"readWrite"`
}

// Comparison is the difference between two snapshots.
type Comparison struct {
	Schema         string          `json:"schema"`
	SchemaVersion  int             `json:"schemaVersion"`
	Tool           Tool            `json:"tool"`
	Old            SnapshotInfo    `json:"old"`
	New            SnapshotInfo    `json:"new"`
	Added          []VolumeBrief   `json:"added"`
	Removed        []VolumeBrief   `json:"removed"`
	Changed        []VolumeChange  `json:"changed"`
	UnchangedCount int             `json:"unchangedCount"`
	CategoryCounts []CategoryCount `json:"categoryCounts"`
	Warnings       []string        `json:"warnings"`
}

// SnapshotInfo identifies one side of a comparison.
type SnapshotInfo struct {
	GeneratedAt       string `json:"generatedAt"`
	ServerVersion     string `json:"serverVersion"`
	Volumes           int    `json:"volumes"`
	SizesRequested    bool   `json:"sizesRequested"`
	HostPathsRedacted bool   `json:"hostPathsRedacted"`
}

// VolumeBrief is a short description of an added or removed volume.
type VolumeBrief struct {
	Name       string `json:"name"`
	Driver     string `json:"driver"`
	Category   string `json:"category"`
	References int    `json:"references"`
	Size       Size   `json:"size"`
}

// VolumeChange lists what changed for a volume present in both snapshots.
type VolumeChange struct {
	Name              string        `json:"name"`
	Fields            []FieldChange `json:"fields"`
	ReferencesAdded   []Reference   `json:"referencesAdded"`
	ReferencesRemoved []Reference   `json:"referencesRemoved"`
	ReferencesChanged []RefChange   `json:"referencesChanged"`
	SizeDeltaBytes    *int64        `json:"sizeDeltaBytes,omitempty"`
}

// FieldChange is a changed scalar field.
type FieldChange struct {
	Field string `json:"field"`
	Old   string `json:"old"`
	New   string `json:"new"`
}

// RefChange is a reference present in both snapshots whose container state,
// ID or access mode changed (for example a recreated Compose container).
type RefChange struct {
	ContainerName string        `json:"containerName"`
	Destination   string        `json:"destination"`
	Kind          string        `json:"kind"`
	Fields        []FieldChange `json:"fields"`
}

// CategoryCount compares the number of volumes per category.
type CategoryCount struct {
	Category string `json:"category"`
	Old      int    `json:"old"`
	New      int    `json:"new"`
}

// DecodeReport reads and validates a report written by this tool.
func DecodeReport(r io.Reader) (*Report, error) {
	data, err := io.ReadAll(io.LimitReader(r, 256<<20))
	if err != nil {
		return nil, err
	}
	var head struct {
		Schema        string `json:"schema"`
		SchemaVersion int    `json:"schemaVersion"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return nil, fmt.Errorf("not a JSON report: %w", err)
	}
	if head.Schema != ReportSchema {
		if head.Schema == "" {
			return nil, errors.New("not a docker-volume-inspector report (missing \"schema\")")
		}
		return nil, fmt.Errorf("unexpected schema %q (want %q)", head.Schema, ReportSchema)
	}
	if head.SchemaVersion != SchemaVersion {
		return nil, fmt.Errorf("unsupported schemaVersion %d (this build reads version %d)", head.SchemaVersion, SchemaVersion)
	}
	var rep Report
	if err := json.Unmarshal(data, &rep); err != nil {
		return nil, fmt.Errorf("invalid report: %w", err)
	}
	for i, v := range rep.Volumes {
		if v.Name == "" {
			return nil, fmt.Errorf("invalid report: volume %d has no name", i)
		}
	}
	return &rep, nil
}

// EncodeJSON writes v as indented JSON followed by a newline. Map keys are
// sorted by encoding/json, so output is deterministic.
func EncodeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}
