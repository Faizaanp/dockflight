package output

import (
	"fmt"
	"io"
	"strings"

	"github.com/faizaanp/dockflight/internal/diff"
)

func renderMarkdown(w io.Writer, report diff.Report) error {
	var b strings.Builder
	b.WriteString("## `dockflight` Image Contract Report\n\n")
	if report.ComposePath != "" {
		fmt.Fprintf(&b, "Compose: `%s` · Platform: `%s`\n\n", sanitizeMarkdownCode(report.ComposePath), sanitizeMarkdownCode(report.Platform))
	} else {
		fmt.Fprintf(&b, "Platform: `%s`\n\n", sanitizeMarkdownCode(report.Platform))
	}
	b.WriteString("| Service | Current | Target | Status |\n|---|---|---|---|\n")
	if len(report.Services) == 0 {
		b.WriteString("| *(none)* | — | — | ✓ 0 issues |\n")
	} else {
		for _, s := range report.Services {
			svc := s.Service
			if svc == "" {
				svc = "(diff)"
			}
			fmt.Fprintf(&b, "| `%s` | `%s` | `%s` | %s |\n",
				sanitizeMarkdownCode(svc), sanitizeMarkdownCode(s.OldRef), sanitizeMarkdownCode(s.NewRef), statusSummary(s.Findings))
		}
	}
	b.WriteString("\n")
	for _, s := range report.Services {
		for _, f := range s.Findings {
			target := fmt.Sprintf("`%s → %s`", sanitizeMarkdownCode(f.OldRef), sanitizeMarkdownCode(f.NewRef))
			if f.Service != "" {
				target = fmt.Sprintf("**%s** (`%s → %s`)", sanitizeMarkdownText(f.Service), sanitizeMarkdownCode(f.OldRef), sanitizeMarkdownCode(f.NewRef))
			}
			fmt.Fprintf(&b, "### [%s] %s — [`%s`](%s)\n", f.Severity.String(), target, sanitizeMarkdownCode(f.RuleID), sanitizeLine(f.DocsURL))
			for _, ev := range f.Evidence {
				fmt.Fprintf(&b, "- %s\n", sanitizeMarkdownEvidence(ev))
			}
			if f.ComposeCollide != "" {
				fmt.Fprintf(&b, "- **Collides with:** %s\n", sanitizeMarkdownText(f.ComposeCollide))
			}
			fmt.Fprintf(&b, "- **Impact:** %s\n", sanitizeMarkdownText(f.Impact))
			if f.Fix != "" {
				fmt.Fprintf(&b, "- **Fix:** %s\n", sanitizeMarkdownText(f.Fix))
			}
			b.WriteString("\n")
		}
	}
	b.WriteString("---\n")
	for _, line := range strings.Split(strings.TrimSpace(report.Footer), "\n") {
		fmt.Fprintf(&b, "_%s_  \n", line)
	}
	_, err := io.WriteString(w, b.String())
	return err
}
