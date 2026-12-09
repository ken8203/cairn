# AGENTS.md

cairn is a Go CLI, shipped with a Claude Code and Codex plugin, that runs agent work across
PRs, repos and machines. Each agent session has a **trail**, an ordered checklist of PRs
and free-text steps. Agent hooks record the PRs a session touches, and `cairn worker`
starts agents on other machines that report back to the trail.

## Commands

```sh
make build                               # ./cairn
make test                                # go test ./...
make lint                                # golangci-lint, pinned in the Makefile
go test ./internal/trail -run TestAdd    # one package, one test
make demo                                # docs/demo.webp from docs/demo/demo.html
```

Go 1.27, with `encoding/json/v2` imported as `json`. When writing Go, follow the
`use-modern-go` skill in `.claude/skills/use-modern-go/`.

## Guardrails

- `hooks/hooks.json` stays byte-for-byte as it is: Codex trusts hooks by its hash, and
  `TestHooksFileUnchanged` pins it. New hook behavior goes into `cairn hook`.
- Package imports follow the dependency rules in
  [docs/architecture.md](docs/architecture.md#package-dependencies); `cmd` passes
  behavior across as functions.
- A behavior change lands with its docs in the same change: the `help` const in
  `cmd/cairn/main.go` for commands, `internal/skills/guides/` for what agents using cairn
  are told, [docs/reference.md](docs/reference.md) for the behavior, the README when
  it changes installing or everyday use, and `docs/demo/demo.html` (then `make demo`) when
  it changes what the panel looks like.
- Comment only what the code can't say: how something cairn doesn't control behaves
  (GitHub, `gh`, Codex, Claude Code, Rex, Herdr.app, POSIX), or a format others read
  (`cairn show --json`, the trail file). Say anything else with names and types.
  `make lint` rejects TODOs, commented-out code and a `//nolint` without a linter and a
  reason.
- Examples use fictional repos (`acme/api`, `acme/web`), in the terse, plain English of
  the existing docs.

## Where to read

- [docs/architecture.md](docs/architecture.md) — before adding a package, background
  work or a terminal host, and before writing tests (how they isolate state, `gh` and
  host CLIs).
- [docs/reference.md](docs/reference.md) — before changing what a command, the hook,
  the panel, setup/doctor or the `--json` output does; it is the spec.
- [README.md](README.md) — the user's view: installing, everyday commands, binding the
  panel.
