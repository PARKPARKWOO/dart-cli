package opendart

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/PARKPARKWOO/dart-cli/core/redact"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
	"github.com/PARKPARKWOO/dart-cli/domains"
)

func newRoot(version string) *cobra.Command {
	return newRootWithSyncDeps(version, productionSyncCommandDeps())
}

func newRootWithSyncDeps(version string, syncDeps syncCommandDeps) *cobra.Command {
	domains.RegisterAll()
	root := &cobra.Command{
		Use:           "opendart",
		Short:         "DART(전자공시) OpenAPI CLI + MCP server",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().String("profile", "", "config profile name")
	root.PersistentFlags().Bool("pretty", false, "indent JSON output")
	root.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "print version",
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintf(cmd.OutOrStdout(), "opendart %s\n", version)
		},
	})
	root.AddCommand(newOpsCmd(), newCallCmd(), newAuthCmd(), newMCPCmd(), newSyncCmdWithDeps(syncDeps))
	return root
}

// Execute runs the CLI. Exit codes: 0 ok, 1 API error, 2 key error, 3 usage, 4 quota.
func Execute(version string) int {
	root := newRoot(version)
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", redact.Apply(err.Error())) // 최종 싱크 방어선 — 모든 경로 마스킹(§5)
		return exitCode(err)
	}
	return 0
}

func exitCode(err error) int {
	var ue *usageError
	if errors.As(err, &ue) {
		return 3
	}
	if transport.IsQuota(err) {
		return 4
	}
	if transport.IsKeyError(err) {
		return 2
	}
	return 1
}
