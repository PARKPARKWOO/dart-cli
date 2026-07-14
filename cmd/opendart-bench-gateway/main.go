package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/PARKPARKWOO/dart-cli/benchmark/gateway"
	"github.com/PARKPARKWOO/dart-cli/benchmark/policy"
	"github.com/PARKPARKWOO/dart-cli/domains"
)

func main() { os.Exit(run()) }

func run() int {
	fs := flag.NewFlagSet("opendart-bench-gateway", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var cfg gateway.Config
	var allowedCSV string
	fs.StringVar(&cfg.BackendSocket, "backend-socket", "", "host broker socket")
	fs.StringVar(&cfg.BackendCapabilityFile, "backend-capability-file", "", "host broker capability")
	fs.IntVar(&cfg.BackendUID, "backend-uid", -1, "expected backend owner uid")
	fs.IntVar(&cfg.BackendGID, "backend-gid", -1, "expected backend owner gid")
	fs.Uint64Var(&cfg.BackendSocketDev, "backend-socket-dev", 0, "expected backend socket device")
	fs.Uint64Var(&cfg.BackendSocketIno, "backend-socket-ino", 0, "expected backend socket inode")
	fs.Uint64Var(&cfg.BackendCapabilityDev, "backend-capability-dev", 0, "expected backend capability device")
	fs.Uint64Var(&cfg.BackendCapabilityIno, "backend-capability-ino", 0, "expected backend capability inode")
	fs.StringVar(&cfg.FrontendSocket, "frontend-socket", "", "agent frontend socket")
	fs.StringVar(&allowedCSV, "allowed-ops", "", "benchmark operation allowlist")
	fs.StringVar(&cfg.FrontendExecutable, "frontend-executable", "", "immutable agent frontend executable")
	fs.StringVar(&cfg.FrontendSHA256, "frontend-sha256", "", "agent frontend SHA-256")
	fs.IntVar(&cfg.FrontendUID, "frontend-uid", -1, "expected agent frontend uid")
	fs.IntVar(&cfg.FrontendGID, "frontend-gid", -1, "expected agent frontend gid")
	fs.IntVar(&cfg.GatewayUID, "gateway-uid", -1, "irreversible post-setup gateway uid")
	fs.IntVar(&cfg.GatewayGID, "gateway-gid", -1, "irreversible post-setup gateway gid")
	if err := fs.Parse(os.Args[1:]); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "benchmark gateway: invalid arguments")
		return 2
	}
	cfg.AllowedOps = policy.ParseCSV(allowedCSV)
	domains.RegisterAll()
	server, err := gateway.New(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "benchmark gateway: secure startup failed")
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := server.Serve(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "benchmark gateway: serving failed")
		return 1
	}
	return 0
}
