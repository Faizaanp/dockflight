package diff

import (
	"encoding/json"
	"fmt"
	"strings"
)

const DocsBaseURL = "https://github.com/faizaanp/dockflight/blob/main/docs/rules/"

func DocsURLFor(ruleID string) string {
	return DocsBaseURL + ruleID + ".md"
}

// Severity orders findings from lowest (Info) to highest (Critical).
type Severity int

const (
	SeverityInfo Severity = iota
	SeverityMedium
	SeverityHigh
	SeverityCritical
)

func (s Severity) String() string {
	switch s {
	case SeverityCritical:
		return "CRITICAL"
	case SeverityHigh:
		return "HIGH"
	case SeverityMedium:
		return "MEDIUM"
	default:
		return "INFO"
	}
}

// MarshalJSON encodes Severity as its canonical uppercase string ("INFO", "MEDIUM", "HIGH", "CRITICAL").
func (s Severity) MarshalJSON() ([]byte, error) {
	return json.Marshal(s.String())
}

// UnmarshalJSON decodes Severity from either its string name or legacy integer value (0-3).
func (s *Severity) UnmarshalJSON(data []byte) error {
	var str string
	if err := json.Unmarshal(data, &str); err == nil {
		switch strings.ToUpper(strings.TrimSpace(str)) {
		case "INFO":
			*s = SeverityInfo
		case "MEDIUM":
			*s = SeverityMedium
		case "HIGH":
			*s = SeverityHigh
		case "CRITICAL":
			*s = SeverityCritical
		default:
			return fmt.Errorf("unknown severity %q", str)
		}
		return nil
	}
	var num int
	if err := json.Unmarshal(data, &num); err == nil {
		if num < int(SeverityInfo) || num > int(SeverityCritical) {
			return fmt.Errorf("severity out of range: %d", num)
		}
		*s = Severity(num)
		return nil
	}
	return fmt.Errorf("invalid severity JSON: %s", string(data))
}

// PlatformSpec represents a normalized OCI target platform (e.g., linux/amd64, linux/arm64/v8).
type PlatformSpec struct {
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	Variant string `json:"variant,omitempty"`
}

// HealthcheckSpec captures normalized OCI healthcheck metadata.
type HealthcheckSpec struct {
	Test        []string `json:"test,omitempty"`
	Disabled    bool     `json:"disabled,omitempty"`
	IntervalNS  int64    `json:"interval_ns,omitempty"`
	TimeoutNS   int64    `json:"timeout_ns,omitempty"`
	StartPeriod int64    `json:"start_period_ns,omitempty"`
	Retries     int      `json:"retries,omitempty"`
}

// ImageSnapshot is the normalized, layer-free OCI metadata contract of one image reference.
type ImageSnapshot struct {
	Ref                string            `json:"ref"`                 // User-supplied ref, e.g. "postgres:18"
	Registry           string            `json:"registry"`            // Normalized registry host
	Repository         string            `json:"repository"`          // Normalized repo, e.g. "library/postgres"
	Tag                string            `json:"tag,omitempty"`       // Empty if digest-only ref
	HasExplicitTag     bool              `json:"has_explicit_tag"`    // False when bare "postgres" defaulted to "latest"
	IsDigestPinned     bool              `json:"is_digest_pinned"`    // True when "@sha256:..." was supplied
	IndexDigest        string            `json:"index_digest"`        // Top-level manifest/index sha256
	ManifestDigest     string            `json:"manifest_digest"`     // Platform-specific manifest sha256 (empty if platform missing)
	Source             string            `json:"source"`              // "remote" | "cache" | "daemon" (v0.3)
	IsMultiArch        bool              `json:"is_multi_arch"`       // True if top-level descriptor was an OCI/Docker index
	TargetPlatform     PlatformSpec      `json:"target_platform"`     // Requested --platform
	PlatformSupported  bool              `json:"platform_supported"`  // False triggers PLATFORM_DROPPED
	AvailablePlatforms []PlatformSpec    `json:"available_platforms"` // Populated on multi-arch index or single config
	OS                 string            `json:"os"`                  // From ConfigFile.OS
	Architecture       string            `json:"architecture"`        // From ConfigFile.Architecture
	Variant            string            `json:"variant,omitempty"`   // From ConfigFile.Variant
	Env                map[string]string `json:"env"`                 // Image default ENV key -> value
	User               string            `json:"user"`                // Raw Config.User ("" | "999" | "999:999" | "postgres")
	Entrypoint         []string          `json:"entrypoint"`          // Config.Entrypoint
	Cmd                []string          `json:"cmd"`                 // Config.Cmd
	WorkingDir         string            `json:"working_dir"`         // Config.WorkingDir
	Volumes            map[string]bool   `json:"volumes"`             // Cleaned POSIX paths from Config.Volumes
	ExposedPorts       map[string]bool   `json:"exposed_ports"`       // Normalized "<port>/<proto>", e.g. "5432/tcp"
	StopSignal         string            `json:"stop_signal"`         // Raw Config.StopSignal ("" normalized to SIGTERM in rule)
	Healthcheck        *HealthcheckSpec  `json:"healthcheck,omitempty"`
	Labels             map[string]string `json:"labels,omitempty"` // OCI labels (used for source repo in v0.2 & base-OS in v0.4)
}

