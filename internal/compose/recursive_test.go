package compose

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func writeStubCompose(t *testing.T, dir, name string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("services:\n  app:\n    image: alpine:3.20\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDiscoverRecursiveComposeFilesSkipsHiddenAndIgnoredDirs(t *testing.T) {
	root := t.TempDir()

	// Valid stacks (including nested stack and root stack)
	want := []string{
		writeStubCompose(t, root, "compose.yaml"),
		writeStubCompose(t, filepath.Join(root, "immich"), "compose.yaml"),
		writeStubCompose(t, filepath.Join(root, "media", "jellyfin"), "compose.yml"),
		writeStubCompose(t, filepath.Join(root, "traefik"), "docker-compose.yml"),
	}
	sort.Strings(want)

	// Directories that MUST be pruned
	for _, skipped := range []string{
		".git",
		".hidden",
		".hidden/nested",
		"node_modules",
		"node_modules/pkg",
		"vendor",
		"vendor/mod",
		".terraform",
		"immich/node_modules/helper",
		"immich/.cache",
	} {
		writeStubCompose(t, filepath.Join(root, skipped), "compose.yaml")
	}

	// Unrelated files must be ignored
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := DiscoverRecursiveComposeFiles(root)
	if err != nil {
		t.Fatalf("DiscoverRecursiveComposeFiles failed: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestDiscoverRecursiveComposeFilesPriorityOrder(t *testing.T) {
	root := t.TempDir()

	// Case 1: docker-compose.yml (index 2) MUST beat docker-compose.yaml (index 3),
	// even though docker-compose.yaml is visited earlier in lexical WalkDir order.
	dirLegacy := filepath.Join(root, "legacy")
	writeStubCompose(t, dirLegacy, "docker-compose.yaml")
	wantLegacy := writeStubCompose(t, dirLegacy, "docker-compose.yml")

	// Case 2: compose.yaml (index 0) MUST beat all others.
	dirAll := filepath.Join(root, "all")
	writeStubCompose(t, dirAll, "docker-compose.yaml")
	writeStubCompose(t, dirAll, "docker-compose.yml")
	writeStubCompose(t, dirAll, "compose.yml")
	wantAll := writeStubCompose(t, dirAll, "compose.yaml")

	// Case 3: compose.yml (index 1) MUST beat docker-compose.yml and docker-compose.yaml.
	dirYml := filepath.Join(root, "yml")
	writeStubCompose(t, dirYml, "docker-compose.yaml")
	writeStubCompose(t, dirYml, "docker-compose.yml")
	wantYml := writeStubCompose(t, dirYml, "compose.yml")

	want := []string{wantAll, wantLegacy, wantYml}
	sort.Strings(want)

	got, err := DiscoverRecursiveComposeFiles(root)
	if err != nil {
		t.Fatalf("DiscoverRecursiveComposeFiles failed: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("priority mismatch:\n got: %v\nwant: %v", got, want)
	}
}

func TestDiscoverRecursiveComposeFilesHiddenRootAndDotDefault(t *testing.T) {
	// Hidden root directory must still be walked (only subdirs are pruned).
	parent := t.TempDir()
	hiddenRoot := filepath.Join(parent, ".stacks")
	wantHidden := writeStubCompose(t, filepath.Join(hiddenRoot, "app"), "compose.yaml")
	writeStubCompose(t, filepath.Join(hiddenRoot, ".secret"), "compose.yaml")

	gotHidden, err := DiscoverRecursiveComposeFiles(hiddenRoot)
	if err != nil {
		t.Fatalf("DiscoverRecursiveComposeFiles(hiddenRoot) failed: %v", err)
	}
	if !reflect.DeepEqual(gotHidden, []string{wantHidden}) {
		t.Fatalf("hidden root: got %v, want [%s]", gotHidden, wantHidden)
	}

	// Empty or whitespace root defaults to "."
	wdRoot := t.TempDir()
	writeStubCompose(t, filepath.Join(wdRoot, "svc"), "compose.yaml")
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(wdRoot); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	for _, input := range []string{"", "   ", "."} {
		got, err := DiscoverRecursiveComposeFiles(input)
		if err != nil {
			t.Fatalf("DiscoverRecursiveComposeFiles(%q) failed: %v", input, err)
		}
		want := []string{filepath.Join("svc", "compose.yaml")}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("input %q: got %v, want %v", input, got, want)
		}
	}
}

func TestDiscoverRecursiveComposeFilesEmptyAndErrors(t *testing.T) {
	emptyDir := t.TempDir()
	// Put only a skipped directory with a compose file and a non-compose file at root
	writeStubCompose(t, filepath.Join(emptyDir, "node_modules"), "compose.yaml")
	if err := os.WriteFile(filepath.Join(emptyDir, "notes.txt"), []byte("none"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := DiscoverRecursiveComposeFiles(emptyDir)
	if err != nil {
		t.Fatalf("expected nil error for valid empty directory, got %v", err)
	}
	if got != nil {
		t.Fatalf("expected nil slice when zero compose files found, got %v", got)
	}

	// Missing directory returns error
	missing := filepath.Join(emptyDir, "does-not-exist")
	if _, err := DiscoverRecursiveComposeFiles(missing); err == nil {
		t.Fatalf("expected error for missing directory %q", missing)
	}

	// File instead of directory returns error
	filePath := filepath.Join(emptyDir, "notes.txt")
	if _, err := DiscoverRecursiveComposeFiles(filePath); err == nil {
		t.Fatalf("expected error when root %q is a file, not a directory", filePath)
	}
}

func TestDiscoverRecursiveComposeFilesCaseInsensitiveSkip(t *testing.T) {
	root := t.TempDir()
	want := writeStubCompose(t, filepath.Join(root, "app"), "compose.yaml")
	writeStubCompose(t, filepath.Join(root, "Node_Modules", "pkg"), "compose.yaml")
	writeStubCompose(t, filepath.Join(root, "VENDOR", "lib"), "compose.yaml")

	got, err := DiscoverRecursiveComposeFiles(root)
	if err != nil {
		t.Fatalf("DiscoverRecursiveComposeFiles failed: %v", err)
	}
	if !reflect.DeepEqual(got, []string{want}) {
		t.Fatalf("got %v, want [%s]", got, want)
	}
}

func TestLoadSpecsContainmentRejectsEscapes(t *testing.T) {
	outer := t.TempDir()
	outsideDir := filepath.Join(outer, "outside")
	scanRoot := filepath.Join(outer, "stacks")
	stackDir := filepath.Join(scanRoot, "app")
	for _, d := range []string{outsideDir, stackDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	outsideInc := filepath.Join(outsideDir, "inc.yaml")
	if err := os.WriteFile(outsideInc, []byte("services:\n  ext:\n    image: alpine:3.20\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideEnv := filepath.Join(outsideDir, "secret.env")
	if err := os.WriteFile(outsideEnv, []byte("SECRET=123\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		yaml    string
		wantSub string
	}{
		{
			name:    "include outside root",
			yaml:    "include:\n  - ../../outside/inc.yaml\nservices:\n  app:\n    image: alpine:3.20\n",
			wantSub: "escapes scan root",
		},
		{
			name:    "extends.file outside root",
			yaml:    "services:\n  app:\n    extends:\n      file: ../../outside/inc.yaml\n      service: ext\n",
			wantSub: "escapes scan root",
		},
		{
			name:    "env_file outside root",
			yaml:    "services:\n  app:\n    image: alpine:3.20\n    env_file:\n      - ../../outside/secret.env\n",
			wantSub: "escapes scan root",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cf := filepath.Join(stackDir, "compose.yaml")
			if err := os.WriteFile(cf, []byte(tc.yaml), 0o644); err != nil {
				t.Fatal(err)
			}
			_, _, err := LoadSpecs(context.Background(), LoadOptions{
				Files:       []string{cf},
				WorkingDir:  stackDir,
				ContainRoot: scanRoot,
			})
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("expected containment error containing %q, got %v", tc.wantSub, err)
			}
		})
	}
}
