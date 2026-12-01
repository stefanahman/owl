// `owl issue open|start <KEY> [--prompt TEXT]` and `owl issue close
// [--force] [<KEY>]`: a feature's workspace — a worktree on the branch
// Linear names for the issue, a window in the features container, the
// agent started on the issue — with the same flow as a review's.
package main

import (
	"fmt"
	"io"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

func runIssueOpen(cfg Config, tracker Tracker, args []string, out io.Writer, arrive bool) error {
	o, err := parseOpenArgs("issue", "issue key", args)
	if err != nil {
		return err
	}
	key, err := parseIssueKey(o.id)
	if err != nil {
		return err
	}
	repo, label, err := issueRepo(cfg, tracker, key, o.repo, out)
	if err != nil {
		return err
	}
	unlock, err := lockWorkspace(repo, key)
	if err != nil {
		return err
	}
	defer unlock()
	name, wt, err := ensureIssueWorktree(cfg, repo, key, o.base, tracker, out)
	if err != nil {
		return err
	}
	ws := workspace{
		label: key,
		name:  name,
		dir:   wt,
		first: issuePrompt(cfg.Issue.Prompt, key, label),
		env:   map[string]string{"OWL_ISSUE": key, "OWL_BRANCH": name},
		cmd:   cfg.Issue.Cmd,
		// Named for the issue as Linear has it, as a project's
		// conversation is: the resume picker, the terminal title, and
		// claude.ai and the Claude app under Remote Control then name the
		// work rather than the machine. Asked of Linear only when the
		// agent starts.
		title: func() string { return sessionName(tracker, key) },
	}
	// The first prompt is typed only into a fresh conversation, and only
	// when the caller brings none of its own: that is when the label
	// reaches the agent. Asked before the open, which may start the
	// conversation that would make the answer no.
	handed := label != "" && o.prompt == "" && strings.Contains(cfg.Issue.Prompt, "{repo_label}") && !hasConversationFor(wt)
	if err := ws.open(cfg, newWindows(cfg, features), repo, o.prompt, arrive, out); err != nil {
		return err
	}
	switch {
	case handed:
		fmt.Fprintf(out, "%s: the agent is handed %s, which the feature skill sets on the issue in Linear\n", key, label)
	case label != "":
		fmt.Fprintf(out, "%s: the agent was not handed %s (it starts on another prompt, or resumes a conversation): label the issue in Linear, or another machine will ask again\n", key, label)
	}
	if cfg.Issue.Claim {
		claim(tracker, key, out)
	}
	return nil
}

// issuePrompt is issue.prompt for one issue: {key}, and {repo_label}
// for the label the picker chose. owl reads Linear and writes no label;
// the agent does, through the feature skill, which takes the label as
// its second argument. With nothing to hand over {repo_label} is
// empty, and the prompt loses the space before it.
func issuePrompt(prompt, key, label string) string {
	return strings.TrimRight(strings.NewReplacer("{key}", key, "{repo_label}", label).Replace(prompt), " ")
}

// issueRepo is the repository an issue's work happens in. A team repos
// names goes to that repository. A team whose workspace has no
// repo_labels goes to the repository owl runs in, as it always has. An
// issue routed by label goes to the first of these that answers:
//
//  1. The mapped repository where a worktree is already checked out
//     for it. A workspace reopens where it is, without asking Linear.
//  2. The repository its label maps to.
//  3. The repository pick maps to, when it has no label.
//
// The label it returns is the one to hand the agent: pick, when pick
// is what placed the work, so the feature skill can set it on the issue
// and every machine opens it in the same place without asking. owl
// itself never writes it.
//
// None of them is the repository owl runs in. The list runs in one
// repository, and an issue routed by label has its work in another.
func issueRepo(cfg Config, tracker Tracker, key, pick string, out io.Writer) (repo, label string, err error) {
	rl, where, ok := cfg.labelRoute(key)
	if !ok {
		if pick != "" {
			return "", "", usageError(fmt.Sprintf("issue open: --repo picks a label, and %s is not routed by one (linear.repo_labels)", key))
		}
		repo, err := cfg.repoFor(key)
		return repo, "", err
	}
	if pick != "" {
		if _, ok := rl.dir(pick); !ok {
			return "", "", usageError(fmt.Sprintf("issue open: --repo %s is not a label %s.repos maps (%s)", pick, where, strings.Join(rl.labels(), ", ")))
		}
	}
	for _, repo := range mappedRepos(rl) {
		if _, _, ok := findIssueWorktree(repo, cfg.WorktreesDir, key); ok {
			// adopt names the label of the repository it moved the work
			// in, and that is the one the worktree is in.
			if picked, err := labelRepo(rl, where, key, pick); pick != "" && err == nil && picked == repo {
				return repo, pick, nil
			}
			return repo, "", nil
		}
	}
	is, err := tracker.Issue(key)
	if err != nil {
		return "", "", err
	}
	if label := is.labelIn(rl.Group); label != "" {
		repo, err := labelRepo(rl, where, key, label)
		if err == nil && pick != "" && !strings.EqualFold(label, pick) {
			// The list read the issue before someone labelled it: the
			// label is the issue's own say, and the newer one.
			fmt.Fprintf(out, "%s carries %s in %s: opening it there, not in %s\n", key, label, rl.Group, pick)
		}
		return repo, "", err
	}
	if pick == "" {
		return "", "", fmt.Errorf("%s has no %s label: pick one with --repo (%s), or from the issue list", key, rl.Group, strings.Join(rl.labels(), ", "))
	}
	repo, err = labelRepo(rl, where, key, pick)
	return repo, pick, err
}

// labelRepo is the repository the label maps to, or why there is none:
// a label the map does not name, or a directory that is no repository.
func labelRepo(rl RepoLabels, where, key, label string) (string, error) {
	dir, ok := rl.dir(label)
	if !ok {
		return "", fmt.Errorf("%s carries %s in %s, a label %s.repos does not map: add it, with the repository it names", key, label, rl.Group, where)
	}
	repo, err := mainRepo(dir)
	if err != nil {
		return "", fmt.Errorf("%s.repos.%s: %s is not a git repository", where, label, dir)
	}
	return repo, nil
}

// knownRepo is the repository an issue's workspace goes in as far as
// the config and the issue's own labels say, asking Linear nothing:
// where the list looks for a conversation a closed workspace left. ok
// is false for an issue its label map cannot place.
func knownRepo(cfg Config, is Issue) (string, bool) {
	rl, _, routed := cfg.labelRoute(is.Key)
	if !routed {
		repo, err := cfg.repoFor(is.Key)
		return repo, err == nil
	}
	dir, ok := rl.dir(is.labelIn(rl.Group))
	if !ok {
		return "", false
	}
	repo, err := mainRepo(dir)
	return repo, err == nil
}

// mappedRepos are the repositories a label map names, each once, in
// label order. A label whose directory is not a repository is left out:
// it is an error for the issue that carries it, not for every other one.
func mappedRepos(rl RepoLabels) []string {
	var repos []string
	for _, label := range rl.labels() {
		if repo, err := mainRepo(rl.Repos[label]); err == nil && !slices.Contains(repos, repo) {
			repos = append(repos, repo)
		}
	}
	return repos
}

// labelOf is the label that maps to the repository, "" when none does.
func labelOf(rl RepoLabels, repo string) string {
	for _, label := range rl.labels() {
		if r, err := mainRepo(rl.Repos[label]); err == nil && r == repo {
			return label
		}
	}
	return ""
}

// sessionName is the title a feature's conversation carries: the key and
// the issue's title. With Linear out of reach it is the key alone, and
// the open goes on — a name is worth a lookup, not a refusal.
func sessionName(tracker Tracker, key string) string {
	if is, err := tracker.Issue(key); err == nil && is.Title != "" {
		return key + " " + is.Title
	}
	return key
}

// claim makes the issue the user's in Linear and says what changed.
// It never fails the open: the workspace is up by now, and a key that
// cannot write is a line to read, not a reason to have opened nothing.
func claim(tracker Tracker, key string, out io.Writer) {
	c, err := tracker.Claim(key)
	if err != nil {
		fmt.Fprintf(out, "%s: not claimed in Linear (issue.claim: false turns this off): %v\n", key, err)
		return
	}
	if s := c.String(); s != "" {
		fmt.Fprintf(out, "%s: %s\n", key, s)
	}
}

// ensureIssueWorktree returns the workspace name and worktree path for
// the issue. It looks for the work that already exists before making
// any of its own, in three steps:
//
//  1. A worktree checked out for the issue — owl's own, else one
//     someone else made in a folder that names the issue, used where
//     it stands. One in a folder that names none is refused, with the
//     adopt that moves it in.
//  2. A branch carrying the key, local or on the remote. The work on an
//     issue rarely lives on the slug Linear names: it is pushed from
//     `eng-4098-cursor-flip-uniform-sets` or `fix/eng-4157-projection`,
//     and creating a fresh branch beside it strands the real one.
//  3. Only when nothing carries the key, the branch Linear names,
//     started from the remote's default branch.
func ensureIssueWorktree(cfg Config, repo, key, base string, tracker Tracker, out io.Writer) (name, wt string, err error) {
	if w, own, ok := findIssueWorktree(repo, cfg.WorktreesDir, key); ok {
		if !own {
			// Found by its branch, in a folder that names no issue: a
			// window named for that folder is one no list finds the issue
			// by, and close leaves what owl did not make. adopt moves it
			// to where open would have put it.
			if !matchesIssue(filepath.Base(w.Path), key) {
				return "", "", fmt.Errorf("%s is checked out in %s, a folder that names no issue: owl issue adopt %s %s moves it into %s", w.Branch, w.Path, key, w.Path, cfg.WorktreesDir)
			}
			fmt.Fprintf(out, "%s is checked out outside %s:\n  %s\nopening it there\n", w.Branch, cfg.WorktreesDir, w.Path)
		}
		// The branch point is behind us — this worktree exists and has
		// commits on it — but the base is still worth recording: a layer
		// is often recognised after the work has started, and the record
		// is what a later session reads before it rebases. Say which
		// half happened, so nobody reads this as the branch being re-cut.
		if base != "" && w.Branch != "" {
			if err := recordBase(repo, w.Branch, base); err != nil {
				return "", "", err
			}
			fmt.Fprintf(out, "%s already exists: recorded %s as its base, but the branch is not re-cut from it\n", w.Branch, base)
		}
		return filepath.Base(w.Path), w.Path, nil
	}
	if _, err := git(repo, "fetch", "--quiet", cfg.Remote); err != nil {
		return "", "", err
	}
	branch, err := issueBranch(repo, cfg.Remote, key, tracker, out)
	if err != nil {
		return "", "", err
	}
	name = worktreeName(branch, key)
	wt = filepath.Join(repo, cfg.WorktreesDir, name)
	if err := excludeFromStatus(repo, cfg.WorktreesDir); err != nil {
		return "", "", err
	}
	// A worktree whose directory is gone — deleted by hand, or a
	// scratchpad the machine cleaned — keeps its registration, and that
	// registration still holds its branch: `worktree add` would refuse
	// the very branch the work is on. Dropping those is what prune is
	// for, and it is a no-op when there are none.
	_, _ = git(repo, "worktree", "prune")
	switch {
	case refExists(repo, "refs/heads/"+branch):
		fmt.Fprintf(out, "checking out %s into %s\n", branch, wt)
		_, err = git(repo, "worktree", "add", wt, branch)
	case refExists(repo, "refs/remotes/"+cfg.Remote+"/"+branch):
		fmt.Fprintf(out, "fetching %s/%s into %s\n", cfg.Remote, branch, wt)
		_, err = git(repo, "worktree", "add", "--track", "-b", branch, wt, cfg.Remote+"/"+branch)
	default:
		from := base
		if from == "" {
			from = defaultBranch(repo, cfg.Remote)
		} else if !refExists(repo, "refs/remotes/"+cfg.Remote+"/"+from) {
			// Named by a project agent stacking this issue on another's
			// work, so the branch below may simply not be pushed yet —
			// which is worth saying, rather than git's complaint about a
			// missing commit-ish.
			return "", "", fmt.Errorf("--base %s: no such branch on %s (is the layer below pushed?)", from, cfg.Remote)
		}
		fmt.Fprintf(out, "creating %s from %s/%s into %s\n", branch, cfg.Remote, from, wt)
		_, err = git(repo, "worktree", "add", "--no-track", "-b", branch, wt, cfg.Remote+"/"+from)
	}
	if err != nil {
		return "", "", err
	}
	if err := recordBase(repo, branch, base); err != nil {
		return "", "", err
	}
	return name, wt, nil
}

// recordBase writes the layer's base into git's own config, under the
// branch it belongs to.
//
// The base has to outlive the sentence that set it. A briefing is one
// prompt in one conversation, and the session that picks the work up
// tomorrow — after a restart, after `close`, after the user comes back
// to it — never read it. That session is exactly the one that must not
// rebase onto the trunk or force-push over the layer below, so what it
// can ask git for is what it has to be:
//
//	git config --get branch.<branch>.owlBase
//
// Empty base, nothing written: an ordinary feature keeps no key, and
// the absence is the answer.
func recordBase(repo, branch, base string) error {
	if base == "" {
		return nil
	}
	_, err := git(repo, "config", "branch."+branch+".owlBase", base)
	return err
}

// baseOf is the branch this one was stacked on, or "" for an ordinary
// one. Read it before rebasing or force-pushing: the answer decides
// whether the trunk or the layer below is what this branch follows.
func baseOf(repo, branch string) string {
	out, err := git(repo, "config", "--get", "branch."+branch+".owlBase")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// issueBranch picks the branch the feature works on: the newest of
// those already carrying the key, else the one Linear names. Several
// is the rare case — a stack, a second attempt — and the newest is the
// one being worked on; the others are named so the choice is visible.
func issueBranch(repo, remote, key string, tracker Tracker, out io.Writer) (string, error) {
	if found := issueBranches(repo, remote, key); len(found) > 0 {
		if len(found) > 1 {
			fmt.Fprintf(out, "%s: %d branches carry the key, taking the newest\n", key, len(found))
			for _, b := range found {
				mark := "  "
				if b == found[0] {
					mark = "▸ "
				}
				fmt.Fprintf(out, "%s%s\n", mark, b)
			}
		}
		return found[0], nil
	}
	issue, err := tracker.Issue(key)
	if err != nil {
		return "", err
	}
	if issue.Branch == "" {
		return "", fmt.Errorf("%s: no branch carries the key and Linear names none", key)
	}
	if !matchesIssue(path.Base(issue.Branch), key) {
		return "", fmt.Errorf("%s: Linear's branch %q does not carry the key; owl finds a feature by it", key, issue.Branch)
	}
	return issue.Branch, nil
}

// worktreeName is the directory a branch's workspace gets: the
// branch's last segment when that already leads with the key, else the
// key in front of it — close and the inference find a feature by the
// key in the name.
func worktreeName(branch, key string) string {
	base := path.Base(branch)
	if matchesIssue(base, key) {
		return base
	}
	return strings.ToLower(key) + "-" + base
}

// refExists reports whether the repository has the ref.
func refExists(repo, ref string) bool {
	_, err := git(repo, "rev-parse", "--verify", "--quiet", ref)
	return err == nil
}

// defaultBranch is the remote's default branch: what its HEAD points
// at in the clone, else what gh knows, else main.
func defaultBranch(repo, remote string) string {
	if ref, err := git(repo, "symbolic-ref", "--short", "refs/remotes/"+remote+"/HEAD"); err == nil {
		if br, ok := strings.CutPrefix(ref, remote+"/"); ok && br != "" {
			return br
		}
	}
	if out, err := runOut(ghIn(repo, "repo", "view", "--json", "defaultBranchRef", "--jq", ".defaultBranchRef.name")); err == nil && out != "" {
		return out
	}
	return "main"
}

func runIssueClose(cfg Config, args []string, out io.Writer) error {
	force, rest := closeFlags(args)
	if len(rest) > 1 {
		return usageError("issue close: expected at most one issue key")
	}
	mx := newWindows(cfg, features)
	var key string
	var err error
	if len(rest) == 1 {
		key, err = parseIssueKey(rest[0])
	} else {
		key, err = inferIssue(mx, cfg)
	}
	if err != nil {
		return err
	}
	isIt := func(name string) bool { return matchesIssue(name, key) }
	repo, err := closeRepo(cfg, key)
	if err != nil {
		return fmt.Errorf("close: %w", err)
	}
	// A feature's branch may hold commits that exist nowhere else;
	// only --force deletes those. A review's branch is a copy of the
	// PR's, so PR close has no such check.
	if !force {
		for _, br := range localBranches(repo, isIt) {
			if ahead := unpushed(repo, br); ahead != "" {
				return fmt.Errorf("%s: branch %s has %s (close --force deletes them)", key, br, ahead)
			}
		}
	}
	return closeWorkspaceIn(cfg, mx, repo, key, isIt, force, out)
}

// closeRepo is the repository close looks in, which is where open put
// the work. For an issue routed by label, that is the mapped repository
// holding a worktree for it, or a local branch close would delete: one
// named for the issue, as close names them, not any branch that
// mentions the key. Failing that, it is the
// repository owl runs in, which is where a workspace opened before its
// workspace had repo_labels still sits. It asks nothing of Linear: the
// label names one of the mapped repositories, and those have already
// been searched.
func closeRepo(cfg Config, key string) (string, error) {
	rl, _, ok := cfg.labelRoute(key)
	if !ok {
		return cfg.repoFor(key)
	}
	repos := mappedRepos(rl)
	for _, repo := range repos {
		if _, _, ok := findIssueWorktree(repo, cfg.WorktreesDir, key); ok {
			return repo, nil
		}
	}
	for _, repo := range repos {
		if len(localBranches(repo, func(br string) bool { return matchesIssue(br, key) })) > 0 {
			return repo, nil
		}
	}
	return cfg.repoFor(key)
}

// unpushed describes the commits of a branch that its upstream does
// not have — or the branch's whole history when it has no upstream —
// as "3 commits not on origin"; "" when nothing would be lost.
func unpushed(repo, branch string) string {
	upstream, err := git(repo, "rev-parse", "--abbrev-ref", branch+"@{upstream}")
	if err != nil {
		// No upstream: every commit past the remote's default branch is
		// only here.
		if n, err := git(repo, "rev-list", "--count", branch, "--not", "--remotes"); err == nil && n != "0" {
			return n + " commits pushed nowhere"
		}
		return ""
	}
	if n, err := git(repo, "rev-list", "--count", upstream+".."+branch); err == nil && n != "0" {
		return n + " commits not on " + upstream
	}
	return ""
}

// inferIssue finds the key of the feature the caller is in: the
// worktree path, then the branch, then the window of the multiplexer.
func inferIssue(mx windows, cfg Config) (string, error) {
	if top, err := git(".", "rev-parse", "--show-toplevel"); err == nil {
		if repo, err := mainRepo("."); err == nil && filepath.Dir(top) == filepath.Join(repo, cfg.WorktreesDir) {
			if key := issueKeyOf(filepath.Base(top)); cfg.isIssueKey(key) {
				return key, nil
			}
		}
	}
	if br, err := git(".", "branch", "--show-current"); err == nil {
		if key := issueKeyOf(path.Base(br)); cfg.isIssueKey(key) {
			return key, nil
		}
	}
	if w, ok := mx.Current(); ok {
		if key := issueKeyOf(w); key != "" {
			return key, nil
		}
	}
	return "", usageError("issue close: issue key required (or run it from inside a feature's worktree or window)")
}
