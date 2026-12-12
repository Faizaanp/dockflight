package output

import (
	"fmt"
	"io"
	"strings"

	"github.com/faizaanp/dockflight/internal/diff"
)

// ValidateFormat checks whether format is supported before performing any I/O.
func ValidateFormat(format string) error {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "table", "json", "markdown", "md", "sarif":
		return nil
	default:
		return fmt.Errorf("unsupported --format %q: expected table, json, markdown, or sarif", format)
	}
}

// sanitizeLine strips/replaces control characters, newlines, and ANSI ESC bytes
// from untrusted OCI metadata so it cannot spoof extra lines or terminal escapes.
func sanitizeLine(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\r' || c == '\n' || c == '\t' {
			b.WriteByte(' ')
			continue
		}
		if c < 0x20 || c == 0x7f {
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// sanitizeMarkdownText neutralizes line breaks, control characters, and raw HTML tags/comments
// in untrusted OCI metadata rendered into GitHub PR comments.
func sanitizeMarkdownText(s string) string {
	return strings.ReplaceAll(sanitizeLine(s), "<", "&lt;")
}

// sanitizeMarkdownEvidence neutralizes HTML tags, markdown links/images, and backticks
// in untrusted OCI evidence strings rendered into GitHub PR comments.
func sanitizeMarkdownEvidence(s string) string {
	s = sanitizeMarkdownText(s)
	s = strings.ReplaceAll(s, "[", `\[`)
	s = strings.ReplaceAll(s, "]", `\]`)
	s = strings.ReplaceAll(s, "`", `\`+"`")
	return s
}

// sanitizeMarkdownCode sanitizes untrusted text placed inside inline code / table cells.
func sanitizeMarkdownCode(s string) string {
	s = sanitizeMarkdownText(s)
	s = strings.ReplaceAll(s, "|", `\|`)
	s = strings.ReplaceAll(s, "`", "'")
	return s
}

// Render formats report into w using the requested format ("table", "json", "markdown", or "sarif").
// It ensures the mandatory scope-honesty footer is always populated.
func Render(w io.Writer, format string, report diff.Report, color bool) error {
	if err := ValidateFormat(format); err != nil {
		return err
	}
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
	case "sarif":
		return renderSARIF(w, report)
	default:
		return fmt.Errorf("unsupported --format %q: expected table, json, markdown, or sarif", format)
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
