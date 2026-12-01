# Jira Workflow Playbooks

## "What's on my plate?"
Run `jira ls --jql 'assignee = currentUser() AND statusCategory != Done' --json`
and `jira inbox --since 1d --json`. Group by:
1. In progress
2. Blocked (check `issuelinks` for "is blocked by")
3. Overdue or due soon (`duedate`)
4. Waiting on the user (recent comments or reviews)
End with a concrete suggested order for the day.

## "Explain PROJ-123" / "Catch me up"
Run `jira context PROJ-123`. Summarize:
- Goal & current status/owner
- Key decisions and open questions from comments (who said what, when)
- Blockers, linked PRs/branches, and sub-tasks
- Obvious next step
Download relevant attachments (`jira attachments PROJ-123 --download -o /tmp/proj-123`)
and read them if logs/screenshots matter.

## "Create a ticket for this"
1. Draft first: concise summary (<80 chars, outcome-oriented), markdown
   description (Context, Tasks/Scope, Acceptance Criteria), type, priority,
   labels, and parent epic if applicable.
2. Show the draft and wait for confirmation if inferred.
3. Create with stdin (`-d -`) so quotes and newlines are safe:
```bash
jira create "Summary" -t Bug --priority High --labels backend --parent PROJ-10 -d - --json <<'MD'
## Context
...
## Acceptance criteria
- ...
MD
```
For a GitHub PR: `jira from-pr <url or number>`.

## "Break this epic down"
Load the epic (`jira context EPIC-10`) and its children (`jira ls --parent EPIC-10 --json`).
Propose missing child tickets as a short list (one line each). After a yes,
create them with `--parent EPIC-10` (`-t Sub-task` for sub-tasks of a story).

## "Start working on PROJ-123"
1. `jira assign PROJ-123 --me`
2. `jira move PROJ-123 "In Progress"` (verify `availableTransitions` first)
3. Ask before touching git, then `jira branch PROJ-123` (`--print` to preview
   the branch name, `--push` to push).

## Standup & release notes
- **Standup**: `jira ls -a --since 1d --json` grouped by assignee (done, in
  progress, blocked).
- **Release notes**: `jira export --jql 'status = Done AND updated >= -14d' --format md`
  and rewrite for end users, not as a raw ticket dump.

## Bulk changes (`batch`)
Always preview with `--dry-run` first and confirm with the user:
```bash
jira ls -s "In Review" --plain | jira batch move Done --dry-run
jira ls -s "In Review" --plain | jira batch move Done
```
`batch` skips TSV `KEY` headers automatically, runs concurrently (`-j 4`), and
uses atomic label updates (`label-add` / `label-rm`).
