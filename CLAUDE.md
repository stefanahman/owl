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
committed in coherent pieces, pushed with CI green, documented, and —
at a milestone — tagged, with a green release run that rewrote the cask
other machines install. Do all of it, in this order, and say which
steps you did and which you left.

A change reaches Stefan's Macs only through what he applies himself:
`eden update packages` upgrades the owl cask, and `eden update claude`
the plugin. On the Omarchy machine no `eden update` part installs owl
yet (eden's `bin/eden-update`, `packages_arch`), so a release does not
reach it: say so in the hand-off. An agent on his machines installs
nothing: a deny rule refuses an agent every `brew` command, every
`claude plugin` command that installs or updates, and `make install`
(eden-gardens `docs/never.md`, line 13). It ends its hand-off with the
`eden update` part the change needs, followed by the checks that need it
(`zsh -lc` below, the cask's `--version`). To try a build before it
ships, run `bin/owl` from `make build`. The rest of the steps are the
agent's.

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

## 3. Push

```sh
git push origin main
```

Nothing is installed at this step. A build reaches Stefan's machine
only as the cask, after the tag (section 5); until then `bin/owl` from
`make build` is how to try it.

CI (`.github/workflows/ci.yml`): `go` (lint, test, and `goreleaser
check`, so a broken release config fails here rather than at the tag),
`macos` (the whole suite on a real tmux), `analysis` (staticcheck),
`vulncheck` (govulncheck on go.mod's toolchain), `plugin` (two `claude plugin validate --strict` runs,
against a pinned `@anthropic-ai/claude-code` that needs bumping as
Claude Code moves). `gh run list --workflow ci --branch main
--limit 1` shows it. The macOS e2e waits thirty seconds for the child
on a cold runner; one failure followed by a pass on the next commit is
the runner, not the code.

On a Mac a login shell runs the cask, while the launchers put
`~/.eden/bin` first on their PATH: a copy left there by an old `make
install` shadows the cask on every hotkey, and `zsh -lc` does not show
it. `eden update packages` warns when it finds one, and `ls -l
~/.eden/bin/owl` shows it. `zsh -lc 'command -v owl; owl --version'`
says what a terminal answers, and it is the check that matters: a build
only you invoke proves nothing about the command Stefan types. The new
surface is checked that way — `zsh -lc 'owl project'`, not `go run .` —
after Stefan's `eden update packages`, so an agent puts that check in
its hand-off and tries its own build with `bin/owl`. Two failures wear
this face: `unknown command <noun>` for a command the cask predates, and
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

A plugin change reaches Stefan's machine from `main`, not from the
tag: the marketplace is this repository. He applies it with `eden
update claude`, which does the two steps it takes — it pulls the
marketplace clone (the catalogue), then updates the installed copy,
which is what a session loads. Only the second makes a new skill
answer; skip it and the skill is on disk, listed by the marketplace,
and still answers `Unknown command`. A running session keeps the
plugin it started with until it restarts, so the hand-off says to
restart.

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
CI green at HEAD. A cloud thread pushes no tag: it hands Stefan the
`owl_release` function further down instead.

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
conclusion. The agent waits for the run in the background, so the
next step is not blocked:

```sh
gh run list --workflow release --branch v0.10.1 --json databaseId,status,conclusion   # until completed success
gh run view <databaseId> --log | grep 'pushing.*homebrew-tap'   # the cask pushed to the tap
```

The work ends there: the tag is pushed, the release run is green, and
its log shows the push to the tap, which the green run says succeeded.
The hand-off gives Stefan his part, which upgrades the cask from the
tap, and the checks after it: the cask's version, which other machines
get; what his terminal answers; and no copy in `~/.eden/bin`, so the
hotkeys run the cask too. A block he pastes has no `#` comments: his
interactive zsh does not set `interactive_comments`, so it passes them
on as arguments.

```sh
eden update packages
/opt/homebrew/bin/owl --version
zsh -lc 'command -v owl; owl --version'
ls -l ~/.eden/bin/owl
```

A cloud thread does not push the tag. Once its pull request has
landed, it hands Stefan the whole release as one block he can paste
into any Mac terminal, from any folder. The block defines a function
and runs it. It tags `origin/main` of the owl checkout, after checking
that the landed commit is in it, and leaves his working tree alone;
once the tag is on GitHub, it works from the tag's commit. It
waits for CI at that commit and for the release run, reads the run's
log for the push to the tap, installs, and compares the version. At the
first failure it stops with a line that says why and what to do, and
pasted again it picks up where it stopped. The thread fills in the
version, the merge commit pr-land printed and the batch, in single
quotes with no apostrophe inside (zsh expands `!` in double quotes, and
an apostrophe ends single ones), and chains the `zsh -lc`
checks of the change's own surface after the call with `&&`, so they
run only after a release that worked.

```sh
owl_release() {
  local o=~/Development/owl r=stefanahman/owl v=$1 sha ci id t i
  case $v in v[0-9]*) ;; *) echo "stopped: the version starts with v, like v0.10.1"; return 1;; esac
  git -C $o fetch -q origin main || { echo "stopped: cannot fetch owl's main into $o"; return 1; }
  t=$(git -C $o ls-remote origin "refs/tags/$v^{}" | cut -f1)
  if [ -n "$t" ]; then sha=$t; else sha=$(git -C $o rev-parse origin/main); fi
  git -C $o merge-base --is-ancestor $2 $sha || { echo "stopped: $2 is not in $sha; land it first"; return 1; }
  ci=$(gh -R $r run list --workflow ci --commit $sha --limit 1 --json databaseId -q '.[0].databaseId')
  [ -n "$ci" ] || { echo "stopped: no CI run for $sha yet, or gh failed above; paste again in a minute"; return 1; }
  echo "waiting for CI at $sha"
  gh -R $r run watch --exit-status $ci >/dev/null || { echo "stopped: CI is red at $sha, or gh failed above"; return 1; }
  if [ -z "$t" ]; then
    git -C $o rev-parse -q --verify refs/tags/$v >/dev/null || git -C $o tag -a $v -m "owl ${v#v}: $3" $sha || { echo "stopped: tag $v not made"; return 1; }
    [ "$(git -C $o rev-parse "$v^{}")" = $sha ] || { echo "stopped: local tag $v is not at $sha; git -C $o tag -d $v, then paste again"; return 1; }
    git -C $o push -q origin $v || { echo "stopped: tag $v not pushed"; return 1; }
  fi
  echo "waiting for the release run of $v"
  for i in {1..60}; do
    id=$(gh -R $r run list --workflow release --branch $v --limit 1 --json databaseId -q '.[0].databaseId')
    [ -n "$id" ] && break; sleep 5
  done
  [ -n "$id" ] || { echo "stopped: no release run for $v after 5 minutes; look at github.com/$r/actions, then paste again"; return 1; }
  gh -R $r run watch --exit-status $id >/dev/null || { echo "stopped: release run $id failed, or gh failed above; if it is red: gh -R $r run rerun $id --failed, then paste again"; return 1; }
  echo "reading run $id's log for the cask's push"
  for i in 1 2 3 4 5 6; do
    gh -R $r run view $id --log 2>/dev/null | grep -q 'pushing.*homebrew-tap' && break
    [ $i = 6 ] && i= || sleep 10
  done
  [ -n "$i" ] || { echo "stopped: run $id did not push the cask; renew HOMEBREW_TAP_GITHUB_TOKEN and ask a thread to push the cask for $v"; return 1; }
  eden update packages || { echo "stopped: eden update packages failed; paste again"; return 1; }
  [ "$(/opt/homebrew/bin/owl --version)" = "owl ${v#v}" ] || { echo "stopped: the cask is not ${v#v} yet; paste again"; return 1; }
  zsh -lc 'command -v owl; owl --version'
  ! ls ~/.eden/bin/owl 2>/dev/null || { echo "stopped: a copy in ~/.eden/bin shadows the cask; remove it"; return 1; }
  echo "owl ${v#v} is released and installed"
}
owl_release v0.10.1 <merge commit> '<the batch, one line>'
```

Patch for fixes and additions, minor for a new command or config key
(a removed key gets a migration error naming the new place — see
parseConfig), major not yet.

A Go security release is a release here too. The `toolchain` line in
go.mod is the Go every build uses — CI, the release, `make build` —
and govulncheck reads it, so CI goes red (weekly, if nobody pushes)
when that Go has a fix owl needs. `go get toolchain@patch`, one commit
`build: go1.X.Y — <the fix>`, and ship. Dependabot does not bump that
line.

A change in mux comes first: tag mux, then here `GOPROXY=direct go get
github.com/stefanahman/mux@vX.Y.Z && go mod tidy`, one commit `build:
mux vX.Y.Z — <why>`, and ship owl.

## Gotchas that cost a day

- A `make install` copy in `~/.eden/bin` came first on the launchers'
  PATH and went stale at the next tag, so the hotkeys ran an old owl
  while the terminal ran the cask. No copy goes there now (section 3).
- A hand-off block that named no checkout, pasted on steflix, tagged
  steflix-stacks; one that said "once the release run is green" in a
  comment ran `eden update packages` before the cask existed. A
  release handed to Stefan is the function in section 5.
- A `go test … | tail -1` printed FAIL and the commit went through:
  the pipeline's status is tail's.
- A tag made while a rebase was stopped pointed at the wrong commit;
  the release had to be cancelled, the tag moved, the run repeated.
- `owl project` answered `unknown command` in Stefan's terminal while
  the checkout build had it and CI was green: committed and pushed is
  not shipped (section 5).
- A Linear filter the fake server accepted happily; only the live API
  could say whether `completedAt: { gte: … }` is a field it takes.
- A prompt typed into a Claude waiting at a dialog answers the dialog.
  That is why `f` is refused while the state is blocked, and why the
  state comes from Claude Code's hooks (claude-status), never from a
  multiplexer's guess — cmux counts the idle reminder as waiting.
