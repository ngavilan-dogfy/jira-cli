package cmd

import (
	"fmt"
	"strings"
	"sync"

	"github.com/ngavilan-dogfy/jira-cli/jira"

	"github.com/spf13/cobra"
)

var (
	contextJSONFlag    bool
	contextHistoryMax  int
	contextCommentsMax int
	contextFast        bool
)

// contextExtras holds the best-effort enrichment data: anything here failing
// to load must not break the command.
type contextExtras struct {
	remoteLinks []jira.RemoteLink
	watchers    *jira.WatchersResult
	worklogs    []jira.Worklog
	dev         *jira.DevStatus
}

var contextCmd = &cobra.Command{
	Use:     "context <issue-key> [issue-key...]",
	Aliases: []string{"ctx"},
	Short:   "Full issue context in one call (optimized for AI agents)",
	Long: `Aggregate everything about an issue in a single command: fields,
description, comments (oldest first, default limit 100), linked issues, subtasks,
attachments, change history, available transitions, remote links
(Confluence/web), watchers, worklogs, linked development info (GitHub
branches/PRs/commits) — and, for epics, their child issues.

Designed so an AI agent (or a human) can load the complete context of a
ticket with one call instead of chaining show + history + transitions.

Output:
  • default → a markdown document (ideal to paste into an LLM prompt)
  • --json  → one object for a single key, or an ordered array for several
  • --compact or --fields → JSON with only the requested data

Examples:
  jira context PROJ-100               # markdown context dump
  jira context PROJ-100 --json        # same, structured
  jira context PROJ-100 --history 0   # skip change history
  jira context PROJ-100 --fast        # core data only (fewer API calls)
  jira ctx 100                        # shorthand key + alias
  jira ctx 100 101 --compact          # short summaries in input order
  jira ctx 100 --fields key,status,availableTransitions`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		sel, err := readSelection(cmd)
		if err != nil {
			return err
		}
		if contextCommentsMax < 0 || contextHistoryMax < 0 {
			return fmt.Errorf("--comments and --history must be zero or positive")
		}
		if sel.active() {
			if contextFast && (sel.wants("remoteLinks") || sel.wants("watchers") || sel.wants("worklogs") || sel.wants("development")) {
				return fmt.Errorf("remove --fast to request remoteLinks, watchers, worklogs or development")
			}
			if contextCommentsMax == 0 && (sel.wants("comments") || sel.wants("commentsTotal")) {
				return fmt.Errorf("cannot select comments with --comments 0")
			}
			if contextHistoryMax == 0 && sel.wants("history") {
				return fmt.Errorf("cannot select history with --history 0")
			}
		}
		asJSON := contextJSONFlag || sel.active()
		rows := make([]contextRow, len(args))
		// Bound fan-out and preserve the input order, including short keys
		// and pasted links. Never emit a partial JSON array on failure.
		for start := 0; start < len(args); start += 3 {
			end := min(start+3, len(args))
			var wg sync.WaitGroup
			for i := start; i < end; i++ {
				wg.Go(func() { rows[i] = loadContext(normalizeKey(args[i]), sel, asJSON) })
			}
			wg.Wait()
			for _, r := range rows[start:end] {
				if r.err != nil {
					return fmt.Errorf("%s: %w", r.key, r.err)
				}
			}
		}
		values := make([]any, len(rows))
		for i, r := range rows {
			if r.warning != "" {
				fmt.Fprintln(cmd.ErrOrStderr(), r.warning)
			}
			if asJSON {
				values[i] = r.value
			} else {
				if i > 0 {
					fmt.Println("\n---")
				}
				fmt.Print(r.markdown)
			}
		}
		if !asJSON {
			return nil
		}
		if len(values) == 1 {
			return sel.print(values[0])
		}
		return sel.print(values)
	},
}

type contextRow struct {
	key, warning, markdown string
	value                  any
	err                    error
}

