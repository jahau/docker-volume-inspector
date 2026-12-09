// Package dockerapi is the only package that talks to the Docker Engine API.
//
// It exposes a narrow, read-only Reader interface. The underlying
// github.com/moby/moby/client value is unexported, so other packages cannot
// reach mutating methods such as VolumeRemove or ContainerCreate. As a second,
// independent layer, every HTTP request the client is about to send passes
// through Guard, which rejects anything that is not a GET (or HEAD for
// /_ping) to one of the allowlisted endpoints. A blocked request never leaves
// the process.
package dockerapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/volume"
	"github.com/moby/moby/client"
)

// Reader lists everything this program can ask the Docker daemon. Each method
// maps to exactly one read-only Engine API endpoint (see Endpoints).
type Reader interface {
	// Ping performs API version negotiation (HEAD/GET /_ping).
	Ping(ctx context.Context) (PingInfo, error)
	// Version returns daemon version information (GET /version).
	Version(ctx context.Context) (VersionInfo, error)
	// ListVolumes lists volumes (GET /volumes). With danglingOnly it passes
	// the daemon's dangling=true filter: volumes no container references.
	ListVolumes(ctx context.Context, danglingOnly bool) (VolumeList, error)
	// ListContainers lists all containers, including stopped ones
	// (GET /containers/json?all=1). Container sizes are not requested.
	ListContainers(ctx context.Context) ([]container.Summary, error)
	// VolumeDiskUsage asks the daemon for per-volume disk usage
	// (GET /system/df?type=volume&verbose=1). The daemon walks every local
	// volume directory to compute it, so it can be slow.
	VolumeDiskUsage(ctx context.Context) ([]volume.Volume, error)
}

// PingInfo is the result of Ping.
type PingInfo struct {
	APIVersion string // the daemon's highest API version
	OSType     string
}

// VersionInfo is the result of Version.
type VersionInfo struct {
	ServerVersion string
	APIVersion    string // the negotiated API version used for requests
	OS            string
	Arch          string
}

// VolumeList is the result of ListVolumes.
type VolumeList struct {
	Volumes  []volume.Volume
	Warnings []string
}

// Endpoint is one allowlisted request.
type Endpoint struct {
	Method string
	Path   string   // without the /vX.Y prefix
	Query  []string // allowed query parameters
}

var endpoints = []Endpoint{
	{http.MethodHead, "/_ping", nil},
	{http.MethodGet, "/_ping", nil},
	{http.MethodGet, "/version", nil},
	{http.MethodGet, "/volumes", []string{"filters"}},
	{http.MethodGet, "/containers/json", []string{"all"}},
	{http.MethodGet, "/system/df", []string{"type", "verbose"}},
}

// Endpoints returns the complete allowlist of requests this program may send.
func Endpoints() []Endpoint {
	out := make([]Endpoint, len(endpoints))
	copy(out, endpoints)
	return out
}

// BlockedError is returned when Guard refuses a request.
type BlockedError struct {
	Method, Path, Reason string
}

func (e *BlockedError) Error() string {
	return fmt.Sprintf("blocked non-allowlisted Docker API request %s %s: %s (this tool is read-only)", e.Method, e.Path, e.Reason)
}

var versionPrefix = regexp.MustCompile(`^/v[0-9]+\.[0-9]+(/|$)`)

// Guard checks a request against the allowlist. It is installed as a request
// hook on the Docker client, so it runs before any byte is sent.
func Guard(req *http.Request) error {
	p := req.URL.Path
	if loc := versionPrefix.FindStringIndex(p); loc != nil {
		p = "/" + strings.TrimPrefix(p[loc[1]-1:], "/")
	}
	block := func(reason string) error {
		return &BlockedError{Method: req.Method, Path: req.URL.Path, Reason: reason}
	}
	var ep *Endpoint
	for i := range endpoints {
		if endpoints[i].Path == p && endpoints[i].Method == req.Method {
			ep = &endpoints[i]
			break
		}
	}
	if ep == nil {
		return block("method and path are not on the read-only allowlist")
	}
	if req.ContentLength > 0 || (req.Body != nil && req.Body != http.NoBody) {
		return block("requests with a body are not allowed")
	}
	q := req.URL.Query()
	for k := range q {
		ok := false
		for _, a := range ep.Query {
			if k == a {
				ok = true
			}
		}
		if !ok {
			return block(fmt.Sprintf("query parameter %q is not allowed", k))
		}
	}
	if p == "/system/df" {
		types := q["type"]
		if len(types) == 0 {
			return block("disk usage must be limited to type=volume")
		}
		for _, t := range types {
			if t != "volume" {
				return block("disk usage must be limited to type=volume")
			}
		}
	}
	return nil
}

// Client implements Reader on top of the official Docker client.
type Client struct {
	cli      *client.Client // unexported: mutating methods are unreachable from other packages
	endpoint string
}

