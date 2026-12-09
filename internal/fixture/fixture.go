// Package fixture is test support: it serves recorded Docker Engine API
// responses from a directory, either as a dockerapi.Reader (Reader) or as a
// mock Engine API HTTP server for the real client (Handler).
//
// A fixture directory contains version.json (GET /version), volumes.json
// (GET /volumes), dangling.json (GET /volumes with the dangling filter),
// containers.json (GET /containers/json) and df.json (GET /system/df, API
// 1.52+ format). Missing files make the corresponding call fail.
//
// It is imported only by tests.
package fixture

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/system"
	"github.com/moby/moby/api/types/volume"

	"github.com/jahau/docker-volume-inspector/internal/dockerapi"
)

// Reader implements dockerapi.Reader from files.
type Reader struct {
	Dir string
	// Errors forces a method to fail: keys are "ping", "version", "volumes",
	// "dangling", "containers", "df".
	Errors map[string]error
}

var _ dockerapi.Reader = (*Reader)(nil)

func (r *Reader) load(name string, v any) error {
	if err := r.Errors[strings.TrimSuffix(name, ".json")]; err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(r.Dir, name))
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// Ping implements dockerapi.Reader.
func (r *Reader) Ping(context.Context) (dockerapi.PingInfo, error) {
	if err := r.Errors["ping"]; err != nil {
		return dockerapi.PingInfo{}, err
	}
	var v system.VersionResponse
	if err := r.load("version.json", &v); err != nil {
		return dockerapi.PingInfo{}, err
	}
	return dockerapi.PingInfo{APIVersion: v.APIVersion, OSType: v.Os}, nil
}

// Version implements dockerapi.Reader.
func (r *Reader) Version(context.Context) (dockerapi.VersionInfo, error) {
	var v system.VersionResponse
	if err := r.load("version.json", &v); err != nil {
		return dockerapi.VersionInfo{}, err
	}
	return dockerapi.VersionInfo{ServerVersion: v.Version, APIVersion: v.APIVersion, OS: v.Os, Arch: v.Arch}, nil
}

// ListVolumes implements dockerapi.Reader.
func (r *Reader) ListVolumes(_ context.Context, dangling bool) (dockerapi.VolumeList, error) {
	name := "volumes.json"
	if dangling {
		name = "dangling.json"
	}
	var l volume.ListResponse
	if err := r.load(name, &l); err != nil {
		return dockerapi.VolumeList{}, err
	}
	return dockerapi.VolumeList{Volumes: l.Volumes, Warnings: l.Warnings}, nil
}

// ListContainers implements dockerapi.Reader.
func (r *Reader) ListContainers(context.Context) ([]container.Summary, error) {
	var c []container.Summary
	err := r.load("containers.json", &c)
	return c, err
}

// VolumeDiskUsage implements dockerapi.Reader.
func (r *Reader) VolumeDiskUsage(context.Context) ([]volume.Volume, error) {
	var du system.DiskUsage
	if err := r.load("df.json", &du); err != nil {
		return nil, err
	}
	if du.VolumeUsage == nil {
		return nil, nil
	}
	return du.VolumeUsage.Items, nil
}

// Request is one request received by the mock server.
type Request struct {
	Method, Path, Query string
}

// Server is a mock Docker Engine API backed by a fixture directory.
type Server struct {
	Dir string
	// APIVersion is sent in the Api-Version header of /_ping (default: the
	// ApiVersion in version.json).
	APIVersion string
	// Status forces an HTTP status for a path suffix, e.g. "/system/df": 403.
	Status map[string]int
	// Raw overrides a path suffix's response body.
	Raw map[string]string

	mu       sync.Mutex
	requests []Request
}

// Requests returns the requests received so far.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

var versioned = regexp.MustCompile(`^/v[0-9]+\.[0-9]+`)

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests = append(s.requests, Request{r.Method, r.URL.Path, r.URL.RawQuery})
	s.mu.Unlock()

	p := versioned.ReplaceAllString(r.URL.Path, "")
	if code := s.Status[p]; code != 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		fmt.Fprintf(w, `{"message":"mock status %d for %s"}`, code, p)
		return
	}
	if p == "/_ping" {
		v := s.APIVersion
		if v == "" {
			var vr system.VersionResponse
			if data, err := os.ReadFile(filepath.Join(s.Dir, "version.json")); err == nil {
				_ = json.Unmarshal(data, &vr)
			}
			v = vr.APIVersion
		}
		w.Header().Set("Api-Version", v)
		w.Header().Set("Ostype", "linux")
		_, _ = w.Write([]byte("OK"))
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, `{"message":"mock: only GET is implemented"}`, http.StatusMethodNotAllowed)
		return
	}
	if raw, ok := s.Raw[p]; ok {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(raw))
		return
	}
	var file string
	switch p {
	case "/version":
		file = "version.json"
	case "/volumes":
		file = "volumes.json"
		if strings.Contains(r.URL.Query().Get("filters"), "dangling") {
			file = "dangling.json"
		}
	case "/containers/json":
		file = "containers.json"
	case "/system/df":
		file = "df.json"
	default:
		http.Error(w, `{"message":"page not found"}`, http.StatusNotFound)
		return
	}
	data, err := os.ReadFile(filepath.Join(s.Dir, file))
	if err != nil {
		http.Error(w, `{"message":"fixture missing"}`, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}
