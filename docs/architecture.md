# cairn architecture

How the code is laid out, for working on cairn itself. What cairn does is in the
[README](../README.md) and the [reference](reference.md).

## Layout

```
cmd/cairn/main.go    the cairn subcommands, wired together
internal/trail       trail files and their locked edits
internal/github      PR state: one batched GraphQL request, the 60-second cache, CI
internal/worker      worker status: the 15-second cache of what hosts say of workers, and
                     `cairn wait`'s outcomes
internal/machine     config.toml's machines and pools, their load, picking one, `__machine`,
                     the mailbox, the signal a worker reports with, the mark a question leaves
                     on its terminal, what may be pruned and setting a machine up
internal/dispatch    `cairn worker`: starting a worker on a machine, giving it turns,
                     collecting its work and cleaning it; and `cairn prune`
internal/session     agent and pane ids, session files, pane pointers, auto-created trails, folder lookup
internal/hook        agent hook payloads, and what a Bash command touched to record
internal/host        the terminal cairn runs in: pane keys, labels, pane titles, the panel
internal/setup       agent plugin CLIs, embedded Herdr.app mod, doctor's checks
internal/skills      the guides `cairn skills` prints, embedded
internal/ui          show, ls, the statusline and the panel
```

The plugin lives at the repo root: `.claude-plugin/` and `.agents/plugins/` hold the
manifests and marketplaces, `hooks/hooks.json` the two hooks, and `skills/cairn` the
skill.

## Package dependencies

`cmd` wires the rest together (`newApp`, `dispatcher`) and hands the host's label and title
lookups, the GitHub query and every Rex call in as functions. `trail`, `github`, `host`,
`hook`, `setup` and `skills` import no other cairn package; `session` uses `trail` and
`host`; `worker` and `machine` use `trail`; `dispatch` uses `trail` and `machine`; `ui`
uses `trail`, `github`, `worker` and `session`. A package that needs another's behavior
takes it as a function from `cmd`.

## The hook

Codex trusts a hook by the hash of its definition, so `hooks/hooks.json` never changes:
`TestHooksFileUnchanged` pins it, and new behavior goes into `cairn hook`.

`cairn hook` returns at once and never fails the agent's command. It parses the Bash
command with `mvdan.cc/sh` (`internal/hook`) and hands the GitHub lookup to a detached
`cairn __record`.

## Background work

Work that shouldn't hold up a command runs detached through `spawn` in
`cmd/cairn/main.go`: `__record` from the hook and `__refresh` for stale PRs and
workers. `spawn`
runs the `cairn` beside the running binary, not the one on `PATH`. A lock in the cache
dir (`TryLock`) keeps one refresh per session running at a time.

State is shared by every cairn process (hooks, panels, agents), so every write to a
trail or session file takes a lock and replaces the file atomically (`trail.Lock`,
`trail.WriteAtomic`).

## Hosts

`internal/host` has one file per terminal, each a `host` value: `rex.go` (with
`rex.lua`, embedded) and `hc.go` (Herdr.app, with `herdr_app.go` for its native mod);
`host.go` dispatches. `rex_workers.go` (with `rex_workers.lua`) asks any Rex server about
worker sessions, or how many agents it runs, whichever terminal cairn runs in, and
`rex_dispatch.go` starts a worker's session, sends it input and reads its screen. A call to
another server goes through `rexOn`, which drops the caller's `$REX_SESSION` and
`$REX_BLOCK`. The Lua runs only on a real server, so check a change to it on one. The
`hosts` slice is in detection order, and a stored pane key
finds its host by its prefix (`hc-`, `rex-`). Every host CLI call, a panel's or a lookup's (pane keys, labels, titles), goes
through `cli`, with its 10-second timeout: the hook and the statusline must not hang on
a host that stopped answering.

## Machines

`internal/machine` runs pools' list commands and `ssh`. What has to happen on a machine is
an op of the hidden `cairn __machine`, which prints JSON. `internal/machine` holds both
ends, and the caller checks the `protocol` version before an op. An op reads its input as
JSON on stdin; only its name is in ssh's argv, which the machine's shell reads. `pack` and
`unpack` also stream a tar of logins from one machine to the other, which the coordinator
passes between two ssh without reading. Ops run on Linux and macOS.

The rules of `cairn prune` are all in `internal/machine/prune.go`. The coordinator only
knows Rex, so it tells the `scan` op each session label's state and whether it has a worker
window, and the `prune` op runs the same scan over the chosen items, removing each as it
judges it.

## Agent guides

`cairn skills get <topic>` prints `internal/skills/guides/<topic>.md`, embedded in the
binary, so an agent always reads the guide for the cairn it runs. Text after
`<!-- full -->` is shown only with `--full`. `skills/cairn/SKILL.md` only points the
agent at `cairn skills get`.

## Tests

Tests never touch real terminals, `gh` or `~/.cairn`:

- `testApp` in `cmd/cairn/main_test.go` gives an app on a temp home, with the host env
  vars (`REX_BLOCK`, `HC_TERMINAL_ID`, `CODEX_THREAD_ID`, `CLAUDE_CODE_SESSION_ID`)
  cleared and a GitHub that knows only the PRs it's given.
- Tests that run the binary build it once (`build` in `cmd/cairn/hook_test.go`). `hookEnv`
  puts it beside a stub `cairn` that logs what it was asked to record, which is what
  `spawn` runs.
- Host CLIs (`rex`, `hc`, `herdr-app`) and `ssh` are faked as scripts on a temp `PATH`.
  git is real, on temp repos, and `TestMain` clears the `GIT_*` variables that would point
  it at the repository the tests run from.