func loadContext(key string, sel selection, asJSON bool) contextRow {
	row := contextRow{key: key}
	var wg sync.WaitGroup
	comments := &jira.CommentsResult{}
	var history []jira.Changelog
	var transitions []jira.Transition
	var children []jira.Issue
	var extras contextExtras
	var commentsErr, historyErr, transitionsErr, childrenErr, remoteErr, watchersErr, worklogsErr, devErr error
	if contextCommentsMax > 0 && (sel.wants("comments") || sel.wants("commentsTotal")) {
		limit := contextCommentsMax
		if !sel.wants("comments") {
			limit = 1
		}
		wg.Go(func() { comments, commentsErr = client.GetComments(key, limit) })
	}
	if contextHistoryMax > 0 && sel.wants("history") {
		wg.Go(func() { history, historyErr = client.GetChangelog(key, contextHistoryMax) })
	}
	if sel.wants("availableTransitions") {
		wg.Go(func() { transitions, transitionsErr = client.GetTransitions(key) })
	}
	issue, err := sel.issue(key)
	if err != nil {
		wg.Wait()
		row.err = fmt.Errorf("failed to get issue: %w", err)
		return row
	}
	if sel.wants("children") && strings.EqualFold(issue.Fields.IssueType.Name, "Epic") {
		wg.Go(func() {
			result, err := client.SearchFields(fmt.Sprintf("parent = %s ORDER BY statusCategory ASC, updated DESC", issue.Key), 100, "summary", "status", "issuetype")
			if err == nil {
				children = result.Issues
			} else {
				childrenErr = err
			}
		})
	}
	if !contextFast {
		if sel.wants("remoteLinks") {
			wg.Go(func() { extras.remoteLinks, remoteErr = client.GetRemoteLinks(key) })
		}
		if sel.wants("watchers") {
			wg.Go(func() { extras.watchers, watchersErr = client.GetWatchers(key) })
		}
		if sel.wants("worklogs") {
			wg.Go(func() { extras.worklogs, worklogsErr = client.GetWorklogs(key, 20) })
		}
		if sel.wants("development") && issue.ID != "" {
			wg.Go(func() { extras.dev, devErr = client.GetDevStatus(issue.ID) })
		}
	}
	wg.Wait()
	for _, v := range []struct {
		name     string
		err      error
		optional bool
	}{
		{"comments", commentsErr, false}, {"history", historyErr, false}, {"transitions", transitionsErr, false},
		{"children", childrenErr, true}, {"remote links", remoteErr, true}, {"watchers", watchersErr, true},
		{"worklogs", worklogsErr, true}, {"development", devErr, true},
	} {
		if v.err != nil && (!v.optional || sel.active()) {
			row.err = fmt.Errorf("failed to get %s: %w", v.name, v.err)
			return row
		}
	}
	if sel.wants("comments") && comments.Total > len(comments.Comments) {
		row.warning = fmt.Sprintf("note: %s showing %d of %d comments, use --comments %d for the full thread", key, len(comments.Comments), comments.Total, comments.Total)
	}
	if asJSON {
		out := buildContextJSON(issue, comments, history, transitions, children, extras)
		row.value, row.err = sel.project(out, issue)
	} else {
		row.markdown = renderContextMarkdown(issue, comments, history, transitions, children, extras)
	}
	return row
}

// --- JSON output ---

type contextOutJSON struct {
	issueDetailJSON
	CommentsTotal        int                `json:"commentsTotal,omitempty"`
	Children             []relatedIssueJSON `json:"children,omitempty"`
	History              []historyEventJSON `json:"history,omitempty"`
	AvailableTransitions []transitionJSON   `json:"availableTransitions,omitempty"`
	RemoteLinks          []remoteLinkJSON   `json:"remoteLinks,omitempty"`
	Watchers             []string           `json:"watchers,omitempty"`
	Worklogs             []worklogJSON      `json:"worklogs,omitempty"`
	Development          *jira.DevStatus    `json:"development,omitempty"`
}

