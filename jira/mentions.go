package jira

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// mentionScanRe finds what ResolveMentions has to look at on a line: code
// spans (skipped), mentions that already carry an account id (kept), and
// bare `@[Name]` mentions (resolved).
var mentionScanRe = regexp.MustCompile("`[^`]+`" + `|@\[([^\]]+)\](\([^)\s]+\))?`)

// bareMentionRe detects likely accidental `@handle` mentions without brackets
// (skipping code spans and `@[...]` mentions).
var bareMentionRe = regexp.MustCompile("`[^`]+`" + `|@\[[^\]]+\](?:\([^)\s]+\))?|(^|[\s(])@([A-Za-z][A-Za-z0-9._-]{1,30})\b`)

// BareMentions returns distinct `@handle` tokens that look like unintentional
// plain-text mentions (not emails, not `@[Name]`, not inside code).
func BareMentions(md string) []string {
	if !strings.Contains(md, "@") {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	inFence := false
	for _, line := range strings.Split(md, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		for _, m := range bareMentionRe.FindAllStringSubmatch(line, -1) {
			if m[2] == "" {
				continue
			}
			tok := "@" + m[2]
			if !seen[tok] {
				seen[tok] = true
				out = append(out, tok)
			}
		}
	}
	return out
}

// mentionContext lazily loads issue/project metadata only when needed (for
// role mentions like @[assignee]/@[reporter] or disambiguating duplicate names).
type mentionContext struct {
	c            *Client
	issueKey     string
	issueLoaded  bool
	issue        *Issue
	issueErr     error
	projLoaded   bool
	projectUsers map[string]bool
}

func (mc *mentionContext) getIssue() (*Issue, error) {
	if mc.issueKey == "" {
		return nil, fmt.Errorf("no issue context available")
	}
	if !mc.issueLoaded {
		mc.issueLoaded = true
		mc.issue, mc.issueErr = mc.c.GetIssue(mc.issueKey)
	}
	return mc.issue, mc.issueErr
}

func (mc *mentionContext) projectUserSet() map[string]bool {
	if mc.projLoaded {
		return mc.projectUsers
	}
	mc.projLoaded = true
	mc.projectUsers = map[string]bool{}
	proj := ""
	if i := strings.LastIndexByte(mc.issueKey, '-'); i > 0 {
		proj = mc.issueKey[:i]
	}
	if proj == "" {
		return mc.projectUsers
	}
	if users, err := mc.c.SearchUsers(proj); err == nil {
		for _, u := range users {
			if u.AccountID != "" {
				mc.projectUsers[u.AccountID] = true
			}
		}
	}
	return mc.projectUsers
}

// ResolveMentions rewrites every `@[Name]` in md as `@[Display Name](accountId)`,
// the form MarkdownToADF turns into a real mention (the person is notified).
// Each name must match exactly one active person; otherwise it returns an
// error naming the candidates, so a comment never goes out mentioning the
// wrong person or silently mentioning no one. Code spans and fenced code
// are left alone, and markdown without `@[` costs no request.
func (c *Client) ResolveMentions(md string) (string, error) {
	return c.ResolveMentionsForIssue("", md)
}

// ResolveMentionsForIssue resolves `@[Name]` mentions with extra context from
// issueKey: supports role shortcuts (`@[me]`, `@[assignee]`, `@[reporter]`),
// matches email addresses, and uses issue participants + project members to
// disambiguate duplicate names in the org.
func (c *Client) ResolveMentionsForIssue(issueKey, md string) (string, error) {
	if !strings.Contains(md, "@[") {
		return md, nil
	}
	mc := &mentionContext{c: c, issueKey: issueKey}
	resolved := map[string]UserField{}
	lines := strings.Split(md, "\n")
	inFence := false
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		var firstErr error
		lines[i] = mentionScanRe.ReplaceAllStringFunc(line, func(tok string) string {
			m := mentionScanRe.FindStringSubmatch(tok)
			if firstErr != nil || m[1] == "" || m[2] != "" {
				return tok
			}
			name := strings.TrimSpace(m[1])
			key := strings.ToLower(name)
			u, ok := resolved[key]
			if !ok {
				var err error
				if u, err = c.resolveMentionTarget(name, mc); err != nil {
					firstErr = err
					return tok
				}
				resolved[key] = u
			}
			return fmt.Sprintf("@[%s](%s)", u.DisplayName, u.AccountID)
		})
		if firstErr != nil {
			return "", firstErr
		}
	}
	return strings.Join(lines, "\n"), nil
}

