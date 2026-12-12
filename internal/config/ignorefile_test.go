package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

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
  - service: stack/db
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
			{Rule: "unpinned_tag"},
			{Service: "legacy-app", Rule: "ENV_DEFAULT_CHANGED"},
			{Service: "stack/db"},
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
		},
		{
			name:    "whitespace-only service and rule",
			content: "ignore:\n  - service: \"   \"\n    rule: \"\\t\"\n",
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
		})
	}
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

	// Neither dirEmpty nor missing dir has an ignore file -> ("", nil)
	cfg, foundPath, err := DiscoverAndLoad("", "  ", dirEmpty, filepath.Join(root, "nonexistent"))
	if err != nil {
		t.Fatalf("unexpected error when no ignore file exists: %v", err)
	}
	if foundPath != "" || len(cfg.Ignore) != 0 {
		t.Fatalf("expected empty discovery result, got path=%q cfg=%+v", foundPath, cfg)
	}

	// Write files in both dirA and dirB; dirA must win when listed first.
	fileA := filepath.Join(dirA, DefaultIgnoreFileName)
	fileB := filepath.Join(dirB, DefaultIgnoreFileName)
	if err := os.WriteFile(fileA, []byte("ignore:\n  - rule: UNPINNED_TAG\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("ignore:\n  - rule: PORT_REMOVED\n"), 0o644); err != nil {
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

	// Malformed file in dirA must fail closed even though dirB is valid.
	if err := os.WriteFile(fileA, []byte("ignore:\n  - service: \"\"\n    rule: \"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err = DiscoverAndLoad(dirA, dirB)
	if err == nil {
		t.Fatalf("expected fail-closed error when first ignore file is invalid")
	}
}

func TestApplySuppressions(t *testing.T) {
	reports := []diff.ServiceReport{
		{
			Service: "web",
			OldRef:  "nginx:1.25",
			NewRef:  "nginx:latest",
			Findings: []diff.Finding{
				{RuleID: "UNPINNED_TAG", Service: "web", Severity: diff.SeverityInfo},
				{RuleID: "PORT_REMOVED", Service: "", Severity: diff.SeverityHigh}, // empty Finding.Service falls back to ServiceReport.Service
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
			Service: "nested/homelab/app",
			OldRef:  "app:1",
			NewRef:  "app:2",
			Findings: []diff.Finding{
				{RuleID: "BASE_OS_SHIFT", Service: "nested/homelab/app", Severity: diff.SeverityInfo},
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

	// Snapshot original slice lengths and contents to verify non-mutation.
	origWebLen := len(reports[0].Findings)
	origMediaLen := len(reports[1].Findings)

	ignore := IgnoreFile{
		Ignore: []IgnoreRule{
			{Rule: "unpinned_tag"},                                   // case-insensitive rule-only
			{Rule: "UNPINNED_TAG"},                                   // duplicate overlap: must still count once
			{Service: "web", Rule: "port_removed"},                   // uses ServiceReport.Service fallback
			{Service: "jellyfin", Rule: "ENV_DEFAULT_CHANGED"},       // unqualified leaf matches media/jellyfin
			{Service: "media/jellyfin", Rule: "VOLUME_PATH_CHANGED"}, // exact stack-qualified match (must not match other/jellyfin)
			{Service: "app"},                                         // service-only matches nested/homelab/app leaf
			{},                                                       // unvalidated empty rule must match nothing
		},
	}

	got, suppressed := ignore.ApplySuppressions(reports)
	if suppressed != 5 {
		t.Fatalf("got suppressed=%d, want 5", suppressed)
	}
	if len(got) != 4 {
		t.Fatalf("expected all 4 ServiceReports retained, got %d", len(got))
	}

	// web, media/jellyfin, nested/homelab/app must have non-nil empty []diff.Finding{}
	for idx := 0; idx < 3; idx++ {
		if got[idx].Findings == nil {
			t.Fatalf("service[%d] (%s) Findings is nil, want non-nil empty slice", idx, got[idx].Service)
		}
		if len(got[idx].Findings) != 0 {
			t.Fatalf("service[%d] (%s) expected 0 findings, got %+v", idx, got[idx].Service, got[idx].Findings)
		}
	}

	// other/jellyfin must retain its VOLUME_PATH_CHANGED finding
	if len(got[3].Findings) != 1 || got[3].Findings[0].RuleID != "VOLUME_PATH_CHANGED" {
		t.Fatalf("expected other/jellyfin finding to remain, got %+v", got[3].Findings)
	}

	// Caller backing slices must be unchanged.
	if len(reports[0].Findings) != origWebLen || len(reports[1].Findings) != origMediaLen {
		t.Fatalf("caller ServiceReport.Findings was mutated")
	}
	if reports[0].Findings[0].RuleID != "UNPINNED_TAG" || reports[0].Findings[1].RuleID != "PORT_REMOVED" {
		t.Fatalf("caller ServiceReport.Findings elements were mutated: %+v", reports[0].Findings)
	}

	// Mutating returned slice must not affect caller's slice.
	got[3].Findings[0].RuleID = "MUTATED"
	if reports[3].Findings[0].RuleID != "VOLUME_PATH_CHANGED" {
		t.Fatalf("mutating returned Findings mutated caller's backing slice")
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

	// Service-scoped rule should not match standalone diff finding with empty service.
	got, suppressed := (IgnoreFile{Ignore: []IgnoreRule{{Service: "web"}}}).ApplySuppressions(reports)
	if suppressed != 0 {
		t.Fatalf("expected 0 suppressed, got %d", suppressed)
	}
	if len(got[0].Findings) != 1 {
		t.Fatalf("expected standalone finding retained, got %+v", got[0].Findings)
	}
	if got[1].Findings == nil || len(got[1].Findings) != 0 {
		t.Fatalf("expected non-nil empty findings slice for empty-svc, got %#v", got[1].Findings)
	}

	// Rule-only suppression DOES match standalone diff finding.
	got, suppressed = (IgnoreFile{Ignore: []IgnoreRule{{Rule: "UNPINNED_TAG"}}}).ApplySuppressions(reports)
	if suppressed != 1 || got[0].Findings == nil || len(got[0].Findings) != 0 {
		t.Fatalf("expected standalone finding suppressed with non-nil empty slice, got suppressed=%d findings=%#v", suppressed, got[0].Findings)
	}

	// Mutating returned slice when no suppressions apply must not mutate caller.
	gotNoMatch, _ := (IgnoreFile{}).ApplySuppressions(reports)
	gotNoMatch[0].Findings[0].RuleID = "CHANGED"
	if reports[0].Findings[0].RuleID != "UNPINNED_TAG" {
		t.Fatalf("mutating returned slice with empty IgnoreFile mutated caller's slice")
	}
}
