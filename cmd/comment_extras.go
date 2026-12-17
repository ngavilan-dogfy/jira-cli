package cmd

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/ngavilan-dogfy/jira-cli/jira"
	"github.com/ngavilan-dogfy/jira-cli/ui"

	"github.com/spf13/cobra"
)

var (
	commentEditJSON   bool
	commentEditLast   bool
	commentEditEditor bool
	commentRmJSON     bool
)

var commentEditCmd = &cobra.Command{
	Use:   "comment-edit <issue-key> [comment-id] [message]",
	Short: "Edit an existing comment",
	Long: `Replace the body of an existing comment.

Use --last to edit your most recent comment on the issue without looking up
its ID. In a terminal without a message (or with -e/--editor), opens $EDITOR
pre-filled with the current comment text.

Find a specific comment ID with: jira show <key> --json | jq '.comments[].id'

Examples:
  jira comment-edit PROJ-251 --last                           # edit your last comment in $EDITOR
  jira comment-edit PROJ-251 --last "Updated context"
  jira comment-edit PROJ-251 12345 "Updated context"
  echo "New body" | jira comment-edit PROJ-251 12345`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		key := normalizeKey(args[0])

		var commentID string
		var existingBody string
		var msgArgs []string

		if commentEditLast {
			me, err := client.GetMyself()
			if err != nil {
				return fmt.Errorf("failed to identify current user: %w", err)
			}
			if me.AccountID == "" {
				return fmt.Errorf("current user has no account ID")
			}
			comments, err := client.GetAllComments(key)
			if err != nil {
				return fmt.Errorf("failed to fetch comments: %w", err)
			}
			for i := len(comments.Comments) - 1; i >= 0; i-- {
				if comments.Comments[i].Author.AccountID == me.AccountID {
					commentID = comments.Comments[i].ID
					existingBody = strings.TrimSpace(jira.ADFToText(comments.Comments[i].Body))
					break
				}
			}
			if commentID == "" {
				return fmt.Errorf("no comment by you found on %s", key)
			}
			msgArgs = args[1:]
		} else {
			if len(args) < 2 {
				return fmt.Errorf("usage: jira comment-edit <issue-key> <comment-id> [message] (or pass --last)")
			}
			commentID = args[1]
			msgArgs = args[2:]
		}

		var message string
		switch {
		case len(msgArgs) >= 1 && !commentEditEditor:
			message = strings.Join(msgArgs, " ")
		case commentEditEditor || (len(msgArgs) == 0 && isTTY()):
			initial := existingBody
			if len(msgArgs) >= 1 {
				initial = strings.Join(msgArgs, " ")
			}
			edited, err := openInEditor(key+"-comment-"+commentID, initial,
				fmt.Sprintf("Editing comment %s on %s (lines starting with '# jira:' are ignored)", commentID, key),
				"Leave empty to cancel.",
			)
			if err != nil {
				return err
			}
			message = edited
		default:
			data, err := io.ReadAll(os.Stdin)
			if err != nil {
				return fmt.Errorf("failed to read from stdin: %w", err)
			}
			message = strings.TrimSpace(string(data))
		}
		if message == "" {
			return fmt.Errorf("comment message cannot be empty")
		}

		if previewing(cmd) {
			adf, err := client.MarkdownToADFForIssue(key, message)
			if err != nil {
				return err
			}
			return preview(cmd, key, map[string]any{"commentId": commentID, "body": adf})
		}
		if err := client.EditComment(key, commentID, message); err != nil {
			return fmt.Errorf("failed to edit comment: %w", err)
		}
		if commentEditJSON {
			return printJSON(map[string]interface{}{"key": key, "commentId": commentID, "edited": true})
		}
		if !isTTY() {
			fmt.Println(key)
			return nil
		}
		fmt.Println(ui.SuccessStyle.Render(fmt.Sprintf("  OK  Comment %s on %s edited", commentID, key)))
		return nil
	},
}

var commentRmCmd = &cobra.Command{
	Use:     "comment-rm <issue-key> <comment-id>",
	Aliases: []string{"comment-delete"},
	Short:   "Delete a comment",
	Long: `Delete a comment by ID. Find IDs with: jira show <key> --json | jq '.comments[].id'

Examples:
  jira comment-rm PROJ-251 12345`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		key := normalizeKey(args[0])
		commentID := args[1]
		if previewing(cmd) {
			return preview(cmd, key, map[string]any{"commentId": commentID})
		}
		if err := client.DeleteComment(key, commentID); err != nil {
			return fmt.Errorf("failed to delete comment: %w", err)
		}
		if commentRmJSON {
			return printJSON(map[string]interface{}{"key": key, "commentId": commentID, "deleted": true})
		}
		if !isTTY() {
			fmt.Println(key)
			return nil
		}
		fmt.Println(ui.SuccessStyle.Render(fmt.Sprintf("  OK  Comment %s on %s deleted", commentID, key)))
		return nil
	},
}

func init() {
	commentEditCmd.Flags().BoolVar(&commentEditJSON, "json", false, "Output as JSON")
	commentEditCmd.Flags().BoolVar(&commentEditLast, "last", false, "Edit your most recent comment on the issue")
	commentEditCmd.Flags().BoolVarP(&commentEditEditor, "editor", "e", false, "Edit comment in $EDITOR")
	commentRmCmd.Flags().BoolVar(&commentRmJSON, "json", false, "Output as JSON")
	rootCmd.AddCommand(commentEditCmd)
	rootCmd.AddCommand(commentRmCmd)
}
