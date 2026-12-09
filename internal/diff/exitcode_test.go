package diff

import (
	"encoding/json"
	"testing"
)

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

func TestSeverityJSONRoundTrip(t *testing.T) {
	cases := []struct {
		sev  Severity
		want string
	}{
		{SeverityInfo, `"INFO"`},
		{SeverityMedium, `"MEDIUM"`},
		{SeverityHigh, `"HIGH"`},
		{SeverityCritical, `"CRITICAL"`},
	}
	for _, tc := range cases {
		b, err := json.Marshal(tc.sev)
		if err != nil {
			t.Fatalf("Marshal(%v): %v", tc.sev, err)
		}
		if string(b) != tc.want {
			t.Fatalf("Marshal(%v) = %s, want %s", tc.sev, string(b), tc.want)
		}
		var decoded Severity
		if err := json.Unmarshal(b, &decoded); err != nil {
			t.Fatalf("Unmarshal(%s): %v", string(b), err)
		}
		if decoded != tc.sev {
			t.Fatalf("Unmarshal(%s) = %v, want %v", string(b), decoded, tc.sev)
		}
	}
	// Legacy integer compatibility
	var legacy Severity
	if err := json.Unmarshal([]byte("2"), &legacy); err != nil || legacy != SeverityHigh {
		t.Fatalf("legacy int unmarshal failed: val=%v err=%v", legacy, err)
	}
	// Invalid values rejected
	for _, bad := range []string{`"UNKNOWN"`, `99`, `-1`, `{}`} {
		var s Severity
		if err := json.Unmarshal([]byte(bad), &s); err == nil {
			t.Fatalf("expected error unmarshaling %s, got %v", bad, s)
		}
	}
}

func TestNginxPackagingReleaseEnvIgnored(t *testing.T) {
	oldS := baseSnap("nginx:1.25", "library/nginx", "1.25")
	oldS.Env["PKG_RELEASE"] = "1~bookworm"
	oldS.Env["NJS_RELEASE"] = "3~bookworm"
	oldS.Env["GPG_KEY"] = "oldkey"
	newS := baseSnap("nginx:1.27", "library/nginx", "1.27")
	newS.Env["PKG_RELEASE"] = "1~trixie"
	newS.Env["NJS_RELEASE"] = "1~trixie"
	newS.Env["DYNPKG_RELEASE"] = "1~trixie"
	newS.Env["GPG_KEY"] = "newkey"

	spec := &ServiceSpec{Name: "web", Image: "nginx:1.27"}
	if findings := Evaluate(oldS, newS, spec); len(findings) != 0 {
		t.Fatalf("expected zero findings for nginx packaging env churn, got %+v", findings)
	}
	if findings := Evaluate(oldS, newS, nil); len(findings) != 0 {
		t.Fatalf("expected zero standalone findings for nginx packaging env churn, got %+v", findings)
	}
}
