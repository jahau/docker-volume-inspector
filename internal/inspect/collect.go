// Package inspect gathers volume and container information through a
// dockerapi.Reader and turns it into a model.Report.
//
// Collect performs the (read-only) API calls; Build is a pure function of the
// API responses, which keeps classification testable with fixtures.
package inspect

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/volume"

	"github.com/jahau/docker-volume-inspector/internal/dockerapi"
)

// Options controls collection and report building.
type Options struct {
	// Sizes requests per-volume sizes from GET /system/df. Off by default
	// because the daemon walks every local volume directory to compute them.
	Sizes bool
	// SizeTimeout bounds the disk-usage request (0 = no extra bound).
	SizeTimeout time.Duration
	// Timeout bounds all other requests together (0 = no extra bound).
	Timeout time.Duration
	// ShowHostPaths disables redaction of host paths and mount option values.
	ShowHostPaths bool
	// GeneratedAt is written to the report as-is (UTC, RFC 3339).
	GeneratedAt time.Time
	// ToolVersion is recorded in the report.
	ToolVersion string
	// Endpoint is the connection scheme recorded in the report.
	Endpoint string
}

// Input is everything Build needs: the raw API responses.
type Input struct {
	Ping           dockerapi.PingInfo
	Version        dockerapi.VersionInfo
	Volumes        []volume.Volume
	VolumeWarnings []string
	// Dangling holds the names the daemon reports as dangling; nil when the
	// cross-check could not be made.
	Dangling   map[string]bool
	Containers []container.Summary
	// DiskUsage holds /system/df volume items when sizes were requested and
	// the query succeeded.
	DiskUsage []volume.Volume
	// DiskUsageError explains why sizes are missing when the query failed.
	DiskUsageError string
	Warnings       []string
}

// Collect queries the daemon through r and builds a report. Errors from the
// required calls are returned (wrapped by dockerapi.Explain); a failed size
// or cross-check query only adds warnings.
func Collect(parent context.Context, r dockerapi.Reader, opt Options) (*Input, error) {
	ctx := parent
	if opt.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(parent, opt.Timeout)
		defer cancel()
	}
	in := &Input{}
	var err error
	if in.Ping, err = r.Ping(ctx); err != nil {
		return nil, dockerapi.Explain(err)
	}
	if in.Version, err = r.Version(ctx); err != nil {
		return nil, dockerapi.Explain(err)
	}
	vl, err := r.ListVolumes(ctx, false)
	if err != nil {
		return nil, dockerapi.Explain(err)
	}
	in.Volumes, in.VolumeWarnings = vl.Volumes, vl.Warnings
	if in.Containers, err = r.ListContainers(ctx); err != nil {
		return nil, dockerapi.Explain(err)
	}
	if dl, err := r.ListVolumes(ctx, true); err != nil {
		in.Warnings = append(in.Warnings, "could not cross-check references with the daemon's dangling-volume filter: "+firstLine(dockerapi.Explain(err).Err.Error()))
	} else {
		in.Dangling = map[string]bool{}
		for _, v := range dl.Volumes {
			in.Dangling[v.Name] = true
		}
	}
	if opt.Sizes {
		// The size query has its own limit, independent of opt.Timeout.
		sctx := parent
		if opt.SizeTimeout > 0 {
			var cancel context.CancelFunc
			sctx, cancel = context.WithTimeout(parent, opt.SizeTimeout)
			defer cancel()
		}
		du, err := r.VolumeDiskUsage(sctx)
		if err != nil {
			f := dockerapi.Explain(err)
			reason := "disk-usage query failed: " + firstLine(f.Err.Error())
			switch f.Kind {
			case dockerapi.KindTimeout:
				reason = fmt.Sprintf("disk-usage query timed out after %s (raise --size-timeout)", opt.SizeTimeout)
			case dockerapi.KindForbidden:
				reason = "disk-usage query was refused by the daemon or an API proxy (403)"
			}
			in.DiskUsageError = reason
			in.Warnings = append(in.Warnings, "sizes unavailable: "+reason)
		} else {
			in.DiskUsage = du
		}
	}
	return in, nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
