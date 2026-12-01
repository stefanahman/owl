# owl — a Claude Code plugin

Four skills. `/owl:project <name>` holds the conversation above the
issues: it reads a Linear project and its milestones — where the specs
live — works out what is in flight, what is blocked and on what, and
what can start now, then dispatches that work into issue workspaces
with `owl issue start`. It writes no feature code itself, and says why:
its worktree is detached at the default branch, so a commit there
belongs to no branch, and the review, the pull request and the ticket
only line up in the issue's own workspace.

`/owl:dependabot <number>` takes a Dependabot pull
request to mergeable: it reads the bump and what changed upstream
between the two versions, checks that against how the repository uses
the package, verifies with the project's own checks, fixes what the
bump broke in small commits on the bot's branch, and drafts the review
as a file you approve. It knows the repository's own policy — the
`ignore` reasons in `dependabot.yml`, an auto-merge workflow where an
approval is a merge — and what its commits do to a Dependabot PR: no
more rebasing, no auto-merge, never `@dependabot recreate`. A major
that needs a migration stops with the plan; the `ignore` command is
named for you to post, never posted for you.

`/owl:feature <key>` implements a Linear issue in the
worktree `owl issue open` starts you in: it reads the ticket and its
documents, agrees the approach with you (and stops when the shape is
yours to decide), builds in small conventional commits, verifies with
the project's own checks, then writes the pull request as a file you
approve — pushing and opening the PR are never pre-approved, and
`Closes <key>` in the body hands the ticket back to Linear. When owl's
picker chose the repository for an issue with no Repo label, owl passes
that label as a second argument, `/owl:feature <key> <label>`, and the
skill sets it on the issue: owl itself only reads Linear.

`/owl:review <number>` reviews a pull request the way a careful senior
engineer would and never posts without you:

1. **Context** — `gh pr view` metadata (draft? auto-merge armed? prior
   reviews? size? external contributor?), CI status, the linked issues.
2. **Careful reading** — the diff plus the whole files around it and
   their callers; every finding needs a concrete failure scenario and
   survives an attempt to refute it. Vague suspicions are dropped.
3. **A design brief, when the shape changes** — endpoints or contracts,
   data models, services or package edges: a map drawn from the code
   (before → after, compatibility, reversibility, companions, numbered
   questions), in plain words a newcomer can follow, every
   claim with its file beside it, unknowns marked, no verdict.
   The skill stops here so you can judge the approach: the shape is
   yours, not the agent's.
4. **Local verification** — build, lint and tests in a worktree for the
   PR (the one `owl pr open` puts you in, or one the skill creates).
5. **A draft file, verified cold** — every finding re-checked at its
   file and line (by a fresh subagent where the harness has them) and
   dropped unless confirmed, then the exact body and inline comments
   written to a file you can edit. The skill stops here, every time.
6. **One atomic post** — after your explicit go, `gh api` posts verdict
   and comments as a single review and prints the URL.

`/owl:review <tip> stack` reviews a stack's line, the trunk up to that
tip, as one piece: the overview bottom up first, each finding on the
layer whose diff holds it, the checks once at the tip, and a draft per
layer that is posted only when you approve it. Sessions on the same
stack leave each other notes, and none posts on a head that already
has your review without asking.

The skills are the process. Everything specific to a codebase —
tracker, build commands, house rules, review voice — comes from a file
in the repository, read by all three, so the same plugin serves a Go
CLI and a TypeScript monorepo. The feature skill also reads a
`## Conventions` section (commit and branch style, the PR template),
the dependabot skill a `## Dependencies` section (pins and why,
subtrees with a lockfile of their own, the merge policy).

Prefer a skill of your own? owl names these only in its config —
`agent.prompt`, `issue.prompt`, the `d` binding — so `/team:review {pr}`
there replaces one, and this plugin need not be installed at all.

## Install

