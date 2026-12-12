package kb

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/faizaanp/dockflight/internal/diff"
)

func snap(ref, repo, tag string) *diff.ImageSnapshot {
	return &diff.ImageSnapshot{
		Ref:               ref,
		Repository:        repo,
		Tag:               tag,
		PlatformSupported: true,
	}
}

func TestLoadEmbeddedContainsAll10SeededRules(t *testing.T) {
	engine, err := LoadEmbedded()
	if err != nil {
		t.Fatalf("LoadEmbedded failed: %v", err)
	}
	rules := engine.Rules()
	expectedIDs := []string{
		"KB_NEXTCLOUD_SKIPPED_MAJOR",
		"KB_TRAEFIK_V2_TO_V3",
		"KB_POSTGRES_PGVECTOR_IMMICH",
		"KB_AUTHENTIK_REDIS_REMOVAL",
		"KB_AUTHELIA_V4_38_CONFIG",
		"KB_KEYCLOAK_QUARKUS_HOSTNAME",
		"KB_PAPERLESS_NGX_REDIS",
		"KB_GITEA_ROOTLESS_PATHS",
		"KB_GRAFANA_ANGULAR_REMOVED",
		"KB_MARIADB_AUTO_UPGRADE",
	}
	if len(rules) != len(expectedIDs) {
		t.Fatalf("expected %d rules, got %d", len(expectedIDs), len(rules))
	}
	byID := make(map[string]Rule, len(rules))
	for _, r := range rules {
		byID[r.ID] = r
		if r.Summary == "" || r.Impact == "" || r.Fix == "" || len(r.Repositories) == 0 {
			t.Fatalf("rule %s has incomplete metadata: %+v", r.ID, r)
		}
	}
	for _, id := range expectedIDs {
		if _, ok := byID[id]; !ok {
			t.Fatalf("missing expected seeded rule %s", id)
		}
	}

	// Ensure Rules() returns a defensive copy.
	rules[0].ID = "MUTATED"
	rules[0].Repositories[0] = "mutated/repo"
	fresh := engine.Rules()
	if fresh[0].ID == "MUTATED" || fresh[0].Repositories[0] == "mutated/repo" {
		t.Fatalf("Rules() did not return a defensive copy")
	}
}

