package cli

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Saved-report commands inherit the legacy scan flags for compatible parsing,
// but reject them explicitly. A local template avoids hiding shared pflag.Flag
// pointers or registering process-global template functions during Execute.
func setSavedReportHelp(command *cobra.Command) {
	command.SetUsageTemplate(`Usage:
  {{.UseLine}}
{{if .HasAvailableSubCommands}}
Available Commands:
{{range .Commands}}{{if .IsAvailableCommand}}  {{.Name}}  {{.Short}}
{{end}}{{end}}{{end}}{{if .HasExample}}
Examples:
{{.Example}}
{{end}}
Flags:
{{.LocalFlags.FlagUsages | trimTrailingWhitespaces}}

Global Flags:
{{with .InheritedFlags.Lookup "cache"}}      --cache string   {{.Usage}}
{{end}}  -j, --json   Emit JSON
`)
}

// Scope and snapshot accept source and resource controls. Render applicable
// inherited flags separately without changing the root command's flag objects.
func inventoryUsage(cmd *cobra.Command) error {
	global := pflag.NewFlagSet(cmd.Name(), pflag.ContinueOnError)
	cmd.InheritedFlags().VisitAll(func(flag *pflag.Flag) {
		if !inheritedFlagRejected(cmd, flag.Name) {
			global.AddFlag(flag)
		}
	})
	_, err := fmt.Fprintf(cmd.OutOrStderr(), "Usage:\n  %s\n\nExamples:\n%s\n\nFlags:\n%s\nGlobal Flags:\n%s",
		cmd.UseLine(), cmd.Example, cmd.LocalFlags().FlagUsages(), global.FlagUsages())
	return err
}
