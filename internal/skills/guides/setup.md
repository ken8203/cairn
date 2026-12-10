# Setting up cairn

Follow these steps in order, to the end. Ask the user only where a step says to.

## 1. Install the binary

Skip this when `command -v cairn` finds it.

```sh
curl -fsSL https://raw.githubusercontent.com/ken8203/cairn/main/install.sh | sh
```

It installs the latest release for macOS or Linux in `~/.local/bin`
(`CAIRN_INSTALL_DIR` picks another directory) and says when that directory isn't on
`PATH`: then add it in the user's shell profile. Elsewhere, or to build from source,
`go install github.com/ken8203/cairn/cmd/cairn@latest` needs Go 1.27; ask the user
before installing Go.

## 2. Run setup

```sh
cairn setup
```

It is safe to run again at any time, and prints one line per step,
`ok|done|skip|manual <step>: <detail>`, then runs `cairn doctor`:

- `ok`, `done`, `skip`: nothing to do.
- `manual`: the detail is the exact action. Do it yourself when it is a command you can
  run and the user agrees. Keep the rest for the user: only they can trust Codex hooks
  (open Codex, run `/hooks`, trust cairn's two) and restart agent sessions.

`cairn setup --dry-run` prints what it would do and changes nothing.

## 3. Check

```sh
cairn doctor --json
```

It prints an array of `{check,status,detail,fix}`. Act on each `fix` of a `fail`, and
run doctor again until no check fails. A `warn` only the user can clear (untrusted Codex
hooks, a session started before the plugin) goes on their list.

## 4. Offer the panel

`cairn panel` shows the trail beside the terminal. Ask the user whether they want a key
for it in the terminal they use, and change their config only once they agree:

- Rex (`REX_BLOCK` is set): add an action to their `init.lua`, with the path
  `command -v cairn` prints:

  ```lua
  rex.action{ name = "cairn", title = "Toggle cairn", run = function(ctx)
    local res = rex.exec{ "<path to cairn>", "panel", "--lua", ctx.block_id }
    if not res.ok then error(res.stderr, 0) end
    loadstring(res.stdout)()
  end }
  rex.bind("ctrl+cmd+p", "cairn")
  ```

- Herdr.app: setup installed the panel. To bind a key, merge
  `{ "global": { "ctrl-shift-t": "mod.open:cairn" } }` into its `keys.json`.
- Any other terminal: there is no key to bind; they run `cairn watch` in a split.

## 5. Offer workers

Ask the user whether agents should start workers on their other machines. If so, run
`cairn skills get dispatch` and follow its "Add a machine" section for each one.

## 6. Report

Tell the user what was installed, then what only they can do, from steps 2 and 3. When
setup printed a `manual …-restart` line, end with restarting that agent, this session
included: cairn's hooks load only when a session starts.
<!-- full -->

## What setup does

1. Checks that `cairn` on `PATH` is this binary.
2. Checks that `gh` is installed and logged in; cairn reads PRs through it.
3. With Claude Code: `claude plugin marketplace add ken8203/cairn` and
   `claude plugin install cairn@cairn`, each only when missing; enables the plugin if
   it is disabled.
4. With Codex: `codex plugin marketplace add ken8203/cairn` and
   `codex plugin add cairn@cairn`, each only when missing. Codex runs a plugin's hooks
   only once the user trusts them.
5. With Herdr.app: installs the compact native panel under its app home's
   `mods/cairn/`, preserving edited assets as manual conflicts. Toggle with
   `cairn panel` or bind `mod.open:cairn`; both toggle the saved Floating/Dock mode.
   First open defaults to Dock, creating a personal layout copy with a resizable
   sidebar and a Cairn button beside native tabs. The button toggles the same saved
   mode; explicit Float is preserved. Older docks gain the button in a new copy.
   Custom tab bars are refused with a Float action.

It leaves agent settings, layout files and keybindings to the user.

`cairn doctor` checks the same things without changing any, then the terminal host,
pane and agent session, and exits 1 when a check fails. The `herdr-mod` check covers
assets, not whether either presentation is open.

## Troubleshooting

- **PRs aren't recorded.** Run `cairn doctor`. The plugin must be installed and enabled
  in the agent, and in Codex its hooks trusted. Hooks load when a session starts, so
  restart the agent after installing: a `warn session` line saying cairn's hook hasn't
  run means this session started without them.
- **`path` fails.** Add the directory doctor names to `PATH` in the shell profile, or
  install into a directory already on it: `CAIRN_INSTALL_DIR=<dir>` for `install.sh`,
  `GOBIN=<dir>` for `go install`.
- **`gh` fails.** Install the GitHub CLI and run `gh auth login`.
- **Codex hooks are untrusted or disabled.** Open Codex, run `/hooks`, and trust or
  enable cairn's SessionStart and PostToolUse hooks.
- **A command wasn't seen.** The hook reads the Bash commands the agent runs; it can't
  see PRs opened by scripts or through the API. `cairn add <pr>` adds one by hand.
