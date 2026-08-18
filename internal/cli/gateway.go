package cli

import (
	"bytes"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"text/template"

	"github.com/bitdlv/gokit/kit/gwgen"
	"github.com/bitdlv/tool/internal/fileutil"
	"github.com/spf13/cobra"
)

func newGatewayCommand() *cobra.Command {
	command := &cobra.Command{Use: "gateway", Short: "Generate route source from protobuf HTTP annotations"}
	command.AddCommand(newGatewayGenerateCommand())
	return command
}

func newGatewayGenerateCommand() *cobra.Command {
	var protoFile, outFile, templateFile string
	var noAuth []string
	var yes bool
	command := &cobra.Command{
		Use:   "generate",
		Short: "Generate routes with a template from the fixed resource directory",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if protoFile == "" || outFile == "" {
				return fmt.Errorf("--proto and --out are required")
			}
			if templateFile == "" {
				cfg, err := loadConfig(cmd)
				if err != nil {
					return err
				}
				templateFile = filepath.Join(cfg.Resources.Templates, "gateway_routes.tpl")
			}
			if _, err := os.Stat(outFile); err == nil && !yes {
				return fmt.Errorf("output %s already exists; review it and pass --yes to overwrite", outFile)
			} else if err != nil && !os.IsNotExist(err) {
				return err
			}

			noAuthSet := make(map[string]bool, len(noAuth))
			for _, path := range noAuth {
				noAuthSet[path] = true
			}
			generated, err := renderGateway(protoFile, templateFile, noAuthSet)
			if err != nil {
				return err
			}
			if filepath.Ext(outFile) == ".go" {
				generated, err = format.Source(generated)
				if err != nil {
					return fmt.Errorf("format generated Go: %w", err)
				}
			}

			if err := os.MkdirAll(filepath.Dir(outFile), 0o755); err != nil {
				return err
			}
			temp, err := os.CreateTemp(filepath.Dir(outFile), ".tool-gateway-*.tmp")
			if err != nil {
				return err
			}
			tempPath := temp.Name()
			defer os.Remove(tempPath)
			if _, err := temp.Write(generated); err != nil {
				temp.Close()
				return err
			}
			if err := temp.Sync(); err != nil {
				temp.Close()
				return err
			}
			if err := temp.Close(); err != nil {
				return err
			}
			if err := fileutil.Publish(tempPath, outFile, yes); err != nil {
				return fmt.Errorf("publish generated routes: %w", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "generated %s\n", outFile)
			return nil
		},
	}
	command.Flags().StringVar(&protoFile, "proto", "", "input .proto file")
	command.Flags().StringVar(&outFile, "out", "", "generated output file")
	command.Flags().StringVar(&templateFile, "template", "", "text/template file")
	command.Flags().StringSliceVar(&noAuth, "no-auth", nil, "HTTP paths routed through the no-auth group")
	command.Flags().BoolVar(&yes, "yes", false, "allow overwriting an existing output file")
	return command
}

func renderGateway(protoFile, templateFile string, noAuth map[string]bool) ([]byte, error) {
	rpcs, err := gwgen.ParseProto(protoFile)
	if err != nil {
		return nil, err
	}
	var noAuthRPCs, authRPCs []gwgen.RPC
	for _, rpc := range rpcs {
		if noAuth[rpc.HTTPPath] {
			noAuthRPCs = append(noAuthRPCs, rpc)
		} else {
			authRPCs = append(authRPCs, rpc)
		}
	}
	parsed, err := template.ParseFiles(templateFile)
	if err != nil {
		return nil, fmt.Errorf("parse gateway template %s: %w", templateFile, err)
	}
	data := gwgen.TemplateData{
		NoAuthRoutes: gwgen.BuildRouteEntries(noAuthRPCs),
		AuthGroups:   gwgen.BuildServiceGroups(authRPCs),
	}
	var output bytes.Buffer
	if err := parsed.Execute(&output, data); err != nil {
		return nil, fmt.Errorf("execute gateway template: %w", err)
	}
	return output.Bytes(), nil
}
