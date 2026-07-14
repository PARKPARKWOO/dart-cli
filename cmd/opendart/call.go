package opendart

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/PARKPARKWOO/dart-cli/core/registry"
)

type usageError struct{ error }

func (e *usageError) Unwrap() error { return e.error }

func parseParams(pairs []string, dataJSON string) (map[string]any, error) {
	in := map[string]any{}
	if dataJSON != "" {
		if err := json.Unmarshal([]byte(dataJSON), &in); err != nil {
			return nil, fmt.Errorf("--data is not valid JSON: %w", err)
		}
	}
	for _, kv := range pairs {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			return nil, fmt.Errorf("bad -p %q (want key=value)", kv)
		}
		in[k] = v
	}
	return in, nil
}

func emit(cmd *cobra.Command, v any) error {
	return emitTo(cmd.OutOrStdout(), cmd, v)
}

// emitTo renders v as JSON to an explicit writer, honoring the same --pretty
// convention as emit. Used to put output on stderr (e.g. an error-path
// summary) without disturbing the stdout success-output contract.
func emitTo(w io.Writer, cmd *cobra.Command, v any) error {
	pretty, _ := cmd.Flags().GetBool("pretty")
	enc := json.NewEncoder(w)
	if pretty {
		enc.SetIndent("", "  ")
	}
	return enc.Encode(v)
}

func newOpsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "ops",
		Short: "등록된 오퍼레이션 목록 (JSON)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			type opInfo struct {
				Name        string `json:"name"`
				KeyRequired bool   `json:"key_required"`
				Summary     string `json:"summary"`
			}
			var out []opInfo
			for _, op := range registry.All() {
				out = append(out, opInfo{op.Name, op.KeyRequired, op.Summary})
			}
			return emit(cmd, out)
		},
	}
}

func newCallCmd() *cobra.Command {
	var pairs []string
	var data string
	cmd := &cobra.Command{
		Use:   "call <operation>",
		Short: "오퍼레이션 실행 (예: opendart call corp.find -p query=쿠팡)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			op, ok := registry.Get(args[0])
			if !ok {
				return &usageError{fmt.Errorf("unknown operation %q — see `opendart ops`", args[0])}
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
			profile, _ := cmd.Flags().GetString("profile")
			env, err := BuildEnv(profile)
			if err != nil {
				return err
			}
			out, err := op.Invoke(cmd.Context(), env, in)
			if err != nil {
				return err
			}
			return emit(cmd, out)
		},
	}
	cmd.Flags().StringArrayVarP(&pairs, "param", "p", nil, "파라미터 key=value (반복)")
	cmd.Flags().StringVar(&data, "data", "", "JSON params")
	return cmd
}