func TestAll10SeededRulesPositiveAndNegative(t *testing.T) {
	engine, err := LoadEmbedded()
	if err != nil {
		t.Fatalf("LoadEmbedded failed: %v", err)
	}

	tests := []struct {
		name         string
		oldSnap      *diff.ImageSnapshot
		newSnap      *diff.ImageSnapshot
		spec         *diff.ServiceSpec
		wantRuleID   string
		wantSeverity diff.Severity
		wantEvidence string
	}{
		// 1. KB_NEXTCLOUD_SKIPPED_MAJOR
		{
			name:         "nextcloud skipped major 28 to 30 triggers critical",
			oldSnap:      snap("nextcloud:28", "library/nextcloud", "28"),
			newSnap:      snap("nextcloud:30", "library/nextcloud", "30"),
			spec:         &diff.ServiceSpec{Name: "nc"},
			wantRuleID:   "KB_NEXTCLOUD_SKIPPED_MAJOR",
			wantSeverity: diff.SeverityCritical,
			wantEvidence: "28 -> 30",
		},
		{
			name:         "nextcloud skipped major with flavor suffix triggers critical",
			oldSnap:      snap("nextcloud:28.0.1-fpm-alpine", "nextcloud", "28.0.1-fpm-alpine"),
			newSnap:      snap("nextcloud:30.0.0-fpm-alpine", "nextcloud", "30.0.0-fpm-alpine"),
			wantRuleID:   "KB_NEXTCLOUD_SKIPPED_MAJOR",
			wantSeverity: diff.SeverityCritical,
		},
		{
			name:    "nextcloud sequential major 28 to 29 does not trigger",
			oldSnap: snap("nextcloud:28", "library/nextcloud", "28"),
			newSnap: snap("nextcloud:29", "library/nextcloud", "29"),
		},
		{
			name:         "nextcloud downgrade 30 to 28 triggers critical",
			oldSnap:      snap("nextcloud:30", "library/nextcloud", "30"),
			newSnap:      snap("nextcloud:28", "library/nextcloud", "28"),
			wantRuleID:   "KB_NEXTCLOUD_SKIPPED_MAJOR",
			wantSeverity: diff.SeverityCritical,
			wantEvidence: "downgrade 30 -> 28",
		},

		// 2. KB_TRAEFIK_V2_TO_V3
		{
			name:         "traefik v2 to v3 triggers high",
			oldSnap:      snap("traefik:v2.11.0", "library/traefik", "v2.11.0"),
			newSnap:      snap("traefik:v3.0.0", "library/traefik", "v3.0.0"),
			spec:         &diff.ServiceSpec{Name: "proxy"},
			wantRuleID:   "KB_TRAEFIK_V2_TO_V3",
			wantSeverity: diff.SeverityHigh,
			wantEvidence: "v2.11.0 -> v3.0.0",
		},
		{
			name:         "traefik v1 to v3 triggers high",
			oldSnap:      snap("traefik:1.7", "traefik", "1.7"),
			newSnap:      snap("traefik:3.1", "traefik", "3.1"),
			wantRuleID:   "KB_TRAEFIK_V2_TO_V3",
			wantSeverity: diff.SeverityHigh,
		},
		{
			name:    "traefik v2.10 to v2.11 does not trigger",
			oldSnap: snap("traefik:v2.10.0", "library/traefik", "v2.10.0"),
			newSnap: snap("traefik:v2.11.0", "library/traefik", "v2.11.0"),
		},
		{
			name:    "traefik v3.0 to v3.1 does not trigger",
			oldSnap: snap("traefik:v3.0.0", "library/traefik", "v3.0.0"),
			newSnap: snap("traefik:v3.1.0", "library/traefik", "v3.1.0"),
		},

		// 3. KB_POSTGRES_PGVECTOR_IMMICH (landed in v1.133.0)
		{
			name:         "immich v1.132 to v1.133 triggers high",
			oldSnap:      snap("ghcr.io/immich-app/immich-server:v1.132.3", "ghcr.io/immich-app/immich-server", "v1.132.3"),
			newSnap:      snap("ghcr.io/immich-app/immich-server:v1.133.0", "ghcr.io/immich-app/immich-server", "v1.133.0"),
			spec:         &diff.ServiceSpec{Name: "immich"},
			wantRuleID:   "KB_POSTGRES_PGVECTOR_IMMICH",
			wantSeverity: diff.SeverityHigh,
		},
		{
			name:         "immich v1.110 to v2.0 triggers high",
			oldSnap:      snap("ghcr.io/immich-app/immich-server:v1.110.0", "ghcr.io/immich-app/immich-server", "v1.110.0"),
			newSnap:      snap("ghcr.io/immich-app/immich-server:v2.0.0", "ghcr.io/immich-app/immich-server", "v2.0.0"),
			spec:         &diff.ServiceSpec{Name: "immich"},
			wantRuleID:   "KB_POSTGRES_PGVECTOR_IMMICH",
			wantSeverity: diff.SeverityHigh,
		},
		{
			name:    "immich v1.135 to v2.0 does not trigger (already on VectorChord)",
			oldSnap: snap("ghcr.io/immich-app/immich-server:v1.135.0", "immich-app/immich-server", "v1.135.0"),
			newSnap: snap("ghcr.io/immich-app/immich-server:v2.0.0", "immich-app/immich-server", "v2.0.0"),
		},
		{
			name:    "immich v1.130 to v1.132 does not trigger",
			oldSnap: snap("ghcr.io/immich-app/immich-server:v1.130.0", "immich-app/immich-server", "v1.130.0"),
			newSnap: snap("ghcr.io/immich-app/immich-server:v1.132.3", "immich-app/immich-server", "v1.132.3"),
		},

		// 4. KB_AUTHENTIK_REDIS_REMOVAL (CalVer 2025.10)
		{
			name:         "authentik calver 2024.12 to 2025.10 triggers high",
			oldSnap:      snap("ghcr.io/goauthentik/server:2024.12.2", "ghcr.io/goauthentik/server", "2024.12.2"),
			newSnap:      snap("ghcr.io/goauthentik/server:2025.10.0", "ghcr.io/goauthentik/server", "2025.10.0"),
			spec:         &diff.ServiceSpec{Name: "authentik"},
			wantRuleID:   "KB_AUTHENTIK_REDIS_REMOVAL",
			wantSeverity: diff.SeverityHigh,
			wantEvidence: "2024.12.2 -> 2025.10.0",
		},
		{
			name:         "authentik beryju repo 2024 to 2025.10 triggers high",
			oldSnap:      snap("beryju/authentik:2024.8.0", "beryju/authentik", "2024.8.0"),
			newSnap:      snap("beryju/authentik:2025.10.1", "beryju/authentik", "2025.10.1"),
			wantRuleID:   "KB_AUTHENTIK_REDIS_REMOVAL",
			wantSeverity: diff.SeverityHigh,
		},
		{
			name:         "authentik 2025.8 to 2025.10 triggers high",
			oldSnap:      snap("ghcr.io/goauthentik/server:2025.8.0", "goauthentik/server", "2025.8.0"),
			newSnap:      snap("ghcr.io/goauthentik/server:2025.10.0", "goauthentik/server", "2025.10.0"),
			wantRuleID:   "KB_AUTHENTIK_REDIS_REMOVAL",
			wantSeverity: diff.SeverityHigh,
			wantEvidence: "2025.8.0 -> 2025.10.0",
		},
		{
			name:    "authentik 2024.12 to 2025.2 does not trigger (Redis still required)",
			oldSnap: snap("ghcr.io/goauthentik/server:2024.12.2", "goauthentik/server", "2024.12.2"),
			newSnap: snap("ghcr.io/goauthentik/server:2025.2.0", "goauthentik/server", "2025.2.0"),
		},
		{
			name:    "authentik 2024.8 to 2024.12 does not trigger",
			oldSnap: snap("ghcr.io/goauthentik/server:2024.8.0", "goauthentik/server", "2024.8.0"),
			newSnap: snap("ghcr.io/goauthentik/server:2024.12.2", "goauthentik/server", "2024.12.2"),
		},

		// 5. KB_AUTHELIA_V4_38_CONFIG (minor_transition, deprecation -> MEDIUM)
		{
			name:         "authelia 4.37 to 4.38 triggers medium deprecation",
			oldSnap:      snap("authelia/authelia:4.37.5", "authelia/authelia", "4.37.5"),
			newSnap:      snap("authelia/authelia:4.38.0", "authelia/authelia", "4.38.0"),
			spec:         &diff.ServiceSpec{Name: "authelia"},
			wantRuleID:   "KB_AUTHELIA_V4_38_CONFIG",
			wantSeverity: diff.SeverityMedium,
			wantEvidence: "4.37.5 -> 4.38.0",
		},
		{
			name:         "authelia 4.36 to 4.39 triggers medium deprecation",
			oldSnap:      snap("authelia/authelia:4.36.0", "authelia/authelia", "4.36.0"),
			newSnap:      snap("authelia/authelia:4.39.0", "authelia/authelia", "4.39.0"),
			wantRuleID:   "KB_AUTHELIA_V4_38_CONFIG",
			wantSeverity: diff.SeverityMedium,
		},
		{
			name:    "authelia 4.38 to 4.39 does not trigger",
			oldSnap: snap("authelia/authelia:4.38.0", "authelia/authelia", "4.38.0"),
			newSnap: snap("authelia/authelia:4.39.0", "authelia/authelia", "4.39.0"),
		},
		{
			name:    "authelia 4.36 to 4.37 does not trigger",
			oldSnap: snap("authelia/authelia:4.36.0", "authelia/authelia", "4.36.0"),
			newSnap: snap("authelia/authelia:4.37.5", "authelia/authelia", "4.37.5"),
		},

		// 6. KB_KEYCLOAK_QUARKUS_HOSTNAME
		{
			name:         "keycloak 24 to 25 with quay.io prefix triggers high",
			oldSnap:      snap("quay.io/keycloak/keycloak:24.0.5", "quay.io/keycloak/keycloak", "24.0.5"),
			newSnap:      snap("quay.io/keycloak/keycloak:25.0.0", "quay.io/keycloak/keycloak", "25.0.0"),
			wantRuleID:   "KB_KEYCLOAK_QUARKUS_HOSTNAME",
			wantSeverity: diff.SeverityHigh,
		},
		{
			name:    "keycloak 25 to 26 does not trigger",
			oldSnap: snap("quay.io/keycloak/keycloak:25.0.0", "keycloak/keycloak", "25.0.0"),
			newSnap: snap("quay.io/keycloak/keycloak:26.0.0", "keycloak/keycloak", "26.0.0"),
		},

		// 7. KB_PAPERLESS_NGX_REDIS
		{
			name:         "paperless-ngx v1 to v2 triggers high",
			oldSnap:      snap("ghcr.io/paperless-ngx/paperless-ngx:1.17.4", "paperless-ngx/paperless-ngx", "1.17.4"),
			newSnap:      snap("ghcr.io/paperless-ngx/paperless-ngx:2.0.0", "paperless-ngx/paperless-ngx", "2.0.0"),
			wantRuleID:   "KB_PAPERLESS_NGX_REDIS",
			wantSeverity: diff.SeverityHigh,
		},
		{
			name:         "paperlessngx alias v1 to v2 triggers high",
			oldSnap:      snap("paperlessngx/paperless-ngx:1.17.4", "paperlessngx/paperless-ngx", "1.17.4"),
			newSnap:      snap("paperlessngx/paperless-ngx:2.11.0", "paperlessngx/paperless-ngx", "2.11.0"),
			wantRuleID:   "KB_PAPERLESS_NGX_REDIS",
			wantSeverity: diff.SeverityHigh,
		},
		{
			name:    "paperless-ngx 2.0 to 2.11 does not trigger",
			oldSnap: snap("ghcr.io/paperless-ngx/paperless-ngx:2.0.0", "paperless-ngx/paperless-ngx", "2.0.0"),
			newSnap: snap("ghcr.io/paperless-ngx/paperless-ngx:2.11.0", "paperless-ngx/paperless-ngx", "2.11.0"),
		},

		// 8. KB_GITEA_ROOTLESS_PATHS (variant_transition)
		{
			name:         "gitea standard to rootless triggers high",
			oldSnap:      snap("gitea/gitea:1.22.0", "gitea/gitea", "1.22.0"),
			newSnap:      snap("gitea/gitea:1.22.1-rootless", "gitea/gitea", "1.22.1-rootless"),
			spec:         &diff.ServiceSpec{Name: "git"},
			wantRuleID:   "KB_GITEA_ROOTLESS_PATHS",
			wantSeverity: diff.SeverityHigh,
			wantEvidence: "1.22.0 -> 1.22.1-rootless",
		},
		{
			name:         "gitea rootless to standard triggers high",
			oldSnap:      snap("gitea/gitea:1.22.1-rootless", "gitea/gitea", "1.22.1-rootless"),
			newSnap:      snap("gitea/gitea:1.22.2", "gitea/gitea", "1.22.2"),
			wantRuleID:   "KB_GITEA_ROOTLESS_PATHS",
			wantSeverity: diff.SeverityHigh,
			wantEvidence: "1.22.1-rootless -> 1.22.2",
		},
		{
			name:         "gitea non-numeric latest to latest-rootless triggers high",
			oldSnap:      snap("gitea/gitea:latest", "gitea/gitea", "latest"),
			newSnap:      snap("gitea/gitea:latest-rootless", "gitea/gitea", "latest-rootless"),
			wantRuleID:   "KB_GITEA_ROOTLESS_PATHS",
			wantSeverity: diff.SeverityHigh,
			wantEvidence: "latest -> latest-rootless",
		},
		{
			name:         "gitea numeric to bare rootless tag triggers high",
			oldSnap:      snap("gitea/gitea:1.22", "gitea/gitea", "1.22"),
			newSnap:      snap("gitea/gitea:rootless", "gitea/gitea", "rootless"),
			wantRuleID:   "KB_GITEA_ROOTLESS_PATHS",
			wantSeverity: diff.SeverityHigh,
			wantEvidence: "1.22 -> rootless",
		},
		{
			name:         "gitea middle rootless segment triggers high",
			oldSnap:      snap("gitea/gitea:1.22.0-Rootless-alpine", "gitea/gitea", "1.22.0-Rootless-alpine"),
			newSnap:      snap("gitea/gitea:1.22.1", "gitea/gitea", "1.22.1"),
			wantRuleID:   "KB_GITEA_ROOTLESS_PATHS",
			wantSeverity: diff.SeverityHigh,
			wantEvidence: "1.22.0-Rootless-alpine -> 1.22.1",
		},
		{
			name:    "gitea rootless to rootless does not trigger",
			oldSnap: snap("gitea/gitea:1.22.0-rootless", "gitea/gitea", "1.22.0-rootless"),
			newSnap: snap("gitea/gitea:1.22.1-rootless", "gitea/gitea", "1.22.1-rootless"),
		},
		{
			name:    "gitea nonrootless substring does not false-trigger",
			oldSnap: snap("gitea/gitea:1.22.0", "gitea/gitea", "1.22.0"),
			newSnap: snap("gitea/gitea:1.22.1-nonrootless", "gitea/gitea", "1.22.1-nonrootless"),
		},
		{
			name:    "gitea empty digest tag does not false-trigger",
			oldSnap: snap("gitea/gitea:1.22.0-rootless", "gitea/gitea", "1.22.0-rootless"),
			newSnap: snap("gitea/gitea@sha256:abc", "gitea/gitea", ""),
		},

		// 9. KB_GRAFANA_ANGULAR_REMOVED
		{
			name:         "grafana 10 to 11 triggers high",
			oldSnap:      snap("grafana/grafana:10.4.0", "grafana/grafana", "10.4.0"),
			newSnap:      snap("grafana/grafana:11.0.0", "grafana/grafana", "11.0.0"),
			wantRuleID:   "KB_GRAFANA_ANGULAR_REMOVED",
			wantSeverity: diff.SeverityHigh,
		},
		{
			name:         "grafana-oss 10 to 11 triggers high",
			oldSnap:      snap("grafana/grafana-oss:10.4.0", "grafana/grafana-oss", "10.4.0"),
			newSnap:      snap("grafana/grafana-oss:11.1.0", "grafana/grafana-oss", "11.1.0"),
			wantRuleID:   "KB_GRAFANA_ANGULAR_REMOVED",
			wantSeverity: diff.SeverityHigh,
		},
		{
			name:    "grafana 11.0 to 11.2 does not trigger",
			oldSnap: snap("grafana/grafana:11.0.0", "grafana/grafana", "11.0.0"),
			newSnap: snap("grafana/grafana:11.2.0", "grafana/grafana", "11.2.0"),
		},

		// 10. KB_MARIADB_AUTO_UPGRADE
		{
			name:         "mariadb 10 to 11 triggers high",
			oldSnap:      snap("mariadb:10.11", "library/mariadb", "10.11"),
			newSnap:      snap("mariadb:11.4", "library/mariadb", "11.4"),
			wantRuleID:   "KB_MARIADB_AUTO_UPGRADE",
			wantSeverity: diff.SeverityHigh,
		},
		{
			name:         "mariadb unprefixed 10 to 11 triggers high",
			oldSnap:      snap("mariadb:10.6", "mariadb", "10.6"),
			newSnap:      snap("mariadb:11.0-noble", "mariadb", "11.0-noble"),
			wantRuleID:   "KB_MARIADB_AUTO_UPGRADE",
			wantSeverity: diff.SeverityHigh,
		},
		{
			name:    "mariadb 11.0 to 11.4 does not trigger",
			oldSnap: snap("mariadb:11.0", "library/mariadb", "11.0"),
			newSnap: snap("mariadb:11.4", "library/mariadb", "11.4"),
		},

		// Cross-repository & platform guards
		{
			name:    "cross-repo swap does not trigger version rule",
			oldSnap: snap("traefik:v2.11.0", "library/traefik", "v2.11.0"),
			newSnap: snap("nginx:3.0.0", "library/nginx", "3.0.0"),
		},
		{
			name:    "cross-repo swap from nginx to traefik v3 does not trigger",
			oldSnap: snap("nginx:2.0.0", "library/nginx", "2.0.0"),
			newSnap: snap("traefik:v3.0.0", "library/traefik", "v3.0.0"),
		},
		{
			name: "unsupported platform skips KB evaluation",
			oldSnap: &diff.ImageSnapshot{
				Ref: "nextcloud:28", Repository: "library/nextcloud", Tag: "28", PlatformSupported: true,
			},
			newSnap: &diff.ImageSnapshot{
				Ref: "nextcloud:30", Repository: "library/nextcloud", Tag: "30", PlatformSupported: false,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			findings := engine.Evaluate(tc.oldSnap, tc.newSnap, tc.spec)
			if tc.wantRuleID == "" {
				if len(findings) != 0 {
					t.Fatalf("expected 0 findings, got %+v", findings)
				}
				return
			}
			if len(findings) == 0 {
				t.Fatalf("expected finding %s, got 0 findings", tc.wantRuleID)
			}
			var found *diff.Finding
			for i := range findings {
				if findings[i].RuleID == tc.wantRuleID {
					found = &findings[i]
					break
				}
			}
			if found == nil {
				t.Fatalf("expected finding %s, got %+v", tc.wantRuleID, findings)
			}
			if found.Severity != tc.wantSeverity {
				t.Fatalf("expected severity %s, got %s", tc.wantSeverity, found.Severity)
			}
			wantSvc := ""
			if tc.spec != nil {
				wantSvc = tc.spec.Name
			}
			if found.Service != wantSvc {
				t.Fatalf("expected service %q, got %q", wantSvc, found.Service)
			}
			if wantDocs := diff.DocsURLFor(tc.wantRuleID); found.DocsURL != wantDocs {
				t.Fatalf("expected DocsURL %q, got %q", wantDocs, found.DocsURL)
			}
			if tc.wantEvidence != "" {
				joined := strings.Join(found.Evidence, "\n")
				if !strings.Contains(joined, tc.wantEvidence) {
					t.Fatalf("expected evidence containing %q, got %v", tc.wantEvidence, found.Evidence)
				}
			}
		})
	}
}

