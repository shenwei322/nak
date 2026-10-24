//go:build full

package subscription

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	// maxProfileBytes bounds what a provider can make the kernel buffer. A real
	// profile with a few hundred nodes is well under a megabyte; eight leaves room
	// without letting a misconfigured URL stream gigabytes into memory.
	maxProfileBytes = 8 << 20
	requestTimeout  = 30 * time.Second
)

// Fetch downloads a profile body. Callers must still validate it: a provider that
// answers 200 with an HTML error page is common enough that status alone proves
// nothing.
func Fetch(ctx context.Context, url string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("build subscription request: %w", err)
	}
	request.Header.Set("User-Agent", "nak/1.0")

	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("fetch subscription: %w", err)
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch subscription: %s answered %d", url, response.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(response.Body, maxProfileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read subscription: %w", err)
	}
	if len(body) > maxProfileBytes {
		return nil, fmt.Errorf("subscription exceeds %d bytes", maxProfileBytes)
	}
	return body, nil
}

// Validate refuses a payload the kernel could not start from. The empty-list case
// is the one that hurts: an endpoint answering 200 with no proxies would otherwise
// replace a working node list with nothing, and the failure would only appear after
// the next restart.
func Validate(data []byte) error {
	var probe struct {
		Proxies []struct {
			Name string `yaml:"name"`
		} `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(data, &probe); err != nil {
		return fmt.Errorf("subscription is not valid yaml: %w", err)
	}
	if len(probe.Proxies) == 0 {
		return fmt.Errorf("subscription carries no proxies")
	}
	return nil
}

// Install replaces the profile so a crash leaves either the old file or the new
// one. Writing in place would mean a machine that lost power mid-write starts with
// a truncated profile and no way back, which is exactly when nobody is watching.
func Install(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".subscription-*")
	if err != nil {
		return fmt.Errorf("stage subscription: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write staged subscription: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("sync staged subscription: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close staged subscription: %w", err)
	}

	if _, err := os.Stat(path); err == nil {
		if err := os.Rename(path, path+".bak"); err != nil {
			return fmt.Errorf("keep previous profile: %w", err)
		}
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("install subscription: %w", err)
	}
	return nil
}

// Apply fetches, validates and installs in that order, so a bad payload never
// touches the file on disk.
func Apply(ctx context.Context, url string, path string) (int, error) {
	body, err := Fetch(ctx, url)
	if err != nil {
		return 0, err
	}
	if err := Validate(body); err != nil {
		return 0, err
	}
	if err := Install(path, body); err != nil {
		return 0, err
	}
	return len(body), nil
}