// MountSpec represents one normalized Compose service mount.
type MountSpec struct {
	Target string `json:"target"` // POSIX path.Clean target inside container
	Type   string `json:"type"`   // "bind" | "volume" | "tmpfs"
}

// ServiceSpec holds the secret-free Compose configuration for one service.
// CRITICAL: Never add container env values to this struct—keys only!
type ServiceSpec struct {
	Name                       string          `json:"name"`
	ComposeFile                string          `json:"compose_file"` // Display basename/relpath for evidence lines
	Image                      string          `json:"image"`
	Mounts                     []MountSpec     `json:"mounts"`
	ContainerEnvKeys           map[string]bool `json:"container_env_keys"`     // Keys from environment: & env_file: ONLY
	MappedContainerPorts       map[string]bool `json:"mapped_container_ports"` // Normalized "<port>/<proto>", e.g. "80/tcp"
	HasExplicitUser            bool            `json:"has_explicit_user"`
	HasExplicitEntrypoint      bool            `json:"has_explicit_entrypoint"`
	HasExplicitCommand         bool            `json:"has_explicit_command"`
	CommandArgs                []string        `json:"command_args,omitempty"` // Un-interpolated command tokens (never expanded with .env/OS secrets)
	HasExplicitWorkdir         bool            `json:"has_explicit_workdir"`
	HasComposeShellHealthcheck bool            `json:"has_compose_shell_healthcheck,omitempty"`
	HealthDependents           []string        `json:"health_dependents,omitempty"` // Services with depends_on condition: service_healthy
}

// Finding represents one self-explaining contract collision or diff item.
type Finding struct {
	RuleID         string   `json:"rule_id"`
	Severity       Severity `json:"severity"`
	Service        string   `json:"service,omitempty"` // Empty in standalone `dockflight diff`
	OldRef         string   `json:"old_ref"`
	NewRef         string   `json:"new_ref"`
	Summary        string   `json:"summary"`
	Evidence       []string `json:"evidence"`                  // Bullet lines showing exact old -> new values
	ComposeCollide string   `json:"compose_collide,omitempty"` // e.g. "volumes mount `pgdata:/var/lib/postgresql/data`"
	Impact         string   `json:"impact"`
	Fix            string   `json:"fix,omitempty"`
	DocsURL        string   `json:"docs_url"` // https://github.com/faizaanp/dockflight/blob/main/docs/rules/<RuleID>.md
}

// ServiceReport groups the check result for one service (or standalone diff pair).
type ServiceReport struct {
	Service     string    `json:"service,omitempty"`
	ComposeFile string    `json:"compose_file,omitempty"`
	OldRef      string    `json:"old_ref"`
	OldSrc      string    `json:"old_source"`
	NewRef      string    `json:"new_ref"`
	NewSrc      string    `json:"new_source"`
	Findings    []Finding `json:"findings"`
}

// SuppressedFinding records a finding suppressed by .dockflight.yml for audit visibility.
type SuppressedFinding struct {
	RuleID   string   `json:"rule_id"`
	Severity Severity `json:"severity"`
	Service  string   `json:"service,omitempty"`
	Reason   string   `json:"reason,omitempty"`
}

// KnownCoreRuleIDs returns the set of all built-in non-KB rule IDs.
func KnownCoreRuleIDs() map[string]bool {
	return map[string]bool{
		"BASE_OS_SHIFT":           true,
		"CMD_CHANGED":             true,
		"DATA_PATH_OUTSIDE_MOUNT": true,
		"ENTRYPOINT_CHANGED":      true,
		"ENV_DEFAULT_CHANGED":     true,
		"ENV_DEFAULT_REMOVED":     true,
		"EXPOSED_PORT_CHANGED":    true,
		"HEALTHCHECK_CHANGED":     true,
		"IMAGE_REPO_CHANGED":      true,
		"MAJOR_VERSION_BUMP":      true,
		"PLATFORM_DROPPED":        true,
		"RELEASE_NOTES_ADVISORY":  true,
		"STOPSIGNAL_CHANGED":      true,
		"UNPINNED_TAG":            true,
		"USER_UID_CHANGED":        true,
		"VOLUME_PATH_CHANGED":     true,
		"WORKDIR_CHANGED":         true,
	}
}

// Report is the top-level structure consumed by all output formatters.
type Report struct {
	Mode        string              `json:"mode"`                   // "check" | "diff"
	ComposePath string              `json:"compose_path,omitempty"` // e.g. "compose.yaml"
	Platform    string              `json:"platform"`               // e.g. "linux/amd64"
	Services    []ServiceReport     `json:"services"`
	Suppressed  []SuppressedFinding `json:"suppressed,omitempty"`
	Footer      string              `json:"footer"` // Mandatory honesty footer
	ExitCode    int                 `json:"exit_code"`
}
