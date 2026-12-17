<h1 align="center">jira</h1>

<p align="center"><strong>Jira Cloud in your terminal — for you, your scripts and your AI agents.</strong><br>
A fast UI that links every ticket to its branches, pull requests and Claude Code sessions, and a CLI built for automation: a stable output contract on every command, and one call that gives an agent everything about a ticket.</p>

<p align="center">
  <a href="https://github.com/ngavilan-dogfy/jira-cli/releases/latest"><img src="https://img.shields.io/github/v/release/ngavilan-dogfy/jira-cli?style=flat-square&color=0052cc&label=release" alt="Latest release"></a>
  <a href="https://github.com/ngavilan-dogfy/jira-cli/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/ngavilan-dogfy/jira-cli/ci.yml?style=flat-square&label=tests" alt="Tests"></a>
  <img src="https://img.shields.io/github/go-mod/go-version/ngavilan-dogfy/jira-cli?style=flat-square&label=go" alt="Go version">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-green?style=flat-square" alt="MIT license"></a>
</p>

<p align="center">
  <img src="assets/mine.png" alt="jira ui: your tickets grouped by status, with pull requests and agents next to them, and the selected ticket on the right" width="860">
</p>

| For you | For scripts | For agents |
|---|---|---|
| `jira ui`: your tickets, the board, and everything in flight on each one — branches, pull requests with their checks, and the Claude Code sessions working on them. | One output contract everywhere: tables in a terminal, TSV in a pipe, JSON with `--json`, errors on stderr, meaningful exit codes. Markdown in, Jira's format out. | `jira context` puts a whole ticket — fields, comments, history, links, transitions — into one prompt-ready document, and a Claude Code skill knows the workflow. |

## Install

```bash
curl -fsSL https://raw.githubusercontent.com/ngavilan-dogfy/jira-cli/main/install.sh | sh
```

The installer picks the build for your OS and CPU, verifies it against the release's `checksums.txt`, and installs it to `~/.local/bin` without sudo. It then offers — never assumes — to add that folder to your `PATH`, to install the `/jira` skill if you use Claude Code, and to run `jira setup`. Running it again updates in place.

No Jira at hand? `jira ui --demo` opens a made-up team's project, with branches, pull requests and agents, so you can look around first. Nothing leaves your machine.

<details>
<summary><strong>Other ways to install, and uninstalling</strong></summary>

