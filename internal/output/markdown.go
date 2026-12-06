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
		fmt.Fprintf(&b, "Compose: `%s` · Platform: `%s`\n\n", report.ComposePath, report.Platform)
	} else {
		fmt.Fprintf(&b, "Platform: `%s`\n\n", report.Platform)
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
			fmt.Fprintf(&b, "| `%s` | `%s` | `%s` | %s |\n", svc, s.OldRef, s.NewRef, statusSummary(s.Findings))
		}
	}
	b.WriteString("\n")
	for _, s := range report.Services {
		for _, f := range s.Findings {
			target := fmt.Sprintf("`%s → %s`", f.OldRef, f.NewRef)
			if f.Service != "" {
				target = fmt.Sprintf("**%s** (`%s → %s`)", f.Service, f.OldRef, f.NewRef)
			}
			fmt.Fprintf(&b, "### [%s] %s — [`%s`](%s)\n", f.Severity.String(), target, f.RuleID, f.DocsURL)
			for _, ev := range f.Evidence {
				fmt.Fprintf(&b, "- %s\n", ev)
			}
			if f.ComposeCollide != "" {
				fmt.Fprintf(&b, "- **Collides with:** %s\n", f.ComposeCollide)
			}
			fmt.Fprintf(&b, "- **Impact:** %s\n", f.Impact)
			if f.Fix != "" {
				fmt.Fprintf(&b, "- **Fix:** %s\n", f.Fix)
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
