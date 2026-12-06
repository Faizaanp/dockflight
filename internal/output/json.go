package output

import (
	"encoding/json"
	"io"

	"github.com/faizaanp/dockflight/internal/diff"
)

func renderJSON(w io.Writer, report diff.Report) error {
	if report.Services == nil {
		report.Services = []diff.ServiceReport{}
	} else {
		services := make([]diff.ServiceReport, len(report.Services))
		copy(services, report.Services)
		report.Services = services
	}
	for i := range report.Services {
		if report.Services[i].Findings == nil {
			report.Services[i].Findings = []diff.Finding{}
		}
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(report)
}
