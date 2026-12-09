package output

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/charmbracelet/lipgloss"
	"github.com/faizaanp/dockflight/internal/diff"
)

func renderTable(w io.Writer, report diff.Report, color bool) error {
	critStyle := lipgloss.NewStyle()
	highStyle := lipgloss.NewStyle()
	dimStyle := lipgloss.NewStyle()
	if color {
		critStyle = critStyle.Foreground(lipgloss.Color("9")).Bold(true)
		highStyle = highStyle.Foreground(lipgloss.Color("11")).Bold(true)
		dimStyle = dimStyle.Foreground(lipgloss.Color("8"))
	}

	var b strings.Builder
	if report.Mode == "check" {
		composePath := report.ComposePath
		if composePath == "" {
			composePath = "compose.yaml"
		}
		fmt.Fprintf(&b, "\nScanning %s (%d targeted service(s), platform: %s)...\n\n",
			sanitizeLine(composePath), len(report.Services), sanitizeLine(report.Platform))
	} else {
		fmt.Fprintf(&b, "\nDiffing OCI image contracts (platform: %s)...\n\n", sanitizeLine(report.Platform))
	}

	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  SERVICE\tCURRENT\tTARGET\tSTATUS")
	if len(report.Services) == 0 {
		fmt.Fprintln(tw, "  (none)\t-\t-\t✓ 0 issues")
	} else {
		for _, s := range report.Services {
			svc := s.Service
			if svc == "" {
				svc = "-"
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n",
				sanitizeLine(svc), sanitizeLine(formatRefWithSrc(s.OldRef, s.OldSrc)), sanitizeLine(formatRefWithSrc(s.NewRef, s.NewSrc)), statusSummary(s.Findings))
		}
	}
	_ = tw.Flush()
	b.WriteString("\n─────────────────────────────────────────────────────────────────────\n")

	for _, s := range report.Services {
		for _, f := range s.Findings {
			badge := fmt.Sprintf("[%s]", f.Severity.String())
			sym := "•"
			switch f.Severity {
			case diff.SeverityCritical:
				sym = "✗"
				badge = critStyle.Render(badge)
			case diff.SeverityHigh, diff.SeverityMedium:
				sym = "!"
				badge = highStyle.Render(badge)
			}
			scope := fmt.Sprintf("(%s -> %s)", sanitizeLine(f.OldRef), sanitizeLine(f.NewRef))
			if f.Service != "" {
				scope = fmt.Sprintf("%s (%s -> %s)", sanitizeLine(f.Service), sanitizeLine(f.OldRef), sanitizeLine(f.NewRef))
			}
			fmt.Fprintf(&b, "%s %s %s — %s\n", sym, badge, scope, sanitizeLine(f.RuleID))
			for _, ev := range f.Evidence {
				fmt.Fprintf(&b, "  • %s\n", sanitizeLine(ev))
			}
			if f.ComposeCollide != "" {
				fmt.Fprintf(&b, "  • Collides with %s\n", sanitizeLine(f.ComposeCollide))
			}
			fmt.Fprintf(&b, "  → Impact: %s\n", sanitizeLine(f.Impact))
			if f.Fix != "" {
				fmt.Fprintf(&b, "  → Fix: %s\n", sanitizeLine(f.Fix))
			}
			fmt.Fprintf(&b, "  → Docs: %s\n\n", sanitizeLine(f.DocsURL))
		}
	}

	b.WriteString(dimStyle.Render(strings.TrimSpace(report.Footer)))
	b.WriteByte('\n')
	fmt.Fprintf(&b, "Exit code: %d\n", report.ExitCode)
	_, err := io.WriteString(w, b.String())
	return err
}

func formatRefWithSrc(ref, src string) string {
	if src != "" {
		return fmt.Sprintf("%s (%s)", ref, src)
	}
	return ref
}
