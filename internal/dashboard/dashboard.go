// Package dashboard serves a read-only HTML view of a volume report on a
// loopback address.
//
// Safety properties, each covered by tests:
//   - it listens only on 127.0.0.1, ::1 or "localhost" (bound to 127.0.0.1);
//     other addresses are refused before a socket is opened;
//   - requests whose Host header is not the loopback address and port the
//     server listens on are rejected, which defeats DNS-rebinding attacks;
//   - only GET and HEAD are accepted; there are no forms and no endpoints
//     that change anything;
//   - the page runs no scripts and loads nothing from other origins (all
//     assets are embedded; Content-Security-Policy enforces this).
package dashboard

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jahau/docker-volume-inspector/internal/backup"
	"github.com/jahau/docker-volume-inspector/internal/dockerapi"
	"github.com/jahau/docker-volume-inspector/internal/model"
	"github.com/jahau/docker-volume-inspector/internal/render"
)

//go:embed assets/index.html.tmpl assets/style.css
var assets embed.FS

// Source produces the report to show. It is called for every page load, so a
// live source reflects the daemon's current state.
type Source func(ctx context.Context) (*model.Report, error)

// Config configures a dashboard server.
type Config struct {
	Source Source
	// Mode is shown in the page header, for example "live" or "snapshot file".
	Mode string
	// RequestTimeout bounds one call to Source (0 = 2 minutes).
	RequestTimeout time.Duration
}