func (c *Client) resolveMentionTarget(name string, mc *mentionContext) (UserField, error) {
	switch strings.ToLower(name) {
	case "me":
		me, err := c.GetMyself()
		if err != nil {
			return UserField{}, fmt.Errorf("looking up @[me]: %w", err)
		}
		return UserField{AccountID: me.AccountID, DisplayName: me.DisplayName, EmailAddress: me.EmailAddress}, nil
	case "assignee":
		if mc.issueKey != "" {
			issue, err := mc.getIssue()
			if err != nil {
				return UserField{}, fmt.Errorf("looking up @[assignee]: %w", err)
			}
			if issue.Fields.Assignee == nil || issue.Fields.Assignee.AccountID == "" {
				return UserField{}, fmt.Errorf("@[assignee]: %s is currently unassigned", mc.issueKey)
			}
			return *issue.Fields.Assignee, nil
		}
	case "reporter":
		if mc.issueKey != "" {
			issue, err := mc.getIssue()
			if err != nil {
				return UserField{}, fmt.Errorf("looking up @[reporter]: %w", err)
			}
			if issue.Fields.Reporter == nil || issue.Fields.Reporter.AccountID == "" {
				return UserField{}, fmt.Errorf("@[reporter]: %s has no reporter", mc.issueKey)
			}
			return *issue.Fields.Reporter, nil
		}
	}
	return c.findUserByName(name, mc)
}

// findUserByName returns the one active person a name or email refers to:
// an exact display-name or email match if there is one, else the only search
// result, else disambiguated by issue participants and project members.
func (c *Client) findUserByName(name string, mc *mentionContext) (UserField, error) {
	data, err := c.do("GET", "/rest/api/3/user/search?maxResults=20&query="+url.QueryEscape(name), nil)
	if err != nil {
		return UserField{}, fmt.Errorf("looking up @[%s]: %w", name, err)
	}
	var found []struct {
		UserField
		AccountType string `json:"accountType"`
		Active      bool   `json:"active"`
	}
	if err := json.Unmarshal(data, &found); err != nil {
		return UserField{}, fmt.Errorf("looking up @[%s]: %w", name, err)
	}
	var people, exact []UserField
	for _, u := range found {
		if !u.Active || (u.AccountType != "" && u.AccountType != "atlassian") {
			continue
		}
		people = append(people, u.UserField)
		if strings.EqualFold(u.DisplayName, name) || (u.EmailAddress != "" && strings.EqualFold(u.EmailAddress, name)) {
			exact = append(exact, u.UserField)
		}
	}
	if len(exact) == 1 {
		return exact[0], nil
	}
	switch len(people) {
	case 0:
		return UserField{}, fmt.Errorf("@[%s] matches nobody in Jira — check the name, or write @[Name](accountId)", name)
	case 1:
		return people[0], nil
	}

	// Multiple org matches: try narrowing to issue participants, then project members.
	if mc != nil && mc.issueKey != "" {
		if issue, err := mc.getIssue(); err == nil && issue != nil {
			partIDs := map[string]bool{}
			if issue.Fields.Assignee != nil {
				partIDs[issue.Fields.Assignee.AccountID] = true
			}
			if issue.Fields.Reporter != nil {
				partIDs[issue.Fields.Reporter.AccountID] = true
			}
			var inIssue []UserField
			for _, u := range people {
				if partIDs[u.AccountID] {
					inIssue = append(inIssue, u)
				}
			}
			if len(inIssue) == 1 {
				return inIssue[0], nil
			}
		}
		if projSet := mc.projectUserSet(); len(projSet) > 0 {
			var inProj []UserField
			for _, u := range people {
				if projSet[u.AccountID] {
					inProj = append(inProj, u)
				}
			}
			if len(inProj) == 1 {
				return inProj[0], nil
			}
		}
	}

	names := make([]string, len(people))
	for i, u := range people {
		names[i] = fmt.Sprintf("%s (%s)", u.DisplayName, u.AccountID)
	}
	return UserField{}, fmt.Errorf("@[%s] matches %d people: %s — use the full name, email, or @[Name](accountId)",
		name, len(people), strings.Join(names, ", "))
}

// MarkdownToADF converts markdown like the package-level MarkdownToADF, after
// resolving `@[Name]` mentions against this Jira.
func (c *Client) MarkdownToADF(md string) (map[string]interface{}, error) {
	return c.MarkdownToADFForIssue("", md)
}

// MarkdownToADFForIssue converts markdown to ADF after resolving `@[Name]`
// mentions with issue and project context.
func (c *Client) MarkdownToADFForIssue(issueKey, md string) (map[string]interface{}, error) {
	md, err := c.ResolveMentionsForIssue(issueKey, md)
	if err != nil {
		return nil, err
	}
	return MarkdownToADF(md), nil
}
