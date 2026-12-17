# JQL, Sprints, Filters & Saved Views

`jira ls` returns 50 issues by default (`-n` for more). `jira export` pages
transparently past Jira's 100-per-page limit (default `-n 200`). Jira's v3
JQL endpoint returns `isLast` without a total count — never invent a total.

## Built-in `jira ls` flags

```bash
jira ls --json                        # my issues, open first
jira ls -a -s "In Progress" --json    # everyone's, by exact status
jira ls -a --since 7d --json          # updated since: 30m, 4h, 7d, 2w, YYYY-MM-DD
jira ls --sprint current --json       # active sprint (current | future | id | name)
jira ls --view standup --json         # saved JQL view from profile YAML
jira ls --parent PROJ-10 --json       # children of an epic or story
jira ls -a -q "timeout" --json        # free-text search
jira ls --label backend,urgent --json # any of these labels
jira ls --assignee none --json        # me | none | accountId
jira ls -p OTHER -a --json            # query another project
jira --profile work ls --json         # query another profile
```

## Focused reads

`ls`, `inbox`, `show`, `context` and JSONL `export` support `--compact` and
`--fields`. Both imply JSON. Use output names from the command's help or raw
`customfield_<id>` values discovered with `jira fields`. Select `key` if you
need to associate results with tickets. Missing values appear as null.
`--compact` alone includes key, summary, status, type, priority and assignee.
With `--fields` it removes whitespace and keeps only the requested fields.

`users`, `fields` and `priorities` cache successful reads for five minutes.
Refresh with `--refresh` or skip local reads and writes with `--no-cache`.

## Common JQL recipes

| Goal | JQL |
|---|---|
| Mine, not done | `assignee = currentUser() AND statusCategory != Done` |
| Changed recently | `updated >= -2d ORDER BY updated DESC` |
| Current sprint, open | `sprint in openSprints() AND statusCategory != Done` |
| An epic's children | `parent = PROJ-10 ORDER BY statusCategory ASC` |
| Bugs by priority | `issuetype = Bug AND statusCategory != Done ORDER BY priority DESC` |
| Unassigned backlog | `assignee is EMPTY AND status = Backlog` |
| Due within 7 days | `duedate <= 7d AND statusCategory != Done ORDER BY duedate ASC` |
| Free text anywhere | `text ~ "payment timeout"` |
| Reserved project key | `project = "IN" AND statusCategory != Done` |

## Saved views

Users can store reusable JQL queries in `~/.config/jira-cli/profiles/<name>.yaml`:

```yaml
views:
  standup: "assignee = currentUser() AND updated >= -1d ORDER BY updated DESC"
  blockers: "project = OPS AND priority = Highest AND statusCategory != Done"
```

Run them with `jira ls --view standup --json`.
