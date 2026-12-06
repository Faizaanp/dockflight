package diff

import "testing"

func TestComputeExitCode(t *testing.T) {
	tests := []struct {
		name     string
		sevs     []Severity
		strict   bool
		expected int
	}{
		{"empty findings", nil, false, 0},
		{"info only", []Severity{SeverityInfo}, false, 0},
		{"info under strict stays 0 (UNPINNED_TAG rule)", []Severity{SeverityInfo}, true, 0},
		{"medium without strict exits 0", []Severity{SeverityMedium}, false, 0},
		{"medium with strict exits 1", []Severity{SeverityMedium}, true, 1},
		{"high exits 1", []Severity{SeverityInfo, SeverityHigh}, false, 1},
		{"critical exits 2", []Severity{SeverityHigh, SeverityCritical}, false, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var findings []Finding
			for _, s := range tc.sevs {
				findings = append(findings, Finding{RuleID: "TEST", Severity: s})
			}
			reports := []ServiceReport{{Service: "app", Findings: findings}}
			if got := ComputeExitCode(reports, tc.strict); got != tc.expected {
				t.Fatalf("ComputeExitCode() = %d, want %d", got, tc.expected)
			}
		})
	}
}

func TestDocsURLFor(t *testing.T) {
	got := DocsURLFor("DATA_PATH_OUTSIDE_MOUNT")
	want := "https://github.com/faizaanp/dockflight/blob/main/docs/rules/DATA_PATH_OUTSIDE_MOUNT.md"
	if got != want {
		t.Fatalf("DocsURLFor() = %q, want %q", got, want)
	}
}
