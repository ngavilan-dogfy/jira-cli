package cmd

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/ngavilan-dogfy/jira-cli/ui"

	"github.com/spf13/cobra"
)

var (
	batchDryRun      bool
	batchJSON        bool
	batchConcurrency int
)

var batchCmd = &cobra.Command{
	Use:   "batch <action> [args...]",
	Short: "Run an action on multiple issues from stdin",
	Long: `Read issue keys from stdin (one per line) and apply an action to each.

Actions:
  move <status>      Transition all issues to a status
  assign me          Assign all to yourself
  assign <id>        Assign all to account ID
  unassign           Unassign all
  label-add <l>      Add label(s) to all
  label-rm <l>       Remove label(s) from all
  comment <msg>      Add same comment to all

Reads keys from stdin — one key per line, ignores empty lines, lines
starting with #, and TSV header rows (KEY). Keys are auto-normalized
(e.g. "100" → "PROJ-100").

Output:
  Prints "OK <key>" or "ERR <key>: <reason>" for each issue.
  With --dry-run, prints "DRY-RUN <key>: <action>" and makes no API calls.
  Exit code is non-zero if any operation failed.

Examples:
  jira ls -s "In Refinement" --plain | jira batch move "In Progress"
  jira ls -s "In Refinement" --plain | jira batch move "In Progress" --dry-run
  echo -e "PROJ-100\nPROJ-101\nPROJ-102" | jira batch assign me
  jira ls -a --plain | awk '$3=="Done" {print $1}' | jira batch label-add archived
  cat keys.txt | jira batch -j 8 comment "Sprint review done"`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		action := args[0]
		if err := validateBatchAction(action, args[1:]); err != nil {
			return err
		}

		keys, err := parseBatchKeys(cmd.InOrStdin())
		if err != nil {
			return fmt.Errorf("cannot read batch input: %w", err)
		}
		if len(keys) == 0 {
			return fmt.Errorf("no issue keys received from stdin")
		}

		if batchDryRun {
			if batchJSON {
				return preview(cmd, "", map[string]any{"keys": keys, "action": action, "args": args[1:]})
			}
			desc := strings.Join(args, " ")
			for _, key := range keys {
				fmt.Printf("DRY-RUN %s: %s\n", key, desc)
			}
			return nil
		}

		// Resolve current user once before fanning out concurrent workers.
		var myselfID string
		if action == "assign" && (args[1] == "me" || args[1] == "--me") {
			myself, err := client.GetMyself()
			if err != nil {
				return err
			}
			myselfID = myself.AccountID
		}

		workers := batchConcurrency
		if workers < 1 {
			workers = 1
		}
		if workers > len(keys) {
			workers = len(keys)
		}

		errs := make([]error, len(keys))
		jobs := make(chan int, len(keys))
		for i := range keys {
			jobs <- i
		}
		close(jobs)

		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range jobs {
					errs[i] = runBatchAction(keys[i], action, args[1:], myselfID)
				}
			}()
		}
		wg.Wait()

		var errCount int
		var results []map[string]any
		for i, key := range keys {
			if batchJSON {
				result := map[string]any{"key": key, "ok": errs[i] == nil}
				if errs[i] != nil {
					errCount++
					result["error"] = commandError(errs[i])["error"]
				}
				results = append(results, result)
				continue
			}
			if errs[i] != nil {
				errCount++
				fmt.Fprintf(os.Stderr, "ERR %s: %s\n", key, errs[i])
			} else {
				fmt.Printf("OK %s\n", key)
			}
		}

		if batchJSON {
			if err := printJSON(results); err != nil {
				return err
			}
		}
		if errCount > 0 {
			return fmt.Errorf("%d of %d operations failed", errCount, len(keys))
		}

		if isTTY() && !batchJSON {
			fmt.Fprintln(os.Stderr, ui.SuccessStyle.Render(fmt.Sprintf("  OK  %d issues processed", len(keys))))
		}
		return nil
	},
}

func validateBatchAction(action string, rest []string) error {
	switch action {
	case "move":
		if len(rest) < 1 {
			return fmt.Errorf("usage: jira batch move <status>")
		}
	case "assign":
		if len(rest) < 1 {
			return fmt.Errorf("usage: jira batch assign --me OR jira batch assign <account-id>")
		}
	case "unassign":
	case "label-add":
		if len(rest) < 1 {
			return fmt.Errorf("usage: jira batch label-add <label>...")
		}
	case "label-rm":
		if len(rest) < 1 {
			return fmt.Errorf("usage: jira batch label-rm <label>...")
		}
	case "comment":
		if len(rest) < 1 {
			return fmt.Errorf("usage: jira batch comment <message>")
		}
	default:
		return fmt.Errorf("unknown action %q — supported: move, assign, unassign, label-add, label-rm, comment", action)
	}
	return nil
}

func parseBatchKeys(r io.Reader) ([]string, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(nil, 1024*1024)
	var keys []string
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Take first field (support TSV input where key is first column)
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		// Skip TSV header row (e.g. `jira ls --plain | jira batch ...`)
		if strings.EqualFold(fields[0], "KEY") {
			continue
		}
		keys = append(keys, normalizeKey(fields[0]))
	}
	// A partial list must never reach the worker pool.
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return keys, nil
}

func runBatchAction(key, action string, rest []string, myselfID string) error {
	switch action {
	case "move":
		return batchMove(key, strings.Join(rest, " "))
	case "assign":
		if rest[0] == "me" || rest[0] == "--me" {
			return client.AssignIssue(key, myselfID)
		}
		return client.AssignIssue(key, rest[0])
	case "unassign":
		return client.AssignIssue(key, "")
	case "label-add":
		return client.UpdateLabels(key, rest, nil)
	case "label-rm":
		return client.UpdateLabels(key, nil, rest)
	case "comment":
		return client.AddComment(key, strings.Join(rest, " "))
	default:
		return fmt.Errorf("unknown action %q", action)
	}
}

func batchMove(key, target string) error {
	transitions, err := client.GetTransitions(key)
	if err != nil {
		return err
	}
	target = strings.ToLower(strings.TrimSpace(target))
	for _, t := range transitions {
		if strings.ToLower(t.Name) == target || strings.ToLower(t.To.Name) == target {
			return client.DoTransition(key, t.ID)
		}
	}
	return fmt.Errorf("no matching transition %q", target)
}

func init() {
	batchCmd.Flags().BoolVar(&batchDryRun, "dry-run", false, "Print actions that would run without making API calls")
	batchCmd.Flags().IntVarP(&batchConcurrency, "concurrency", "j", 4, "Number of concurrent API workers")
	batchCmd.Flags().BoolVar(&batchJSON, "json", false, "Output JSON including per-issue errors")
	rootCmd.AddCommand(batchCmd)
}
