<p align="center">
  <img src="docs/logo.svg" width="120" alt="">
</p>

<h1 align="center">cairn</h1>

<p align="center">
  <b>Lay the trail. Send agents down it.</b><br>
  Run agent work that spans PRs, repos and machines from one ordered checklist per session.
</p>

Hikers stack stones into cairns so the next person can find the way. Agent work leaves a
trail too: an API change in one repo, its client in another, a release and a feature flag
that aren't PRs at all, and agents on other machines doing parts of it. cairn keeps that
chain as a **trail**, an ordered checklist for each agent session.

- **Record.** When an agent opens or pushes a PR, cairn's hook adds it to the session's
  trail, which shows the PR's review and CI state.
- **Dispatch.** An agent hands a task to another agent on one of your machines. That
  worker is a step on the trail, and `cairn wait` reports when it finishes or asks a
  question.
- **Follow.** `cairn panel` keeps the trail beside your terminal. Another session joins a
  trail with `cairn use <name>`, so a teammate or tomorrow's session picks up where you
  left off.

<p align="center">
  <img src="docs/demo.webp" width="900" alt="A coordinator agent checks the machines, starts a Codex worker on cloud-a and a Claude worker on devbox, opens its own PR, answers the iOS worker's question, and the cairn panel collects all three PRs and ticks both workers">
</p>

## Install

```sh
curl -fsSL https://raw.githubusercontent.com/ken8203/cairn/main/install.sh | sh
cairn setup
```

`install.sh` puts the latest release for macOS or Linux in `~/.local/bin`, which must be
on `PATH` (`CAIRN_INSTALL_DIR` picks another directory). From source, with Go 1.27:
`go install github.com/ken8203/cairn/cmd/cairn@latest`, or `make install` in a checkout.

`cairn setup` installs cairn's plugin into Claude Code and Codex, and a native Herdr.app
panel when `herdr-app` is on `PATH`, then runs `cairn doctor` to check the install. Codex runs a plugin's hooks
only once you trust them: open Codex, run `/hooks`, and trust cairn's two.
`cairn setup --dry-run` shows what it would run.

### Let your agent set it up

Paste this into Claude Code or Codex:

```text
Set up cairn (github.com/ken8203/cairn) on this machine: run `cairn skills get setup`
and follow that guide to the end. If cairn isn't installed yet, install it first with
`curl -fsSL https://raw.githubusercontent.com/ken8203/cairn/main/install.sh | sh`.
Ask me before changing my config files.
```

## Trails

A trail is a plain Markdown file in `~/.cairn/trails/`, nothing more:

```markdown
# checkout-v2

- [ ] acme/api#120
- [ ] acme/web#45
- [ ] worker devbox/checkout-ios
- [ ] release api 1.4
- [ ] staging: enable CHECKOUT_V2

## Notes

- 2026-11-02 #120 waiting on review
```

A PR step counts as done once GitHub says merged or closed; any other step is ticked by
hand. Edit the file however you like; cairn only rewrites the lines it changes.

A step `worker <host>/<name>` is an agent working on another machine, as
[Workers](#workers) describes.

## Use

Most of the time cairn stays out of your way. When an agent opens or pushes a PR, cairn's
hook records it, and a session without a trail gets one, named after the terminal tab you
named, else the PR's branch. A later session in the same repo and branch is told about
that trail, and joins it with `cairn use <name>`. When you do want a hand on the wheel:

```
cairn                  this session's trail, else this folder's, and the PRs it touched
cairn ls [--all]       unfinished trails, or all, with their progress and next step
cairn use <name>       attach this session to a trail, creating it if needed
cairn rm <name>...     remove trails; `--finished --apply` removes the finished ones
cairn add <step>...    append steps: owner/repo#n, a PR URL, free text, or
                       "worker <host>/<name>"
