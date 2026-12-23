package cli

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/c3-oss/prosa/internal/boardmcp"
	"github.com/c3-oss/prosa/internal/cli/rpc"
)

// newBoardMCPCmd is started by agents and not by people.
func newBoardMCPCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "board-mcp",
		Short:  "The way of an agent to the board of its card",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cred, err := boardmcp.ReadCred()
			if err != nil {
				return err
			}
			return boardmcp.Serve(rpc.ContextOrBackground(cmd.Context()), boardmcp.Client(cred), os.Stdin, os.Stdout)
		},
	}
}