```
/plugin marketplace add stefanahman/owl
/plugin install owl@owl
```

Requires git and an authenticated `gh`. The skill pre-approves what it
needs to read the PR and check it out — `gh pr view/checks/diff/checkout`,
`gh issue view`, `git worktree add/list/remove`, `git log/show/diff/blame/status`,
`Read`, `Grep`, `Glob`, `WebFetch` — and only for its own turn. Posting the review
(`gh api`) is not pre-approved on purpose: it goes through your
permission prompt every time, a second gate behind approving the
draft. The build and test commands of local verification (the skill's Step 3) run under your normal
permission settings too; the `pnpm-turbo` module keeps to commands a
`Bash(pnpm:*)` rule can safely auto-allow and never uses `pnpm exec`,
`pnpm dlx` or `npx`.

## Configure a repository

Two optional files, same format, read in order:

- `.claude/owl.md` — committed, shared by the team.
- `.claude/owl.local.md` — yours; add `.claude/*.local.md` to
  `.gitignore`. Frontmatter keys override the shared file's, sections
  add to them.

```markdown
---
modules: [linear, pnpm-turbo, mongodb, service-boundaries]
ticket_pattern: 'PROJ-\d+'
brief: page
---

## Verification
Integration tests need `docker compose up -d db` first.

## Design brief
Routes live in `apps/*/src/routes/`, RPC contracts in `packages/contracts/`, collection schemas in `packages/db/src/schemas/`, migrations in `packages/db/migrations/`.

## Extra lenses
- Tenant-scoped collections are keyed on `tenantId`; every query filters by it.
- Soft deletes: filter `deletedAt: null` unless the code says why not.
- RPC contracts (Zod) live in `packages/contracts/`, never in the consuming service.

## Writing style
Prefer `suggestion` blocks over prose for one-line fixes.
```

- `modules` — shipped add-ons to enable (below).
- `ticket_pattern` — how issue ids look in titles, bodies and branches; read by the tracker modules.
- `brief` — `file` (default), `page` or `artifact`: `page` also writes the design brief as an HTML page next to the file, to open in a browser: the questions first, the plain text visible, the file references folded under each claim, and the flow diagram; `artifact` publishes that page too, when the Artifact tool is available — under Claude Code's auto mode the classifier blocks that publish for a private repository unless your `autoMode.environment` names Claude artifacts as a trusted destination.
- `## Verification` — how to build, lint and test this repo (local verification, the skill's Step 3). With a stack module enabled, this adds to it.
- `## Design brief` — where the shape lives in this repository: routes, contracts, schemas, migrations. Tells the brief where to look.
- `## Extra lenses` — what to look for in this codebase, applied alongside the built-in lenses (careful reading, the skill's Step 2). This is also where the modules read their project specifics.
- `## Writing style` — additions to the shipped [writing-style.md](skills/review/writing-style.md).

Without any file the core workflow runs on its own; local verification then detects
the build system and confirms the commands with you before running
them.

## Modules

| Module | Step | What it adds |
|---|---|---|
| `linear` | 1 | Linked Linear issues and documents via the Linear MCP tools |
| `github-issues` | 1 | Linked GitHub issues via `gh issue view` |
| `pnpm-turbo` | 3 | `pnpm install`, scoped `turbo build/lint/test`, and the command constraint that keeps `Bash(pnpm:*)` safe to auto-allow |
| `mongodb` | 2 | Index coverage, tenant scoping, soft deletes, schema migrations, aggregation and write hazards |
| `service-boundaries` | 2 | Services talk only through the messaging layer; contracts and shared packages are public API |

Each module is one markdown file under
[skills/review/modules/](skills/review/modules/); the first line
says which step it plugs into. A project-specific rule that doesn't fit
a module goes in your project file's sections — no fork needed.

## Hacking

```sh
claude --plugin-dir ./owl        # from the owl checkout
claude plugin validate ./owl --strict
```
