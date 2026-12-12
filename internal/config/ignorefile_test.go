package config

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/faizaanp/dockflight/internal/diff"
)

func TestLoadIgnoreFile_Missing(t *testing.T) {
	path := filepath.Join(t.TempDir(), DefaultIgnoreFileName)
	cfg, found, err := LoadIgnoreFile(path)
	if err != nil {
		t.Fatalf("expected nil error for missing file, got %v", err)
	}
	if found {
		t.Fatalf("expected found=false for missing file, got true")
	}
	if len(cfg.Ignore) != 0 {
		t.Fatalf("expected empty Ignore slice, got %+v", cfg.Ignore)
	}
}

func TestLoadIgnoreFile_ValidAndTrimmed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, DefaultIgnoreFileName)
	content := `ignore:
  - rule: "  unpinned_tag  "
  - service: "  legacy-app "
    rule: ENV_DEFAULT_CHANGED
    reason: "handled by app wrapper"
    expires: "2027-06-01"
  - service: stack/db
    rule: BASE_OS_SHIFT
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, found, err := LoadIgnoreFile(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !found {
		t.Fatalf("expected found=true")
	}
	want := IgnoreFile{
		Ignore: []IgnoreRule{
			{Rule: "UNPINNED_TAG"},
			{Service: "legacy-app", Rule: "ENV_DEFAULT_CHANGED", Reason: "handled by app wrapper", Expires: "2027-06-01"},
			{Service: "stack/db", Rule: "BASE_OS_SHIFT"},
		},
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Fatalf("got %+v, want %+v", cfg, want)
	}
}

func TestLoadIgnoreFile_EmptyCommentsOnly(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, DefaultIgnoreFileName)
	if err := os.WriteFile(path, []byte("# no rules yet\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, found, err := LoadIgnoreFile(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !found {
		t.Fatalf("expected found=true")
	}
	if len(cfg.Ignore) != 0 {
		t.Fatalf("expected 0 rules, got %+v", cfg.Ignore)
	}
}

func TestLoadIgnoreFile_InvalidCases(t *testing.T) {
	tests := []struct {
		name    string
		content string
		wantErr string
	}{
		{
			name:    "malformed yaml",
			content: "ignore:\n  - rule: [unclosed\n",
		},
		{
			name:    "wrong root type",
			content: "- just-a-list\n",
		},
		{
			name:    "ignore scalar instead of list",
			content: "ignore: UNPINNED_TAG\n",
		},
		{
			name:    "empty rule object",
			content: "ignore:\n  - {}\n",
			wantErr: "must specify rule",
		},
		{
			name:    "whitespace-only service and rule",
			content: "ignore:\n  - service: \"   \"\n    rule: \"\\t\"\n",
			wantErr: "must specify rule",
		},
		{
			name:    "service-only wildcard rejected",
			content: "ignore:\n  - service: db\n",
			wantErr: "service-only wildcards are not allowed",
		},
		{
			name:    "unknown field typo rejected",
			content: "ignore:\n  - service: db\n    rul: UNPINNED_TAG\n",
			wantErr: "not found in type",
		},
		{
			name:    "unknown rule ID rejected",
			content: "ignore:\n  - rule: MADE_UP_RULE\n",
			wantErr: "unknown rule ID",
		},
		{
			name:    "invalid expires format rejected",
			content: "ignore:\n  - rule: UNPINNED_TAG\n    expires: tomorrow\n",
			wantErr: "invalid expires date",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), DefaultIgnoreFileName)
			if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			_, found, err := LoadIgnoreFile(path)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if found {
				t.Fatalf("expected found=false on error")
			}
			if tc.wantErr != "" && !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestLoadIgnoreFile_ResourceBounds(t *testing.T) {
	t.Run("oversized file rejected", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), DefaultIgnoreFileName)
		big := bytes.Repeat([]byte("# a"), MaxIgnoreFileBytes/2)
		if err := os.WriteFile(path, big, 0o644); err != nil {
			t.Fatal(err)
		}
		_, _, err := LoadIgnoreFile(path)
		if err == nil || !strings.Contains(err.Error(), "exceeds maximum allowed") {
			t.Fatalf("expected size limit error, got %v", err)
		}
	})

	t.Run("yaml alias bomb rejected", func(t *testing.T) {
		var sb strings.Builder
		sb.WriteString("a: &a [\"x\",\"x\",\"x\",\"x\"]\n")
		sb.WriteString("ignore:\n")
		for i := 0; i < MaxYAMLAliases+5; i++ {
			sb.WriteString("  - *a\n")
		}
		_, err := ParseIgnoreBytes("bomb.yml", []byte(sb.String()))
		if err == nil || !strings.Contains(err.Error(), "alias count exceeds") {
			t.Fatalf("expected alias bomb rejection, got %v", err)
		}
	})

	t.Run("too many entries rejected", func(t *testing.T) {
		var sb strings.Builder
		sb.WriteString("ignore:\n")
		for i := 0; i < MaxIgnoreRules+1; i++ {
			sb.WriteString("  - rule: UNPINNED_TAG\n")
		}
		_, err := ParseIgnoreBytes("many.yml", []byte(sb.String()))
		if err == nil || !strings.Contains(err.Error(), "exceed maximum allowed") {
			t.Fatalf("expected max entries error, got %v", err)
		}
	})
}

func TestLoadIgnoreFile_DirectoryReturnsError(t *testing.T) {
	dirPath := filepath.Join(t.TempDir(), DefaultIgnoreFileName)
	if err := os.MkdirAll(dirPath, 0o755); err != nil {
		t.Fatal(err)
	}
	_, found, err := LoadIgnoreFile(dirPath)
	if err == nil {
		t.Fatalf("expected error when ignore path is a directory")
	}
	if found {
		t.Fatalf("expected found=false on directory read error")
	}
}

func TestDiscoverAndLoad_OrderDedupAndFailClosed(t *testing.T) {
	root := t.TempDir()
	dirA := filepath.Join(root, "a")
	dirB := filepath.Join(root, "b")
	dirEmpty := filepath.Join(root, "empty")
	for _, d := range []string{dirA, dirB, dirEmpty} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	cfg, foundPath, err := DiscoverAndLoad("", "  ", dirEmpty, filepath.Join(root, "nonexistent"))
	if err != nil {
		t.Fatalf("unexpected error when no ignore file exists: %v", err)
	}
	if foundPath != "" || len(cfg.Ignore) != 0 {
		t.Fatalf("expected empty discovery result, got path=%q cfg=%+v", foundPath, cfg)
	}

	fileA := filepath.Join(dirA, DefaultIgnoreFileName)
	fileB := filepath.Join(dirB, DefaultIgnoreFileName)
	if err := os.WriteFile(fileA, []byte("ignore:\n  - rule: UNPINNED_TAG\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("ignore:\n  - rule: EXPOSED_PORT_CHANGED\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, foundPath, err = DiscoverAndLoad(dirEmpty, dirA+string(filepath.Separator)+".", dirA, dirB)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if foundPath != fileA {
		t.Fatalf("got foundPath=%q, want %q", foundPath, fileA)
	}
	if len(cfg.Ignore) != 1 || cfg.Ignore[0].Rule != "UNPINNED_TAG" {
		t.Fatalf("unexpected cfg from dirA: %+v", cfg)
	}

	// Context cancellation honored.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := DiscoverAndLoadContext(ctx, dirA); err == nil {
		t.Fatalf("expected context cancellation error")
	}

	// Malformed file in dirA must fail closed even though dirB is valid.
	if err := os.WriteFile(fileA, []byte("ignore:\n  - service: \"\"\n    rule: \"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err = DiscoverAndLoad(dirA, dirB)
	if err == nil {
		t.Fatalf("expected fail-closed error when first ignore file is invalid")
	}
}

func TestApplySuppressions_CriticalBlockedByDefaultAndAuditTrail(t *testing.T) {
	reports := []diff.ServiceReport{
		{
			Service: "web",
			OldRef:  "nginx:1.25",
			NewRef:  "nginx:latest",
			Findings: []diff.Finding{
				{RuleID: "UNPINNED_TAG", Service: "web", Severity: diff.SeverityInfo},
				{RuleID: "EXPOSED_PORT_CHANGED", Service: "", Severity: diff.SeverityHigh},
			},
		},
		{
			Service: "media/jellyfin",
			OldRef:  "jellyfin/jellyfin:10.9",
			NewRef:  "jellyfin/jellyfin:10.10",
			Findings: []diff.Finding{
				{RuleID: "ENV_DEFAULT_CHANGED", Service: "media/jellyfin", Severity: diff.SeverityMedium},
				{RuleID: "VOLUME_PATH_CHANGED", Service: "media/jellyfin", Severity: diff.SeverityCritical},
			},
		},
		{
			Service: "other/jellyfin",
			OldRef:  "jellyfin/jellyfin:10.9",
			NewRef:  "jellyfin/jellyfin:10.10",
			Findings: []diff.Finding{
				{RuleID: "VOLUME_PATH_CHANGED", Service: "other/jellyfin", Severity: diff.SeverityCritical},
			},
		},
	}

	ignore := IgnoreFile{
		Ignore: []IgnoreRule{
			{Rule: "UNPINNED_TAG", Reason: "dev stack"},
			{Service: "web", Rule: "EXPOSED_PORT_CHANGED"},
			{Service: "jellyfin", Rule: "ENV_DEFAULT_CHANGED"},
			{Service: "media/jellyfin", Rule: "VOLUME_PATH_CHANGED"},
			{Service: "other/jellyfin"}, // empty rule must never match even if unvalidated
		},
	}

	// Default options: CRITICAL is NOT suppressed and produces a warning.
	got, suppressed, warnings := ignore.ApplySuppressionsWithOptions(reports, ApplyOptions{})
	if len(suppressed) != 3 {
		t.Fatalf("got %d suppressed, want 3: %+v", len(suppressed), suppressed)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "cannot suppress CRITICAL finding VOLUME_PATH_CHANGED on media/jellyfin") {
		t.Fatalf("expected CRITICAL block warning, got %+v", warnings)
	}
	if len(got[1].Findings) != 1 || got[1].Findings[0].RuleID != "VOLUME_PATH_CHANGED" {
		t.Fatalf("CRITICAL finding must remain when AllowCritical is false, got %+v", got[1].Findings)
	}
	if len(got[2].Findings) != 1 {
		t.Fatalf("other/jellyfin CRITICAL must remain (no service-only wildcard), got %+v", got[2].Findings)
	}

	// With AllowCritical: true, media/jellyfin CRITICAL IS suppressed (still not other/jellyfin).
	gotAllow, suppressedAllow, warningsAllow := ignore.ApplySuppressionsWithOptions(reports, ApplyOptions{AllowCritical: true})
	if len(suppressedAllow) != 4 {
		t.Fatalf("with AllowCritical=true got %d suppressed, want 4: %+v", len(suppressedAllow), suppressedAllow)
	}
	if len(warningsAllow) != 0 {
		t.Fatalf("unexpected warnings with AllowCritical=true: %+v", warningsAllow)
	}
	if len(gotAllow[1].Findings) != 0 {
		t.Fatalf("expected media/jellyfin findings empty with AllowCritical=true, got %+v", gotAllow[1].Findings)
	}
}

func TestApplySuppressions_Expiry(t *testing.T) {
	reports := []diff.ServiceReport{
		{
			Service: "web",
			Findings: []diff.Finding{
				{RuleID: "UNPINNED_TAG", Service: "web", Severity: diff.SeverityInfo},
			},
		},
	}
	ignore := IgnoreFile{
		Ignore: []IgnoreRule{
			{Service: "web", Rule: "UNPINNED_TAG", Expires: "2026-01-01"},
		},
	}
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	got, suppressed, warnings := ignore.ApplySuppressionsWithOptions(reports, ApplyOptions{Now: now})
	if len(suppressed) != 0 {
		t.Fatalf("expired rule should not suppress, got %+v", suppressed)
	}
	if len(got[0].Findings) != 1 {
		t.Fatalf("finding should remain after expiry")
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "expired on 2026-01-01") {
		t.Fatalf("expected expiry warning, got %+v", warnings)
	}
}

func TestApplySuppressions_EmptyIgnoreAndStandaloneDiff(t *testing.T) {
	reports := []diff.ServiceReport{
		{
			OldRef: "a:1",
			NewRef: "a:2",
			Findings: []diff.Finding{
				{RuleID: "UNPINNED_TAG"},
			},
		},
		{
			Service:  "empty-svc",
			Findings: nil,
		},
	}

	got, suppressed := (IgnoreFile{Ignore: []IgnoreRule{{Service: "web", Rule: "UNPINNED_TAG"}}}).ApplySuppressions(reports)
	if suppressed != 0 {
		t.Fatalf("expected 0 suppressed, got %d", suppressed)
	}
	if len(got[0].Findings) != 1 {
		t.Fatalf("expected standalone finding retained, got %+v", got[0].Findings)
	}
	if got[1].Findings == nil || len(got[1].Findings) != 0 {
		t.Fatalf("expected non-nil empty findings slice for empty-svc, got %#v", got[1].Findings)
	}

	got, suppressed = (IgnoreFile{Ignore: []IgnoreRule{{Rule: "UNPINNED_TAG"}}}).ApplySuppressions(reports)
	if suppressed != 1 || got[0].Findings == nil || len(got[0].Findings) != 0 {
		t.Fatalf("expected standalone finding suppressed with non-nil empty slice, got suppressed=%d findings=%#v", suppressed, got[0].Findings)
	}

	gotNoMatch, _ := (IgnoreFile{}).ApplySuppressions(reports)
	gotNoMatch[0].Findings[0].RuleID = "CHANGED"
	if reports[0].Findings[0].RuleID != "UNPINNED_TAG" {
		t.Fatalf("mutating returned slice with empty IgnoreFile mutated caller's slice")
	}
}
