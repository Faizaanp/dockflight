package oci

import (
	"path"
	"strings"

	"github.com/faizaanp/dockflight/internal/diff"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
)

// NormalizePort ensures "<port>/<proto>" lowercase format (defaulting missing proto to "tcp").
func NormalizePort(raw string) string {
	p := strings.ToLower(strings.TrimSpace(raw))
	if p == "" {
		return ""
	}
	if !strings.Contains(p, "/") {
		return p + "/tcp"
	}
	return p
}

// SnapshotFromConfigFile converts a parsed OCI v1.ConfigFile into a normalized ImageSnapshot.
func SnapshotFromConfigFile(rawRef string, cf *v1.ConfigFile, target diff.PlatformSpec) *diff.ImageSnapshot {
	variantMatch := target.Variant == "" || cf.Variant == "" || cf.Variant == target.Variant
	snap := &diff.ImageSnapshot{
		Ref:               rawRef,
		TargetPlatform:    target,
		PlatformSupported: cf.OS == target.OS && cf.Architecture == target.Arch && variantMatch,
		OS:                cf.OS,
		Architecture:      cf.Architecture,
		Variant:           cf.Variant,
		Env:               make(map[string]string, len(cf.Config.Env)),
		User:              cf.Config.User,
		Entrypoint:        append([]string(nil), cf.Config.Entrypoint...),
		Cmd:               append([]string(nil), cf.Config.Cmd...),
		WorkingDir:        cf.Config.WorkingDir,
		Volumes:           make(map[string]bool, len(cf.Config.Volumes)),
		ExposedPorts:      make(map[string]bool, len(cf.Config.ExposedPorts)),
		StopSignal:        cf.Config.StopSignal,
		Labels:            make(map[string]string, len(cf.Config.Labels)),
	}
	if ref, err := name.ParseReference(rawRef); err == nil {
		snap.Registry = ref.Context().RegistryStr()
		snap.Repository = ref.Context().RepositoryStr()
		switch r := ref.(type) {
		case name.Tag:
			snap.Tag = r.TagStr()
			// Check whether rawRef explicitly contained ":" after last "/"
			slashIdx := strings.LastIndex(rawRef, "/")
			tail := rawRef[slashIdx+1:]
			snap.HasExplicitTag = strings.Contains(tail, ":")
		case name.Digest:
			snap.IsDigestPinned = true
			// Preserve any explicit :tag preceding @sha256:... (e.g., postgres:18@sha256:...)
			beforeAt, _, _ := strings.Cut(rawRef, "@")
			slashIdx := strings.LastIndex(beforeAt, "/")
			tail := beforeAt[slashIdx+1:]
			if _, tag, ok := strings.Cut(tail, ":"); ok && tag != "" {
				snap.Tag = tag
				snap.HasExplicitTag = true
			}
		}
		if strings.Contains(rawRef, "@sha256:") {
			snap.IsDigestPinned = true
		}
	}
	for _, kv := range cf.Config.Env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			snap.Env[k] = v
		}
	}
	for vol := range cf.Config.Volumes {
		snap.Volumes[path.Clean(vol)] = true
	}
	for port := range cf.Config.ExposedPorts {
		if np := NormalizePort(port); np != "" {
			snap.ExposedPorts[np] = true
		}
	}
	for k, v := range cf.Config.Labels {
		snap.Labels[k] = v
	}
	if cf.Config.Healthcheck != nil {
		disabled := len(cf.Config.Healthcheck.Test) > 0 && cf.Config.Healthcheck.Test[0] == "NONE"
		snap.Healthcheck = &diff.HealthcheckSpec{
			Test:        append([]string(nil), cf.Config.Healthcheck.Test...),
			Disabled:    disabled,
			IntervalNS:  int64(cf.Config.Healthcheck.Interval),
			TimeoutNS:   int64(cf.Config.Healthcheck.Timeout),
			StartPeriod: int64(cf.Config.Healthcheck.StartPeriod),
			Retries:     cf.Config.Healthcheck.Retries,
		}
	}
	return snap
}
