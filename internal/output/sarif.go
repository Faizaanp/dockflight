package output

import (
	"crypto/sha256"
	"encoding/hex"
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
	RuleID              string            `json:"ruleId"`
	Level               string            `json:"level"`
	Message             sarifMessage      `json:"message"`
	Locations           []sarifLocation   `json:"locations,omitempty"`
	PartialFingerprints map[string]string `json:"partialFingerprints,omitempty"`
}

type sarifLocation struct {
	PhysicalLocation sarifPhysicalLocation `json:"physicalLocation"`
}

type sarifPhysicalLocation struct {
	ArtifactLocation sarifArtifactLocation `json:"artifactLocation"`
	Region           *sarifRegion          `json:"region,omitempty"`
}

type sarifRegion struct {
	StartLine int `json:"startLine"`
}

type sarifArtifactLocation struct {
	URI string `json:"uri"`
}

type sarifRuleAccumulator struct {
	maxSev  diff.Severity
	summary string
	helpURI string
}

var genericRuleDescriptions = map[string]string{
	"PLATFORM_DROPPED":             "Target container platform dropped from image",
	"DATA_PATH_OUTSIDE_MOUNT":      "Container data path moved outside Compose mount",
	"VOLUME_PATH_CHANGED":          "Image declared VOLUME paths changed",
	"USER_UID_CHANGED":             "Container runtime USER/UID changed with mounted storage",
	"ENTRYPOINT_CHANGED":           "Image ENTRYPOINT changed",
	"ENV_DEFAULT_CHANGED":          "Image default environment variable changed",
	"ENV_DEFAULT_REMOVED":          "Image default environment variable removed",
	"EXPOSED_PORT_CHANGED":         "Image declared EXPOSE port removed or changed",
	"HEALTHCHECK_CHANGED":          "Image HEALTHCHECK changed with dependent services",
	"WORKDIR_CHANGED":              "Image WORKDIR changed with relative command path",
	"CMD_CHANGED":                  "Image default CMD changed",
	"STOPSIGNAL_CHANGED":           "Image STOPSIGNAL changed",
	"MAJOR_VERSION_BUMP":           "Image major version bumped",
	"IMAGE_REPO_CHANGED":           "Service switched upstream image repository",
	"UNPINNED_TAG":                 "Image uses unpinned :latest or untagged reference",
	"BASE_OS_SHIFT":                "Image base OS/libc family shifted",
	"RELEASE_NOTES_ADVISORY":       "Upstream release notes mention breaking changes",
	"KB_NEXTCLOUD_SKIPPED_MAJOR":   "Nextcloud forbids skipping major versions or downgrading across majors",
	"KB_TRAEFIK_V2_TO_V3":          "Traefik v3 removed v2 router matcher syntax",
	"KB_POSTGRES_PGVECTOR_IMMICH":  "Immich v1.133.0+ requires VectorChord Postgres extension migration",
	"KB_AUTHENTIK_REDIS_REMOVAL":   "Authentik 2025.10+ removed the external Redis dependency",
	"KB_AUTHELIA_V4_38_CONFIG":     "Authelia 4.38+ deprecated legacy YAML/env config keys",
	"KB_KEYCLOAK_QUARKUS_HOSTNAME": "Keycloak 25+ replaced legacy hostname options with hostname v2",
	"KB_PAPERLESS_NGX_REDIS":       "Paperless-ngx v2+ changed env/broker config and dropped ARMv7",
	"KB_GITEA_ROOTLESS_PATHS":      "Gitea standard vs -rootless path and UID break",
	"KB_GRAFANA_ANGULAR_REMOVED":   "Grafana 11 removed legacy AngularJS plugin and panel support",
	"KB_MARIADB_AUTO_UPGRADE":      "MariaDB 11+ requires MARIADB_AUTO_UPGRADE=1 from 10.x",
}

func renderSARIF(w io.Writer, report diff.Report) error {
	footer := report.Footer
	if strings.TrimSpace(footer) == "" {
		footer = diff.MandatoryFooter
	}

	ruleMap := make(map[string]*sarifRuleAccumulator)
	results := make([]sarifResult, 0)

	for _, s := range report.Services {
		uri := resolveSARIFArtifactURI(report.Mode, s.ComposeFile, report.ComposePath)
		for _, f := range s.Findings {
			acc, exists := ruleMap[f.RuleID]
			if !exists {
				desc := genericRuleDescriptions[f.RuleID]
				if desc == "" {
					desc = sanitizeLine(strings.TrimSpace(f.Summary))
				}
				acc = &sarifRuleAccumulator{
					maxSev:  f.Severity,
					summary: desc,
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

			var locs []sarifLocation
			if uri != "" {
				locs = []sarifLocation{{
					PhysicalLocation: sarifPhysicalLocation{
						ArtifactLocation: sarifArtifactLocation{URI: uri},
						Region:           &sarifRegion{StartLine: 1},
					},
				}}
			}

			svcName := strings.TrimSpace(f.Service)
			if svcName == "" {
				svcName = strings.TrimSpace(s.Service)
			}

			results = append(results, sarifResult{
				RuleID:    f.RuleID,
				Level:     sarifLevel(f.Severity),
				Message:   sarifMessage{Text: formatSARIFMessage(s, f)},
				Locations: locs,
				PartialFingerprints: map[string]string{
					"primaryLocationLineHash": computeSARIFFingerprint(f.RuleID, uri, svcName, f.Summary),
				},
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

func computeSARIFFingerprint(ruleID, uri, service, summary string) string {
	h := sha256.New()
	for _, p := range []string{ruleID, uri, service, summary} {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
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

func formatSARIFMessage(s diff.ServiceReport, f diff.Finding) string {
	summary := sanitizeLine(strings.TrimSpace(f.Summary))
	impact := sanitizeLine(strings.TrimSpace(f.Impact))

	oldRef := sanitizeLine(strings.TrimSpace(f.OldRef))
	if oldRef == "" {
		oldRef = sanitizeLine(strings.TrimSpace(s.OldRef))
	}
	newRef := sanitizeLine(strings.TrimSpace(f.NewRef))
	if newRef == "" {
		newRef = sanitizeLine(strings.TrimSpace(s.NewRef))
	}
	refSpan := ""
	if oldRef != "" && newRef != "" {
		refSpan = " (" + oldRef + " -> " + newRef + ")"
	}

	var body string
	switch {
	case summary != "" && impact != "":
		body = summary + refSpan + " — " + impact
	case summary != "":
		body = summary + refSpan
	case impact != "":
		body = impact + refSpan
	default:
		body = f.RuleID + refSpan
	}

	if len(f.Evidence) > 0 {
		var evParts []string
		for i, ev := range f.Evidence {
			if i >= 3 {
				break
			}
			if cleanEv := sanitizeLine(strings.TrimSpace(ev)); cleanEv != "" {
				evParts = append(evParts, cleanEv)
			}
		}
		if len(evParts) > 0 {
			body += " Evidence: " + strings.Join(evParts, "; ")
		}
	}

	svc := strings.TrimSpace(f.Service)
	if svc == "" {
		svc = strings.TrimSpace(s.Service)
	}
	if svc != "" {
		return "[" + sanitizeLine(svc) + "] " + body
	}
	return body
}

func resolveSARIFArtifactURI(mode, serviceComposeFile, reportComposePath string) string {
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
		if strings.EqualFold(strings.TrimSpace(mode), "diff") {
			return "" // Do not fabricate a fake compose.yaml in standalone diff mode
		}
		raw = "compose.yaml"
	}
	return strings.ReplaceAll(sanitizeLine(raw), "\\", "/")
}
