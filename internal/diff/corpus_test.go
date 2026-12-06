package diff

import (
	"fmt"
	"testing"
)

func TestPatchMinorFalsePositiveBudgetUnder5Percent(t *testing.T) {
	type pair struct {
		name string
		oldS *ImageSnapshot
		newS *ImageSnapshot
		spec *ServiceSpec
	}
	var corpus []pair
	repos := []struct {
		repo, oldTag, newTag, verKey, oldVer, newVer string
	}{
		{"library/postgres", "17.1", "17.2", "PG_VERSION", "17.1-1", "17.2-1"},
		{"library/redis", "7.4.0", "7.4.1", "REDIS_DOWNLOAD_URL", "http://old/7.4.0.tar.gz", "http://new/7.4.1.tar.gz"},
		{"library/nginx", "1.27.1", "1.27.2", "NGINX_VERSION", "1.27.1", "1.27.2"},
		{"library/alpine", "3.19", "3.20", "PATH", "/usr/bin", "/usr/local/bin:/usr/bin"},
		{"library/node", "22.10", "22.11", "NODE_VERSION", "22.10.0", "22.11.0"},
		{"library/python", "3.12.6", "3.12.7", "PYTHON_SHA256", "aaaa", "bbbb"},
		{"library/ruby", "3.3.5", "3.3.6", "RUBY_DOWNLOAD_URL", "https://cache.ruby-lang.org/3.3.5", "https://cache.ruby-lang.org/3.3.6"},
		{"library/golang", "1.25.1", "1.25.2", "GOLANG_VERSION", "1.25.1", "1.25.2"},
		{"library/mariadb", "11.4.3", "11.4.4", "MARIADB_VERSION", "1:11.4.3", "1:11.4.4"},
		{"library/caddy", "2.8.4", "2.9.0", "CADDY_VERSION", "v2.8.4", "v2.9.0"},
		{"library/traefik", "v3.2.0", "v3.2.1", "BUILD_DATE", "2026-01-01", "2026-02-01"},
		{"linuxserver/plex", "2025.12", "2026.01", "BUILD_VERSION", "2025.12", "2026.01"},
		{"library/mongo", "8.0.1", "8.0.3", "MONGO_VERSION", "8.0.1", "8.0.3"},
		{"library/valkey", "8.0.0", "8.0.1", "VALKEY_DOWNLOAD_SHA256", "111", "222"},
		{"library/haproxy", "3.0.4", "3.0.5", "HAPROXY_SHA256", "abc", "def"},
		{"library/rabbitmq", "4.0.2", "4.0.3", "RABBITMQ_VERSION", "4.0.2", "4.0.3"},
		{"library/vaultwarden", "1.32.1", "1.32.2", "LANG", "C.UTF-8", "en_US.UTF-8"},
		{"library/memcached", "1.6.31", "1.6.32", "MEMCACHED_SHA1", "same", "same"},
		{"library/eclipse-temurin", "21.0.4", "21.0.5", "JAVA_VERSION", "jdk-21.0.4", "jdk-21.0.5"},
		{"library/httpd", "2.4.61", "2.4.62", "HTTPD_VERSION", "2.4.61", "2.4.62"},
	}

	for _, r := range repos {
		o := baseSnap(fmt.Sprintf("%s:%s", r.repo, r.oldTag), r.repo, r.oldTag)
		o.Env[r.verKey] = r.oldVer
		o.Volumes["/data"] = true
		n := baseSnap(fmt.Sprintf("%s:%s", r.repo, r.newTag), r.repo, r.newTag)
		n.Env[r.verKey] = r.newVer
		n.Volumes["/data"] = true
		corpus = append(corpus, pair{
			name: r.repo,
			oldS: o,
			newS: n,
			spec: &ServiceSpec{
				Name:   "svc",
				Mounts: []MountSpec{{Target: "/data", Type: "volume"}},
			},
		})
	}

	noisy := 0
	for _, item := range corpus {
		for _, f := range Evaluate(item.oldS, item.newS, item.spec) {
			if f.Severity >= SeverityMedium {
				noisy++
				t.Logf("noisy patch/minor finding on %s: %+v", item.name, f)
				break
			}
		}
	}
	rate := float64(noisy) / float64(len(corpus))
	if rate > 0.05 {
		t.Fatalf("false-positive rate %.1f%% (%d/%d) exceeds 5%% quality bar!", rate*100, noisy, len(corpus))
	}
}
