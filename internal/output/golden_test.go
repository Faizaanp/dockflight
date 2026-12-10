package output

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/faizaanp/dockflight/internal/diff"
)

func sampleReport() diff.Report {
	return diff.Report{
		Mode:        "check",
		ComposePath: "compose.yaml",
		Platform:    "linux/amd64",
		Services: []diff.ServiceReport{{
			Service: "db",
			OldRef:  "postgres:17",
			OldSrc:  "remote",
			NewRef:  "postgres:18",
			NewSrc:  "remote",
			Findings: []diff.Finding{{
				RuleID:   "DATA_PATH_OUTSIDE_MOUNT",
				Severity: diff.SeverityCritical,
				Service:  "db",
				OldRef:   "postgres:17",
				NewRef:   "postgres:18",
				Summary:  "Data path PGDATA moved outside Compose mount",
				Evidence: []string{
					"Env default PGDATA changed: /var/lib/postgresql/data -> /var/lib/postgresql/18/docker",
					"Declared VOLUME changed: /var/lib/postgresql/data -> /var/lib/postgresql",
				},
				ComposeCollide: "compose.yaml mounts `/var/lib/postgresql/data`",
				Impact:         "Postgres 18+ entrypoint refuses to start when an old /var/lib/postgresql/data mount is present.",
				Fix:            "Back up first (`pg_dumpall`), then mount `/var/lib/postgresql`.",
				DocsURL:        diff.DocsURLFor("DATA_PATH_OUTSIDE_MOUNT"),
			}},
		}},
		Footer:   diff.MandatoryFooter,
		ExitCode: 2,
	}
}

func TestAllFormattersIncludeMandatoryFooterAndFindings(t *testing.T) {
	rep := sampleReport()
	for _, fmtName := range []string{"", "table", "json", "markdown", "md"} {
		t.Run("format_"+fmtName, func(t *testing.T) {
			var buf bytes.Buffer
			if err := Render(&buf, fmtName, rep, false); err != nil {
				t.Fatalf("Render(%q) failed: %v", fmtName, err)
			}
			out := buf.String()
			if !strings.Contains(out, "DATA_PATH_OUTSIDE_MOUNT") {
				t.Fatalf("format %q missing finding:\n%s", fmtName, out)
			}
			if !strings.Contains(out, "Checked: OCI image contract") || !strings.Contains(out, "Not checked: application config syntax") {
				t.Fatalf("format %q missing mandatory honesty footer:\n%s", fmtName, out)
			}
			if fmtName == "json" {
				if !strings.Contains(out, `"severity": "CRITICAL"`) {
					t.Fatalf("expected string severity in JSON output, got:\n%s", out)
				}
				var parsed diff.Report
				if err := json.Unmarshal(buf.Bytes(), &parsed); err != nil {
					t.Fatalf("invalid JSON output: %v\n%s", err, out)
				}
				if parsed.ExitCode != 2 {
					t.Fatalf("parsed.ExitCode = %d, want 2", parsed.ExitCode)
				}
				if parsed.Footer != diff.MandatoryFooter {
					t.Fatalf("parsed.Footer = %q, want %q", parsed.Footer, diff.MandatoryFooter)
				}
				if len(parsed.Services) != 1 || len(parsed.Services[0].Findings) != 1 {
					t.Fatalf("unexpected parsed services/findings: %+v", parsed.Services)
				}
			}
		})
	}
}

func TestRenderPopulatesEmptyFooterAndIsDeterministic(t *testing.T) {
	rep := sampleReport()
	rep.Footer = ""
	for _, fmtName := range []string{"table", "json", "markdown"} {
		var first, second bytes.Buffer
		if err := Render(&first, fmtName, rep, false); err != nil {
			t.Fatalf("Render(%s) first call failed: %v", fmtName, err)
		}
		if err := Render(&second, fmtName, rep, false); err != nil {
			t.Fatalf("Render(%s) second call failed: %v", fmtName, err)
		}
		if first.String() != second.String() {
			t.Fatalf("format %s output is not deterministic:\nfirst:\n%s\nsecond:\n%s", fmtName, first.String(), second.String())
		}
		if !strings.Contains(first.String(), "Not checked: application config syntax") {
			t.Fatalf("format %s failed to auto-populate mandatory footer:\n%s", fmtName, first.String())
		}
	}
}