- **A specific version or folder**: `curl -fsSL …/install.sh | JIRA_VERSION=v1.1.0 JIRA_INSTALL_DIR=~/bin sh`. `JIRA_NO_SETUP=1`, `JIRA_NO_SKILL=1` and `JIRA_NO_MODIFY_PATH=1` keep it from asking.
- **With Go** (1.25+): `go install github.com/ngavilan-dogfy/jira-cli/cmd/jira@latest`
- **By hand**: download `jira-<os>-<arch>` from the [latest release](https://github.com/ngavilan-dogfy/jira-cli/releases/latest), check it against `checksums.txt`, make it executable and put it on your `PATH`. On Windows: `jira-windows-amd64.exe`.
- **From source**: `make install` builds and copies it to `~/.local/bin`.
- **Uninstall**: `rm ~/.local/bin/jira`; `rm -rf ~/.config/jira-cli` also removes your profiles and tokens; `jira skill remove` removes the Claude Code skill.

</details>

## Set up

```bash
jira setup
```

<p align="center"><img src="assets/setup.gif" alt="jira setup: the site, the email filled in from git, the API token taken from the clipboard, the default project and the extras" width="720"></p>

1. **Your Jira site** — paste any link from Jira, or just the site name. A link to a ticket also notes its project.
2. **Sign in** — with an **API token**, which works with Google and SSO accounts. Your email comes filled in from git, choosing the work identity when you keep several. Setup opens Atlassian's token page and says what to click; click **Copy** and the token is taken from your clipboard. If Jira refuses it, setup says why: the wrong email, a password instead of a token, an expired token. Companies that turned API tokens off can use the **browser login (OAuth)**, and setup walks through the one-time app registration.
3. **Default project** — where `jira ls` and `jira ui` start, and what short keys expand to (`306` → `OPS-306`).
4. **Extras** — where your repositories live, so branches and pull requests appear on their tickets; signing the GitHub CLI in if it isn't; and the Claude Code skill.

Nothing is saved until the end. Settings are written to `~/.config/jira-cli/`, readable only by you, and the token is cleared from the clipboard once saved. Run `jira setup` again to check everything, switch project or start over; `jira doctor` checks it all without changing anything.

In CI and containers there is nothing to set up — see [Configuration](#configuration).

## The terminal UI

`jira ui` opens on your last tab; `jira ui 306` jumps straight into a ticket.

| | |
|---|---|
| **Lists** — tabs for *Mine*, *Work*, *Team*, *Watching*, *Recent* and *Epics*, plus a *Search* (text or JQL). Issues are grouped by status, sub-tasks nested under their parent, finished work folded. Wide terminals preview the selected ticket, with code, tables, checklists and clickable links. | <img src="assets/mine.png" width="420" alt="The Mine tab"> |
| **Work** — every ticket with something in flight: local branches and worktrees (matched by the key in their name), pull requests with their checks and review state, and the Claude Code sessions on them, showing whether each is **working**, **waiting for you** or **needs approval**. | <img src="assets/work.png" width="420" alt="The Work tab"> |
| **Board** — `b` turns any tab into a Kanban board; `H` / `L` move a card to the neighbouring status. | <img src="assets/board.png" width="420" alt="The board"> |
| **Detail** — description, work, comments, sub-tasks, links and history, with the fields on the side. `P` goes to the parent; `⏎` opens a sub-task or link. | <img src="assets/detail.png" width="420" alt="A ticket's detail"> |
| **Start an agent** — `C` creates a worktree with a `<type>/<KEY>-<slug>` branch off the default branch (or continues the ticket's branch) and opens `claude` in a new iTerm2 tab with the ticket as its first message, without taking your focus. It can also assign the ticket to you and move it to *In Progress*. | <img src="assets/launch.png" width="420" alt="Starting an agent on a ticket"> |

On any screen: `m` move, `c` comment (`@` autocompletes project members with `Tab`, `Ctrl+E` opens `$EDITOR`), `e` edit fields, `E` edit the description in `$EDITOR`, `i` / `A` assign, `n` / `N` new issue or sub-task, `w` watch, `B` git branch, `y` / `Y` copy key or link, `o` open in the browser. `:` is the command palette — type a key or a number to jump to it — and `?` lists every key.

The UI paints with your terminal's own colors, remembers your tab, layout and folded groups, and caches each tab so it appears instantly and refreshes in the background.

## Comments, Markdown & Mentions

Write naturally in markdown — `jira` converts it to Atlassian Document Format (ADF) and reads ADF back with links, status lozenges, dates and attachment markers preserved.

```bash
jira comment PROJ-100                                           # opens $EDITOR
jira comment PROJ-100 "Fixed in staging" --attach ./trace.png   # comment + attachment
jira comment PROJ-100 "@[assignee] ready for review [PR #42](https://github.com/org/repo/pull/42)"
jira comment PROJ-100 --dry-run < note.md                       # preview ADF JSON, post nothing
jira comment-edit PROJ-100 --last                               # edit your last comment in $EDITOR
jira edit PROJ-100 -e                                           # edit description in $EDITOR
cat spec.md | jira edit PROJ-100 -d -                           # replace description from stdin
```

- **Markdown**: headings, nested bullet/ordered lists, checklists (`- [ ]`), `**bold**` / `__bold__`, `*italic*` / `_italic_`, `~~strike~~`, inline & fenced code, GFM tables (including `\|` and `` `a | b` ``), blockquotes, panels (`:::info`, `:::warning`, `:::note`, `:::success`, `:::error`, `:::tip`) and automatic links for bare URLs.
- **Smart mentions**: `@[Name]` or `@[email@company.com]` creates a real Jira mention that notifies the person. Role shortcuts **`@[assignee]`**, **`@[reporter]`** and **`@[me]`** work on any issue. Ambiguous names are narrowed using issue participants and project members before failing safely with a candidate list.

## For agents

- **`jira context KEY`** is built for agents: fields, description, up to 100 comments by default (raise `--comments` for longer threads), links, sub-tasks, attachments, recent history, available transitions, epic children, watchers and development info — fetched in parallel in one call, as markdown ready for a prompt, or `--json`. `--fast` skips the enrichment calls.
- **Keys are forgiving.** `100` means `PROJ-100` in your default project, and a pasted Jira link works wherever a key does: `jira context "https://acme.atlassian.net/browse/OPS-7"`.
- **`jira export --jql '…' --format md`** turns a whole epic or backlog into one document; `--comments` includes the discussion.
- **Writing is markdown.** Descriptions and comments are written in markdown and converted to Jira's document format, and read back with links preserved. `@[Full Name]`, `@[email]`, `@[assignee]` and `@[reporter]` notify people, and a bare URL becomes a link.
- **`jira batch <action>`** applies a move, an assignment, atomic label updates or a comment concurrently to every key on stdin (skipping TSV headers automatically, with `--dry-run` and `-j/--concurrency`): `jira ls -s "In Review" --plain | jira batch move Done`.
- **`jira wait KEY --status Done`** blocks until a status is reached (exit `0` matched, `2` timeout, `1` errors).

### Faster reads and previews

```bash
jira context PROJ-1 PROJ-2 --compact
jira ctx 100 101 --fields key,status,availableTransitions
jira ls --fields key,summary,assignee,customfield_10016 --compact
jira show PROJ-1 --fields key,description
jira export --fields key,status,comments -n 25
jira edit PROJ-1 --priority High --dry-run
jira doctor --perf --json
```

With a single key, `context --json` returns an object. Multiple keys return
an array in input order or Markdown sections in the same order. A failed
required read stops the command before any partial array is printed.

Use `--compact` on `ls`, `inbox`, `show`, `context` and JSONL `export` for
a short JSON summary (key, summary, status, type, priority and assignee).
Use `--fields` to choose output names from the command's help. Both flags
imply JSON. Together they emit only your fields without indentation.
Absent values are null. Raw custom fields accept IDs such as `customfield_10016`.
The CLI requests only relevant fields and skips unused enrichment calls.

`users`, `fields` and `priorities` cache successful reads for five minutes
in the OS user cache under `jira-cli/metadata-v1`. Profile, site, project and
credential changes use separate cache keys. Cached user records contain names
and account IDs. Use `--refresh` to update the cache or `--no-cache` to bypass it.
Tickets, comments, transitions and write-time lookups stay live.

Each ticket mutation and `branch` supports `--dry-run`. Previews can perform
reads, resolve mentions or open an editor. The preview does not check all
server-side permissions. `batch --dry-run` does no API calls.
In JSON mode command failures include a structured error on stderr, with
`error.code`, `error.message` and `error.httpStatus` when available. Check the
exit code even when a command has produced output. If a partial reply includes
a comment URL, inspect the existing comment before posting again.

`doctor --perf` times the normal site, sign-in, project and search checks.
It flags checks over 1.5 seconds and shows API attempts and 429 responses.
The unauthenticated site probe is timed separately from API attempts.

### Agent skill (`/jira`)

```bash
jira skill install                    # installs for all detected agents
jira skill install --target claude    # or: codex, cursor, antigravity, agents, all
```

Installs the `/jira` skill (`SKILL.md` + `references/` for progressive disclosure: formatting/mentions, JQL/sprints, and playbooks) with read-only auto-approval in Claude Code. The skill ships inside the binary and is refreshed automatically by `jira update`. [AGENTS.md](AGENTS.md) is the same guidance for any other agent.

## Scripting

- **stdout carries data only.** In a terminal, colored tables; when piped, tab-separated values with a header row; with `--json` (most commands), JSON and nothing else.
- **Exit codes**: `0` success, `1` failure (the message on stderr), `2` when `jira wait` times out.
- **Retries** are built in: JSON requests share a concurrency limit of eight per client. A 429 pauses workers and halves the limit, which recovers gradually after successes. A requested cooldown over 30 seconds returns an error instead of retrying early. Server errors are retried only on reads. Don't add your own on top.
- **Search** uses Jira's paginated JQL endpoint, which returns no total; `--limit` caps how many issues are fetched.

JSON field names are treated as a public interface: renaming or removing one is a breaking change and ships as a new major version.

## Configuration

**Profiles.** `jira setup --profile work` creates another profile; `jira profile use work` switches to it; `jira profile ls` lists them. Pass `--profile work` (or set `JIRA_PROFILE=work`) on any command to target a profile without switching the global default. `jira config` shows and edits the active one.

**Sprints & saved views.** Filter the current sprint with `jira ls --sprint current` (or `future`, a sprint ID, or a sprint name). Add a `views:` map to your profile YAML (`~/.config/jira-cli/profiles/<name>.yaml`) to run named JQL queries with `jira ls --view standup`:

```yaml
views:
  standup: "assignee = currentUser() AND updated >= -1d ORDER BY updated DESC"
  blockers: "project = OPS AND priority = Highest AND statusCategory != Done"
```

| Variable | Effect |
|---|---|
| `JIRA_PROFILE` | Select a profile for this command without changing `~/.config/jira-cli/active`. |
| `JIRA_DOMAIN`, `JIRA_EMAIL`, `JIRA_TOKEN` | Sign in with an API token without a profile (or override an OAuth profile in CI): the site name (`acme`), your Atlassian email and the token. |
| `JIRA_PROJECT` | Default project for short keys and `jira ls`. |
| `JIRA_REPOS` | Folder with your git checkouts, one level down, for the UI's *Work* tab. |
| `JIRA_NO_UPDATE_NOTIFIER=1` | Don't mention new releases after commands. |

Non-interactive setup takes the token on stdin: `echo "$JIRA_TOKEN" | jira setup --site acme --email you@acme.com --token-stdin --project OPS`.

| Path | Contents |
|---|---|
| `~/.config/jira-cli/profiles/*.yaml` | Profiles: site, sign-in method and credentials (mode 0600) |
| `~/.config/jira-cli/active` | The active profile's name |
| `~/.config/jira-cli/client_id`, `client_secret` | The OAuth app used by browser login, shared by profiles (mode 0600) |
| `~/.config/jira-cli/tui-<profile>.json` | UI state: tab, layout, folded groups |
| `~/.config/jira-cli/templates/` | Your issue templates |
| `<OS cache dir>/jira-cli/` | Cached tabs, agent prompts and the daily update check |

## Security and privacy

- Credentials never leave your machine except to authenticate against Atlassian. The CLI talks to your Jira site, Atlassian's sign-in and API hosts, a local callback during browser login, and GitHub for updates; there is no telemetry. The UI runs your local `git`, `gh` and `claude` to show and start work.
- OAuth sessions refresh under a file lock, so several processes — you and a few agents — can share one without invalidating each other.
- The clipboard is read only while setup waits for a token, only a value shaped like an Atlassian token is taken, and it is cleared from the clipboard once saved.
- Updates are verified against the release's SHA-256 checksums, and the new binary must run before it replaces the old one.

To report a vulnerability, see [SECURITY.md](SECURITY.md).

## Troubleshooting

`jira doctor` checks the install, your `PATH`, the site, your session, the project and the optional tools, and prints a fix for each problem.

| You see | Do this |
|---|---|
| `command not found: jira` | Open a new terminal. If it persists, add `export PATH="$HOME/.local/bin:$PATH"` to `~/.zshrc` or `~/.bashrc`. |
| *Jira didn't accept that email + token* | Use the email you sign in to Atlassian with and an **API token** (not your password); create a new one if it expired. |
| *Jira refused access*, or API tokens are disabled | `jira setup` → *Browser login (OAuth)*. |
| Pull requests don't show on tickets | `gh auth login`, or run `jira setup` and accept the GitHub sign-in in the extras. |
| `jira` runs a different tool | Another `jira` comes first in your `PATH`; `jira doctor` says which. |

## Updating

```bash
jira update
```

Shows what's new, downloads the release for your machine, verifies its checksum and that it runs, and only then replaces the current binary; your settings are untouched. When a newer release exists, commands run in a terminal mention it after their output — checked in the background, at most once a day.

## Contributing

`make check` runs vet, the tests and a build. Releases are cut automatically from [Conventional Commits](https://www.conventionalcommits.org) on `main`. Start with [CONTRIBUTING.md](CONTRIBUTING.md); [ARCHITECTURE.md](ARCHITECTURE.md) maps the code and the decisions behind it.

## License

[MIT](LICENSE)
