package output

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/faizaanp/dockflight/internal/diff"
)

type parsedSARIFLog struct {
	Schema  string `json:"$schema"`
	Version string `json:"version"`
	Runs    []struct {
		Tool struct {
			Driver struct {
				Name            string `json:"name"`
				InformationURI  string `json:"informationUri"`
				FullDescription struct {
					Text string `json:"text"`
				} `json:"fullDescription"`
				Rules []struct {
					ID               string `json:"id"`
					ShortDescription struct {
						Text string `json:"text"`
					} `json:"shortDescription"`
					HelpURI              string `json:"helpUri"`
					DefaultConfiguration struct {
						Level string `json:"level"`
					} `json:"defaultConfiguration"`
				} `json:"rules"`
			} `json:"driver"`
		} `json:"tool"`
		Results []struct {
			RuleID  string `json:"ruleId"`
			Level   string `json:"level"`
			Message struct {
				Text string `json:"text"`
			} `json:"message"`
			Locations []struct {
				PhysicalLocation struct {
					ArtifactLocation struct {
						URI string `json:"uri"`
					} `json:"artifactLocation"`
					Region struct {
						StartLine int `json:"startLine"`
					} `json:"region"`
				} `json:"physicalLocation"`
			} `json:"locations"`
			PartialFingerprints map[string]string `json:"partialFingerprints"`
		} `json:"results"`
	} `json:"runs"`
}

func TestValidateFormatAcceptsSARIFAndUpdatesError(t *testing.T) {
	for _, f := range []string{"sarif", "SARIF", " sarif "} {
		if err := ValidateFormat(f); err != nil {
			t.Fatalf("ValidateFormat(%q) returned unexpected error: %v", f, err)
		}
	}
	err := ValidateFormat("xml")
	if err == nil {
		t.Fatal("expected error for unsupported format")
	}
	want := `unsupported --format "xml": expected table, json, markdown, or sarif`
	if err.Error() != want {
		t.Fatalf("ValidateFormat error = %q, want %q", err.Error(), want)
	}
}

