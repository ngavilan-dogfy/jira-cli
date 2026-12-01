# Formatting, Markdown → ADF & Mentions

`jira` converts Markdown to Atlassian Document Format (ADF) when writing
(`create`, `edit`, `comment`, `comment-edit`, `batch comment`), and reads ADF
back with links (`[text](href)`), status lozenges (`[BLOCKED]`), dates, and
attachment markers preserved.

## Supported Markdown

- **Headings**: `#` .. `######` (never Jira wiki `h2.`).
- **Inline marks**: `**bold**` / `__bold__`, `*italic*` / `_italic_`
  (identifiers like `foo_bar_baz` stay untouched), `~~strike~~`, `` `code` ``.
  - Jira's ADF forbids combining `code` with `strong`/`em`/`link` on the same
    node: write `[api](https://...)` rather than ``[`api`](https://...)`` when
    you want a clickable link.
- **Lists**: bullet (`-`, `*`), ordered (`1.`), **nested lists** (2-space
  indent), and checklists (`- [ ]`, `- [x]`).
- **Paragraphs**: consecutive lines merge into one paragraph; end a line with
  two spaces or `\` for a `hardBreak`.
- **Code blocks**: fenced with language (` ```go `, ` ```bash `, ` ```sql `).
- **Tables**: standard GFM tables; `\|` and `` `a | b` `` inside cells are safe.
- **Panels**: `:::info`, `:::note`, `:::warning`, `:::success`, `:::error`,
  `:::tip` closed with `:::`.
- **Links**: `[readable label](https://...)` (preferred), or bare URLs (auto-
  linked without absorbing trailing punctuation).

## Mentions (real notifications)

| Syntax | Behavior |
|---|---|
| `@[Ada Lovelace]` | Looks up active Jira user; notifies them. |
| `@[ada@company.com]` | Exact email lookup (great when names collide). |
| `@[assignee]` | Resolves to the issue's current assignee (fails if unassigned). |
| `@[reporter]` | Resolves to the issue's reporter. |
| `@[me]` | Resolves to the authenticated user. |
| `@[Ada Lovelace](accountId)` | Skips lookup; uses the exact account ID. |

- **Never write bare `@name`** without brackets — Jira treats it as plain text
  and sends no notification.
- **Disambiguation**: if a name matches multiple people in the org, `jira`
  automatically narrows by issue participants (assignee/reporter) and then
  assignable members of the ticket's project. If still ambiguous, nothing is
  posted and the candidate list + `accountId`s are printed.
- **Preview before posting**: run `jira comment PROJ-123 --dry-run < note.md`
  to resolve mentions (read-only) and inspect the exact ADF JSON without
  posting.
- **Replying to a comment**: use `jira comment PROJ-123 --reply <comment-id> "..."`
  (get `<comment-id>` from the `[id:...]` header in `jira context` or
  `jira show --json`). The CLI tries native threading via `parentId`; if Jira
  Cloud REST v3 rejects or strips `parentId`, it automatically quotes the
  parent comment, links to `?focusedCommentId=<id>`, and `@[mentions]` its
  author so they are notified.
- **Attachments with comments**: `jira comment PROJ-123 "See logs" --attach a.log --attach err.png`
  uploads files first (failing fast if any path is invalid) and then posts the
  comment, returning `commentId` and direct `?focusedCommentId=...` URL.
