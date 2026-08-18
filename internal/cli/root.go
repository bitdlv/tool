package cli

import (
	"fmt"
	"io"

	toolconfig "github.com/bitdlv/tool/internal/config"
	"github.com/spf13/cobra"
)

const version = "0.1.0"

func New(stdout, stderr io.Writer) *cobra.Command {
	root := &cobra.Command{
		Use:           "tool",
		Short:         "Cross-platform database, gateway and OpenAPI maintenance toolkit",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       version,
	}
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.PersistentFlags().String("config", toolconfig.DefaultPath, "fixed YAML configuration file")
	root.AddCommand(newGatewayCommand(), newDBCommand(), newOpenAPICommand())
	return root
}

func loadConfig(command *cobra.Command) (*toolconfig.Config, error) {
	path, err := command.Root().PersistentFlags().GetString("config")
	if err != nil {
		return nil, fmt.Errorf("read --config: %w", err)
	}
	return toolconfig.Load(path)
}

func Execute(stdout, stderr io.Writer, args []string) error {
	root := New(stdout, stderr)
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		return fmt.Errorf("tool: %w", err)
	}
	return nil
}
