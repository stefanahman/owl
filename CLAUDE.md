# owl — agent notes

owl is the launcher for review, feature and project work — three
lists, `owl pr`, `owl issue` and `owl project` (README.md, docs/). It
ships together with four sibling repos, each with a CLAUDE.md like this
one: [mux](https://github.com/stefanahman/mux), the multiplexer drivers
owl imports; [spaces](https://github.com/stefanahman/spaces), the
desktop spaces and hotkeys owl's popup lives in;
[claude-status](https://github.com/stefanahman/claude-status), the
Claude Code hooks that write the agent's state owl reads back;
[mcp-defer](https://github.com/stefanahman/mcp-defer).

A change is not done when the code compiles. It is done when it is
committed in coherent pieces, pushed with CI green, installed where the
shell finds it, documented, and — at a milestone — tagged so the cask
other machines install catches up. Do all of it, in this order, and
say which steps you did and which you left.

Some steps change Stefan's machine, not this repo: `make install`,
every `brew` command, and every `claude plugin` command that installs
or updates. An agent on his machines does not run them, and a deny rule
refuses them (eden-gardens `docs/never.md`, line 13). It stops before
each one and ends its hand-off with the exact commands for Stefan to
run, followed by the checks that need them (`zsh -lc` below, the
cask's `--version`). The rest of the steps are the agent's.

## 1. Build and test

```sh
make test      # go test . and the e2e suite (needs tmux; all hermetic)
make lint      # gofmt, go vet
make build     # bin/owl — the plugin directory at the root is also called owl,
               # so `go build -o owl` would land on it
GOTOOLCHAIN=go1.27.1 go run honnef.co/go/tools/cmd/staticcheck@2026.2.1 ./...   # CI's analysis job; 2026.2.1 cannot read go1.27.2
OWL_SMOKE=1 go test -run TestFetchSmoke .   # the fourth mode: your real gh, from a checkout
```

Check exit codes, not output: `go test ./... | tail` hides a failure
behind tail's exit 0. A new or changed Linear query is verified against
the live API before it ships: the fake server in linear_test.go proves
the client, never that Linear accepts the filter — send the query's
exact shape with `curl` and the cached token, or run the built binary
against the real workspace. After a deliberate UI change, `make
update-snapshots` and look at the PNGs in e2e/testdata — `.gitattributes`
keeps those bytes from being normalised, so a snapshot diff is real.
Behaviour comes with a test; the three hermetic layers are in
CONTRIBUTING.md, and the smoke run above is the fourth.

## 2. Commit

Conventional commits, lower-case subject, a body that says why in the
README's voice — `feat(issue): a row shows every open PR whose branch
carries its key`. Most commits carry no scope; when one helps, the nouns are the three
lists — `pr`, `issue`, `project` — plus `linear`, `plugin`, `config`
and `e2e`. The history's `pr-review` is the old pr-owl name and is not
worth continuing. Smallest coherent commits, dependencies
before consumers, refactor before feature; every commit compiles with
its tests — `git rebase --exec 'go vet ./...' <base>` proves it, run on
a clean tree and finished before anything else: `git tag` marks HEAD,
and a stopped rebase leaves HEAD on the wrong commit. No Co-Authored-By
trailers.

## 3. Push, and install the checkout build

```sh
git push origin main
make install BIN=~/.eden/bin     # Stefan's: the checkout build, versioned by git describe
```

That install runs twice: once here, and **again after the tag is
pushed** (section 5). The version is stamped from `git describe`, so a
copy built before the tag reports `v0.9.0-2-g<sha>` while the cask
reports `0.10.0` — and since the launchers pin `~/.eden/bin` first,
that stale copy is what every hotkey runs.

CI (`.github/workflows/ci.yml`): `go` (lint, test, and `goreleaser
check`, so a broken release config fails here rather than at the tag),
`macos` (the whole suite on a real tmux), `analysis` (staticcheck),
`vulncheck` (govulncheck on go.mod's toolchain), `plugin` (two `claude plugin validate --strict` runs,
against a pinned `@anthropic-ai/claude-code` that needs bumping as
Claude Code moves). `gh run list --workflow ci --branch main
--limit 1` shows it. The macOS e2e waits thirty seconds for the child
on a cold runner; one failure followed by a pass on the next commit is
the runner, not the code.

On Stefan's machine a login shell puts `/opt/homebrew/bin` before
`~/.eden/bin`, so `owl` in a terminal is the cask until the next
release, while hotkeys and spaces prefer the checkout. `zsh -lc
'command -v owl; owl --version'` says which answers, and it is the
check that matters: a build only you invoke proves nothing about the
command Stefan types. The new surface is checked that way — `zsh -lc
'owl project'`, not `go run .` — after Stefan's install, so an agent
puts that check in its hand-off and tries its own build with
`bin/owl` from `make build`. Two failures wear this
face: `unknown command <noun>` for a command the cask predates, and
`field X not found in type main.Config` for a config key it predates.

## 4. Document

README.md is the front page, short; docs/ holds the reference, one
file per list (reviews.md, features.md, projects.md) plus
getting-started.md (herdr and cmux, install to first review), keys.md,
commands.md, configuration.md, how-it-works.md and multiplexers.md —
facts as tables, one voice. docs/design/ holds the design notes
(projects.md, written
before the project layer and now part built: the list, the workspace
and the named conversation shipped, the fork-and-join model and the
shared-branch mode did not, and its Open section is where the next
session starts; stacks.md, the stack review, built as written);
owl/README.md is the plugin. The config
template lives in config.go (`owl config init`) and, abridged, in
docs/configuration.md: keys and defaults in step
(TestTemplateMatchesDefaults checks the code side). A new or changed
skill bumps one version in three places: `owl/.claude-plugin/plugin.json`,
and both `metadata.version` and the `plugins[0]` entry in
`.claude-plugin/marketplace.json`. `claude plugin validate .` and
`claude plugin validate ./owl --strict` check the shape but not that the
versions agree; `claude plugin tag --dry-run ./owl` does, and exits 1
when they disagree. CI runs all three.

Getting a plugin change onto this machine takes two commands and a
restart, and each does a different thing. Both are Stefan's to run:

```sh
claude plugin marketplace update owl   # the catalogue: pulls the marketplace clone
claude plugin update owl@owl           # the installed copy, which is what a session loads
```

Neither alone is enough, and a running session keeps the plugin it
started with — `claude plugin update` says so. Skip the second and a
new skill is on disk, listed by the marketplace, and still answers
`Unknown command`.

Two consumers live outside this repo. A new list wants a workspace of
its own in Stefan's spaces config, beside prs and issues, and the names
`reviews`, `features` and `projects` are shared by owl's config
defaults, that spaces config and tmux.conf's status-bar aggregate —
rename one and you rename all three. Neither is yours to edit from
here: say so in the handoff.

## 5. Ship at a milestone

One case is not a judgment call: **a new or changed command surface
ships as soon as it works.** Until the cask has it, `owl <new thing>`
in Stefan's terminal answers `unknown command`, and anything wired to
it — a spaces workspace, a hotkey — is broken. Everything else batches:
tag when a feature is complete, at the end of a chunk of work, or when
asked. Before tagging: tree clean, no rebase in progress, HEAD pushed,
CI green at HEAD.

```sh
git tag -a v0.10.1 -m "owl 0.10.1: <the batch, one line>"
git push origin v0.10.1
```

The tag runs `release.yml`: goreleaser builds macOS and Linux binaries,
publishes the GitHub release and rewrites the cask in
stefanahman/homebrew-tap. That last step needs the repository secret
`HOMEBREW_TAP_GITHUB_TOKEN`, a fine-grained token with contents:write
on the tap; when it is missing or expired the release itself succeeds
and the cask silently stays behind, so read the run's log, not just its
conclusion. Then, in the background so the next step is not blocked
(the agent runs the first line; the rest are Stefan's, the
`--version` check after his upgrade):

```sh
gh run list --workflow release --branch v0.10.1 --json status,conclusion   # until completed success
brew update && brew upgrade --cask owl
/opt/homebrew/bin/owl --version           # the cask is what other machines get
make install BIN=~/.eden/bin              # and the copy the hotkeys run, now stamped with the tag
```

Patch for fixes and additions, minor for a new command or config key
(a removed key gets a migration error naming the new place — see
parseConfig), major not yet.

A Go security release is a release here too. The `toolchain` line in
go.mod is the Go every build uses — CI, the release, `make install` —
and govulncheck reads it, so CI goes red (weekly, if nobody pushes)
when that Go has a fix owl needs. `go get toolchain@patch`, one commit
`build: go1.X.Y — <the fix>`, and ship. Dependabot does not bump that
line.

A change in mux comes first: tag mux, then here `GOPROXY=direct go get
github.com/stefanahman/mux@vX.Y.Z && go mod tidy`, one commit `build:
mux vX.Y.Z — <why>`, and ship owl.

## Gotchas that cost a day

- The cask shadows the checkout in login shells, and the checkout
  copy goes stale the moment you tag, until Stefan reinstalls (sections
  3 and 5).
- A `go test … | tail -1` printed FAIL and the commit went through:
  the pipeline's status is tail's.
- A tag made while a rebase was stopped pointed at the wrong commit;
  the release had to be cancelled, the tag moved, the run repeated.
- `owl project` answered `unknown command` in Stefan's terminal while
  the checkout build had it and CI was green: committed and pushed is
  not shipped (sections 3 and 5).
- A Linear filter the fake server accepted happily; only the live API
  could say whether `completedAt: { gte: … }` is a field it takes.
- A prompt typed into a Claude waiting at a dialog answers the dialog.
  That is why `f` is refused while the state is blocked, and why the
  state comes from Claude Code's hooks (claude-status), never from a
  multiplexer's guess — cmux counts the idle reminder as waiting.
