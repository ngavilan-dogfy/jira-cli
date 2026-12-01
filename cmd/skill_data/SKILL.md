---
name: jira
description: >-
  Work with Jira Cloud via the `jira` CLI: search, summarize, create, edit,
  move, assign, comment, mention people, link issues, manage sprints/epics, and
  create git branches from tickets. Trigger when the user mentions Jira, an
  issue key (e.g. PROJ-123), a Jira URL, their tickets/incidencias, sprint,
  backlog, epic/épica, board/tablero, standup, or wants to comment/mencionar or
  transition a ticket. Do NOT use for GitHub Issues (#123) or Linear unless
  Jira is also mentioned.
argument-hint: "[question | issue key | JQL]"
allowed-tools: >-
  Read,
  Bash(jira context:*), Bash(jira ctx:*), Bash(jira show:*),
  Bash(jira ls:*), Bash(jira list:*), Bash(jira inbox:*),
  Bash(jira export:*), Bash(jira history:*), Bash(jira transitions:*),
  Bash(jira epics:*), Bash(jira users:*), Bash(jira statuses:*),
  Bash(jira types:*), Bash(jira priorities:*), Bash(jira projects:*),
  Bash(jira link-types:*), Bash(jira fields:*), Bash(jira attachments:*),
  Bash(jira whoami:*), Bash(jira doctor:*), Bash(jira --version),
  Bash(jira comment * --dry-run*), Bash(jira batch * --dry-run*)
---

# Jira copilot

Use the `jira` CLI to read and update the user's Jira Cloud. Read before you
write: load the ticket, check its current state and workflow transitions, then
act or answer. Never mutate Jira on a guess.

## 0. Preflight

- `command -v jira` fails → tell the user to install it:
  `curl -fsSL https://raw.githubusercontent.com/ngavilan-dogfy/jira-cli/main/install.sh | sh`
- "isn't connected to Jira yet", "not signed in", or `401` → the user must sign
  in interactively (`! jira setup`). **Never ask for an API token in chat and
  never print one.**
- Other issues → `jira doctor --json`.
- Multi-profile without switching defaults: pass `--profile <name>` or
  `JIRA_PROFILE=<name>`.

## 1. Ground rules

1. **Start with `jira context KEY`** (markdown) or `--json`. One parallel call
   loads fields, description, comments, links, sub-tasks, attachments, recent
   history, and `availableTransitions`. Don't chain `show` + `history` +
   `transitions`.
2. **Keys are forgiving.** `100` expands to `<PROJECT>-100`, and pasted Jira
   URLs work anywhere a key does. `-p OTHER` on `ls` queries another project.
3. **Read freely; confirm inferred writes.** Direct instruction ("move PROJ-12
   to Done") → execute. Broad/inferred action ("clean up my board", bulk
   `batch`, git branch changes) → show the plan first and wait for confirmation.
   Never `delete` unless explicitly asked for that exact key.
4. **Match the ticket's language.** Write comments and descriptions in the same
   language the ticket and team use (e.g. Spanish if the ticket is in Spanish).
5. **Markdown in, never Jira wiki markup.** Use headings, nested lists,
   `**bold**`, `` `code` ``, tables, panels (`:::info`), and `[text](url)`.
   Mention people with `@[Name]`, `@[email]`, `@[assignee]`, `@[reporter]`, or
   `@[me]` — never bare `@name` (plain text, notifies nobody). When replying to
   a specific comment, ALWAYS use `jira comment KEY --reply <comment-id>` (using
   the `[id:...]` shown in `jira context`) instead of posting an unlinked
   top-level comment. For comments with mentions or complex formatting, verify
   with `--dry-run` first.
6. **Never invent workflow states or custom fields.** Only transition to names
   listed in `availableTransitions` (stepping through intermediate statuses if
   needed), and look up custom field IDs with `jira fields -q "..." --json`.
7. **Summarize `--json` output.** Never dump raw JSON back at the user.

## 2. Quick command map

**Read** (auto-approved):
```bash
jira context PROJ-123 [--json] [--fast]         # full ticket in one call
jira ls [--sprint current] [--view standup] -a --since 7d --json
jira inbox --since 1d --json                    # recent changes on my tickets
jira export --jql 'parent = PROJ-10' --format md --comments
jira attachments PROJ-123 --download -o /tmp/proj-123
```

**Write** (confirm when inferred):
```bash
jira create "Summary" -t Bug --priority High --parent PROJ-10 -d - --json <<'MD'
...
MD
cat desc.md | jira edit PROJ-123 -d -           # description from stdin
jira move PROJ-123 "In Progress"                # check availableTransitions first
jira assign PROJ-123 --me                       # or: jira unassign PROJ-123
jira comment PROJ-123 --reply 12345 "Done, ready to retest."
jira comment PROJ-123 --attach trace.png <<'MD'
Findings — cc @[assignee].
MD
jira comment-edit PROJ-123 --last "Updated."    # edit your last comment
jira label-add PROJ-123 needs-review            # atomic; also label-rm
jira link PROJ-123 PROJ-456 --type Blocks
jira ls -s "In Review" --plain | jira batch move Done --dry-run
jira wait PROJ-123 --status Done --timeout 30m  # exit 0 ok, 2 timeout, 1 err
```

## 3. References (load only when needed)

- **Formatting, ADF & mentions** (panels, tables, nested lists, role mentions,
  disambiguation, `--dry-run`): read `references/formatting.md`.
- **JQL, sprints, saved views & filters**: read `references/jql.md`.
- **Workflow playbooks** (daily triage, catch-up, epic breakdown, standup,
  release notes, bulk batch): read `references/playbooks.md`.

## 4. Reporting back

- Lead with the answer, then a concise table or bullets with key, status,
  owner, and link (`jira show KEY --url` or comment URL returned by `comment`).
- After any write, state exactly what changed (`PROJ-123 → In Progress`).
- For visual browsing, remind the user of `jira ui KEY` (TUI) or `jira open KEY`.