type remoteLinkJSON struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Application string `json:"application,omitempty"`
}

type worklogJSON struct {
	Author    string `json:"author"`
	TimeSpent string `json:"timeSpent"`
	Started   string `json:"started"`
	Comment   string `json:"comment,omitempty"`
}

type historyEventJSON struct {
	Created string `json:"created"`
	Author  string `json:"author"`
	Field   string `json:"field"`
	From    string `json:"from,omitempty"`
	To      string `json:"to,omitempty"`
}

type transitionJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	To   string `json:"to"`
}

func buildContextJSON(issue *jira.Issue, comments *jira.CommentsResult, history []jira.Changelog, transitions []jira.Transition, children []jira.Issue, extras contextExtras) contextOutJSON {
	out := contextOutJSON{issueDetailJSON: buildIssueDetailJSON(issue, comments)}
	if comments != nil {
		out.CommentsTotal = comments.Total
	}

	for _, c := range children {
		out.Children = append(out.Children, relatedIssueJSON{
			Key:     c.Key,
			Type:    c.Fields.IssueType.Name,
			Status:  c.Fields.Status.Name,
			Summary: c.Fields.Summary,
		})
	}
	for _, e := range history {
		for _, it := range e.Items {
			out.History = append(out.History, historyEventJSON{
				Created: e.Created,
				Author:  e.Author.DisplayName,
				Field:   it.Field,
				From:    it.FromString,
				To:      it.ToString,
			})
		}
	}
	for _, t := range transitions {
		out.AvailableTransitions = append(out.AvailableTransitions, transitionJSON{
			ID:   t.ID,
			Name: t.Name,
			To:   t.To.Name,
		})
	}
	for _, rl := range extras.remoteLinks {
		out.RemoteLinks = append(out.RemoteLinks, remoteLinkJSON{
			Title:       rl.Object.Title,
			URL:         rl.Object.URL,
			Application: rl.Application.Name,
		})
	}
	if extras.watchers != nil {
		for _, w := range extras.watchers.Watchers {
			out.Watchers = append(out.Watchers, w.DisplayName)
		}
	}
	for _, wl := range extras.worklogs {
		out.Worklogs = append(out.Worklogs, worklogJSON{
			Author:    wl.Author.DisplayName,
			TimeSpent: wl.TimeSpent,
			Started:   wl.Started,
			Comment:   strings.TrimSpace(jira.ADFToText(wl.Comment)),
		})
	}
	if extras.dev != nil && (len(extras.dev.Branches) > 0 || len(extras.dev.PullRequests) > 0 || len(extras.dev.Commits) > 0) {
		out.Development = extras.dev
	}
	return out
}

// --- Markdown output ---

