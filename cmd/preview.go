package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

func init() {
	// comment and batch already provide their own preview formats.
	for _, c := range []*cobra.Command{createCmd, editCmd, assignCmd, unassignCmd, attachCmd,
		moveCmd, deleteCmd, commentEditCmd, commentRmCmd, fromPRCmd, linkCmd, labelAddCmd,
		labelRemoveCmd, watchCmd, unwatchCmd, branchCmd} {
		c.Flags().Bool("dry-run", false, "Print a JSON preview without writing to Jira or Git (may read current data)")
	}
}

func previewing(cmd *cobra.Command) bool {
	v, _ := cmd.Flags().GetBool("dry-run")
	return v
}
func preview(cmd *cobra.Command, key string, changes any) error {
	return printJSON(map[string]any{"dryRun": true, "action": cmd.Name(), "key": key, "changes": changes})
}
func validateFiles(files []string) error {
	for _, path := range files {
		f, err := os.Open(path)
		if err != nil {
			return fmt.Errorf("cannot open attachment: %w", err)
		}
		info, err := f.Stat()
		f.Close()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("attachment %q is not a regular file", path)
		}
	}
	return nil
}
