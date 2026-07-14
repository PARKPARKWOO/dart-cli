package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/PARKPARKWOO/dart-cli/benchmark/broker"
	"github.com/PARKPARKWOO/dart-cli/benchmark/fixture"
	"github.com/PARKPARKWOO/dart-cli/domains"
)

func main() { os.Exit(run()) }

func run() int {
	fs := flag.NewFlagSet("opendart-fixture-broker", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var fixtureDir, socketPath, capabilityFile, allowedCSV string
	var requestLimit, responseLimit int64
	var timeout, idleTimeout time.Duration
	fs.StringVar(&fixtureDir, "fixture-dir", "", "host-only fixture directory")
	fs.StringVar(&socketPath, "socket", "", "private Unix socket path")
	fs.StringVar(&capabilityFile, "capability-file", "", "0600 per-run capability file")
	fs.StringVar(&allowedCSV, "allowed-ops", "", "comma-separated operation allowlist")
	fs.Int64Var(&requestLimit, "request-limit-bytes", 1<<20, "maximum JSONL request bytes")
	fs.Int64Var(&responseLimit, "response-limit-bytes", 32<<20, "maximum JSONL result bytes")
	fs.DurationVar(&timeout, "request-timeout", 30*time.Second, "per-request deadline")
	fs.DurationVar(&idleTimeout, "idle-timeout", 15*time.Minute, "persistent gateway connection idle deadline")
	if err := fs.Parse(os.Args[1:]); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "fixture broker: invalid arguments")
		return 2
	}
	domains.RegisterAll()
	env, err := fixture.LoadEnv(fixtureDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fixture broker: invalid fixture bundle")
		return 1
	}
	server, err := broker.NewServer(broker.ServerConfig{
		Env: env, SocketPath: socketPath, CapabilityFile: capabilityFile,
		AllowedOps: splitOps(allowedCSV), RequestLimit: requestLimit,
		ResponseLimit: responseLimit, RequestTimeout: timeout, IdleTimeout: idleTimeout,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "fixture broker: invalid secure configuration")
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := server.Serve(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "fixture broker: serving failed")
		return 1
	}
	return 0
}

func splitOps(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return strings.Split(value, ",")
}
