// Package clilauncher is the CLI-only agent frontend. It deliberately has no
// MCP dependency or command surface.
package clilauncher

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/PARKPARKWOO/dart-cli/benchmark/policy"
	"github.com/PARKPARKWOO/dart-cli/core/redact"
	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/domains"
)

type Config struct {
	Invoker    registry.Invoker
	AllowedOps []string
	Version    string
}

type usageError struct{ error }

func Run(ctx context.Context, cfg Config, args []string, stdout, stderr io.Writer) int {
	domains.RegisterAll()
	if len(args) == 1 && args[0] == "version" {
		fmt.Fprintf(stdout, "opendart-bench-cli %s\n", cfg.Version)
		return 0
	}
	surface, err := policy.Validate(cfg.AllowedOps)
	if err != nil {
		fmt.Fprintln(stderr, "error: invalid benchmark CLI configuration")
		return 1
	}
	if cfg.Invoker == nil {
		fmt.Fprintln(stderr, "error: benchmark gateway unavailable")
		return 1
	}
	root := newRoot(cfg.Version, cfg.Invoker, surface)
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	if err := root.ExecuteContext(ctx); err != nil {
		fmt.Fprintln(stderr, "error:", redact.Apply(err.Error()))
		var usage *usageError
		if errors.As(err, &usage) {
			return 3
		}
		return 1
	}
	return 0
}

func newRoot(version string, invoker registry.Invoker, surface policy.Surface) *cobra.Command {
	var pretty bool
	root := &cobra.Command{
		Use: "opendart", Short: "isolated OpenDART CLI benchmark frontend",
		SilenceUsage: true, SilenceErrors: true,
	}
	root.PersistentFlags().BoolVar(&pretty, "pretty", false, "indent JSON output")
	root.AddCommand(&cobra.Command{
		Use: "version", Args: noArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintf(cmd.OutOrStdout(), "opendart-bench-cli %s\n", version)
		},
	})
	root.AddCommand(newOpsCommand(surface, &pretty), newCallCommand(invoker, surface, &pretty))
	return root
}

func newOpsCommand(surface policy.Surface, pretty *bool) *cobra.Command {
	return &cobra.Command{
		Use: "ops", Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			type opInfo struct {
				Name        string `json:"name"`
				KeyRequired bool   `json:"key_required"`
				Summary     string `json:"summary"`
			}
			catalog := policy.Catalog(surface)
			out := make([]opInfo, 0, len(catalog))
			for _, op := range catalog {
				out = append(out, opInfo{op.Name, op.KeyRequired, op.Summary})
			}
			return emit(cmd.OutOrStdout(), out, *pretty, surface.Mode)
		},
	}
}

func newCallCommand(invoker registry.Invoker, surface policy.Surface, pretty *bool) *cobra.Command {
	var pairs []string
	var data string
	cmd := &cobra.Command{
		Use: "call <operation>",
		Args: func(cmd *cobra.Command, args []string) error {
			if err := cobra.ExactArgs(1)(cmd, args); err != nil {
				return &usageError{err}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if args[0] == policy.DeniedOperation {
				return errors.New("operation denied by benchmark policy")
			}
			if !surface.Allows(args[0]) {
				return &usageError{errors.New("operation not allowed")}
			}
			op, ok := registry.Get(args[0])
			if !ok {
				return &usageError{errors.New("unknown operation")}
			}
			in, err := parseParams(pairs, data)
			if err != nil {
				return &usageError{err}
			}
			if err := registry.ValidateParams(op, in); err != nil {
				return &usageError{err}
			}
			if err := registry.CoerceParams(op, in); err != nil {
				return &usageError{err}
			}
			out, err := invoker.Invoke(cmd.Context(), args[0], in)
			if err != nil {
				return err
			}
			return emit(cmd.OutOrStdout(), out, *pretty, surface.Mode)
		},
	}
	cmd.Flags().StringArrayVarP(&pairs, "param", "p", nil, "parameter key=value (repeatable)")
	cmd.Flags().StringVar(&data, "data", "", "JSON params")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return &usageError{err} })
	return cmd
}

func parseParams(pairs []string, data string) (map[string]any, error) {
	in := map[string]any{}
	if data != "" {
		dec := json.NewDecoder(strings.NewReader(data))
		if err := dec.Decode(&in); err != nil {
			return nil, errors.New("--data is not valid JSON")
		}
		if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) || in == nil {
			return nil, errors.New("--data must be one JSON object")
		}
	}
	for _, pair := range pairs {
		name, value, ok := strings.Cut(pair, "=")
		if !ok || name == "" {
			return nil, errors.New("bad --param (want key=value)")
		}
		in[name] = value
	}
	return in, nil
}

func emit(w io.Writer, value any, pretty bool, mode policy.Mode) error {
	if mode == policy.L1 && !pretty {
		raw, err := json.Marshal(value)
		if err != nil {
			return err
		}
		_, err = io.Copy(w, bytes.NewReader(raw))
		return err
	}
	enc := json.NewEncoder(w)
	if pretty {
		enc.SetIndent("", "  ")
	}
	return enc.Encode(value)
}

func noArgs(cmd *cobra.Command, args []string) error {
	if err := cobra.NoArgs(cmd, args); err != nil {
		return &usageError{err}
	}
	return nil
}