func TestRenderSARIFStructureSeveritiesRulesAndUnescapedJSON(t *testing.T) {
	rep := diff.Report{
		Mode:        "check",
		ComposePath: "compose.yaml",
		Platform:    "linux/amd64",
		Services: []diff.ServiceReport{
			{
				Service: "db",
				OldRef:  "postgres:17",
				NewRef:  "postgres:18",
				Findings: []diff.Finding{
					{
						RuleID:   "DATA_PATH_OUTSIDE_MOUNT",
						Severity: diff.SeverityCritical,
						Service:  "db",
						Summary:  "Data path PGDATA moved -> outside mount",
						Impact:   "Postgres 18+ refuses to start & fails boot.",
						DocsURL:  diff.DocsURLFor("DATA_PATH_OUTSIDE_MOUNT"),
					},
					{
						RuleID:   "UID_CHANGED",
						Severity: diff.SeverityHigh,
						Service:  "db",
						Summary:  "Runtime UID changed",
						Impact:   "Mounted volume permissions may break.",
						DocsURL:  "", // Verify fallback to diff.DocsURLFor("UID_CHANGED")
					},
					{
						RuleID:   "BASE_OS_SHIFT",
						Severity: diff.SeverityMedium,
						Service:  "db",
						Summary:  "Base OS changed",
						Impact:   "musl DNS differences.",
						DocsURL:  diff.DocsURLFor("BASE_OS_SHIFT"),
					},
				},
			},
			{
				Service: "web",
				OldRef:  "nginx:1.25",
				NewRef:  "nginx:latest",
				Findings: []diff.Finding{
					{
						RuleID:   "UNPINNED_TAG",
						Severity: diff.SeverityInfo,
						Service:  "", // Should fall back to ServiceReport.Service ("web")
						Summary:  "Unpinned image tag",
						Impact:   "Tag resolves dynamically.",
						DocsURL:  diff.DocsURLFor("UNPINNED_TAG"),
					},
					// Same RuleID as db's BASE_OS_SHIFT, but lower severity and empty summary:
					// rule entry must deduplicate, keep highest severity ("warning"), and keep first non-empty summary.
					{
						RuleID:   "BASE_OS_SHIFT",
						Severity: diff.SeverityInfo,
						Service:  "web",
						Summary:  "",
						Impact:   "Minor libc shift.",
						DocsURL:  diff.DocsURLFor("BASE_OS_SHIFT"),
					},
				},
			},
		},
		Footer:   diff.MandatoryFooter + "\n(2 finding(s) suppressed via .dockflight.yml)",
		ExitCode: 2,
	}

	var buf bytes.Buffer
	if err := Render(&buf, "sarif", rep, false); err != nil {
		t.Fatalf("Render(sarif) failed: %v", err)
	}
	raw := buf.String()

	// Verify HTML escaping is disabled for ->, —, and &
	if strings.Contains(raw, `\u003e`) || strings.Contains(raw, `\u003c`) || strings.Contains(raw, `\u0026`) {
		t.Fatalf("SARIF JSON escaped HTML characters unexpectedly:\n%s", raw)
	}
	if !strings.Contains(raw, "->") || !strings.Contains(raw, "—") || !strings.Contains(raw, "&") {
		t.Fatalf("expected unescaped '->', '—', and '&' in SARIF output:\n%s", raw)
	}

	var doc parsedSARIFLog
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatalf("invalid SARIF JSON: %v\n%s", err, raw)
	}

	if doc.Schema != "https://json.schemastore.org/sarif-2.1.0.json" {
		t.Fatalf("$schema = %q, want SARIF 2.1.0 schema", doc.Schema)
	}
	if doc.Version != "2.1.0" {
		t.Fatalf("version = %q, want 2.1.0", doc.Version)
	}
	if len(doc.Runs) != 1 {
		t.Fatalf("len(runs) = %d, want 1", len(doc.Runs))
	}

	driver := doc.Runs[0].Tool.Driver
	if driver.Name != "dockflight" {
		t.Fatalf("driver.name = %q, want dockflight", driver.Name)
	}
	if driver.InformationURI != "https://github.com/faizaanp/dockflight" {
		t.Fatalf("driver.informationUri = %q", driver.InformationURI)
	}
	if !strings.Contains(driver.FullDescription.Text, diff.MandatoryFooter) {
		t.Fatalf("fullDescription.text missing MandatoryFooter: %q", driver.FullDescription.Text)
	}
	if !strings.Contains(driver.FullDescription.Text, "(2 finding(s) suppressed via .dockflight.yml)") {
		t.Fatalf("fullDescription.text missing suppression note: %q", driver.FullDescription.Text)
	}

	// Rules must be deduplicated and sorted by ID:
	// BASE_OS_SHIFT, DATA_PATH_OUTSIDE_MOUNT, UID_CHANGED, UNPINNED_TAG
	if len(driver.Rules) != 4 {
		t.Fatalf("len(driver.rules) = %d, want 4: %+v", len(driver.Rules), driver.Rules)
	}
	wantRuleOrder := []struct {
		id      string
		level   string
		summary string
		helpURI string
	}{
		{"BASE_OS_SHIFT", "warning", "Image base OS/libc family shifted", diff.DocsURLFor("BASE_OS_SHIFT")},
		{"DATA_PATH_OUTSIDE_MOUNT", "error", "Container data path moved outside Compose mount", diff.DocsURLFor("DATA_PATH_OUTSIDE_MOUNT")},
		{"UID_CHANGED", "error", "Runtime UID changed", diff.DocsURLFor("UID_CHANGED")},
		{"UNPINNED_TAG", "note", "Image uses unpinned :latest or untagged reference", diff.DocsURLFor("UNPINNED_TAG")},
	}
	for i, w := range wantRuleOrder {
		got := driver.Rules[i]
		if got.ID != w.id {
			t.Errorf("rule[%d].id = %q, want %q", i, got.ID, w.id)
		}
		if got.DefaultConfiguration.Level != w.level {
			t.Errorf("rule[%d](%s).level = %q, want %q", i, got.ID, got.DefaultConfiguration.Level, w.level)
		}
		if got.ShortDescription.Text != w.summary {
			t.Errorf("rule[%d](%s).shortDescription = %q, want %q", i, got.ID, got.ShortDescription.Text, w.summary)
		}
		if got.HelpURI != w.helpURI || got.HelpURI == "" {
			t.Errorf("rule[%d](%s).helpUri = %q, want %q", i, got.ID, got.HelpURI, w.helpURI)
		}
	}

	results := doc.Runs[0].Results
	if len(results) != 5 {
		t.Fatalf("len(results) = %d, want 5", len(results))
	}
	if results[0].RuleID != "DATA_PATH_OUTSIDE_MOUNT" || results[0].Level != "error" {
		t.Errorf("result[0] = %+v", results[0])
	}
	if results[0].Message.Text != "[db] Data path PGDATA moved -> outside mount (postgres:17 -> postgres:18) — Postgres 18+ refuses to start & fails boot." {
		t.Errorf("result[0].message.text = %q", results[0].Message.Text)
	}
	if results[0].PartialFingerprints["primaryLocationLineHash"] == "" {
		t.Errorf("expected non-empty partialFingerprints on SARIF result")
	}
	if results[0].Locations[0].PhysicalLocation.Region.StartLine != 1 {
		t.Errorf("expected region.startLine = 1, got %d", results[0].Locations[0].PhysicalLocation.Region.StartLine)
	}
	if results[1].Level != "error" || results[2].Level != "warning" || results[3].Level != "note" || results[4].Level != "note" {
		t.Errorf("unexpected result levels: %+v", results)
	}
	if !strings.HasPrefix(results[3].Message.Text, "[web] ") {
		t.Errorf("expected [web] prefix fallback from ServiceReport.Service, got %q", results[3].Message.Text)
	}
}

