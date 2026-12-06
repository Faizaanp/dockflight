package diff

import "testing"

func BenchmarkEvaluatePostgres18Collision(b *testing.B) {
	pg17 := baseSnap("postgres:17", "library/postgres", "17")
	pg17.Env["PGDATA"] = "/var/lib/postgresql/data"
	pg17.Volumes["/var/lib/postgresql/data"] = true
	pg18 := baseSnap("postgres:18", "library/postgres", "18")
	pg18.Env["PGDATA"] = "/var/lib/postgresql/18/docker"
	pg18.Volumes["/var/lib/postgresql"] = true
	spec := &ServiceSpec{
		Name:   "db",
		Mounts: []MountSpec{{Target: "/var/lib/postgresql/data", Type: "volume"}},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = Evaluate(pg17, pg18, spec)
	}
}
