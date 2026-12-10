package main

import (
	"os"

	"github.com/faizaanp/dockflight/internal/cli"
)

var version = ""

func main() {
	if version != "" {
		cli.Version = version
	}
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