// ValidateListen checks that addr is a loopback host:port and returns the
// address to bind. "localhost" is bound as 127.0.0.1 without a DNS lookup.
func ValidateListen(addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("invalid listen address %q: %w (use 127.0.0.1:PORT or [::1]:PORT)", addr, err)
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 0 || p > 65535 {
		return "", fmt.Errorf("invalid port in listen address %q", addr)
	}
	if strings.EqualFold(host, "localhost") {
		host = "127.0.0.1"
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() || strings.Contains(host, "%") {
		return "", fmt.Errorf("refusing to listen on %q: the dashboard only binds to loopback addresses (127.0.0.1, ::1 or localhost), because Docker metadata must not be exposed to the network", host)
	}
	return net.JoinHostPort(ip.String(), port), nil
}

// AllowedHosts returns the Host header values accepted for a server bound to
// the given loopback listener address.
func AllowedHosts(bound string) []string {
	host, port, err := net.SplitHostPort(bound)
	if err != nil {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return nil
	}
	hosts := []string{net.JoinHostPort(ip.String(), port), net.JoinHostPort("localhost", port)}
	if port == "80" {
		bare := ip.String()
		if ip.To4() == nil {
			bare = "[" + bare + "]"
		}
		hosts = append(hosts, bare, "localhost")
	}
	return hosts
}

type server struct {
	cfg     Config
	allowed map[string]bool
	tmpl    *template.Template
	css     []byte
	mu      sync.Mutex
}

// Handler returns the HTTP handler. allowedHosts are the exact Host header
// values to accept (see AllowedHosts).
func Handler(cfg Config, allowedHosts []string) (http.Handler, error) {
	if cfg.Source == nil {
		return nil, errors.New("dashboard: no report source")
	}
	if cfg.RequestTimeout == 0 {
		cfg.RequestTimeout = 2 * time.Minute
	}
	t, err := template.New("index.html.tmpl").Funcs(funcs).ParseFS(assets, "assets/index.html.tmpl")
	if err != nil {
		return nil, err
	}
	css, err := assets.ReadFile("assets/style.css")
	if err != nil {
		return nil, err
	}
	s := &server{cfg: cfg, allowed: map[string]bool{}, tmpl: t, css: css}
	for _, h := range allowedHosts {
		s.allowed[strings.ToLower(h)] = true
	}
	return s, nil
}

// Serve listens on addr (which must pass ValidateListen) and serves until ctx
// is cancelled. ready is called with the URL once the socket is open.
func Serve(ctx context.Context, addr string, cfg Config, ready func(url string)) error {
	bind, err := ValidateListen(addr)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", bind)
	if err != nil {
		return err
	}
	bound := ln.Addr().String()
	h, err := Handler(cfg, AllowedHosts(bound))
	if err != nil {
		ln.Close()
		return err
	}
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      cfg.RequestTimeout + 30*time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	if cfg.RequestTimeout == 0 {
		srv.WriteTimeout = 3 * time.Minute
	}
	if ready != nil {
		ready("http://" + bound + "/")
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
		return nil
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func setSecurityHeaders(h http.Header) {
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cache-Control", "no-store")
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setSecurityHeaders(w.Header())
	if !s.allowed[strings.ToLower(r.Host)] {
		http.Error(w, "forbidden: unexpected Host header (the dashboard only answers requests addressed to its loopback address)", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed: the dashboard is read-only", http.StatusMethodNotAllowed)
		return
	}
	switch r.URL.Path {
	case "/":
		s.page(w, r)
	case "/report.json":
		s.json(w, r)
	case "/static/style.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = w.Write(s.css)
	default:
		http.NotFound(w, r)
	}
}

func (s *server) report(r *http.Request) (*model.Report, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.RequestTimeout)
	defer cancel()
	return s.cfg.Source(ctx)
}

func (s *server) json(w http.ResponseWriter, r *http.Request) {
	rep, err := s.report(r)
	if err != nil {
		http.Error(w, errorText(err), http.StatusServiceUnavailable)
		return
	}
	var buf bytes.Buffer
	if err := model.EncodeJSON(&buf, rep); err != nil {
		http.Error(w, "encoding failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = io.Copy(w, &buf)
}

func errorText(err error) string {
	if f := dockerapi.Explain(err); f != nil {
		return f.Error()
	}
	return err.Error()
}

type pageData struct {
	Report     *model.Report
	Mode       string
	Error      string
	Filter     string
	Volumes    []model.Volume
	Categories []categoryCount
	// Coverage maps volume names to backup coverage; nil without a manifest.
	Coverage map[string]model.VolumeCoverage
	// CoverageCounts lists the coverage classes in order, with counts.
	CoverageCounts []coverageCount
}

type coverageCount struct {
	Class string
	Count int
}

type categoryCount struct {
	ID, Title string
	Count     int
	Active    bool
}

func (s *server) page(w http.ResponseWriter, r *http.Request) {
	filter := r.URL.Query().Get("category")
	if filter != "" && !validCategory(filter) {
		http.Error(w, "unknown category", http.StatusBadRequest)
		return
	}
	data := pageData{Mode: s.cfg.Mode, Filter: filter}
	status := http.StatusOK
	rep, err := s.report(r)
	if err != nil {
		data.Error = errorText(err)
		status = http.StatusServiceUnavailable
	} else {
		data.Report = rep
		for _, c := range model.Categories {
			data.Categories = append(data.Categories, categoryCount{ID: c, Title: model.CategoryTitle(c), Count: rep.Summary.ByCategory[c], Active: c == filter})
		}
		for _, v := range rep.Volumes {
			if filter == "" || v.Category == filter {
				data.Volumes = append(data.Volumes, v)
			}
		}
		if c := rep.BackupCoverage; c != nil {
			data.Coverage = map[string]model.VolumeCoverage{}
			for _, vc := range c.Volumes {
				data.Coverage[vc.Name] = vc
			}
			for _, class := range model.CoverageClasses {
				data.CoverageCounts = append(data.CoverageCounts, coverageCount{class, c.Summary[class]})
			}
		}
	}
	var buf bytes.Buffer
	if err := s.tmpl.Execute(&buf, data); err != nil {
		http.Error(w, "rendering failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.Copy(w, &buf)
}

func validCategory(c string) bool {
	for _, x := range model.Categories {
		if x == c {
			return true
		}
	}
	return false
}

var funcs = template.FuncMap{
	"size": func(sz model.Size) string {
		if sz.Status == model.SizeAvailable && sz.Bytes != nil {
			return render.Bytes(*sz.Bytes)
		}
		if sz.Status == model.SizeNotRequested {
			return "not requested"
		}
		return "unavailable"
	},
	"title": model.CategoryTitle,
	"age":   func(seconds int64) string { return backup.FormatAge(time.Duration(seconds) * time.Second) },
	"bytes": render.Bytes,
	"short": func(n string) string {
		if len(n) == 64 && strings.Trim(n, "0123456789abcdef") == "" {
			return n[:12] + "…"
		}
		return n
	},
}