func renderContextMarkdown(issue *jira.Issue, comments *jira.CommentsResult, history []jira.Changelog, transitions []jira.Transition, children []jira.Issue, extras contextExtras) string {
	f := issue.Fields
	var b strings.Builder

	fmt.Fprintf(&b, "# %s — %s\n\n", issue.Key, f.Summary)

	meta := func(label, value string) {
		if value != "" {
			fmt.Fprintf(&b, "- **%s:** %s\n", label, value)
		}
	}
	meta("Status", f.Status.Name)
	meta("Type", f.IssueType.Name)
	if f.Priority != nil {
		meta("Priority", f.Priority.Name)
	}
	if f.Resolution != nil {
		meta("Resolution", f.Resolution.Name)
	}
	if f.Assignee != nil {
		meta("Assignee", fmt.Sprintf("%s (%s)", f.Assignee.DisplayName, f.Assignee.AccountID))
	} else {
		meta("Assignee", "unassigned")
	}
	if f.Reporter != nil {
		meta("Reporter", f.Reporter.DisplayName)
	}
	if f.Parent != nil {
		meta("Parent", fmt.Sprintf("%s — %s", f.Parent.Key, f.Parent.Fields.Summary))
	}
	if len(f.Labels) > 0 {
		meta("Labels", strings.Join(f.Labels, ", "))
	}
	if len(f.Components) > 0 {
		names := make([]string, len(f.Components))
		for i, c := range f.Components {
			names[i] = c.Name
		}
		meta("Components", strings.Join(names, ", "))
	}
	meta("Due", f.DueDate)
	meta("Created", jira.ParseTime(f.Created).Format("2006-01-02 15:04"))
	meta("Updated", jira.ParseTime(f.Updated).Format("2006-01-02 15:04"))
	meta("URL", client.BrowseURL(issue.Key))

	if desc := strings.TrimSpace(jira.ADFToText(f.Description)); desc != "" {
		fmt.Fprintf(&b, "\n## Description\n\n%s\n", desc)
	}

	if links := flattenLinks(f.IssueLinks); len(links) > 0 {
		b.WriteString("\n## Linked issues\n\n")
		for _, l := range links {
			fmt.Fprintf(&b, "- %s **%s** — %s _(%s)_\n", l.Relation, l.Key, l.Summary, l.Status)
		}
	}

	if len(f.Subtasks) > 0 {
		fmt.Fprintf(&b, "\n## Subtasks (%d)\n\n", len(f.Subtasks))
		for _, s := range f.Subtasks {
			fmt.Fprintf(&b, "- **%s** [%s] %s\n", s.Key, s.Fields.Status.Name, s.Fields.Summary)
		}
	}

	if len(children) > 0 {
		fmt.Fprintf(&b, "\n## Epic children (%d)\n\n", len(children))
		for _, c := range children {
			fmt.Fprintf(&b, "- **%s** [%s] %s\n", c.Key, c.Fields.Status.Name, c.Fields.Summary)
		}
	}

	if len(f.Attachments) > 0 {
		fmt.Fprintf(&b, "\n## Attachments (%d)\n\n", len(f.Attachments))
		for _, a := range f.Attachments {
			fmt.Fprintf(&b, "- %s (%s, %d bytes) — download: `jira attachments %s --download`\n", a.Filename, a.MimeType, a.Size, issue.Key)
		}
	}

	if dev := extras.dev; dev != nil && (len(dev.PullRequests) > 0 || len(dev.Branches) > 0 || len(dev.Commits) > 0) {
		b.WriteString("\n## Development (linked code)\n")
		if len(dev.PullRequests) > 0 {
			fmt.Fprintf(&b, "\n### Pull requests (%d)\n\n", len(dev.PullRequests))
			for _, pr := range dev.PullRequests {
				fmt.Fprintf(&b, "- [%s] %s — %s\n", pr.Status, pr.Name, pr.URL)
			}
		}
		if len(dev.Branches) > 0 {
			fmt.Fprintf(&b, "\n### Branches (%d)\n\n", len(dev.Branches))
			for _, br := range dev.Branches {
				repo := ""
				if br.Repository != "" {
					repo = " (" + br.Repository + ")"
				}
				fmt.Fprintf(&b, "- %s%s — %s\n", br.Name, repo, br.URL)
			}
		}
		if len(dev.Commits) > 0 {
			fmt.Fprintf(&b, "\n### Commits (%d)\n\n", len(dev.Commits))
			for _, cm := range dev.Commits {
				msg := strings.SplitN(cm.Message, "\n", 2)[0]
				fmt.Fprintf(&b, "- %s — %s\n", msg, cm.URL)
			}
		}
	}

	if len(extras.remoteLinks) > 0 {
		b.WriteString("\n## Remote links\n\n")
		for _, rl := range extras.remoteLinks {
			app := ""
			if rl.Application.Name != "" {
				app = " _(" + rl.Application.Name + ")_"
			}
			fmt.Fprintf(&b, "- [%s](%s)%s\n", rl.Object.Title, rl.Object.URL, app)
		}
	}

	if len(extras.worklogs) > 0 {
		fmt.Fprintf(&b, "\n## Worklog (%d entries)\n\n", len(extras.worklogs))
		for _, wl := range extras.worklogs {
			line := fmt.Sprintf("- %s · %s — %s", jira.ParseTime(wl.Started).Format("2006-01-02"), wl.Author.DisplayName, wl.TimeSpent)
			if comment := strings.TrimSpace(jira.ADFToText(wl.Comment)); comment != "" {
				line += ": " + comment
			}
			b.WriteString(line + "\n")
		}
	}

	if extras.watchers != nil && len(extras.watchers.Watchers) > 0 {
		names := make([]string, len(extras.watchers.Watchers))
		for i, w := range extras.watchers.Watchers {
			names[i] = w.DisplayName
		}
		fmt.Fprintf(&b, "\n## Watchers (%d)\n\n%s\n", extras.watchers.WatchCount, strings.Join(names, ", "))
	}

	if comments != nil && len(comments.Comments) > 0 {
		fmt.Fprintf(&b, "\n## Comments (%d, oldest first)\n", len(comments.Comments))
		repliesByParent := map[string][]jira.Comment{}
		byID := map[string]bool{}
		for _, c := range comments.Comments {
			if c.ID != "" {
				byID[c.ID] = true
			}
		}
		var roots []jira.Comment
		for _, c := range comments.Comments {
			if c.ParentID != "" && byID[c.ParentID] {
				repliesByParent[c.ParentID] = append(repliesByParent[c.ParentID], c)
			} else {
				roots = append(roots, c)
			}
		}
		for _, c := range roots {
			idTag := ""
			if c.ID != "" {
				idTag = fmt.Sprintf("[id:%s] ", c.ID)
			}
			fmt.Fprintf(&b, "\n### %s%s — %s\n\n%s\n",
				idTag,
				c.Author.DisplayName,
				jira.ParseTime(c.Created).Format("2006-01-02 15:04"),
				strings.TrimSpace(jira.ADFToText(c.Body)))
			for _, r := range repliesByParent[c.ID] {
				ridTag := ""
				if r.ID != "" {
					ridTag = fmt.Sprintf("[id:%s] ", r.ID)
				}
				fmt.Fprintf(&b, "\n#### ↳ %s%s — %s _(reply to #%s)_\n\n%s\n",
					ridTag,
					r.Author.DisplayName,
					jira.ParseTime(r.Created).Format("2006-01-02 15:04"),
					c.ID,
					strings.TrimSpace(jira.ADFToText(r.Body)))
			}
		}
	}

	if len(history) > 0 {
		fmt.Fprintf(&b, "\n## History (last %d events)\n\n", len(history))
		for _, e := range history {
			for _, it := range e.Items {
				from := it.FromString
				if from == "" {
					from = "∅"
				}
				to := it.ToString
				if to == "" {
					to = "∅"
				}
				fmt.Fprintf(&b, "- %s · %s — %s: %s → %s\n",
					jira.ParseTime(e.Created).Format("2006-01-02 15:04"),
					e.Author.DisplayName, it.Field, from, to)
			}
		}
	}

	if len(transitions) > 0 {
		b.WriteString("\n## Available transitions\n\n")
		for _, t := range transitions {
			fmt.Fprintf(&b, "- %s → **%s** (id %s)\n", t.Name, t.To.Name, t.ID)
		}
	}

	return b.String()
}

func init() {
	contextCmd.Flags().BoolVar(&contextJSONFlag, "json", false, "Output as one structured JSON object")
	contextCmd.Flags().IntVar(&contextHistoryMax, "history", 20, "Max change-history events to include (0 to skip)")
	contextCmd.Flags().IntVar(&contextCommentsMax, "comments", 100, "Max comments to include (0 to skip)")
	contextCmd.Flags().BoolVar(&contextFast, "fast", false, "Skip remote links, watchers, worklogs and dev info (fewer API calls)")
	addSelection(contextCmd)
	rootCmd.AddCommand(contextCmd)
}
