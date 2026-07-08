package opendart

import (
	"github.com/spf13/cobra"

	"github.com/PARKPARKWOO/dart-cli/frontends/mcpserver"
)

func newMCPCmd() *cobra.Command {
	root := &cobra.Command{Use: "mcp", Short: "MCP 서버"}
	root.AddCommand(&cobra.Command{
		Use:   "serve",
		Short: "stdio MCP 서버 (claude mcp add 대상)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			profile, _ := cmd.Flags().GetString("profile")
			env, err := BuildEnv(profile)
			if err != nil {
				return err
			}
			return mcpserver.Serve(cmd.Context(), env, "dev")
		},
	})
	return root
}
