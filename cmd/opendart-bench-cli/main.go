package main

import (
	"context"
	"fmt"
	"os"

	"github.com/PARKPARKWOO/dart-cli/benchmark/clilauncher"
	"github.com/PARKPARKWOO/dart-cli/benchmark/frontend"
)

var version = "dev"

func main() {
	client, allowedOps, err := frontend.OpenFixed()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error: secure frontend startup failed")
		os.Exit(1)
	}
	defer client.Close()
	cfg := clilauncher.Config{
		Invoker:    client,
		AllowedOps: allowedOps,
		Version:    version,
	}
	os.Exit(clilauncher.Run(context.Background(), cfg, os.Args[1:], os.Stdout, os.Stderr))
}
