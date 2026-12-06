package output

import (
	"fmt"
	"io"
	"strings"

	"github.com/faizaanp/dockflight/internal/diff"
)

// Render formats report into w using the requested format ("table", "json", or "markdown").
// It ensures the mandatory scope-honesty footer is always populated.
func Render(w io.Writer, format string, report diff.Report, color bool) error {
	if strings.TrimSpace(report.Footer) == "" {
		report.Footer = diff.MandatoryFooter
	}
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "table":
		return renderTable(w, report, color)
	case "json":
		return renderJSON(w, report)
	case "markdown", "md":
		return renderMarkdown(w, report)
	default:
		return fmt.Errorf("unsupported --format %q: expected table, json, or markdown", format)
	}
}

func statusSummary(findings []diff.Finding) string {
	counts := map[diff.Severity]int{}
	for _, f := range findings {
		counts[f.Severity]++
	}
	var parts []string
	for _, sev := range []diff.Severity{
		diff.SeverityCritical,
		diff.SeverityHigh,
		diff.SeverityMedium,
		diff.SeverityInfo,
	} {
		if n := counts[sev]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, sev.String()))
		}
	}
	if len(parts) == 0 {
		return "✓ 0 issues"
	}
	prefix := "• "
	if counts[diff.SeverityCritical] > 0 {
		prefix = "✗ "
	} else if counts[diff.SeverityHigh] > 0 || counts[diff.SeverityMedium] > 0 {
		prefix = "! "
	}
	return prefix + strings.Join(parts, ", ")
}
