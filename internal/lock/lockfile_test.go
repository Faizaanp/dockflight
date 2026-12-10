package lock

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestWriteAndReadRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), DefaultFileName)
	want := File{
		Version:  CurrentVersion,
		Platform: "linux/amd64",
		Services: map[string]LockedService{
			"web": {
				Image:          "nginx:latest",
				IndexDigest:    "sha256:3333",
				ManifestDigest: "sha256:4444",
			},
			"db": {
				Image:          "postgres:17-alpine",
				IndexDigest:    "sha256:1111",
				ManifestDigest: "sha256:2222",
			},
		},
	}

	if err := Write(p, want); err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	got, err := Read(p)
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}

	if got.Version != want.Version {
		t.Fatalf("Version = %d, want %d", got.Version, want.Version)
	}
	if got.Platform != want.Platform {
		t.Fatalf("Platform = %q, want %q", got.Platform, want.Platform)
	}
	if len(got.Services) != len(want.Services) {
		t.Fatalf("len(Services) = %d, want %d", len(got.Services), len(want.Services))
	}
	for k, wantSvc := range want.Services {
		gotSvc, ok := got.Services[k]
		if !ok {
			t.Fatalf("missing service %q", k)
		}
		if gotSvc != wantSvc {
			t.Fatalf("service %q = %+v, want %+v", k, gotSvc, wantSvc)
		}
	}
}

func TestWriteDeterministicFormattingAndKeyOrder(t *testing.T) {
	dir := t.TempDir()
	p1 := filepath.Join(dir, "a.lock")
	p2 := filepath.Join(dir, "b.lock")

	s1 := map[string]LockedService{}
	s1["zeta"] = LockedService{Image: "redis:7", IndexDigest: "sha256:aaaa", ManifestDigest: "sha256:bbbb"}
	s1["alpha"] = LockedService{Image: "caddy:2", IndexDigest: "sha256:cccc", ManifestDigest: "sha256:dddd"}
	s1["mid"] = LockedService{Image: "postgres:17", IndexDigest: "sha256:eeee", ManifestDigest: "sha256:ffff"}

	s2 := map[string]LockedService{}
	s2["mid"] = LockedService{Image: "postgres:17", IndexDigest: "sha256:eeee", ManifestDigest: "sha256:ffff"}
	s2["zeta"] = LockedService{Image: "redis:7", IndexDigest: "sha256:aaaa", ManifestDigest: "sha256:bbbb"}
	s2["alpha"] = LockedService{Image: "caddy:2", IndexDigest: "sha256:cccc", ManifestDigest: "sha256:dddd"}

	if err := Write(p1, File{Version: 1, Platform: "linux/arm64/v8", Services: s1}); err != nil {
		t.Fatalf("Write p1: %v", err)
	}
	if err := Write(p2, File{Version: 1, Platform: "linux/arm64/v8", Services: s2}); err != nil {
		t.Fatalf("Write p2: %v", err)
	}

	b1, err := os.ReadFile(p1)
	if err != nil {
		t.Fatalf("ReadFile p1: %v", err)
	}
	b2, err := os.ReadFile(p2)
	if err != nil {
		t.Fatalf("ReadFile p2: %v", err)
	}

	if !bytes.Equal(b1, b2) {
		t.Fatalf("bytes differ across insertion order:\n--- b1 ---\n%s\n--- b2 ---\n%s", b1, b2)
	}

	if len(b1) == 0 || b1[len(b1)-1] != '\n' {
		t.Fatalf("expected trailing newline, got %q", string(b1))
	}

	text := string(b1)
	idxAlpha := strings.Index(text, `"alpha"`)
	idxMid := strings.Index(text, `"mid"`)
	idxZeta := strings.Index(text, `"zeta"`)
	if !(idxAlpha < idxMid && idxMid < idxZeta) {
		t.Fatalf("expected sorted service keys (alpha < mid < zeta), got:\n%s", text)
	}
}

func TestWriteNormalizesZeroVersionAndNilServices(t *testing.T) {
	p := filepath.Join(t.TempDir(), DefaultFileName)
	if err := Write(p, File{Platform: "linux/amd64"}); err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	text := string(raw)
	if strings.Contains(text, "null") {
		t.Fatalf("expected empty object {} for services, not null:\n%s", text)
	}
	if !strings.Contains(text, `"services": {}`) {
		t.Fatalf("expected %q in output:\n%s", `"services": {}`, text)
	}
	if !strings.Contains(text, `"version": 1`) {
		t.Fatalf("expected %q in output:\n%s", `"version": 1`, text)
	}

	got, err := Read(p)
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	if got.Version != CurrentVersion {
		t.Fatalf("Version = %d, want %d", got.Version, CurrentVersion)
	}
	if got.Services == nil {
		t.Fatal("expected non-nil Services map after Read")
	}
}