func TestStandaloneDiffModeFormatting(t *testing.T) {
	rep := diff.Report{
		Mode:     "diff",
		Platform: "linux/amd64",
		Services: []diff.ServiceReport{{
			Service: "",
			OldRef:  "alpine:3.19",
			OldSrc:  "cache",
			NewRef:  "alpine:3.20",
			NewSrc:  "remote",
			Findings: []diff.Finding{{
				RuleID:   "CMD_CHANGED",
				Severity: diff.SeverityInfo,
				Service:  "",
				OldRef:   "alpine:3.19",
				NewRef:   "alpine:3.20",
				Summary:  "Default CMD changed",
				Evidence: []string{"CMD changed: [/bin/sh] -> [sh]"},
				Impact:   "Default startup arguments changed when no custom command is supplied.",
				DocsURL:  diff.DocsURLFor("CMD_CHANGED"),
			}},
		}},
		ExitCode: 0,
	}

	var tableBuf, jsonBuf, mdBuf bytes.Buffer
	if err := Render(&tableBuf, "table", rep, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tableBuf.String(), "Diffing OCI image contracts") || !strings.Contains(tableBuf.String(), "(alpine:3.19 -> alpine:3.20)") {
		t.Fatalf("unexpected standalone table output:\n%s", tableBuf.String())
	}

	if err := Render(&jsonBuf, "json", rep, false); err != nil {
		t.Fatal(err)
	}
	var parsed diff.Report
	if err := json.Unmarshal(jsonBuf.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Mode != "diff" || parsed.Services[0].Service != "" || parsed.Services[0].Findings[0].RuleID != "CMD_CHANGED" {
		t.Fatalf("unexpected standalone JSON round-trip: %+v", parsed)
	}

	if err := Render(&mdBuf, "markdown", rep, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(mdBuf.String(), "`(diff)`") || !strings.Contains(mdBuf.String(), "CMD_CHANGED") {
		t.Fatalf("unexpected standalone markdown output:\n%s", mdBuf.String())
	}
}

func TestEmptyServicesAndZeroFindingsHandling(t *testing.T) {
	// Case 1: Empty / nil Services slice (e.g., --base-file with zero changed images)
	emptyRep := diff.Report{
		Mode:        "check",
		ComposePath: "compose.yaml",
		Platform:    "linux/amd64",
		Services:    nil,
		ExitCode:    0,
	}

	var jsonBuf bytes.Buffer
	if err := Render(&jsonBuf, "json", emptyRep, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(jsonBuf.String(), `"services": []`) {
		t.Fatalf("expected empty services array in JSON, got:\n%s", jsonBuf.String())
	}
	var parsed diff.Report
	if err := json.Unmarshal(jsonBuf.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Services == nil || len(parsed.Services) != 0 {
		t.Fatalf("expected non-nil empty services slice on JSON round-trip, got %#v", parsed.Services)
	}

	for _, fmtName := range []string{"table", "markdown"} {
		var buf bytes.Buffer
		if err := Render(&buf, fmtName, emptyRep, false); err != nil {
			t.Fatalf("Render(%s) failed: %v", fmtName, err)
		}
		out := buf.String()
		if !strings.Contains(out, "0 issues") {
			t.Fatalf("expected clean 0 issues summary in %s output:\n%s", fmtName, out)
		}
		if !strings.Contains(out, "Not checked: application config syntax") {
			t.Fatalf("missing mandatory footer in empty %s output:\n%s", fmtName, out)
		}
	}

	// Case 2: Service present with nil Findings slice
	cleanSvcRep := diff.Report{
		Mode:        "check",
		ComposePath: "compose.yaml",
		Platform:    "linux/amd64",
		Services: []diff.ServiceReport{{
			Service:  "app",
			OldRef:   "nginx:1.25",
			OldSrc:   "remote",
			NewRef:   "nginx:1.25",
			NewSrc:   "remote",
			Findings: nil,
		}},
		ExitCode: 0,
	}
	jsonBuf.Reset()
	if err := Render(&jsonBuf, "json", cleanSvcRep, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(jsonBuf.String(), `"findings": []`) {
		t.Fatalf("expected empty findings array in JSON, got:\n%s", jsonBuf.String())
	}
}

func TestInvalidFormatReturnsError(t *testing.T) {
	var buf bytes.Buffer
	err := Render(&buf, "xml", sampleReport(), false)
	if err == nil {
		t.Fatal("expected error for unsupported format")
	}
	if !strings.Contains(err.Error(), "unsupported --format") {
		t.Fatalf("unexpected error message: %v", err)
	}
}

func TestTableColorRendering(t *testing.T) {
	var buf bytes.Buffer
	if err := Render(&buf, "table", sampleReport(), true); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, "DATA_PATH_OUTSIDE_MOUNT") || !strings.Contains(out, "Exit code: 2") {
		t.Fatalf("unexpected colored table output:\n%s", out)
	}
}

func TestUntrustedMetadataSanitization(t *testing.T) {
	rep := diff.Report{
		Mode:        "check",
		ComposePath: "compose.yaml\n<script>bad</script>",
		Platform:    "linux/amd64",
		Services: []diff.ServiceReport{{
			Service: "web\x1b[31m",
			OldRef:  "app:1",
			NewRef:  "app:2",
			Findings: []diff.Finding{{
				RuleID:   "ENV_DEFAULT_CHANGED",
				Severity: diff.SeverityMedium,
				Service:  "web",
				OldRef:   "app:1",
				NewRef:   "app:2",
				Evidence: []string{"ENV FOO changed: a -> b\n✗ [CRITICAL] spoofed\x1b[31m<script>alert(1)</script>"},
				Impact:   "impact <!-- hidden -->",
				DocsURL:  diff.DocsURLFor("ENV_DEFAULT_CHANGED"),
			}},
		}},
		ExitCode: 0,
	}

	var tblBuf, mdBuf bytes.Buffer
	if err := Render(&tblBuf, "table", rep, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(tblBuf.String(), "\x1b") || strings.Contains(tblBuf.String(), "\n✗ [CRITICAL] spoofed") {
		t.Fatalf("table output did not sanitize newline/ANSI:\n%s", tblBuf.String())
	}

	if err := Render(&mdBuf, "markdown", rep, false); err != nil {
		t.Fatal(err)
	}
	md := mdBuf.String()
	if strings.Contains(md, "<script>") || strings.Contains(md, "<!-- hidden -->") {
		t.Fatalf("markdown output did not escape HTML tags/comments:\n%s", md)
	}
	if !strings.Contains(md, "&lt;script>") || !strings.Contains(md, "a -> b") {
		t.Fatalf("markdown output should escape '<' while preserving '->':\n%s", md)
	}

	// Markdown evidence must escape [links](url) and backticks
	linkRep := diff.Report{
		Mode:     "diff",
		Platform: "linux/amd64",
		Services: []diff.ServiceReport{{
			OldRef: "a:1", NewRef: "a:2",
			Findings: []diff.Finding{{
				RuleID:   "ENV_DEFAULT_CHANGED",
				Severity: diff.SeverityMedium,
				OldRef:   "a:1", NewRef: "a:2",
				Evidence: []string{"ENV X changed: a -> [click](https://evil.example) `code`"},
				Impact:   "changed",
				DocsURL:  diff.DocsURLFor("ENV_DEFAULT_CHANGED"),
			}},
		}},
	}
	var linkBuf bytes.Buffer
	if err := Render(&linkBuf, "markdown", linkRep, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(linkBuf.String(), "[click](https://evil.example)") || strings.Contains(linkBuf.String(), "`code`") {
		t.Fatalf("markdown evidence did not escape links/backticks:\n%s", linkBuf.String())
	}
}
