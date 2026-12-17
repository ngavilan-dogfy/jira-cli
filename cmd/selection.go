package cmd

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/ngavilan-dogfy/jira-cli/jira"
	"github.com/spf13/cobra"
)

// Each flag set belongs to its command. A zero selection preserves the
// existing JSON, Markdown, TSV and interactive contracts.
type selection struct {
	compact bool
	names   []string
	fields  []string
	custom  []string
}

var customID = regexp.MustCompile(`^customfield_[0-9]+$`)

const baseNames = "key,summary,status,type,priority,assignee,parent,labels,due,created,updated,url"
const detailNames = ",resolution,assigneeId,reporter,reporterId,components,description,links,subtasks,attachments,comments"
const contextNames = ",commentsTotal,history,children,availableTransitions,remoteLinks,watchers,worklogs,development"

func addSelection(cmd *cobra.Command) {
	cmd.Flags().Bool("compact", false, "Short JSON for agents (key, summary, status, type, priority, assignee). Combine with --fields to override")
	cmd.Flags().StringSlice("fields", nil, "Comma-separated JSON fields or customfield_<id>. Implies JSON. See help for names")
	cmd.Long += "\n\nField selection (--fields)\n  " + strings.ReplaceAll(availableNames(cmd.Name()), ",", ", ") + "\n  Also accepts customfield_<id>. --compact removes indentation."
}

func availableNames(name string) string {
	switch name {
	case "ls", "inbox":
		return baseNames
	case "context":
		return baseNames + detailNames + contextNames
	default:
		return baseNames + detailNames
	}
}

func readSelection(cmd *cobra.Command) (selection, error) {
	names, _ := cmd.Flags().GetStringSlice("fields")
	compact, _ := cmd.Flags().GetBool("compact")
	if cmd.Flags().Changed("fields") && len(names) == 0 {
		return selection{}, fmt.Errorf("--fields cannot be empty")
	}
	if compact && len(names) == 0 {
		names = []string{"key", "summary", "status", "type", "priority", "assignee"}
	}
	return parseSelection(cmd.Name(), names, compact)
}

func parseSelection(command string, names []string, compact bool) (selection, error) {
	s := selection{compact: compact}
	allowed := strings.Split(availableNames(command), ",")
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if slices.Contains(s.names, name) {
			continue
		}
		if customID.MatchString(name) {
			s.custom = append(s.custom, name)
		} else if !slices.Contains(allowed, name) {
			return selection{}, fmt.Errorf("unknown field %q for %s (see jira %s --help)", name, command, command)
		}
		s.names = append(s.names, name)
		api := name
		switch name {
		case "key", "url", "comments", "commentsTotal", "history", "availableTransitions", "remoteLinks", "watchers", "worklogs", "development":
			continue
		case "type", "children":
			api = "issuetype"
		case "due":
			api = "duedate"
		case "assigneeId":
			api = "assignee"
		case "reporterId":
			api = "reporter"
		case "links":
			api = "issuelinks"
		case "attachments":
			api = "attachment"
		}
		if !slices.Contains(s.fields, api) {
			s.fields = append(s.fields, api)
		}
	}
	if s.active() && len(s.fields) == 0 {
		s.fields = []string{"key"}
	}
	return s, nil
}

func (s selection) active() bool           { return len(s.names) > 0 }
func (s selection) wants(name string) bool { return !s.active() || slices.Contains(s.names, name) }
func (s selection) search(jql string, limit int, defaults []string) (*jira.SearchResult, error) {
	if s.active() {
		defaults = s.fields
	}
	return client.SearchFields(jql, limit, defaults...)
}
func (s selection) issue(key string) (*jira.Issue, error) {
	if s.active() {
		return client.GetIssueFields(key, s.fields...)
	}
	return client.GetIssueDetail(key)
}

// Preserve numeric precision in custom fields, and use null for absent
// selected values so the requested columns stay predictable.
func (s selection) project(v any, issue *jira.Issue) (any, error) {
	if !s.active() {
		return v, nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var all map[string]json.RawMessage
	if err = json.Unmarshal(raw, &all); err != nil {
		return nil, err
	}
	out := make(map[string]json.RawMessage, len(s.names))
	for _, k := range s.names {
		out[k] = all[k]
	}
	if s.active() && s.wants("commentsTotal") && len(out["commentsTotal"]) == 0 {
		out["commentsTotal"] = json.RawMessage("0")
	}
	for _, k := range s.custom {
		out[k] = issue.Custom[k]
	}
	return out, nil
}
func (s selection) print(v any) error {
	if !s.compact {
		return printJSON(v)
	}
	return printCompact(v)
}
func (s selection) printList(issues []jira.Issue) error {
	rows := issuesToJSON(issues)
	if !s.active() {
		return printJSON(rows)
	}
	out := make([]any, len(rows))
	for i, row := range rows {
		v, err := s.project(row, &issues[i])
		if err != nil {
			return err
		}
		out[i] = v
	}
	return s.print(out)
}