var _ Reader = (*Client)(nil)

// Options configures Connect.
type Options struct {
	// Host overrides DOCKER_HOST and the current Docker CLI context.
	Host string
	// Getenv and HomeDir are used to resolve DOCKER_HOST / DOCKER_CONTEXT;
	// nil means os.Getenv and os.UserHomeDir.
	Getenv  func(string) string
	HomeDir func() (string, error)
	// HTTPClient is for tests only.
	HTTPClient *http.Client
}

// Connect creates a read-only client. It does not contact the daemon; the
// first request (normally Ping) does.
//
// Host resolution order: Options.Host, DOCKER_HOST (with DOCKER_TLS_VERIFY and
// DOCKER_CERT_PATH), the current Docker CLI context, the platform default.
func Connect(o Options) (*Client, error) {
	getenv := o.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	home := o.HomeDir
	if home == nil {
		home = os.UserHomeDir
	}
	opts := []client.Opt{}
	if o.HTTPClient != nil {
		opts = append(opts, client.WithHTTPClient(o.HTTPClient))
	}
	host := o.Host
	if host == "" && getenv("DOCKER_HOST") == "" {
		h, err := contextHost(getenv, home)
		if err != nil {
			return nil, err
		}
		host = h
	}
	if host == "" {
		host = getenv("DOCKER_HOST")
	}
	if host == "" {
		host = client.DefaultDockerHost
	}
	u, err := client.ParseHostURL(host)
	if err != nil {
		return nil, fmt.Errorf("invalid Docker host %q: %w", host, err)
	}
	switch u.Scheme {
	case "unix", "npipe", "tcp", "http", "https":
	case "ssh":
		return nil, errors.New("ssh:// Docker hosts are not supported (they need the docker CLI's ssh helper); forward the socket instead, for example with ssh -L, and use DOCKER_HOST=unix://... or tcp://")
	default:
		return nil, fmt.Errorf("unsupported Docker host scheme %q", u.Scheme)
	}
	if getenv("DOCKER_HOST") != "" && o.Host == "" {
		// FromEnv also applies DOCKER_TLS_VERIFY, DOCKER_CERT_PATH and DOCKER_API_VERSION.
		opts = append(opts, client.FromEnv)
	} else {
		opts = append(opts, client.WithHost(host))
		if v := getenv("DOCKER_API_VERSION"); v != "" {
			opts = append(opts, client.WithAPIVersion(v))
		}
	}
	opts = append(opts,
		client.WithUserAgent("docker-volume-inspector"),
		client.WithHTTPRequestHook(Guard),
	)
	cli, err := client.New(opts...)
	if err != nil {
		return nil, fmt.Errorf("configuring Docker client: %w", err)
	}
	return &Client{cli: cli, endpoint: u.Scheme}, nil
}

// Endpoint returns the connection scheme (unix, npipe, tcp, ...).
func (c *Client) Endpoint() string { return c.endpoint }

// Close releases idle connections.
func (c *Client) Close() error { return c.cli.Close() }

// Ping implements Reader.
func (c *Client) Ping(ctx context.Context) (PingInfo, error) {
	p, err := c.cli.Ping(ctx, client.PingOptions{NegotiateAPIVersion: true})
	if err != nil {
		return PingInfo{}, err
	}
	return PingInfo{APIVersion: p.APIVersion, OSType: p.OSType}, nil
}

// Version implements Reader.
func (c *Client) Version(ctx context.Context) (VersionInfo, error) {
	v, err := c.cli.ServerVersion(ctx, client.ServerVersionOptions{})
	if err != nil {
		return VersionInfo{}, err
	}
	return VersionInfo{ServerVersion: v.Version, APIVersion: c.cli.ClientVersion(), OS: v.Os, Arch: v.Arch}, nil
}

// ListVolumes implements Reader.
func (c *Client) ListVolumes(ctx context.Context, danglingOnly bool) (VolumeList, error) {
	opts := client.VolumeListOptions{}
	if danglingOnly {
		opts.Filters = make(client.Filters).Add("dangling", "true")
	}
	res, err := c.cli.VolumeList(ctx, opts)
	if err != nil {
		return VolumeList{}, err
	}
	w := append([]string(nil), res.Warnings...)
	sort.Strings(w)
	return VolumeList{Volumes: res.Items, Warnings: w}, nil
}

// ListContainers implements Reader.
func (c *Client) ListContainers(ctx context.Context) ([]container.Summary, error) {
	res, err := c.cli.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return nil, err
	}
	return res.Items, nil
}

// VolumeDiskUsage implements Reader.
func (c *Client) VolumeDiskUsage(ctx context.Context) ([]volume.Volume, error) {
	res, err := c.cli.DiskUsage(ctx, client.DiskUsageOptions{Volumes: true, Verbose: true})
	if err != nil {
		return nil, err
	}
	return res.Volumes.Items, nil
}
