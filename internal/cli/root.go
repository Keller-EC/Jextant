// Package cli defines the jextant commands and flags.
package cli

import "github.com/spf13/cobra"

// NewRootCommand returns the jextant command with all subcommands attached.
func NewRootCommand(version string) *cobra.Command {
	root := &cobra.Command{
		Use:   "jextant",
		Short: "Scan Joomla sites for installed extensions and known vulnerabilities",
		// main prints the error once, without the usage text.
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.AddCommand(newVersionCommand(version), newScanCommand(version))
	return root
}