func TestRenderSARIFZeroFindingsAndEmptyFooter(t *testing.T) {
	rep := diff.Report{
		Mode:        "check",
		ComposePath: "compose.yaml",
		Platform:    "linux/amd64",
		Services:    nil,
		Footer:      "",
		ExitCode:    0,
	}

	var buf bytes.Buffer
	if err := Render(&buf, "sarif", rep, false); err != nil {
		t.Fatalf("Render(sarif) failed: %v", err)
	}
	raw := buf.String()
	if !strings.Contains(raw, `"results": []`) {
		t.Fatalf("expected non-null empty results array, got:\n%s", raw)
	}
	if !strings.Contains(raw, `"rules": []`) {
		t.Fatalf("expected non-null empty rules array, got:\n%s", raw)
	}

	var doc parsedSARIFLog
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatalf("invalid SARIF JSON: %v", err)
	}
	if doc.Runs[0].Tool.Driver.FullDescription.Text != diff.MandatoryFooter {
		t.Fatalf("fullDescription.text = %q, want MandatoryFooter", doc.Runs[0].Tool.Driver.FullDescription.Text)
	}
	if doc.Runs[0].Results == nil || len(doc.Runs[0].Results) != 0 {
		t.Fatalf("expected non-nil empty results slice, got %#v", doc.Runs[0].Results)
	}
}

func TestRenderSARIFArtifactLocationsAndBackslashNormalization(t *testing.T) {
	cases := []struct {
		name        string
		composePath string
		svcFile     string
		svcName     string
		wantURI     string
		wantPrefix  string
	}{
		{
			name:        "multi-stack ServiceReport.ComposeFile with Windows backslashes",
			composePath: `stacks`,
			svcFile:     `stacks\immich\compose.yaml`,
			svcName:     "immich/server",
			wantURI:     "stacks/immich/compose.yaml",
			wantPrefix:  "[immich/server] ",
		},
		{
			name:        "multi-file -f comma-separated ComposePath fallback",
			composePath: `infra\base.yaml, infra\override.yaml`,
			svcFile:     "",
			svcName:     "api",
			wantURI:     "infra/base.yaml",
			wantPrefix:  "[api] ",
		},
		{
			name:        "standalone diff default compose.yaml and no service prefix",
			composePath: "",
			svcFile:     "",
			svcName:     "",
			wantURI:     "compose.yaml",
			wantPrefix:  "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rep := diff.Report{
				Mode:        "check",
				ComposePath: tc.composePath,
				Platform:    "linux/amd64",
				Services: []diff.ServiceReport{{
					Service:     tc.svcName,
					ComposeFile: tc.svcFile,
					OldRef:      "app:1",
					NewRef:      "app:2",
					Findings: []diff.Finding{{
						RuleID:   "CMD_CHANGED",
						Severity: diff.SeverityInfo,
						Service:  tc.svcName,
						Summary:  "Default CMD changed",
						Impact:   "Startup command changed.",
						DocsURL:  diff.DocsURLFor("CMD_CHANGED"),
					}},
				}},
			}

			var buf bytes.Buffer
			if err := Render(&buf, "sarif", rep, false); err != nil {
				t.Fatalf("Render(sarif) failed: %v", err)
			}

			var doc parsedSARIFLog
			if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
				t.Fatalf("invalid SARIF JSON: %v", err)
			}

			res := doc.Runs[0].Results[0]
			if len(res.Locations) != 1 {
				t.Fatalf("len(locations) = %d, want 1", len(res.Locations))
			}
			gotURI := res.Locations[0].PhysicalLocation.ArtifactLocation.URI
			if gotURI != tc.wantURI {
				t.Errorf("artifactLocation.uri = %q, want %q", gotURI, tc.wantURI)
			}
			if tc.wantPrefix != "" {
				if !strings.HasPrefix(res.Message.Text, tc.wantPrefix) {
					t.Errorf("message.text = %q, want prefix %q", res.Message.Text, tc.wantPrefix)
				}
			} else if strings.HasPrefix(res.Message.Text, "[") {
				t.Errorf("did not expect service prefix in standalone diff message: %q", res.Message.Text)
			}
		})
	}
}
