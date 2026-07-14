package main

import (
	"context"
	"fmt"
	"os"

	"github.com/PARKPARKWOO/dart-cli/benchmark/frontend"
	"github.com/PARKPARKWOO/dart-cli/benchmark/mcplauncher"
)

var version = "dev"

func main() {
	client, allowedOps, err := frontend.OpenFixed()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error: secure frontend startup failed")
		os.Exit(1)
	}
	defer client.Close()
	cfg := mcplauncher.Config{
		Invoker:    client,
		AllowedOps: allowedOps,
		Version:    version,
	}
	if err := mcplauncher.Serve(context.Background(), cfg, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
