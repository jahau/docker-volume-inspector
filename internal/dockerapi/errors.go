package dockerapi

import (
	"context"
	"errors"
	"strings"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

// Failure kinds returned by Explain.
const (
	KindPermissionDenied = "permission-denied" // cannot open the socket / pipe
	KindUnreachable      = "unreachable"       // daemon not running or wrong host
	KindAPIVersion       = "api-version"       // daemon API too old (or forced version too new)
	KindForbidden        = "forbidden"         // daemon or proxy answered 401/403
	KindTimeout          = "timeout"
	KindBlocked          = "blocked" // the read-only guard refused a request (a bug)
	KindNotSupported     = "not-supported"
	KindOther            = "other"
)

// Failure is a Docker error with a short explanation for humans.
type Failure struct {
	Kind string
	Hint string
	Err  error
}

func (f *Failure) Error() string {
	if f.Hint == "" {
		return f.Err.Error()
	}
	return f.Err.Error() + "\n" + f.Hint
}

func (f *Failure) Unwrap() error { return f.Err }

// Explain classifies an error returned by a Reader method.
func Explain(err error) *Failure {
	if err == nil {
		return nil
	}
	var f *Failure
	if errors.As(err, &f) {
		return f
	}
	msg := err.Error()
	lower := strings.ToLower(msg)
	var blocked *BlockedError
	switch {
	case errors.As(err, &blocked):
		return &Failure{KindBlocked, "This is a bug in docker-volume-inspector: it tried to send a request outside its read-only allowlist. Nothing was sent. Please report it.", err}
	case errors.Is(err, context.DeadlineExceeded):
		return &Failure{KindTimeout, "The Docker daemon did not answer in time. Increase --timeout, or check that the daemon is responsive (docker info).", err}
	case client.IsErrConnectionFailed(err) && (strings.Contains(lower, "permission denied") || strings.Contains(lower, "access is denied")):
		return &Failure{KindPermissionDenied, "The current user cannot open the Docker API socket. Access to the socket is equivalent to root on the host, so this tool does not try to work around it. Options: run the tool as a user who already has Docker access, use rootless Docker, or point --host / DOCKER_HOST at a read-only API proxy. See SECURITY.md.", err}
	case client.IsErrConnectionFailed(err):
		return &Failure{KindUnreachable, "Is the Docker daemon running, and is --host / DOCKER_HOST / the current docker context correct? (docker context ls)", err}
	case strings.Contains(lower, "minimum supported api version") || strings.Contains(lower, "is too new") || strings.Contains(lower, "is too old"):
		return &Failure{KindAPIVersion, "The daemon's API version is outside the range this client supports (Docker Engine API " + client.MinAPIVersion + " to " + client.MaxAPIVersion + "). If DOCKER_API_VERSION is set, unset it to let the client negotiate.", err}
	case cerrdefs.IsPermissionDenied(err) || cerrdefs.IsUnauthorized(err):
		return &Failure{KindForbidden, "The daemon (or an API proxy or authorization plugin in front of it) refused this read-only request. If you use a socket proxy, allow GET for /_ping, /version, /volumes, /containers/json and, for --sizes, /system/df.", err}
	case cerrdefs.IsNotImplemented(err) || cerrdefs.IsNotFound(err):
		return &Failure{KindNotSupported, "The daemon does not support this endpoint.", err}
	}
	return &Failure{KindOther, "", err}
}