func TestCalVerRejectedUnlessAllowCalVer(t *testing.T) {
	if _, _, ok := parseMajorMinor("2024.12.2", false); ok {
		t.Fatalf("expected CalVer 2024.12.2 to be rejected when allowCalVer=false")
	}
	maj, min, ok := parseMajorMinor("2024.12.2", true)
	if !ok || maj != 2024 || min != 12 {
		t.Fatalf("expected (2024, 12, true), got (%d, %d, %v)", maj, min, ok)
	}

	// Custom engine with skipped_major on a hypothetical CalVer repo should not fire.
	eng := &Engine{
		rules: []Rule{
			{
				ID:           "KB_TEST_SKIPPED",
				Repositories: []string{"example/app"},
				Trigger:      "skipped_major",
				Severity:     "HIGH",
				Summary:      "test",
				Impact:       "test",
				Fix:          "test",
			},
		},
	}
	got := eng.Evaluate(
		snap("example/app:2024.1", "example/app", "2024.1"),
		snap("example/app:2026.1", "example/app", "2026.1"),
		nil,
	)
	if len(got) != 0 {
		t.Fatalf("expected CalVer tags not to trigger skipped_major, got %+v", got)
	}
}

func TestNilSafety(t *testing.T) {
	var nilEng *Engine
	if got := nilEng.Rules(); got != nil {
		t.Fatalf("expected nil Rules() on nil Engine, got %+v", got)
	}
	if got := nilEng.Evaluate(snap("a:1", "a", "1"), snap("a:2", "a", "2"), nil); got != nil {
		t.Fatalf("expected nil Evaluate() on nil Engine, got %+v", got)
	}
	eng, err := LoadEmbedded()
	if err != nil {
		t.Fatal(err)
	}
	if got := eng.Evaluate(nil, snap("a:2", "a", "2"), nil); got != nil {
		t.Fatalf("expected nil on nil oldSnap, got %+v", got)
	}
	if got := eng.Evaluate(snap("a:1", "a", "1"), nil, nil); got != nil {
		t.Fatalf("expected nil on nil newSnap, got %+v", got)
	}
}