cairn link <step> <pr> turn a free-text step into that PR once it's open
cairn done <step>      tick a free-text or worker step
cairn untick <step>    untick one
cairn note <text>      append a note
cairn ask "<question>" show you what only you can decide; `--done` closes it
cairn panel            show or hide the trail beside this pane
```

`<step>` is a row number or a name, as in `cairn done "release api"`. `done` and `untick`
also take part of a text step; `link` wants the whole text, on one row
([how names match](docs/reference.md#trails)). A trail's name starts with a letter or digit
and uses letters, digits, `.`, `_` and `-`.

When an agent needs a decision only you can make, such as whether to merge, it runs
`cairn ask`. The question heads the trail under **Needs you**, beside workers
that have waited on an answer too long, and its terminal tab is marked as blocked
([asking the user](docs/reference.md#asking-the-user)).

`cairn --help` lists every command.

## Workers

An agent can hand a task to another agent on one of your machines. The agent that hands it
out is the coordinator, and the agent that takes it is a worker. The worker is a step on
the coordinator's trail, so the trail shows whether it is working, done, or blocked on a
question.

The coordinator writes a brief, a folder holding `brief.md`, and starts the worker:

```sh
cairn worker start fix-login --brief ./brief --model opus --effort high --repo . --branch fix-login
cairn wait                                 # until a worker finishes or asks a question
cairn worker reply fix-login "use the v2 endpoint"
cairn worker collect fix-login ./out       # its report, and its branch fetched home
cairn worker clean fix-login               # end it and remove its worktree
```

`cairn wait` prints each outcome as one line of JSON. It adds a PR the worker delivers to
the trail, and a question it asks as a note
([waiting for workers](docs/reference.md#waiting-for-workers)). Everything else a
coordinator does is in [dispatching workers](docs/reference.md#dispatching-workers).

A step `worker <host>/<name>` also follows an agent you started yourself in the Rex
session `<name>` on `<host>`, one of your machines or a Rex host, as the session's
[program status](docs/reference.md#workers) says.

### Machines

List your machines in `~/.cairn/config.toml`, and `cairn machines` shows which are up,
their load, how many agents are busy and which cairn each runs:

```toml
[[machines]]
name = "devbox"  # an ssh destination, and a Rex host of that name
```

Each needs cairn and Rex. A command can list the machines instead, as for a cloud pool:
[config and output](docs/reference.md#machines).

`cairn machines setup mac-mini --from devbox` copies logins and clones to a new machine and
checks that it can take a worker ([setting up a machine](docs/reference.md#setting-up-a-machine)).

`cairn prune` lists what finished tasks left on the machines, such as the worktrees of
merged PRs, and `cairn prune --apply` removes it ([pruning](docs/reference.md#pruning)).

## Panel

Keep the trail in sight while you work: `cairn panel` opens the pane's trail beside it,
in whatever way your terminal does best. Agents run it when you ask to see the trail;
bind it to a key to toggle it yourself.

**Works in** Rex · Herdr.app, and in any other terminal through
`cairn watch` in a split.

<details>
<summary><b>Rex</b>: a sidebar on the right, floating or docked</summary>

Add an action to `init.lua`:

```lua
rex.action{ name = "cairn", title = "Toggle cairn", run = function(ctx)
  local res = rex.exec{ os.getenv("HOME") .. "/.local/bin/cairn", "panel", "--lua", ctx.block_id }
  if not res.ok then error(res.stderr, 0) end
  loadstring(res.stdout)()
end }
rex.bind("ctrl+cmd+p", "cairn")
```

It opens floating. Dock it beside your panes, or float it again, with Rex's own Float Pane
(<kbd>opt</kbd>+<kbd>cmd</kbd>+<kbd>enter</kbd>); it opens the same way next time.

</details>

<details>
<summary><b>Herdr.app</b>: a compact native panel, floating or docked</summary>

`cairn setup` installs the native mod in `~/.config/herdr-app/mods/cairn/`
(`HERDR_APP_HOME`, else `XDG_CONFIG_HOME`, overrides the home). It shows trail
progress, steps, PR state, CI, notes and touched PRs; click a PR to open GitHub.
Clicking the panel keeps the last terminal selected. Editing stays in the CLI.

Run `cairn panel` in a Herdr.app terminal to toggle the last-selected mode; `--close`
closes Cairn in both modes without reopening it. **Dock** places it beside the terminal
and **Float** brings it back to a window. The first open defaults to Dock and creates a
personal layout copy with a **Cairn** button beside the native tabs/Files/Changes.
The button toggles the saved mode and stays available when the panel is hidden or floating.
The original layout and other panels are preserved. Drag the divider to resize;
Herdr remembers the width and Cairn remembers the mode across restarts.
The panel keeps the terminal selected when opened, even when you switch tabs or change
Dock/Float mode. Close and reopen it to select another terminal. The header names its
source tab; hover for the terminal address.

An explicitly saved Float preference is preserved. Custom tab bars without one visible
native `tabs` block are refused with an error and a Float action. Escape or `q` closes
the panel and `r` refreshes while it has keyboard focus; docking does not take focus from the terminal. Setup preserves edited
mod files and leaves layouts and keys alone. To bind a key, merge into `keys.json`:

```json
{ "global": { "ctrl-shift-t": "mod.open:cairn" } }
```

Without an installed mod or a reachable app, `cairn panel` uses the `hc` terminal
panel. [Details and remote requirements](docs/reference.md#herdrapp-panel).

</details>

<details>
<summary><b>Ghostty and the rest</b>: any terminal without a pane API</summary>

Run `cairn watch` in a split yourself.

</details>

Inside the TUI panel (the native Herdr.app floating panel uses clickable PR links):

| Key | Action |
| --- | --- |
| <kbd>1</kbd>–<kbd>9</kbd> | open that row's PR in the browser gh uses or its worker's session in the Rex app, tick that step, or close that question |
| <kbd>x</kbd> then <kbd>1</kbd>–<kbd>9</kbd> | tick that worker or step |
| <kbd>d</kbd> | list finished steps, or fold them into one line again |
| <kbd>n</kbd> | show every note, or only the latest again |
| <kbd>e</kbd> | edit the trail in `$EDITOR` |
| <kbd>r</kbd> | refresh from GitHub now |
| <kbd>j</kbd>/<kbd>k</kbd>, arrows, mouse wheel | scroll a trail taller than the panel |
| <kbd>q</kbd> | close |

## Claude Code statusline

Want the trail one glance away? `cairn statusline` prints the session's trail, its
progress and next step. Append it to
whatever `statusLine.command` `~/.claude/settings.json` already has:

```json
"statusLine": { "type": "command", "command": "<existing command>; ~/.local/bin/cairn statusline" }
```

## Docs

- [Reference](docs/reference.md): how cairn behaves in full — setup and doctor,
  sessions and panes, `~/.cairn`, finding a trail by folder, what the hook records, the
  panel on each host, and the `cairn show --json` format.
- [Architecture](docs/architecture.md): how the code is laid out, for working on cairn.
  Build with `make build`, test with `make test`.
