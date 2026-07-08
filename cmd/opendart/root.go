package opendart

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

func newRoot(version string) *cobra.Command {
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
	return root
}

// Execute runs the CLI. Exit codes: 0 ok, 1 API error, 2 key error, 3 usage, 4 quota.
func Execute(version string) int {
	root := newRoot(version)
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return exitCode(err)
	}
	return 0
}

func exitCode(err error) int { return 1 } // Task 9에서 분기
