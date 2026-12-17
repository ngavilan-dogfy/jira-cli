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
	commentJSON   bool
	commentDryRun bool
	commentFile   string
	commentEditor bool
	commentAttach []string
	commentReply  string
)

var commentCmd = &cobra.Command{
	Use:   "comment <issue-key> [message]",
	Short: "Add a comment to an issue",
	Long: `Add a comment to an issue, written in markdown — headings, lists (including
nested lists), bold, italic, code, tables, panels and links become Jira's own
formatting. A bare URL becomes a link.

Mention people with @[Name]: the name (or email) is looked up and they are
notified. Role shortcuts @[assignee], @[reporter] and @[me] also work.
Ambiguous names are narrowed using issue participants and project members;
if still ambiguous, the comment is not posted and candidates are listed.
@[Name](accountId) skips the lookup.

Input sources:
  • inline message argument(s)
  • -f / --file <path>
  • piped via stdin
  • in a terminal with no message (or -e/--editor) → opens $EDITOR

Output:
  • TTY    → success message + direct link to the comment
  • Piped  → just the issue key (for chaining)
  • --json → {"key":"PROJ-100","commented":true,"commentId":"...","url":"..."}
  • A reply posted without its thread or quote exits 1 with the comment URL.
    Inspect that comment before retrying to avoid duplicate posts.

Examples:
  jira comment PROJ-100                                       # compose in $EDITOR
  jira comment PROJ-100 "Deployed to staging"
  jira comment PROJ-100 --reply 12345 "Done, ready to retest" # reply in thread (or quoted fallback)
  jira comment 100 "See screenshot" --attach ./error.png
  jira comment PROJ-100 -f release-notes.md
  echo "Automated comment" | jira comment PROJ-100
  jira comment PROJ-100 "@[assignee] can you review [the PR](https://example.com/pr/7)?"
  jira comment PROJ-100 --dry-run < note.md                   # preview ADF; post nothing`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		key := normalizeKey(args[0])

		var message string
		switch {
		case commentFile != "":
			data, err := os.ReadFile(commentFile)
			if err != nil {
				return fmt.Errorf("failed to read %s: %w", commentFile, err)
			}
			message = strings.TrimSpace(string(data))
		case len(args) >= 2 && !commentEditor:
			message = strings.Join(args[1:], " ")
		case commentEditor || (len(args) == 1 && isTTY()):
			initial := ""
			if len(args) >= 2 {
				initial = strings.Join(args[1:], " ")
			}
			edited, err := openInEditor(key+"-comment", initial,
				"Commenting on "+key+" (lines starting with '# jira:' are ignored)",
				"Markdown supported · Mention with @[Name], @[email], @[assignee], @[reporter]",
				"Leave empty to cancel.",
			)
			if err != nil {
				return err
			}
			message = edited
		default:
			// Read from stdin
			data, err := io.ReadAll(os.Stdin)
			if err != nil {
				return fmt.Errorf("failed to read from stdin: %w", err)
			}
			message = strings.TrimSpace(string(data))
		}

		if message == "" {
			return fmt.Errorf("comment message cannot be empty")
		}

		if err := validateFiles(commentAttach); err != nil {
			return err
		}
		if commentDryRun {
			// Resolves mentions (read-only) and prints the document Jira
			// would receive, so formatting can be checked before posting.
			adf, err := client.MarkdownToADFForIssue(key, message)
			if err != nil {
				return err
			}
			out := map[string]interface{}{"key": key, "commented": false, "dryRun": true, "body": adf}
			if commentReply != "" {
				out["replyTo"] = commentReply
			}
			if len(commentAttach) > 0 {
				out["attachments"] = commentAttach
			}
			return printJSON(out)
		}

		// Upload attachments before posting so missing/invalid files fail fast.
		var uploaded []jira.Attachment
		if len(commentAttach) > 0 {
			atts, err := client.AddAttachment(key, commentAttach)
			if err != nil {
				return fmt.Errorf("failed to attach files: %w", err)
			}
			uploaded = atts
		}

		if isTTY() && !commentJSON {
			if bare := jira.BareMentions(message); len(bare) > 0 {
				fmt.Fprintf(os.Stderr, "note: %s sent as plain text — use @[Name] to notify people in Jira\n", strings.Join(bare, ", "))
			}
		}

		var created *jira.Comment
		var threaded bool
		var err error
		if commentReply != "" {
			created, threaded, err = client.ReplyToComment(key, commentReply, message)
		} else {
			created, err = client.AddCommentResult(key, message)
		}
		if err != nil && created == nil {
			return fmt.Errorf("failed to add comment: %w", err)
		}
		replyErr := err

		commentURL := client.BrowseURL(key)
		commentID := ""
		if created != nil && created.ID != "" {
			commentID = created.ID
			commentURL += "?focusedCommentId=" + created.ID
		}

		if replyErr != nil {
			// The POST succeeded, so retrying the command would post twice.
			replyErr = fmt.Errorf("comment posted at %s without a thread or quote: %w. Do not repost", commentURL, replyErr)
		}
		if commentJSON {
			out := map[string]interface{}{
				"key":       key,
				"commented": true,
				"url":       commentURL,
			}
			if commentID != "" {
				out["commentId"] = commentID
			}
			if commentReply != "" {
				out["replyTo"] = commentReply
				out["threaded"] = threaded
			}
			if len(uploaded) > 0 {
				names := make([]string, len(uploaded))
				for i, a := range uploaded {
					names[i] = a.Filename
				}
				out["attachments"] = names
			}
			if replyErr != nil {
				out["quoted"] = false
				out["warning"] = replyErr.Error()
			}
			if err := printJSON(out); err != nil {
				return err
			}
			return replyErr
		}
		if replyErr != nil {
			return replyErr
		}

		if !isTTY() {
			fmt.Println(key)
			return nil
		}

		msg := fmt.Sprintf("  OK  Comment added to %s", key)
		if commentReply != "" {
			if threaded {
				msg = fmt.Sprintf("  OK  Reply added to %s (thread #%s)", key, commentReply)
			} else {
				msg = fmt.Sprintf("  OK  Reply added to %s (quoted #%s)", key, commentReply)
			}
		}
		if len(uploaded) > 0 {
			msg += fmt.Sprintf(" (+%d attachment(s))", len(uploaded))
		}
		fmt.Println(ui.SuccessStyle.Render(msg))
		if commentID != "" {
			fmt.Println(ui.Dimmed.Render("  " + commentURL))
		}
		return nil
	},
}

func init() {
	commentCmd.Flags().BoolVar(&commentJSON, "json", false, "Output as JSON")
	commentCmd.Flags().BoolVar(&commentDryRun, "dry-run", false, "Print the document that would be sent, as JSON, and post nothing")
	commentCmd.Flags().StringVarP(&commentFile, "file", "f", "", "Read comment markdown from a file")
	commentCmd.Flags().BoolVarP(&commentEditor, "editor", "e", false, "Compose comment in $EDITOR")
	commentCmd.Flags().StringSliceVar(&commentAttach, "attach", nil, "Attach file(s) to the issue alongside the comment (repeatable)")
	commentCmd.Flags().StringVar(&commentReply, "reply", "", "Reply to a specific comment ID (native thread when supported, else quoted reply + @mention)")
	rootCmd.AddCommand(commentCmd)
}