func TestAllKBRulesHaveDocsFiles(t *testing.T) {
	eng, err := LoadEmbedded()
	if err != nil {
		t.Fatalf("LoadEmbedded failed: %v", err)
	}
	for _, r := range eng.Rules() {
		docPath := filepath.Join("..", "..", "docs", "rules", r.ID+".md")
		info, err := os.Stat(docPath)
		if err != nil {
			t.Errorf("missing docs file for KB rule %s at %s: %v", r.ID, docPath, err)
			continue
		}
		if info.Size() == 0 {
			t.Errorf("docs file for KB rule %s is empty", r.ID)
		}
	}
}

func TestKBBlindSpots_FloatingTagsMirrorsAndDigestRootless(t *testing.T) {
	eng, err := LoadEmbedded()
	if err != nil {
		t.Fatalf("LoadEmbedded failed: %v", err)
	}

	t.Run("mariadb lts floating tag resolved via MARIADB_VERSION env", func(t *testing.T) {
		oldS := &diff.ImageSnapshot{
			Ref: "mariadb:lts", Repository: "library/mariadb", Tag: "lts", PlatformSupported: true,
			Env: map[string]string{"MARIADB_VERSION": "1:10.11.8+maria~ubu2204"},
		}
		newS := &diff.ImageSnapshot{
			Ref: "mariadb:lts", Repository: "library/mariadb", Tag: "lts", PlatformSupported: true,
			Env: map[string]string{"MARIADB_VERSION": "1:11.4.2+maria~ubu2404"},
		}
		findings := eng.Evaluate(oldS, newS, &diff.ServiceSpec{Name: "db"})
		if len(findings) != 1 || findings[0].RuleID != "KB_MARIADB_AUTO_UPGRADE" {
			t.Fatalf("expected KB_MARIADB_AUTO_UPGRADE for mariadb:lts, got %+v", findings)
		}
	})

	t.Run("nextcloud latest floating tag resolved via NEXTCLOUD_VERSION env", func(t *testing.T) {
		oldS := &diff.ImageSnapshot{
			Ref: "nextcloud:latest", Repository: "library/nextcloud", Tag: "latest", PlatformSupported: true,
			Env: map[string]string{"NEXTCLOUD_VERSION": "28.0.1"},
		}
		newS := &diff.ImageSnapshot{
			Ref: "nextcloud:latest", Repository: "library/nextcloud", Tag: "latest", PlatformSupported: true,
			Env: map[string]string{"NEXTCLOUD_VERSION": "30.0.0"},
		}
		findings := eng.Evaluate(oldS, newS, nil)
		if len(findings) != 1 || findings[0].RuleID != "KB_NEXTCLOUD_SKIPPED_MAJOR" {
			t.Fatalf("expected KB_NEXTCLOUD_SKIPPED_MAJOR for nextcloud:latest, got %+v", findings)
		}
	})

	t.Run("registry mirrored repo matches KB rule", func(t *testing.T) {
		oldS := snap("myregistry.local/mirror/library/mariadb:10.11", "myregistry.local/mirror/library/mariadb", "10.11")
		newS := snap("myregistry.local/mirror/library/mariadb:11.4", "myregistry.local/mirror/library/mariadb", "11.4")
		findings := eng.Evaluate(oldS, newS, nil)
		if len(findings) != 1 || findings[0].RuleID != "KB_MARIADB_AUTO_UPGRADE" {
			t.Fatalf("expected KB_MARIADB_AUTO_UPGRADE on mirrored repo, got %+v", findings)
		}
	})

	t.Run("gitea digest-pinned rootless detected via config", func(t *testing.T) {
		oldS := snap("gitea/gitea:1.22.0", "gitea/gitea", "1.22.0")
		newS := &diff.ImageSnapshot{
			Ref: "gitea/gitea@sha256:abc", Repository: "gitea/gitea", Tag: "", PlatformSupported: true,
			Volumes: map[string]bool{"/var/lib/gitea": true},
		}
		findings := eng.Evaluate(oldS, newS, nil)
		if len(findings) != 1 || findings[0].RuleID != "KB_GITEA_ROOTLESS_PATHS" {
			t.Fatalf("expected KB_GITEA_ROOTLESS_PATHS for digest-pinned rootless gitea, got %+v", findings)
		}
	})
}

func TestValidateRuleStrict(t *testing.T) {
	if err := validateRule(Rule{ID: "bad-id!", Repositories: []string{"a/b"}, Trigger: "skipped_major", Severity: "HIGH", Summary: "s", Impact: "i", Fix: "f"}); err == nil {
		t.Fatalf("expected invalid charset error")
	}
	if err := validateRule(Rule{ID: "KB_EMPTY_TEXT", Repositories: []string{"a/b"}, Trigger: "skipped_major", Severity: "HIGH"}); err == nil {
		t.Fatalf("expected empty summary/impact/fix error")
	}
}
