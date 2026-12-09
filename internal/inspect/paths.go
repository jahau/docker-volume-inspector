package inspect

import (
	"path"
	"regexp"
	"strings"

	"github.com/jahau/docker-volume-inspector/internal/model"
)

var windowsDrive = regexp.MustCompile(`^[A-Za-z]:`)

// normPath normalizes a daemon-side host path for comparison. Paths are
// compared as strings only; nothing on the local file system is touched.
// Windows-style paths are compared case-insensitively with forward slashes.
func normPath(p string) string {
	if p == "" {
		return ""
	}
	win := windowsDrive.MatchString(p) || strings.HasPrefix(p, `\\`)
	if win {
		p = strings.ToLower(strings.ReplaceAll(p, `\`, "/"))
	}
	if !strings.HasPrefix(p, "/") && !win {
		return ""
	}
	return path.Clean(p)
}

func splitPath(p string) (parent, base string) {
	i := strings.LastIndex(p, "/")
	if i <= 0 {
		return "", p
	}
	return p[:i], p[i+1:]
}

type relation int

const (
	relNone     relation = iota
	relInside            // the path is one of dirs or below one of them
	relAncestor          // the path contains one of dirs
)

func pathRelation(src string, dirs []string) relation {
	if src == "" || len(dirs) == 0 {
		return relNone
	}
	for _, d := range dirs {
		if src == d || strings.HasPrefix(src, withSlash(d)) {
			return relInside
		}
	}
	for _, d := range dirs {
		if strings.HasPrefix(d, withSlash(src)) {
			return relAncestor
		}
	}
	return relNone
}

func withSlash(p string) string {
	if strings.HasSuffix(p, "/") {
		return p
	}
	return p + "/"
}

// Label values that are always host paths (Docker Compose metadata).
var pathLabels = map[string]bool{
	"com.docker.compose.project.working_dir":      true,
	"com.docker.compose.project.config_files":     true,
	"com.docker.compose.project.environment_file": true,
}

func looksLikeHostPath(v string) bool {
	return strings.HasPrefix(v, "/") || strings.HasPrefix(v, `\\`) || strings.HasPrefix(v, "~") ||
		(windowsDrive.MatchString(v) && len(v) > 2 && (v[2] == '\\' || v[2] == '/'))
}

// redactLabels copies labels, replacing host-path values unless show is set.
func redactLabels(in map[string]string, show bool) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		if !show && (pathLabels[k] || looksLikeHostPath(v)) {
			v = model.Redacted
		}
		out[k] = v
	}
	return out
}

// Mount option keys (inside the local driver's "o" option) whose values are
// credentials. They are masked even with --show-host-paths.
var credentialKeys = map[string]bool{
	"password": true, "pass": true, "passwd": true, "username": true, "user": true,
	"credentials": true, "cred": true, "domain": true, "secret": true, "token": true,
	"key": true, "keyfile": true,
}

// redactOptions copies driver options. By default only the "type" value is
// kept (device paths, server addresses and mount flags are redacted). With
// show set, values are kept except credentials inside "o".
func redactOptions(in map[string]string, show bool) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		switch {
		case k == "type":
		case !show:
			v = model.Redacted
		case k == "o":
			v = maskCredentials(v)
		case credentialKeys[strings.ToLower(k)]:
			v = model.Redacted
		}
		out[k] = v
	}
	return out
}

func maskCredentials(o string) string {
	parts := strings.Split(o, ",")
	for i, p := range parts {
		k, _, ok := strings.Cut(p, "=")
		if ok && credentialKeys[strings.ToLower(strings.TrimSpace(k))] {
			parts[i] = k + "=" + model.Redacted
		}
	}
	return strings.Join(parts, ",")
}
