package dockerapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// contextHost returns the Docker host of the current Docker CLI context, or ""
// when the default context is in use (or no CLI configuration exists).
//
// Only two things are read: the "currentContext" field of config.json and the
// context's meta.json. Other config.json fields (including credentials) are
// not decoded. TLS-protected contexts are not supported; use DOCKER_HOST with
// DOCKER_TLS_VERIFY/DOCKER_CERT_PATH for those.
func contextHost(getenv func(string) string, home func() (string, error)) (string, error) {
	dir := getenv("DOCKER_CONFIG")
	if dir == "" {
		h, err := home()
		if err != nil || h == "" {
			return "", nil
		}
		dir = filepath.Join(h, ".docker")
	}
	name := getenv("DOCKER_CONTEXT")
	if name == "" {
		var cfg struct {
			CurrentContext string `json:"currentContext"`
		}
		data, err := readSmall(filepath.Join(dir, "config.json"))
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			return "", fmt.Errorf("reading Docker CLI config: %w", err)
		}
		if err := json.Unmarshal(data, &cfg); err != nil {
			return "", fmt.Errorf("reading Docker CLI config %s: %w", filepath.Join(dir, "config.json"), err)
		}
		name = cfg.CurrentContext
	}
	if name == "" || name == "default" {
		return "", nil
	}
	sum := sha256.Sum256([]byte(name))
	id := hex.EncodeToString(sum[:])
	if _, err := os.Stat(filepath.Join(dir, "contexts", "tls", id, "docker")); err == nil {
		return "", fmt.Errorf("docker context %q uses TLS, which is not supported for contexts; set DOCKER_HOST, DOCKER_TLS_VERIFY and DOCKER_CERT_PATH instead, or pass --host", name)
	}
	data, err := readSmall(filepath.Join(dir, "contexts", "meta", id, "meta.json"))
	if err != nil {
		return "", fmt.Errorf("docker context %q: %w", name, err)
	}
	var meta struct {
		Endpoints map[string]struct {
			Host string `json:"Host"`
		} `json:"Endpoints"`
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return "", fmt.Errorf("docker context %q: invalid meta.json: %w", name, err)
	}
	host := meta.Endpoints["docker"].Host
	if host == "" {
		return "", fmt.Errorf("docker context %q has no Docker endpoint", name)
	}
	return host, nil
}

func readSmall(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 4<<20))
}
