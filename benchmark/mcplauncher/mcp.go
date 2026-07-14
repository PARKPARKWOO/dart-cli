// Package mcplauncher is the MCP-only agent frontend. It accepts exactly
// `mcp serve` and contains no CLI command parser.
package mcplauncher

import (
	"context"
	"errors"

	"github.com/PARKPARKWOO/dart-cli/benchmark/policy"
	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/domains"
	"github.com/PARKPARKWOO/dart-cli/frontends/mcpserver"
)

type Config struct {
	Invoker    registry.Invoker
	AllowedOps []string
	Version    string
}

func Serve(ctx context.Context, cfg Config, args []string) error {
	if len(args) != 2 || args[0] != "mcp" || args[1] != "serve" {
		return errors.New("MCP benchmark frontend accepts exactly: mcp serve")
	}
	domains.RegisterAll()
	surface, err := policy.Validate(cfg.AllowedOps)
	if err != nil {
		return errors.New("invalid benchmark MCP configuration")
	}
	if cfg.Invoker == nil {
		return errors.New("benchmark gateway unavailable")
	}
	return mcpserver.ServeWithInvokerAndCatalog(ctx, cfg.Invoker, cfg.Version, policy.Catalog(surface))
}
