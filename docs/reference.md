# cairn reference

How cairn behaves, in full. The [README](../README.md) covers installing and everyday
use; this picks up where it stops.

- [Setup and doctor](#setup-and-doctor)
- [Trails](#trails)
- [Asking the user](#asking-the-user)
- [Workers](#workers)
- [Waiting for workers](#waiting-for-workers)
- [Machines](#machines)
- [Setting up a machine](#setting-up-a-machine)
- [Dispatching workers](#dispatching-workers)
- [Pruning](#pruning)
- [Sessions](#sessions)
- [State](#state)
- [Folders](#folders)
- [Recording](#recording)
- [Panel](#panel)
- [JSON](#json)
- [Statusline](#statusline)

## Setup and doctor

`cairn setup` checks that `cairn` on `PATH` is the binary just built and that `gh` is
logged in, then installs cairn's plugin into Claude Code and Codex, whichever are on
`PATH`, through their own plugin CLIs:

```sh
claude plugin marketplace add ken8203/cairn && claude plugin install cairn@cairn
codex plugin marketplace add ken8203/cairn && codex plugin add cairn@cairn
```

Setup prints one `ok|done|skip|manual <step>: <detail>` line per step,
runs only what's missing, leaves user settings and layouts alone, and ends with `cairn doctor`.
`cairn setup --dry-run` shows what it would run. Agents load a plugin's hooks only when a
session starts, so after installing or enabling the plugin in an agent setup prints
`manual <agent>-restart: restart running <Agent> sessions to load cairn's hooks`.

`cairn doctor` prints `ok|warn|fail <check>: <detail>` lines, or with `--json` an array of
`{check,status,detail,fix}`: whether `cairn` on `PATH` is this binary, `gh` is logged in,
`cairn@cairn` is installed and enabled in Claude Code and Codex, and both its hooks are
trusted in `$CODEX_HOME/config.toml`, then the terminal host, pane and agent session. Untrusted or disabled Codex hooks are a `warn`, since setup can't trust them for
you. In an agent session that never ran cairn's `SessionStart` hook (no `hooked/<session>`
marker, see [State](#state)), as one started before the plugin was installed, the
`session` check is a `warn` whose fix is to restart that session.

With `herdr-app` on `PATH`, setup also installs the [native panel](#herdrapp-panel).
Doctor adds a read-only `herdr-mod` check for missing, stale or edited assets; current
assets do not imply that the floating panel is open.

`cairn skills get` prints guides built into the binary, so an agent reads the one that
matches the cairn it runs. The plugin's `cairn` skill only points the agent there.
The `setup` guide is a procedure an agent follows to the end: install the binary, run
setup, clear doctor's failures, offer a panel key and workers, then tell the user what is
left for them. The README's install prompt hands a new agent to it.

`cairn version` prints the version: the release's for a release build, the module's for
`go install`, else `(devel)`. Releases come from release-please: merging its release PR
tags `v<version>`, and GoReleaser attaches `cairn_<os>_<arch>.tar.gz` for darwin and linux
on amd64 and arm64, with `checksums.txt`. `install.sh` installs the latest of them.

## Trails

A trail's name starts with a letter or digit and uses letters, digits, `.`, `_` and `-`.

A step that starts with `owner/repo#n` is a PR step: it counts as done once GitHub says
merged or closed. A step that reads `worker <host>/<name>` is a [worker step](#workers).
Any other step is free text. Worker and text steps are ticked by hand. Notes are dated
`YYYY-MM-DD` (older ones `MM-DD`). Edit the file freely; cairn only rewrites the lines it
changes.

`cairn add` refuses a PR GitHub doesn't know, and leaves out one the trail already has,
so adding it again is safe. A step written before its PR exists
becomes that PR with `cairn link <step> <pr>`, which also drops any other entry for it.

`cairn done <step>` ticks a text or worker step and `cairn untick <step>` unticks it;
running either on a step already so changes nothing. `<step>`, which `link` takes too, is a row number
when it is all digits, else a name. A row's number shifts when a PR joins the trail above it, as the hook and `cairn
wait` add them, so a name is the safer of the two:

- a worker step's whole `<host>/<name>`, never a part of it;
- a text step's whole text; for `done` and `untick`, else a part of it that only one text
  step contains.

`link` takes no part of a text: it replaces the step's text, so the same command run again
would reach whatever other step contains the part. For the same reason it refuses a name
that is on several rows. `done` and `untick` take the first of those that still needs the
change, so running one again moves on to the next.

A name that fits no step, or several that differ, changes nothing, and the error lists the
rows it could have meant. All three print the row they acted on, and `done` and `untick`
say so when it was already that way. PR steps have no name here: by number, `done` and
`untick` refuse them, as `link` does.

A PR whose base branch is another step's head is shown as stacked, with a hint once that
base has merged. Every row is numbered. A PR's ref is a link to it (OSC 8), blue and
underlined, with a red curly underline while its
CI fails, and its state is a chip in GitHub's color for it. A PR URL in a worker's message or a note shows as
`repo#n`, linked and dotted underlined. Notes show their month and day, wrapped beside
them, and a long text or worker step wraps under its own text; a PR's title is cut to one
line. `cairn` and `cairn show` list every step and note in the trail's order; the TUI panel
[groups and folds them](#panel).

Writes take a lock and replace the trail atomically, so sessions adding steps at the same
time don't lose one.

`cairn ls` lists trails, most recently changed first. A finished trail, one with at least
one step and every step done, is left out unless you pass `--all`; a last line counts the
ones left out.

### Removing trails

A trail stays until `cairn rm` removes it. There is no archive: its notes go with it.

`cairn rm <name>...` removes the trails named and prints `removed <name>` for each. It
refuses one that isn't finished, naming the steps left, and one with an
[open question](#asking-the-user), even with every step done. A trail with no steps isn't
finished either. `--force` removes them all the same. It removes what it can, and exits 1
if it refused any name or a name is no trail.

`cairn rm --finished` sweeps the finished trails that have no open question. Without
`--apply` it removes nothing:

```
keep    login        changed in the last day
keep    search       this session's trail
remove  checkout-v2  4/4 steps done
1 to remove; run again with --apply
```

A finished trail whose file changed in the last day stays, so a session that just finished
its work keeps its trail, and so does the calling session's own. A PR merging doesn't
change the file. With `--apply` each trail is
judged again right before it is removed, and the last line counts the ones removed, as
`removed 1`. A trail that can't be removed is left out of the table, its error goes to
stderr, and the command exits 1.

Both forms ask GitHub for PR states as `ls` does, and ask again about a closed PR, which
may have been reopened since. A PR cairn knows no state for isn't done.

Removing a trail takes its file, what cairn keeps for it alone
(`cache/reported/<trail>.json`, `cache/asks/<trail>.json` and their lock files) and the
marks its open questions left on terminals. Every session on it is left without a trail,
with its PRs and places, and the name is free for a new trail. Workers and their mailboxes
stay where they are: [`clean`](#cleaning) them first, or [`prune`](#pruning) later.

## Asking the user

`cairn ask "<question>"` puts a question only the user can answer on the session's own
trail, in a section before the notes that is there while a question is open:

```markdown
## Needs you

- 2026-11-03T10:00:00+08:00 may I merge acme/web#45?
```

Newlines become spaces and control characters are removed. Asking an open question again
changes nothing. A line you write there without a time is a question too, shown without
an age; no line there is a step or a note.

`cairn ask --done "<question>"` closes one, by its whole text or a part that only one open
question has, and keeps it as the note `asked: <question>`. Text that fits none, or
several, changes nothing, and the error lists the open ones.

An open question also marks the terminal it was asked from: a program status record
(OSC 7501, as in [Signalling](#signalling)) with `state=blocked:kind=question:app=cairn`
and an id of its own, beside whatever the agent there reports. The message is cut at 2048
bytes, the most Rex takes. Closing the question from any process on that machine clears
the mark: `cache/asks/<trail>.json` keeps the process that holds the terminal and when it
started, and nothing is written once that process is gone. For a question you delete from
the file, the mark goes when your `cairn edit` or the panel's `e` ends, else at the next
`cairn ask --done`. Without a terminal, `ask` and `ask --done` change only the trail. Rex
ties a mark to the program in front when it was made, so one an agent makes stays, while
one you make by hand in a shell may go as soon as `cairn ask` or the shell's next program
ends.

### What needs you

The views, except the native [Herdr.app panel](#herdrapp-panel), list first, under `Needs you (<n>)`, what waits on the user:

| Item | When |
| --- | --- |
| an open question | at once |
| an unticked [worker](#workers) `blocked` with kind `auth` | at once |
| an unticked worker `blocked` with another kind, or none | once its report is 5 minutes old; until then it is its coordinator's to answer |

A worker that failed, ended or stalled, and failing CI, are the coordinator's too and are
not listed. Each row has how long it has waited, `<host>/<name>` for a worker, which keeps
its step row as well, and the text, wrapped and in bold yellow.

## Workers

A worker step follows an agent working somewhere else, in the Rex session labelled
`<name>` on `<host>`. `<host>` is a [machine](#machines), whose `rex` says which server it
is, else a `rex hosts` label or a Rex server's address.
[`cairn worker start`](#dispatching-workers) adds such a step:

```markdown
- [ ] worker devbox/checkout-ios
```

The line must read exactly so, with `<host>` and `<name>` made of letters, digits, `.`,
`_` and `-`; anything else is a text step. A worker step is done only when you tick it with
`cairn done <host>/<name>`: what its agent reports never ticks it.

For a machine a [pool](#pools) lists, cairn keeps what the pool said in `cache/rex.json`
and asks it again after five minutes, so a status doesn't wait on the pool's command each
time.

Its status comes from Rex program status, which any program can report on its terminal
(OSC 7501). cairn asks each host about all its workers on the trail at once, running a Lua
script it carries (`rex -S <host> do - --all`). From the records in the session's running
terminals, leaving out [cairn's own](#asking-the-user), it takes the most pressing state,
`blocked`, `error`, `working`, `done`, then `idle`, preferring among equals a record with
a message, then the newest. Sessions that
share a label count as one.

| State | Meaning |
| --- | --- |
| `blocked` | waiting on someone, often with its question as the message |
| `error`, `working`, `done` | as reported |
| `idle` | as reported, or any state cairn doesn't know, or nothing reported yet |
| `exited` | the session's programs have ended |
| `gone` | no session has that label |
| `unknown` | Rex couldn't be reached or failed, or the host hasn't answered yet |

Views show a worker as `host/name  status`: `working 12m` or `idle 3h`, counting from that
report, else the state and its message, as `blocked: which base branch?` or
`done: PR #12 green at 3f2a1c9`. `blocked` is bold yellow.

Statuses are cached for 15 seconds. `cairn`, `cairn show` (with `--json` too) and the
statusline answer from the cache at once and ask about stale ones in the background, so a
slow or unreachable host never holds them up; a worker nobody has asked about yet shows as
`unknown`. The [TUI panel](#panel) asks as it refreshes. A ticked worker step is finished
with: like a merged PR, it keeps the answer it has, until `r` in the panel asks again. It
shows that answer only when it is a final one, `done`, `error`, `exited` or `gone`.
Anything else, such as `working`, would go stale there, so the row is `host/name` alone.

## Waiting for workers

`cairn wait [--for <seconds>]` blocks until a worker on the session's own trail has an
outcome not yet reported on that trail, prints it as one line of JSON, and exits 0:

```json
{"worker":"devbox/checkout-ios","host":"devbox","name":"checkout-ios","status":"done","message":"https://github.com/acme/web/pull/45 @ 3f2a1c9: green","since":"2026-11-03T10:00:00.5Z"}
```

It follows the unticked [worker steps](#workers), asking each of their hosts every 5
seconds and caching the answers for the views. It reads the trail again each time, so it
covers a worker added while it waits. A trail found through the pane or the folder doesn't
count: without a trail of its own the session gets an error naming `cairn use`, and with no
unticked worker step, at the start or later, `no workers to wait for`, so a loop around it
ends. With `--for <seconds>` it gives up after that long: exit 124, and
`cairn: nothing new within 30s` on stderr.

It also ends, with exit 1, once nothing more can come: every unticked worker has delivered
(a `done` report with a message), `exited` or `gone`, and all their outcomes are reported.
Stderr names each, as
`cairn: no worker is underway: devbox/checkout-ios done, devbox/flag-research exited`.
Any other worker may still have news, as when you answer it in Rex, so `cairn wait` keeps
waiting on it, and on a delivered one that is `blocked` or `error` again. A delivered one
that is `working` doesn't hold it, since an agent still works for a moment after it
reports, and a job it leaves running keeps it so.

| `status` | When |
| --- | --- |
| `done` | a report in state `done` with a message |
| `partial` | the same, with the title `partial` |
| `blocked` | a `blocked` report of kind `question` at once; any other once it is 30 seconds old, as a permission UI may resolve itself first |
| `error` | an `error` report |
| `exited` | the session's programs have ended |
| `gone` | no session has that label |
| `stalled` | the worker's [status](#workers) is `done` without a message, or `idle`, from a report 5 minutes old |
| `stalled` | the status is `working` from a report 60 minutes old |
| `unreachable` | the status has been `unknown` for 5 minutes without a break |

Each report restarts those times, so an agent that reports as it goes, as Claude Code does
at each tool call, is `stalled` while `working` only when one step holds it that long. An
outage starts when cairn first gets no answer for the worker and ends with any other
answer; `cairn wait` keeps asking meanwhile, and reports each outage once. The reports are
those of the session's running terminals, and the `done` and `error` ones left behind by
programs that have ended, so a worker's last word survives its exit. cairn knows nothing
of the program that made them.

`worker` is `<host>/<name>`, as on the step. `message` and `kind` (`permission`,
`question` or `auth`) are the report's, with control characters removed, and `since` is
when it arrived on the host, which the 30 seconds, 5 and 60 minutes count from; for
`unreachable` it is when the outage began. Each of the three is left out when empty:
`exited` and `gone` have none of them, and `unreachable` only `since`.

An outcome is reported once per trail, whichever wait or session sees it: cairn keeps the
worker, status and `since` of each in `cache/reported/<trail>.json`. It is printed before it
is recorded there or on the trail, so a wait that dies in between, or can't write its
output, may leave it to be reported twice but never loses it. An outcome goes to whichever
session's wait sees it first, so join a trail with `cairn use` to take its work over, not
for two coordinators to work it at once.

A worker that reports again, as after another round of work, does so at a new time.
`exited` and `gone` have none, so each is reported once, and again only if `cairn wait` has
since seen the session back.

A worker whose `done` or `partial` has been reported has delivered, so its `exited` and
`gone` are not reported at all, as when its host reboots while its PR waits for review;
views still show them. That lasts until `cairn wait` sees the session up without a `done`
report that has a message, as at the start of a follow-up round, whose coordinator clears
the old report. A `working` state alone doesn't end it, since an agent still works for a
moment after it reports. A follow-up whose session dies before any wait has seen it is not
reported.

Reporting an outcome records it on the trail:

- a `done` or `partial` whose message starts with GitHub PR URLs, separated by spaces or
  commas, adds those PRs in that order, ahead of the first unticked free-text or worker
  step, leaving out any the trail has (GitHub isn't asked about them first);
- a `blocked` with a message appends the note `<name> asks: <message>`.

Nothing else is recorded, and the worker step is not ticked: `cairn done <host>/<name>`
once you are finished with the worker, or [`cairn worker clean`](#cleaning) to end it too.
`cairn wait` only watches; it never sends a worker input, starts one or ends one.

## Machines

`cairn machines [--json]` lists the machines agents can work on and what each is doing. You
name them in `config.toml` in `${CAIRN_HOME:-~/.cairn}`. The file is optional: without it,
the command says how to add a machine.

```toml
[agents.claude]
args = ["--permission-mode", "auto", "--model", "{model}", "--effort", "{effort}"]

[dispatch]                       # for every machine
root = "~/code"
logins = [".config/gh/hosts.yml"]

[[machines]]                     # one you keep running
name = "mac-mini"                # its ssh destination and Rex host too
cairn = "~/.local/bin/cairn"

[[pools]]                        # the ones a command lists
name = "cloud"
list = "acme-cloud machines --json"
wrap = ["nice", "-n", "10"]
```

| Key | In | Meaning |
| --- | --- | --- |
| `name` | `[[machines]]`, `[[pools]]` | letters, digits, `.`, `_` and `-`, starting with a letter or digit; no two alike, and no pool named `static` |
| `ssh` | `[[machines]]` | the ssh destination; `name` if left out |
| `rex` | `[[machines]]` | a `rex hosts` label or a Rex server's address; `name` if left out |
| `list` | `[[pools]]` | the command that [lists the pool](#pools) |
| `cairn` | all three | how the machine's shell runs cairn; `cairn` if left out |
| `root` | all three | the folder its repos are in, `~` being its home; `~/code` if left out |
| `wrap` | all three | a command prefix its agents run under; none if left out |
| `logins` | all three | the logins its agents need, as paths in the home folder, which [setup](#setting-up-a-machine) copies to it |
| `args` | `[agents.<name>]` | the arguments an agent starts with, [see below](#dispatching-workers) |
| `prompt` | `[dispatch]` | a new worker's first turn, [see below](#dispatching-workers) |

"All three" are `[dispatch]`, `[[machines]]` and `[[pools]]`: a machine's own key wins over
its pool's, which wins over `[dispatch]`'s, and `wrap = []` or `logins = []` wins with
nothing. `root`, `wrap`, `logins`, `prompt` and `[agents]` say how
[workers](#dispatching-workers) run, which listing the machines doesn't use; `logins` is for
[`cairn machines setup`](#setting-up-a-machine). A key cairn doesn't know is an error.

### Pools

A pool's `list` runs through `sh -c`, has 30 seconds to answer, and prints a JSON array:

```json
[
  {"name": "cloud-a", "state": "running",
   "load": {"cpus": 8, "load1": 2.1, "mem_used": 12884901888, "mem_total": 33554432000}},
  {"name": "cloud-b", "state": "stopped", "wake": "acme-cloud start b"}
]
```

| Field | Meaning |
| --- | --- |
| `name` | required, like a config name, and no other machine's |
| `state` | required; cairn asks only `running` machines anything, and shows any other state as it is |
| `ssh`, `rex` | as in `[[machines]]` |
| `wake` | a command that starts the machine; cairn shows it and never runs it |
| `load` | how busy it is, memory in bytes; `cpus` must be above 0. With it, cairn doesn't measure the machine |

Other fields are ignored, `root`, `wrap`, `logins` and `cairn` among them: how to run
workers comes from `config.toml` alone, the pool's `[[pools]]` section or `[dispatch]`.
When the command fails, or prints anything but such an array, the pool is one row in state
`error` and the other machines are listed as usual.

### What a machine is asked

Every `[[machines]]` entry counts as `running`. cairn asks all the running machines at once:

- **Agents**, from its Rex server, with the script [worker steps](#workers) use. An agent
  is a terminal whose running program reports program status; it is busy while any of its
  reports is `working` or `blocked`. A report left by a program that has ended, as in a
  shell whose agent quit, doesn't count.
- **Load**, unless its pool gave it: `ssh <ssh> -- cairn __machine load`, with
  `BatchMode=yes` so ssh never prompts. The machine needs cairn installed, and `cairn` set
  to its path when a non-interactive ssh doesn't find it on `PATH`. On Linux the numbers
  come from `/proc`, memory used being the total less what is available; on macOS from
  `sysctl` and `vm_stat`, used being app, wired and compressed memory, as Activity Monitor
  counts it.

`cairn __machine <op>` is cairn talking to cairn, one JSON line an op: `version` prints
`{"protocol":4,"version":"0.2.0"}`, its protocol and what `cairn version` prints there, and
`load` prints `{"os","cpus","load1","mem_used","mem_total"}`. cairn asks for the version
first. When the machine's protocol is older it reports `upgrade cairn on <machine>`, and
when it is newer, `upgrade cairn here`. A field added to an answer leaves the protocol as
it is. The listing takes the machine's cairn version from the answer it asks for before
load, so a machine whose pool gave its load isn't asked and its version is unknown. The ops
[`cairn worker`](#dispatching-workers) uses, `prepare`, `mailbox`, `put`, `clear`, `has`,
`collect` and `clean`, those of [`cairn prune`](#pruning), `scan` and `prune`, and
[setup](#setting-up-a-machine)'s `survey`, `pack`, `unpack`, `clone`, `trust` and `tools`,
read their input as JSON on stdin, so nothing you give it passes through the machine's
shell. `pack` answers with a tar stream instead of JSON, and `unpack` reads one after its
line of input.

### Output

```
NAME      SOURCE  STATE    REX  CPU  LOAD1  MEMORY      AGENTS  BUSY  VERSION
mac-mini  static  running  ok   10   1.50   18.2/32.0G  2       1     0.2.0
devbox    static  running  ok   8    2.10   12.0/31.2G  0       0     0.1.0
cloud-b   cloud   stopped  -    -    -      -           -       -     -

devbox: runs cairn 0.1.0, this cairn 0.2.0
```

`REX` is `ok`, or `down` when a running machine's server doesn't answer. `MEMORY` is used
and total in GiB. `VERSION` is what `cairn version` prints on the machine, `-` when cairn
couldn't learn it: the machine wasn't asked or didn't answer, or its cairn is too old to
say. Under the table comes a line for each thing that went wrong, as
`cloud-a: upgrade cairn on cloud-a`, and one for each machine whose version isn't this
cairn's. The command still exits 0; it fails only on a config it can't read.

The two versions are compared as strings. A release reads as `0.2.0`, and a build from a
checkout past a release as a pseudo-version naming its commit, as
`0.2.1-0.20261228063504-761f56ef0e4d`, so builds of two commits differ. Builds of one
commit with different uncommitted changes both end in `+dirty` and read alike, as do two
`(devel)` builds, which carry no commit. A checkout without the release tags names the same
commit differently, so its build reads as another version.

`--json` prints the same as an array, `[]` without machines:

```json
[{"name":"devbox","source":"static","state":"running","ssh":"devbox","rex":"devbox",
  "load":{"os":"linux","cpus":8,"load1":2.1,"mem_used":12884901888,"mem_total":33554432000},
  "agents":{"total":0,"busy":0},"version":"0.1.0","version_differs":true}]
```

- `source` is `static` or the pool's name; `state` is `running`, `error`, or the pool's word.
- `ssh` and `rex` are how cairn reaches the machine; a failed pool's row has neither.
- `agents` is there only when the machine's Rex answered.
- `load` is there when known; `os` is left out of a pool's own numbers.
- `version` is there when the machine's cairn said it; `version_differs` is `true` when it
  isn't this cairn's, and left out otherwise.
- `wake` is the pool's; `errors` is a list of what went wrong. Both are left out when empty.

Fields may be added; existing ones keep their meaning.

## Setting up a machine

`cairn machines setup <machine> --from <machine> [<repo>...]` brings a new machine level
with one that already takes workers: it copies logins and main clones to the first from
the second, then checks the first can take a worker. Both are running machines of your
`config.toml` or its pools, not the same one nor the same ssh destination, with cairn on
them. cairn installs nothing there and logs no agent in.

1. **Logins.** The paths in the new machine's `logins` are copied as a tar stream from one
   ssh to the other, so none of them is written to your computer. Files and folders keep
   their modes. A login that is itself a link is copied as what it leads to, a link inside
   one as a link. Setup adds and replaces files and removes none, and leaves out
   `.config/gcloud/logs`. A login the other machine lacks is named, `not on devbox:
   .netrc`. Each is a path relative to the home folder; an absolute one, one starting with
   `~` and one with `..` are refused before anything is copied. Nothing outside `logins` is
   written, whatever the other machine answers.
2. **Clones.** Each main clone of the other machine, a git repo directly in its `root` with
   an `origin`, is cloned into the new machine's `root` under the same folder name with
   `gh repo clone`. Name folders to copy only those; one the other machine doesn't have
   stops setup before it changes anything. A folder already cloned there is left as it is,
   `have api`. An origin on a host other than github.com keeps the host, so `gh` needs a
   login for it there; one that names no hosted repo, as a local path, fails, for you to
   clone by hand. An `origin` has to be a URL `gh repo clone` takes, so one through an ssh
   host alias fails too. Each clone gets half an hour.
3. **Trust.** Claude Code's folder trust prompt is accepted for `root`, which mailboxes
   take over, and for each of those clones, in the new machine's `~/.claude.json`. The rest
   of the file and its mode are kept; without one, setup makes one only you can read.
4. **Checks.** It ends with what a worker needs there:

```
ok cairn on mac-mini: protocol 4
ok cairn for agents on mac-mini: on the PATH an agent gets
fail gh for agents on mac-mini: not on the PATH an agent gets; fix: install it, or add its folder to PATH in the login shell's profile, such as ~/.zprofile or ~/.profile
ok git for agents on mac-mini: on the PATH an agent gets
ok agent claude on mac-mini: on the PATH an agent gets
ok agent codex on mac-mini: on the PATH an agent gets
ok gh over ssh on mac-mini: on the PATH ssh gives a command
ok Rex on mac-mini: answers
```

An agent runs under `wrap` with the environment of your login shell there, without its
interactive configuration, so a `PATH` set in `~/.zshrc` doesn't count. Setup starts that
shell from the system's own `PATH`, so a folder only ssh adds doesn't count either. The
agent runs `cairn` to [signal](#signalling), `git` for its work and `gh` for its PR. Setup
also looks for the program of each agent kind your `config.toml` names under `[agents]`,
or of `claude` and `codex` when it names none. Setup, [`clean`](#cleaning) and
[`prune`](#pruning) run `gh` over ssh, which has a `PATH` of its own.

A part that fails prints a line starting with `fail` and doesn't stop the others; setup
then exits 1. On a machine whose cairn speaks another protocol it changes nothing and only
checks. Run it again once you have fixed what it named: it keeps the clones and trust
already there and copies the logins again.

What is left to you:

- Install cairn, Rex, git, gh and the agents on the new machine first.
- Log each agent in there. `claude` and `codex` rotate their refresh tokens, so a login
  copied from another machine would stop working; leave theirs out of `logins`.
- A login kept in a system keychain is in no file to copy, as `gh`'s is by default where
  there is one. Log in on the new machine, or log in on the one you copy from with
  `gh auth login --insecure-storage`.
- `origin` has to fetch there without a prompt, which [dispatching](#dispatching-workers)
  needs. Where gh clones over https, run `gh auth setup-git` on the new machine.

## Dispatching workers

`cairn worker` starts an agent on one of your [machines](#machines), gives it turns, brings
its work home and ends it. The worker is a Rex session on the machine's server, named after
its task, and a [worker step](#workers) on the trail.

```
cairn worker start <task> --brief <dir> --model <m> --effort <e> [--machine auto|<name>]
                   [--kind <agent>] [--repo <dir> [--clone <path>] [--branch <b> [--base <rev>]]]
cairn worker read <task> [--machine <name>]
cairn worker open <task> [--machine <name>]
cairn worker followup <task> <review-N.md> [--machine <name>]
cairn worker reply <task> <text> [--machine <name>]
cairn worker collect <task> <local-dir> [--machine <name>]
cairn worker clean <task> [--machine <name>]
cairn worker signal done|partial|blocked <message>
```

A machine needs cairn, Rex, git, and the agent on the `PATH` of a login shell. For a task in
a repo it also needs a main clone of it, which `cairn worker` never makes, whose `origin` it
can fetch without a prompt. For Claude Code that clone must be trusted.
[`cairn machines setup`](#setting-up-a-machine) clones and trusts the repos another machine
has; for a new one, clone it there and run `claude` in it once.
For [`clean`](#cleaning) and [`prune`](#pruning) to delete merged branches, `gh` must be
logged in there and on the `PATH` that ssh gives a command.

### The agent's command

Rex runs `<wrap…> <kind> <args…> <prompt>`. `<kind>` is the program, `args` its
`[agents.<kind>]` arguments with `{model}` and `{effort}` filled in, and `wrap` the
machine's prefix, such as one that caps its memory. These two kinds are built in, and your
`args` replace theirs; any other kind needs its own section.

```toml
[agents.claude]
args = ["--permission-mode", "auto", "--model", "{model}", "--effort", "{effort}"]

[agents.codex]
args = ["--approve-for-me", "-m", "{model}", "-c", "model_reasoning_effort={effort}"]

[dispatch]
prompt = "Read {brief} and follow it."
```

`prompt` is the default shown. It must hold `{brief}`, which becomes the absolute path of
the task's `brief.md` on the machine.

### The mailbox

```
<root>/
  <repo>/                the main clone
  <repo>.<task>/         the worktree of a task with --branch
  delegate/<task>/       the mailbox
    brief.md             and everything else in the --brief folder
    review-<n>.md        each followup
    REPORT.md            written by the worker, when its brief asks for one
    .task.json           {"repo","clone","branch","base","kind","model","effort","cwd","trail"}
    .cleaned             left by clean or prune, which frees the task's name
  delegate/<task>.<time>/  a cleaned mailbox, moved here when its name was used again
```

`refs/delegate/<task>` in the clone marks the commit a task's branch started from. In
`.task.json`, `repo` is the folder on your computer, and `base` that commit; `trail` is the
trail the [worker step](#workers) goes on, which says
[whose task it is](#reading-and-answering). The keys a task has no use for are empty.

### Starting

`<task>` matches `[a-z][a-z0-9_-]{0,31}`. cairn refuses one the trail already has a worker
for, ticked or not, or the machine already has a mailbox or a Rex session for: Rex would let
a second session take the name, and `cairn wait` couldn't tell them apart. A mailbox that
[`clean`](#cleaning) or [`prune`](#pruning) is done with doesn't count.

| Option | Meaning |
| --- | --- |
| `--brief` | a folder holding `brief.md`; all its files are copied to the mailbox, and it may hold no links |
| `--machine` | a machine's name, or `auto`, the default |
| `--kind` | the agent; `claude` inside Claude Code (`$CLAUDECODE`), else required. A Codex (`$CODEX_THREAD_ID`) has to pass it, even one launched from Claude Code |
| `--repo` | a repo on your computer; the worker starts in the machine's clone of it |
| `--clone` | where that clone is, an absolute path or `~/…` (quote the `~`); else `<root>/<name of origin>` |
| `--branch` | a new branch for the task, in a worktree of the clone |
| `--base` | the commit it starts at, `HEAD` of `--repo` if left out |

Without `--repo` the worker starts in its mailbox. The base commit needn't be on `origin`:
the clone takes it from its own fetch when it can, else cairn pushes it there over ssh.

`auto` takes, of the running machines whose Rex answers and whose load is known, the one
with the fewest busy agents, then the lowest load per CPU, then the most free memory. When
that machine's cairn speaks another protocol, it takes the next.

The step `worker <machine>/<task>` goes on the session's trail. A session without one gets
the trail named after the task, as [`cairn use`](#sessions) would attach it. cairn then
waits up to 30 seconds for the agent to report `working`, `blocked`, `done` or `error` as
Rex program status, and prints:

```json
{"machine":"devbox","cwd":"/home/me/code/api.checkout-ios","trail":"checkout-v2","status":"working"}
```

A worker that stays silent, as one held at a trust prompt, or that exits, is an error; it is
on the trail by then, and `cairn worker read` shows why. A start that fails earlier adds
nothing to the trail. If git makes the worktree and still fails, as when a `post-checkout`
hook can't run, or Rex can't start the session, the mailbox, and the worktree and branch of
a `--branch` task, are left on the machine, and the error says to run
[`cairn worker clean`](#cleaning) with `--machine`, which removes the worktree and branch so
the same start can run again. A session that is there although Rex reported an error counts
as started.

### Reading and answering

These, `collect` and `clean` find the task's machine on its worker step of the session's
own trail, an unticked one first; `--machine` names it instead.

A task's name is free again once [`clean`](#cleaning) or [`prune`](#pruning) is done with
it, so another trail's task may hold it by then. Before they change anything, `followup`,
`reply`, `collect` and `clean` compare the `trail` in the task's `.task.json` with the
session's trail, or with the task's name for a session without one. When they differ,
nothing is sent, copied, fetched, noted, ticked or removed, with or without `--machine`:

```
checkout-ios on devbox belongs to trail checkout-v3: `cairn use checkout-v3` only to take that trail's work over
```

Taking the work over with `cairn use` needs an agent session or a pane, so from a shell
outside both, these four take only a task whose `trail` is its own name.

A `.task.json` that can't be read, or whose `trail` is no trail name, stops them too. One
with no `trail`, as of a task started while cairn on either end was older, is not checked.
The comparison goes by name alone: a task started by a session without a trail passes for
any such session, and two computers can each have a trail of the same name. `read` and
`open` only look, so they don't compare.

- `read` prints the last 120 lines of the worker's screen, also of one that has exited.
- `open` switches the Rex app on this machine to the worker's session, as the
  [panel](#panel)'s number keys do. The app must have the worker's machine among its Remote
  Hosts. An app elsewhere, as on a phone, stays where it is; if another there has the same
  label, nothing switches.
- `followup` copies a file named `review-<n>.md` into the mailbox and submits `Read <path>
  and address it. Update REPORT.md, then signal again.`
- `reply` submits your text, and notes `<task> answered: <its first line>`, up to 200
  characters, on the session's trail.

`followup` and `reply` first clear the worker's last signal, so the next one is this
round's. They wait up to 30 seconds for the agent's next report, and print its state, as
`{"status":"working"}`. A worker that has exited is an error to these two, and one whose
session is gone to all three: `no worker <task> on <machine>`.

A worker is held at a prompt of its own, such as a permission or login prompt, while any
report on its agent's terminal is `blocked`, however old. Its signal, cairn's own reports and
those of programs that have ended don't count. The text would answer the prompt, so
`followup` and `reply` refuse a held worker and type nothing into it: look with `read`, or
show it to the user with `open`. A worker that asked with
[`cairn worker signal blocked`](#signalling) and ended its turn is not held, and takes a
`reply`.

### Collecting

`collect` copies `REPORT.md` and `.task.json` from the mailbox into `<local-dir>`, which it
makes, over whatever has those names there. For a task with a branch it then fetches the
branch from the machine's clone into `refs/remotes/<machine>/<branch>` of the recorded
`repo`, without tags, and prints the commits and the diffstat since the task's base:

```
branch: refs/remotes/devbox/checkout-ios (base 5d0c1e6a9b2f47d38c1a0e5b7f9d2c4a6e8b1f03)
3f2a1c9 fix(checkout): keep the cart on retry
 ios/Checkout.swift | 12 ++++++++----
 1 file changed, 8 insertions(+), 4 deletions(-)
report: ./checkout-ios/REPORT.md
```

For [another trail's task](#reading-and-answering) it writes and fetches nothing.

A task without a branch prints only the `report:` line. A mailbox with no `REPORT.md` is an
error naming it, as is a `repo` that isn't on this computer. The worker can write its
record, so a record whose branch or base is no such thing to git is an error too.

### Cleaning

`clean` retires a worker, printing a line for each part, done or with nothing to do:

```
ticked devbox/checkout-ios on checkout-v2
ended Rex session session:01a2… on devbox
removed the worktree /home/me/code/api.checkout-ios
deleted the branch checkout-ios
removed refs/delegate/checkout-ios
kept the mailbox /home/me/code/delegate/checkout-ios
cleaned checkout-ios
```

1. It ticks the task's worker step on the session's trail, before ending the worker, so a
   running `cairn wait` doesn't report it `gone`. A task with no unticked step there, as
   after a start that failed, leaves the trail as it is.
2. It ends the Rex sessions on the machine labelled `<task>` that have a `delegate`
   window, as the ones `start` makes do, if the machine has a task of that name not yet
   cleaned. A session of that name without the window is your own, and stays.
3. It removes the worktree `<clone>.<task>` and `refs/delegate/<task>`. Some worktrees
   stop it with an error, after the worker has ended: one with changes or untracked files,
   one on no branch with commits no ref has, and one with submodules checked out, which git
   won't remove. Sort it out on the machine and run it again.
4. It deletes the branch when its tip is still the task's base, so nothing was committed
   on it. It also deletes one when `gh`, run in the clone, finds a merged PR for it whose
   head is in the clone's own repo, the branch's last commit isn't newer than the merge,
   and the commit was pushed: it is that PR's head, or a remote-tracking branch has it.
   Otherwise it says why the branch stays: no merged PR, commits since, commits never
   pushed or `gh` failing. A worktree on another branch than the task's record names keeps
   its branch whatever is on it.

It keeps the main clone and the mailbox, report and all. The task's name is free again, and
the next task to take it moves the old mailbox to `delegate/<task>.<time>`. A trail still
takes a name once: start it again from a session on another trail. Run `clean` again after
sorting out what stopped it. A branch it kept stays, as only the worktree tied it to the
task.

`clean` [refuses another trail's task](#reading-and-answering); tick your own step with
`cairn done <machine>/<task>`.

### Signalling

A worker reports its outcome from any shell it runs:

```sh
cairn worker signal done "https://github.com/acme/api/pull/121 @ 3f2a1c9: checks pass"
cairn worker signal partial "the Android half still fails; see REPORT.md"
cairn worker signal blocked "which base branch, main or release-1.4?"
```

It writes a program status record to the terminal of its nearest parent process that has
one, which is the agent's, on Linux and macOS: `ESC ] 7501 ;
state=done:app=delegate:id=task:title=<outcome>:msg=<message> ESC \`, title and message in
base64, and `state=blocked:kind=question` for `blocked`. [`cairn wait`](#waiting-for-workers)
picks it up. It needs no config, prints nothing, and takes no empty message.

## Pruning

`cairn prune [--apply] [--machine <name>]` sweeps what finished tasks left on your
[machines](#machines): worktrees, workers, mailboxes, branches and task bases, whichever
trail or session started them. Without `--apply` it removes nothing. It asks every running
machine at once, or only the one `--machine` names:

```
prune  devbox   worktree  api.checkout-ios  its PR is merged
skip   devbox   worktree  web.fix-login     uncommitted changes
keep   devbox   worker    flag-research     its report is less than a day old
prune  devbox   branch    api:retry-cart    its PR is closed
skip   cloud-b  machine   -                 stopped; wake it with `acme-cloud start b`
2 to prune; run again with --apply
```

The columns are the verdict, the machine, what the thing is, its name and why:

- `prune`: what `--apply` removes, or, with it, has removed.
- `keep`: not finished with.
- `skip`: something cairn won't decide or couldn't do. Look at it.

The last line counts the `prune` lines, as `pruned <n>` after `--apply`. A machine that
isn't running, that ssh or Rex can't reach, or whose cairn speaks another protocol is a
`skip` line, and the others are swept. The command exits 1 only on bad usage, a config it
can't read or a `--machine` nobody lists.

### What is pruned

All of it is under the machine's `root`.

| What | Name | Pruned when |
| --- | --- | --- |
| `worktree` | `<repo>.<task>`, beside the main clone `<repo>` | its PR is merged, as [`clean`](#cleaning) asks of a branch it deletes, and no other is open; it has no changes or untracked files; the task's record names the same branch; and its worker is not busy |
| `worker` | `<task>`, the worker session of a task with a mailbox and no worktree | it is not busy, and either it has a `REPORT.md` and nothing in the mailbox changed for a day, or the task is already cleaned |
| `mailbox` | `<task>`, or `<task>.<time>` of a moved one | nothing in it changed for 14 days, and the task has neither a worktree nor a session |
| `branch` | `<repo>:<branch>`, one no worktree has checked out | no PR from the clone's own repo with that head is open, the newest one is merged or closed, nothing was committed on it since, and its tip was pushed |
| `ref` | `<repo>:refs/delegate/<task>` | the task has neither a worktree nor a mailbox, and the ref is over an hour old |

A worker session is one labelled with a task that has a mailbox, and with a `delegate`
window, as `start` makes it; cairn ends no other. It is busy while any report of the
sessions with that label is `working` or `blocked`, or when Rex can't tell what they are
doing.

Pruning a worktree removes `refs/delegate/<task>` and the branch with it; files git ignores
go with the folder. When the mailbox's record names that clone, the task goes too, as it
does when its worker is pruned: its worker sessions end and its mailbox is marked
`.cleaned`. The mailbox stays, report and all, and the name is free at once, as after
[`clean`](#cleaning).

Never touched: worktrees outside `root` or named otherwise; a worktree on no branch, with
no merged PR, with an open one, or with nothing committed since the task's base; a branch
with no PR, or with an open one; the default branch of `origin` (`main` and `master` when
`origin/HEAD` is unset), in a worktree or not; branches of a clone with no `origin`;
sessions that are not a worker's; and folders under `delegate/` without a `.task.json`,
such as notes several tasks share.

A `skip` line says what stands in the way:

| Reason | Means |
| --- | --- |
| `uncommitted changes`, `the worktree is locked` | the PR is merged, but the worktree holds something |
| `committed to since its PR merged` (or `closed`), `it has commits that were never pushed` | the branch has work GitHub may not |
| `the task's record names <branch>` | the worktree is on another branch than its task's |
| `its worker is working` (`blocked`, `unknown`) | nothing is removed under a worker |
| `gh …`, `git …`, `…/.task.json: …` | the command failed, or the record can't be read |
| `changed since the scan` | it stopped being prunable before `--apply` reached it |
| `ran out of time; …` | a machine gets about four minutes, and cairn did not get to this one |
| `…; left its session: …` | it was removed, or judged finished, but the session is still there; a later run ends it once it is not busy |
| `not confirmed removed; …` | `--apply` lost the machine; the next run shows what is left |

With `--apply`, cairn asks Rex again and the machine judges each thing again right before
removing it, so what changed since the scan stays. Sessions end after that, and only if
they are still not busy. `prune` ticks no trail: [`cairn done`](#trails) a worker step you
are finished with.

## Sessions

A session is keyed by `$CODEX_THREAD_ID`, else `$CLAUDE_CODE_SESSION_ID`, else the pane
it runs in (a human in a plain pane). Codex comes first because a Codex launched from
Claude Code inherits Claude's session id.

cairn knows the panes of these terminals, checked in this order:

| Host | Pane key | Tab | Label |
| --- | --- | --- | --- |
| Herdr.app | `hc-<address>.<core-id>` from `$HC_TERMINAL_ID` and `hc server status --json`'s `core.id`, titles and labels from the `hc` CLI | the app tab in the same `where` label, unless still its number | the app space in `hc get`'s `where` label |
| Rex | `rex-<block id>` from `$REX_BLOCK` | the label of the window holding the block, unless still Rex's `Window <last 8 of its id>` or a worker window's (starting `delegate`) | the Rex session's label |

Titles come from each host's CLI and are blank when it can't answer.

In Ghostty or any other terminal there is no pane: an agent session works as anywhere
else, but a human has no session of their own.

Herdr.app keys name a logical terminal: its permanent address on a permanent core.
Shell recovery keeps its last agent trail. Replacing the core gives it a different key.
Older `hc-<address>.<scope>` keys remain readable when passed explicitly. After an
upgrade, sessions re-register under the new key on their next cairn command or hook;
there is no prefix or timestamp migration. The private `HC_SCOPE` is not read.

A Rex key names one block: a restored or reused pane starts fresh. Run
`cairn use <name>` there to rejoin a trail.

A pane id comes from the environment, which a program can carry out of its pane: a Codex
app-server started in one Rex block keeps that `$REX_BLOCK` for the threads it runs from
any tab, even once the block is gone. So before an agent session points a Rex block at
itself (see [State](#state)), cairn asks `rex block call <block> process` for the
block's foreground program and points it only when that is cairn or its ancestor. Such a
session still keeps its own trail; its tab's panel finds it by folder. Herdr.app
terminals are trusted.

A session that touches a PR already on another trail does not join it. When a session
without a trail opens or pushes its own PR, cairn starts a trail for it, named after the
pane's tab when you named it, else the PR's branch, else the host's label (both above),
else `trail-<key>`, with `-2`, `-3`, … added if that name is taken. A tab holds one piece
of work, while a label such as a Rex session's is shared by every tab in it. A
[worker](#dispatching-workers)'s window is named `delegate` by cairn, not by you, so a
worker's trail is named after its branch. A name from a tab, branch or label is made to
fit rather than refused: other characters become `-`, the ones it can't start with are
dropped, and a name with nothing left is passed over.

## State

All of cairn's state lives in `${CAIRN_HOME:-~/.cairn}`:

```
~/.cairn/
  config.toml                          your machines, which you write (see Machines)
  trails/<name>.md                     the trails
  sessions/<key>.json                  each session's trail, PRs and places
  panes/<pane-key>                     the last agent session that ran cairn in a pane
  hooked/<session>                     empty: this agent session ran cairn's SessionStart hook
  rex-panel                            how Rex's panel was last seen: float or dock
  cache/prs/<owner>/<repo>/<n>.json    PR state from GitHub
  cache/workers/<host>/<name>.json     worker status from Rex
  cache/rex.json                       the Rex server of each machine a pool listed
  cache/reported/<trail>.json          the worker outcomes `cairn wait` has reported
  cache/asks/<trail>.json              whose terminal shows each open question
```

A session's file is

```json
{"trail": "checkout-v2", "prs": ["https://github.com/acme/api/pull/120"],
 "places": [{"dir": "/home/me/api", "repo": "acme/api", "branch": "checkout-v2"}],
 "updated": "2026-11-03T10:00:00+08:00"}
```

with `trail` `null` until the session is on one. `places` are where the session recorded
its PRs from: the git toplevel (a worktree's own), the `owner/repo` of its `origin`
remote, and the branch. Session files are written under a lock and replaced atomically,
so a hook's record and an agent's `cairn use` don't lose each other's change.

A pane's file holds one session id; it is what that pane's panel shows. Pointers
untouched for 30 days are removed whenever another is written, and so are hook markers.
PR state is cached for 60 seconds and [worker](#workers) status for 15, shared by every
cairn process; a running [`cairn wait`](#waiting-for-workers) renews its workers' status
more often. A merged PR and a ticked worker are not asked about again, and a closed PR,
which may be reopened, after an hour; `r` in the panel asks about every PR and worker.

## Folders

The unit of work is a repo, branch and worktree, not a terminal, so a folder finds its
trail whichever host or agent session opens it. The trail of a folder is:

1. a trail with a PR step in the folder's `origin` repo whose head branch is the
   folder's branch (from the PR cache; a PR not fetched yet doesn't match), else
2. the trail of a session that recorded a PR from the same git toplevel and branch,

the most recently changed trail when several match. Outside a git repo, or on a
detached HEAD, a folder has none. Each git call gets two seconds.

Views show, in order, the session's own trail, that of the session the pane last ran,
then the folder's: `cairn` and `cairn show` (the cwd, or `--dir <path>`), the
statusline (its cwd), `cairn watch` (`--dir`, else its cwd, else in Rex the block's; see
[Panel](#panel)) and `cairn panel`, which hands the caller's cwd to the watch it
starts. A trail found by folder says so,
`found by folder: api on checkout-v2 — cairn use checkout-v2 to join`, and `cairn` shows
it even outside any session or pane. The folder never binds a session: `add`, `done`,
`note` and `link` still need the session's own trail, and their error names the
folder's. When a session starts without a trail in a folder that has one, the agent is
told that trail and to `cairn use` it if it is continuing that work.

## Recording

The plugin runs `cairn hook` on two of the agent's hook events. After each Bash command
the agent runs, it records the PR for the session when the command:

- opens a PR (`gh pr create`), taking the last PR URL it printed,
- pushes a branch that has one (`git push`), or
- runs `gh pr checkout|co|comment|review|edit|merge|ready|close|reopen|update-branch`.

The command is parsed as shell, so each command in `cd api && git push; gh pr merge 3`
counts, and `cd`, `git -C <dir>` and `gh -R <repo>` are followed from the session's
directory. A `cd` inside `if`, a loop or a function, or a `pushd`, leaves the directory
unknown, and nothing after it is recorded. Commands hidden in a script or a variable are
not seen; `cairn add` them.

PRs the agent authors (create, push) join the session's trail ahead of its first
unfinished free-text step and behind the PRs already there, so they keep the order they
were opened in; a trail is started if the session has none. The hook keys the session by
the id the agent hands it, and asks GitHub from a detached `cairn __record`, so it returns
at once and never fails the agent's command. That `__record` has left the pane's
process tree, so it leaves the pane's pointer alone; `SessionStart` and the agent's own
cairn commands point the pane.

Each record also stores the place it was recorded from (see [State](#state)): the dir a
push, a `gh pr` command or `gh pr create` ran in.

When a session starts on a trail, as when it resumes, the hook tells the agent the
trail's name, progress and next step; a session without one, in a folder that has one,
hears of that trail instead. Agents without hooks get no automatic recording.

## Panel

`cairn watch <pane>` keeps the trail of the session last run in a pane on screen, and
switches to a new session once it has run cairn there; `<pane>` is a pane key (see
[Sessions](#sessions)), or a Rex block. Without one it watches the pane it runs in. When
the pane's session has no trail, it shows the trail of `--dir`, else of the folder it
runs in, else, in Rex, of the folder of the block's foreground program, asked again on
each refresh. `cairn panel --lua` hands no `--dir`, since an init.lua action runs it in
Rex's own folder.

`cairn panel [pane]` toggles that view for a pane, the current one without a key, in the
way its host suits best; `cairn panel --close` only closes it. Agents run it when you ask
to see the trail, and a host's own keybinding can pass the focused pane's key. The
README's [Panel](../README.md#panel) section shows how to bind it.

| Host | Panel |
| --- | --- |
| Rex | along the right of the window, floating or [docked](#rex-panel), labelled `cairn · <trail> <done>/<total>`; toggling hides and shows the window's panel for the same trail, and replaces one for another trail (`rex do - -b <block>` with a Lua script cairn carries) |
| Herdr.app | a native `cairn` mod in saved Floating/Dock mode; otherwise a terminal named `cairn-<address>` from `hc run` |

Rex starts an action's programs without the terminal's environment, where `rex` itself
can't be found, so its action toggles the layer in the Lua `cairn panel --lua [block]`
prints rather than through `cairn panel`.

In a terminal without a pane API, `cairn panel` says so and exits 0. Each host CLI call
times out after 10 seconds, and a failure is one line on stderr with exit 1.

The TUI panel opens on the cached PR and worker states and asks for the stale ones behind
them, fits itself to its pane as it's resized, and refreshes every 60 seconds, or every 15
while its trail has an unticked worker step. A number key opens its row's PR in the
browser, ticks or unticks its text step, closes its question under `Needs you` as
`cairn ask --done` does, or shows its worker's session in the Rex app as
[`cairn worker open`](#reading-and-answering) does. A worker under `Needs you` shows the
number of its step row, so coming and going there it shifts no other row's. If opening fails, the
last line says why until the next key. `x` and then a number ticks or unticks a worker step,
or a text step; any other key cancels it.

It also reports those workers on its own terminal, since nothing else of cairn's runs when
their 5 minutes pass: one program status record, `blocked` with `app=cairn:id=workers`, of
kind `auth` if any of them is, else `question`, with the first one's message and how many
more there are. It is cleared when none is left and when the panel quits.

It heads the trail with a progress bar, then lists the steps in groups, each in the
trail's order. A group without steps is left out.

| Group | Steps |
| --- | --- |
| `In progress` | open and draft PRs, and unticked worker steps in any state |
| `Next` | every other unfinished step, a PR of unknown state included |
| `✓ <n> done` | finished steps, folded into that line; `d` lists them under it, and folds them again |

`▶` marks the trail's next step, whichever group it is in, and a stacked PR keeps its `└`
when its parent is in another group.

A row keeps its group and its place until `d` folds the finished steps, whatever happens
to its step: one that finishes, a PR that is merged or reopened, a finished step you
untick. So rows don't move between groups under the keys, and a key pressed again unticks
its step. Folding puts every step in the group it belongs to by then, as opening the panel
or switching to another trail does. Only a PR of unknown state moves by itself, once, when
its state first arrives, usually with the first refresh after opening.

The rows are numbered from top to bottom for the number keys, so a row's number is not its
step's. A key acts on the step its row showed, even if others have joined the trail since,
and does nothing if that step is gone.

Under `Notes` is the latest note, in full, with how many older ones there are; `n` shows
all of them, oldest first, and folds them again.

The watched pane and the last refresh sit above the keys at the bottom. In Rex the panel labels its own block
`cairn · <trail> <done>/<total>`, which the pane header shows, and leaves a block the user
labelled alone. A minimized panel keeps refreshing, so it shows the latest state when
restored.

### Rex panel

The panel first opens floating. Rex's own Float Pane (`opt+cmd+enter`, or the pane's
button) docks it among the panes and floats it again, and cairn follows: each toggle or
`--close` notes in `rex-panel` which of the two it found, and the next panel opens that
way.

A floating panel is minimized and restored, so it keeps its place in the list. Rex can't
minimize a docked pane: toggling closes it, and opens it again at the full height of the
window, 28% wide, without taking focus. Rex's Autobalance setting evens out a tab's panes
when one opens, so for a second cairn puts the width back if that happens. When a zoomed
pane covers the docked panel, toggling shows it instead. Toggling from the panel itself
hides it.

In a window's own panes, cairn takes only a terminal it started for the panel, so a pane
of yours named `cairn` is left alone.

### Herdr.app panel

Setup embeds and installs `main.js`, `dock.js`, `mod.json` and `binary.js` into
`<app-home>/mods/cairn/`. The app home is `$HERDR_APP_HOME`, else
`$XDG_CONFIG_HOME/herdr-app`, else `~/.config/herdr-app`. `binary.js` contains this
cairn executable's absolute path. `.cairn-owned.json` records generated file hashes:
setup updates owned files, preserves edits and unknown content with a manual conflict,
and writes nothing on a dry run. Doctor reads these files without changing them.
Move conflicting files aside yourself before reinstalling; keep your edits in a separate
mod if you want to maintain a variant.

The mod installs with `place: "none"`. First open defaults to Dock unless Float was
explicitly saved. Float uses a 920 × 420 window with Herdr's frame, border and shadow.
**Dock** switches to a right sidebar that shares space with the terminal; **Float** hides the sidebar and returns to the window.
The sidebar starts at 400 px, has an invisible draggable divider and places PR titles below the
state/CI/ref row. Herdr persists resized dimensions in its native layout state.
Its frame matches the default terminal pane: 10 px corners, a 1 px border that uses
the accent color while focused, and an 8 px gap beside the terminal.

The first Dock in a layout without a Cairn dock creates a personal copy with a block
beside its active-tab content and a Cairn toolbar beside the native tabs block.
The tabs slot becomes a row, retaining its ID, geometry, paint and window-drag setting;
its original content and props stay in a flexible child beside the fixed-width button.
No tabs fork or extra mod is installed. An older marked dock without a toolbar is
upgraded through a new copy; layouts containing both reuse them.
It checks actual files through `readTextFile`, using an
available `<layout>-cairn` name (then `-2`, `-3`, ...), skipping names with existing
layout files or saved layout state, and creates the complete copy
through `writeTextFile` with `expected: null` for exclusive creation. Only after that
write succeeds does it queue `layout.switch`. A write failure or creation race leaves
the floating view and previous mode intact with a visible error. Layout names must
contain only letters, digits, hyphens and underscores; changing layouts during
preparation cancels the switch. It preserves the original
layout, Spaces, tab bar, status and Files/Changes panels. Later switches reuse the dock
by its `content.mod: "cairn"` and `content.props.cairnMode: "dock"` marker, regardless
of its node ID. Layouts without one unambiguous active-tab block inside a container,
or with duplicate IDs, are refused with a visible error; use Float or another layout.
Adding a toolbar also requires exactly one visible native `content.mod: "tabs"` block.
Custom or ambiguous tab bars are left untouched and offer Float instead.
This customization happens on Dock, not during setup. Setup never edits layouts or keys.
The mod does not write `.state/` files.

The selected mode is saved with Herdr's `shared` API under `cairn.mode`; `cairn.target`
stores the source terminal, source tab metadata, presentation and open version between copies. These runtime choices are
separate from installed assets and do not create setup ownership conflicts.

The Cairn toolbar button, `cairn panel` and the `mod.open:cairn` keybinding toggle the
saved mode. The button remains when the dock is hidden or Float is selected, without
fetching data, polling or taking focus. Its highlight follows visible dock ancestry
and stack selection, or a live floating view. Each toolbar mount requests a fresh
visibility acknowledgement so persisted shared values cannot light it after restart.
In dock mode, a short-lived overlay routes the toggle to the installed sidebar and closes itself,
without taking keyboard focus or querying cairn. `cairn panel --close` closes Cairn's
`mod-cairn` overlay and hides marked Cairn docks in the current layout, idempotently.
It reads the current layout's public JSON for node IDs and sends `layout.hide`; it
never writes layout/state files. It leaves other panels and overlays alone.

```sh
herdr-app do mod.open --name cairn  # toggle the saved mode
cairn panel --close               # close Cairn in both modes
```

Merge `"ctrl-shift-t":"mod.open:cairn"` into a suitable `keys.json` section, such as
`global`, keeping other bindings. The × button closes the current presentation.
Escape or `q` closes and `r` refreshes only while Cairn has keyboard focus. Sidebar
mounts keep terminal focus; click the panel to focus it. PR links are clickable;
editing and ticking steps stay in the CLI.

Without mod files or a reachable app, `cairn panel` falls back to the `hc` TUI panel.
A failed native command or unreadable/malformed layout during close is reported as an
error. In the native panel, `cairn panel [key]` uses the app's selected terminal at
opening, even with an explicit key. The key still selects the host/fallback; the native
mod does not bind or mutate that target's session.

A fresh open captures the selected terminal (including a `terminal.show` replacement),
just as Rex Watch fixes its pane key. Changing focus or tabs does not change this source.
Dock/Float conversions and visible view restoration retain it; closing and reopening
selects the newly focused terminal. Reloading the panel preserves its source.
Hidden docks neither query nor adopt incidental focus.
With no terminal focus on a fresh open, Cairn shows an empty source and asks you to focus
a terminal and reopen. Only an active presentation or mode handoff restores a saved source;
a closed target is not a fallback for an unrelated tab.

The header shows the source pane's tab name, including native unnamed labels such as
`2`, prefixed by the machine for remote targets. Tab moves and renames update live.
A terminal without a known source tab uses `Terminal`; it never borrows the current tab's label. Hover over
it to see the terminal address. A missing source shows an unavailable status, without
adopting another terminal or displaying cached trail data.

Both modes poll every three seconds and resolve the latest agent session through the
same terminal key. Folder fallback uses that terminal's live cwd; an unknown cwd disables
folder fallback instead of reusing an old folder. Each copy runs one request at a time
and discards replies from an older open, folder or unavailable source. All trail, PR
and CI logic remains in `cairn show --pane ... --json`;
cache expiry and background refresh work as usual. A worker step shows its `text`, in the
blocked color while it is blocked. PR links open only validated
GitHub HTTPS URLs. The native panel is read-only; use the CLI to edit trails.

For remote terminals, the mod runs `cairn` through Herdr's `exec` on that machine,
using its local terminal address and core ID. Install current cairn, `hc` and authenticated
`gh` there; the remote `cairn` must be on `PATH`. It reads that machine's cairn state,
never the local machine's. Missing cwd means no folder fallback.

## JSON

`cairn show --json` (or `cairn --json`) prints this session's trail as one JSON object,
for panels and tools. Like the statusline, it answers from the cache at once, refreshes
stale PRs and workers in the background, and run without the agent's session id, follows
the pane to the session last run there, then the folder.

```json
{
  "trail": {
    "name": "checkout-v2",
    "done": 1,
    "total": 4,
    "needs_you": [
      {"kind": "question", "text": "may I merge acme/api#121?",
       "since": "2026-11-03T10:00:00+08:00"},
      {"kind": "worker", "text": "which base branch?", "since": "2026-11-03T10:00:00.5Z",
       "host": "devbox", "name": "checkout-ios"}
    ],
    "steps": [
      {"n": 1, "kind": "pr", "done": true, "ref": "acme/api#120",
       "url": "https://github.com/acme/api/pull/120", "title": "Add the checkout API",
       "state": "merged", "ci": "pass"},
      {"n": 2, "kind": "pr", "done": false, "ref": "acme/api#121",
       "url": "https://github.com/acme/api/pull/121", "title": "Retry failed checkouts",
       "state": "open", "ci": "pending", "stacked_on": "acme/api#120"},
      {"n": 3, "kind": "worker", "text": "devbox/checkout-ios  blocked: which base branch?",
       "done": false, "state": "blocked", "host": "devbox", "name": "checkout-ios",
       "message": "which base branch?", "since": "2026-11-03T10:00:00.5Z"},
      {"n": 4, "kind": "text", "text": "release api 1.4", "done": false}
    ],
    "notes": ["2026-11-02 #120 waiting on review"]
  },
  "via": "session",
  "prs": [
    {"ref": "acme/docs#7", "url": "https://github.com/acme/docs/pull/7",
     "title": "Document the checkout flow", "state": "draft", "ci": "fail"}
  ]
}
```

- `trail` is `null` for a session without one. `done` counts finished steps; `n` is the
  row number `cairn done`, `untick` and `link` take.
- `needs_you` is [what waits on the user](#what-needs-you), `[]` when nothing does. `kind`
  is `question` or `worker`, and only a worker has `host` and `name`; a field without a
  value is left out.
- `via` is how the trail was found: `session` (its own), `pane` (the session the pane
  last ran) or `dir` (the folder, `--dir` or the cwd; see [Folders](#folders)). It is
  left out when `trail` is `null`.
- A step's `kind` is `pr`, `worker` or `text`. A text step has `text`; a PR step has `ref`
  (`owner/repo#n`), `url`, `title`, `state` and `ci`, and `stacked_on`, the `ref` of the
  step whose head is its base, when it is stacked.
- A PR's `state` is `open`, `draft`, `merged`, `closed`, or `unknown` before GitHub has
  answered, when `title` is left out; `ci` is `none`, `pending`, `pass` or `fail`.
- A [worker](#workers) step has `host`, `name` and `state` (`blocked`, `error`,
  `working`, `done`, `idle`, `exited`, `gone` or `unknown`); `message`, left out when
  empty; and `since`, when the report behind `state` arrived, left out when unknown. Its
  `text` is the line views show for it, and its `done` says only whether it is ticked. A
  ticked one whose answer isn't final has no `state`, `message` or `since`.
- `prs` are the PRs the session touched that aren't on its trail, each like a PR step's
  PR, and `[]` when there are none.

`cairn show --pane <key> [--json] [--dir <path>]` reads that pane instead of the
caller's agent or pane. It never registers a pane pointer or binds a session. Full
stored keys and Rex `block:` keys work; `hc-t1` resolves a live terminal's permanent
core ID by asking the local `hc` CLI, without using the caller's HC environment.
Run this shorthand on the terminal's own machine. Missing or invalid `--pane` values
fail. No data succeeds with `{"trail":null,"prs":[]}`. Only an explicit `--dir` enables
folder fallback here: the mod's cwd must not become the target's folder.

Fields may be added; existing ones keep their meaning.

## Statusline

`cairn statusline` prints the session's trail, its progress and next step (or, without a
trail, the open PRs the session touched), with `⚠ <n>` after the progress while `n` things
[need you](#what-needs-you); a [worker](#workers) as the next step comes with
its status. It answers from the cache at once and refreshes stale PRs and workers in the
background, one refresh per session at a time. Run without the agent's
session id, it follows the pane to the session last run there, as the panel does; without
a trail either way, it shows the trail of its cwd's folder.
