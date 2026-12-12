package lock

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

const (
	// DefaultFileName is the default lockfile name written alongside a Compose file.
	DefaultFileName = "dockflight.lock"
	// CurrentVersion is the supported lockfile schema version.
	CurrentVersion = 1
)

// LockedService pins a Compose service image reference to its resolved OCI digests.
type LockedService struct {
	Image          string `json:"image"`
	IndexDigest    string `json:"index_digest"`
	ManifestDigest string `json:"manifest_digest"`
}

// File represents the serialized dockflight.lock schema.
type File struct {
	Version  int                      `json:"version"`
	Platform string                   `json:"platform"`
	Services map[string]LockedService `json:"services"`
}

// Write serializes f deterministically and atomically writes it to path.
func Write(path string, f File) error {
	if f.Version == 0 {
		f.Version = CurrentVersion
	}
	if f.Services == nil {
		f.Services = map[string]LockedService{}
	}

	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal lockfile: %w", err)
	}
	b = append(b, '\n')

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create lockfile directory: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".dockflight-lock-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp lockfile: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp lockfile: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp lockfile: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp lockfile: %w", err)
	}
	if err := withWindowsRetry(func() error {
		return os.Rename(tmpName, path)
	}); err != nil {
		return fmt.Errorf("rename lockfile: %w", err)
	}
	cleanup = false
	return nil
}

// Read loads and validates a dockflight.lock file from path.
func Read(path string) (File, error) {
	var b []byte
	if err := withWindowsRetry(func() error {
		var readErr error
		b, readErr = os.ReadFile(path)
		return readErr
	}); err != nil {
		return File{}, err
	}

	// Strip optional UTF-8 BOM so lockfiles edited on Windows parse cleanly.
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})

	var f File
	if err := json.Unmarshal(b, &f); err != nil {
		return File{}, fmt.Errorf("parse lockfile %s: %w", path, err)
	}
	if f.Version != CurrentVersion {
		return File{}, fmt.Errorf("unsupported lockfile version %d (expected %d)", f.Version, CurrentVersion)
	}
	if f.Services == nil {
		f.Services = map[string]LockedService{}
	}
	return f, nil
}

func withWindowsRetry(fn func() error) error {
	const maxAttempts = 20
	var err error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		err = fn()
		if err == nil || !isTransientWindowsFileError(err) {
			return err
		}
		if attempt < maxAttempts-1 {
			backoff := 5*time.Millisecond + time.Duration(attempt%6)*time.Millisecond
			time.Sleep(backoff)
		}
	}
	return err
}

func isTransientWindowsFileError(err error) bool {
	if runtime.GOOS != "windows" || err == nil {
		return false
	}
	if errors.Is(err, os.ErrPermission) {
		return true
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno == 5 || errno == 32 // ERROR_ACCESS_DENIED, ERROR_SHARING_VIOLATION
	}
	return false
}