func TestWriteAtomicOverwriteAndParentDirCreation(t *testing.T) {
	base := t.TempDir()
	nestedDir := filepath.Join(base, "sub", "dir")
	p := filepath.Join(nestedDir, DefaultFileName)

	first := File{
		Version:  1,
		Platform: "linux/amd64",
		Services: map[string]LockedService{
			"app": {Image: "app:1.0", IndexDigest: "sha256:1111", ManifestDigest: "sha256:2222"},
		},
	}
	if err := Write(p, first); err != nil {
		t.Fatalf("first Write failed: %v", err)
	}

	second := File{
		Version:  1,
		Platform: "linux/amd64",
		Services: map[string]LockedService{
			"app": {Image: "app:2.0", IndexDigest: "sha256:3333", ManifestDigest: "sha256:4444"},
		},
	}
	if err := Write(p, second); err != nil {
		t.Fatalf("overwrite Write failed: %v", err)
	}

	got, err := Read(p)
	if err != nil {
		t.Fatalf("Read after overwrite failed: %v", err)
	}
	if got.Services["app"].Image != "app:2.0" || got.Services["app"].IndexDigest != "sha256:3333" {
		t.Fatalf("unexpected service after overwrite: %+v", got.Services["app"])
	}

	entries, err := os.ReadDir(nestedDir)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != DefaultFileName {
		t.Fatalf("expected only %s in %s (no leftover temp files), got %v", DefaultFileName, nestedDir, entries)
	}
}

func TestReadErrors(t *testing.T) {
	dir := t.TempDir()

	t.Run("missing file preserves os.ErrNotExist", func(t *testing.T) {
		_, err := Read(filepath.Join(dir, "missing.lock"))
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected errors.Is(err, os.ErrNotExist), got %v", err)
		}
	})

	t.Run("corrupt json", func(t *testing.T) {
		p := filepath.Join(dir, "corrupt.lock")
		if err := os.WriteFile(p, []byte("{not-json"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(p); err == nil {
			t.Fatal("expected parse error for corrupt JSON")
		}
	})

	t.Run("unsupported version", func(t *testing.T) {
		for _, payload := range []string{
			`{"version": 0, "platform": "linux/amd64", "services": {}}`,
			`{"version": 2, "platform": "linux/amd64", "services": {}}`,
			`{"platform": "linux/amd64", "services": {}}`,
		} {
			p := filepath.Join(dir, "badver.lock")
			if err := os.WriteFile(p, []byte(payload), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := Read(p)
			if err == nil || !strings.Contains(err.Error(), "unsupported lockfile version") {
				t.Fatalf("expected unsupported lockfile version error for %s, got %v", payload, err)
			}
		}
	})

	t.Run("null services initializes empty map", func(t *testing.T) {
		p := filepath.Join(dir, "nullsvc.lock")
		if err := os.WriteFile(p, []byte(`{"version": 1, "platform": "linux/amd64", "services": null}`), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := Read(p)
		if err != nil {
			t.Fatalf("Read failed: %v", err)
		}
		if got.Services == nil {
			t.Fatal("expected non-nil Services map")
		}
		if len(got.Services) != 0 {
			t.Fatalf("expected 0 services, got %d", len(got.Services))
		}
	})
}

func TestWriteConcurrentOverwriteAndRead(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, DefaultFileName)

	initial := File{
		Version:  CurrentVersion,
		Platform: "linux/amd64",
		Services: map[string]LockedService{
			"app": {Image: "app:1.0", IndexDigest: "sha256:0000", ManifestDigest: "sha256:0000"},
		},
	}
	if err := Write(p, initial); err != nil {
		t.Fatalf("initial Write failed: %v", err)
	}

	const writers = 6
	const iters = 5
	var wg sync.WaitGroup
	errCh := make(chan error, writers*iters+writers*iters)

	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				lf := File{
					Version:  CurrentVersion,
					Platform: "linux/amd64",
					Services: map[string]LockedService{
						"app": {
							Image:          fmt.Sprintf("app:%d.%d", id, i),
							IndexDigest:    fmt.Sprintf("sha256:%04x", id*100+i),
							ManifestDigest: fmt.Sprintf("sha256:%04x", id*100+i),
						},
					},
				}
				if err := Write(p, lf); err != nil {
					errCh <- fmt.Errorf("writer %d iter %d: %w", id, i, err)
					return
				}
			}
		}(w)
	}

	for r := 0; r < 2; r++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < iters*2; i++ {
				got, err := Read(p)
				if err != nil {
					errCh <- fmt.Errorf("reader %d iter %d: %w", id, i, err)
					return
				}
				if got.Version != CurrentVersion {
					errCh <- fmt.Errorf("reader %d iter %d: bad version %d", id, i, got.Version)
					return
				}
			}
		}(r)
	}

	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Error(err)
	}
}
