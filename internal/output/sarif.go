package output

import (
	"encoding/json"
	"io"
	"sort"
	"strings"

	"github.com/faizaanp/dockflight/internal/diff"
)

const (
	sarifSchemaURL    = "https://json.schemastore.org/sarif-2.1.0.json"
	sarifVersion      = "2.1.0"
	dockflightInfoURI = "https://github.com/faizaanp/dockflight"
)

type sarifLog struct {
	Schema  string     `json:"$schema"`
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool    sarifTool     `json:"tool"`
	Results []sarifResult `json:"results"`
}

type sarifTool struct {
	Driver sarifDriver `json:"driver"`
}

type sarifDriver struct {
	Name            string                     `json:"name"`
	InformationURI  string                     `json:"informationUri"`
	FullDescription sarifMessage               `json:"fullDescription"`
	Rules           []sarifReportingDescriptor `json:"rules"`
}

type sarifReportingDescriptor struct {
	ID                   string             `json:"id"`
	ShortDescription     sarifMessage       `json:"shortDescription"`
	HelpURI              string             `json:"helpUri"`
	DefaultConfiguration sarifConfiguration `json:"defaultConfiguration"`
}

type sarifConfiguration struct {
	Level string `json:"level"`
}

type sarifMessage struct {
	Text string `json:"text"`
}

type sarifResult struct {
	RuleID    string          `json:"ruleId"`
	Level     string          `json:"level"`
	Message   sarifMessage    `json:"message"`
	Locations []sarifLocation `json:"locations,omitempty"`
}

type sarifLocation struct {
	PhysicalLocation sarifPhysicalLocation `json:"physicalLocation"`
}

type sarifPhysicalLocation struct {
	ArtifactLocation sarifArtifactLocation `json:"artifactLocation"`
}

type sarifArtifactLocation struct {
	URI string `json:"uri"`
}

type sarifRuleAccumulator struct {
	maxSev  diff.Severity
	summary string
	helpURI string
}

func renderSARIF(w io.Writer, report diff.Report) error {
	footer := report.Footer
	if strings.TrimSpace(footer) == "" {
		footer = diff.MandatoryFooter
	}

	ruleMap := make(map[string]*sarifRuleAccumulator)
	results := make([]sarifResult, 0)

	for _, s := range report.Services {
		uri := resolveSARIFArtifactURI(s.ComposeFile, report.ComposePath)
		for _, f := range s.Findings {
			acc, exists := ruleMap[f.RuleID]
			if !exists {
				acc = &sarifRuleAccumulator{
					maxSev:  f.Severity,
					summary: sanitizeLine(strings.TrimSpace(f.Summary)),
					helpURI: sanitizeLine(strings.TrimSpace(f.DocsURL)),
				}
				ruleMap[f.RuleID] = acc
			} else {
				if f.Severity > acc.maxSev {
					acc.maxSev = f.Severity
				}
				if acc.summary == "" {
					if sum := sanitizeLine(strings.TrimSpace(f.Summary)); sum != "" {
						acc.summary = sum
					}
				}
				if acc.helpURI == "" {
					if u := sanitizeLine(strings.TrimSpace(f.DocsURL)); u != "" {
						acc.helpURI = u
					}
				}
			}

			results = append(results, sarifResult{
				RuleID:  f.RuleID,
				Level:   sarifLevel(f.Severity),
				Message: sarifMessage{Text: formatSARIFMessage(s.Service, f)},
				Locations: []sarifLocation{{
					PhysicalLocation: sarifPhysicalLocation{
						ArtifactLocation: sarifArtifactLocation{URI: uri},
					},
				}},
			})
		}
	}

	ruleIDs := make([]string, 0, len(ruleMap))
	for id := range ruleMap {
		ruleIDs = append(ruleIDs, id)
	}
	sort.Strings(ruleIDs)

	rules := make([]sarifReportingDescriptor, 0, len(ruleIDs))
	for _, id := range ruleIDs {
		acc := ruleMap[id]
		summary := acc.summary
		if summary == "" {
			summary = id
		}
		helpURI := acc.helpURI
		if helpURI == "" {
			helpURI = diff.DocsURLFor(id)
		}
		rules = append(rules, sarifReportingDescriptor{
			ID:               id,
			ShortDescription: sarifMessage{Text: summary},
			HelpURI:          helpURI,
			DefaultConfiguration: sarifConfiguration{
				Level: sarifLevel(acc.maxSev),
			},
		})
	}

	doc := sarifLog{
		Schema:  sarifSchemaURL,
		Version: sarifVersion,
		Runs: []sarifRun{{
			Tool: sarifTool{
				Driver: sarifDriver{
					Name:            "dockflight",
					InformationURI:  dockflightInfoURI,
					FullDescription: sarifMessage{Text: footer},
					Rules:           rules,
				},
			},
			Results: results,
		}},
	}

	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}

func sarifLevel(sev diff.Severity) string {
	switch sev {
	case diff.SeverityCritical, diff.SeverityHigh:
		return "error"
	case diff.SeverityMedium:
		return "warning"
	default:
		return "note"
	}
}

func formatSARIFMessage(serviceName string, f diff.Finding) string {
	summary := sanitizeLine(strings.TrimSpace(f.Summary))
	impact := sanitizeLine(strings.TrimSpace(f.Impact))

	var body string
	switch {
	case summary != "" && impact != "":
		body = summary + " — " + impact
	case summary != "":
		body = summary
	case impact != "":
		body = impact
	default:
		body = f.RuleID
	}

	svc := strings.TrimSpace(f.Service)
	if svc == "" {
		svc = strings.TrimSpace(serviceName)
	}
	if svc != "" {
		return "[" + sanitizeLine(svc) + "] " + body
	}
	return body
}

func resolveSARIFArtifactURI(serviceComposeFile, reportComposePath string) string {
	raw := strings.TrimSpace(serviceComposeFile)
	if raw == "" {
		cp := strings.TrimSpace(reportComposePath)
		if cp != "" {
			if idx := strings.Index(cp, ", "); idx >= 0 {
				raw = strings.TrimSpace(cp[:idx])
			} else if idx := strings.Index(cp, ","); idx >= 0 {
				raw = strings.TrimSpace(cp[:idx])
			} else {
				raw = cp
			}
		}
	}
	if raw == "" {
		raw = "compose.yaml"
	}
	return strings.ReplaceAll(sanitizeLine(raw), "\\", "/")
}
