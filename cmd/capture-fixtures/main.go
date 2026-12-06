package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func main() {
	outDir := flag.String("out", "testdata/configs", "output directory")
	timeout := flag.Duration("timeout", 15*time.Second, "per-image registry timeout")
	flag.Parse()
	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		panic(err)
	}
	targets := map[string]string{
		"postgres17.json": "postgres:17",
		"postgres18.json": "postgres:18",
		"openjdk17.json":  "eclipse-temurin:17-jre",
		"openjdk21.json":  "eclipse-temurin:21-jre",
		"traefik2.json":   "traefik:v2.11",
		"traefik3.json":   "traefik:v3.3",
		"alpine319.json":  "alpine:3.19",
		"alpine320.json":  "alpine:3.20",
	}
	plat := v1.Platform{OS: "linux", Architecture: "amd64"}
	for file, refStr := range targets {
		ref, err := name.ParseReference(refStr)
		if err != nil {
			panic(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), *timeout)
		img, err := remote.Image(ref, remote.WithContext(ctx), remote.WithAuthFromKeychain(authn.DefaultKeychain), remote.WithPlatform(plat))
		if err != nil {
			cancel()
			fmt.Fprintf(os.Stderr, "warn: skipping %s: %v\n", refStr, err)
			continue
		}
		raw, err := img.RawConfigFile()
		cancel()
		if err != nil {
			fmt.Fprintf(os.Stderr, "warn: skipping %s config: %v\n", refStr, err)
			continue
		}
		if err := os.WriteFile(filepath.Join(*outDir, file), raw, 0o644); err != nil {
			panic(err)
		}
		fmt.Printf("saved %s (%d bytes)\n", file, len(raw))
	}
}
