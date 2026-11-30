// Configuration: $XDG_CONFIG_HOME/owl/config.yaml, or the file named
// by --config or $OWL_CONFIG.
// Every key has a default; a missing file is not an error. Keys the
// file doesn't mention keep their defaults, unknown keys are rejected
// so a typo can't silently fall back to the default.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Config is the parsed config file; see configTemplate for what each
// key means. Obtain one via loadConfig (or defaultConfig in tests) so
// it has been validated and the derived fields are set.
type Config struct {
	Mux          string            `yaml:"mux"`
	Tmux         TmuxConfig        `yaml:"tmux"`
	Herdr        HerdrConfig       `yaml:"herdr"`
	Remote       string            `yaml:"remote"`
	WorktreesDir string            `yaml:"worktrees_dir"`
	DefaultRepo  string            `yaml:"default_repo"`
	Repos        map[string]string `yaml:"repos"`
	Agent        AgentConfig       `yaml:"agent"`
	OpenCmd      string            `yaml:"open_cmd"`
	OnOpen       string            `yaml:"on_open"`
	Hooks        HooksConfig       `yaml:"hooks"`
	Theme        ThemeConfig       `yaml:"theme"`
	Keys         KeysConfig        `yaml:"keys"`
	Bindings     BindingsConfig    `yaml:"bindings"`
	Linear       LinearWorkspaces  `yaml:"linear"`
	PR           PRConfig          `yaml:"pr"`
	Issue        IssueConfig       `yaml:"issue"`
	Mine         MineConfig        `yaml:"mine"`
	Project      ProjectConfig     `yaml:"project"`
	Groups       GroupsConfig      `yaml:"groups"`
	MergedWindow Window            `yaml:"merged_window"`
	DoneWindow   Window            `yaml:"done_window"`
}

// Window is how far back a "what just finished" section reaches, as
// written: `3d`, `12h`, `90m`. It keeps the text as well as the
// duration, because the section header says it back to you — a header
// reading "Merged (last 72h)" for a config that says 3d would be owl
// paraphrasing the user to the user.
type Window struct {
	D    time.Duration
	Text string
}

func (w Window) String() string { return w.Text }

// UnmarshalYAML parses Go's own duration units and `d` for days, which
// Go does not have: a window is spoken about in days far more often
// than in hours, and `72h` is nobody's idea of three days.
func (w *Window) UnmarshalYAML(node *yaml.Node) error {
	var text string
	if err := node.Decode(&text); err != nil {
		return err
	}
	d, err := parseWindow(text)
	if err != nil {
		return err
	}
	*w = Window{D: d, Text: text}
	return nil
}

// parseWindow reads `3d` as three days and everything else as Go does.
func parseWindow(text string) (time.Duration, error) {
	if days, ok := strings.CutSuffix(text, "d"); ok {
		n, err := strconv.ParseFloat(days, 64)
		if err != nil {
			return 0, fmt.Errorf("%q is not a window (try 3d, 12h, 90m)", text)
		}
		return time.Duration(n * float64(24*time.Hour)), nil
	}
	d, err := time.ParseDuration(text)
	if err != nil {
		return 0, fmt.Errorf("%q is not a window (try 3d, 12h, 90m)", text)
	}
	return d, nil
}

// window is the duration, for the code that only wants that.
func window(text string) Window {
	d, err := parseWindow(text)
	if err != nil {
		panic("owl: bad built-in window " + text) // only defaults reach this
	}
	return Window{D: d, Text: text}
}

// IssueConfig is the feature side: where feature windows live under
// tmux, and the agent's first prompt on an issue.
type IssueConfig struct {
	Session string `yaml:"session"`
	Prompt  string `yaml:"prompt"`
	// Cmd is the agent command a feature's workspace starts with, in
	// place of agent.cmd; "" is agent.cmd.
	Cmd string `yaml:"cmd"`
	// Claim makes an opened issue the user's in Linear: started, and
	// assigned to them when nobody holds it.
	Claim bool `yaml:"claim"`
}

// GroupStyle is how a scope's workspace group is shown. cmux draws
// them in its sidebar; tmux and herdr have no such thing and ignore it.
type GroupStyle struct {
	Color string `yaml:"color"`
	Icon  string `yaml:"icon"`
}

// GroupsConfig styles one group per scope. The groups are named after
// the scopes themselves — reviews, features, projects — the same words
// as the tmux sessions, so there is no fourth vocabulary to keep in
// step.
//
// Off unless asked for, because grouping costs something that is not
// obvious until you have lived with it: cmux orders groups by their
// own most recent notification and members below their anchor by
// theirs, so a sidebar that read top to bottom as recency stops doing
// that. One switch and not one per scope — a single group is enough to
// pull its members out of the common order, so the trade does not
// divide.
type GroupsConfig struct {
	Enabled  bool       `yaml:"enabled"`
	Reviews  GroupStyle `yaml:"reviews"`
	Features GroupStyle `yaml:"features"`
	Projects GroupStyle `yaml:"projects"`
}

// ProjectConfig is the project side: where project windows live under
// tmux, and the first prompt of the conversation that sits above the
// issues.
type ProjectConfig struct {
	Session string `yaml:"session"`
	Prompt  string `yaml:"prompt"`
	// Cmd is the agent command a project's workspace starts with, in
	// place of agent.cmd; "" is agent.cmd.
	Cmd string `yaml:"cmd"`
	// DimStatuses are the statuses that mean present but not moving.
	// Nothing in the data marks them: Linear types Paused as `started`,
	// the same as In Progress, because `paused` is not one of the types
	// a workspace can give a status. Naming them here is what separates
	// them, and it keeps owl out of the business of knowing that a
	// status called Paused is special.
	DimStatuses []string `yaml:"dim_statuses"`
}

// dimmed reports whether a status is one of the parked ones.
func (p ProjectConfig) dimmed(status string) bool {
	for _, s := range p.DimStatuses {
		if strings.EqualFold(s, status) {
			return true
		}
	}
	return false
}

// MineConfig is the pane of your own PRs. It has no session of its
// own — one of your PRs opens into its branch's workspace, which is a
// feature's window or a review's depending on the branch — only the
// first prompt of a conversation that starts there.
type MineConfig struct {
	Prompt string `yaml:"prompt"`
}

// PRConfig is the pull request list: which repositories it spans.
//
// Without owners it spans the one repo you are standing in, which is
// what owl did before there was a choice. With them it spans every
// repo those accounts own, and the directory you happen to be in stops
// deciding what you can see.
type PRConfig struct {
	Owners []string `yaml:"owners"`
	// Teams are the teams whose review requests you follow, as org/team.
	// nil when the key is not written: every team you are in counts.
	Teams []string `yaml:"teams"`
}

// Asked is the part of the PR searches that says which pull requests
// are yours to look at, so the review list, the merged section and
// `owl pr --check` always agree on the row set.
//
// The OR keeps PRs visible past your review submission: a review
// request alone drops a PR the moment you submit (GitHub clears the
// request), hiding exactly the PRs you want to keep watching for
// follow-up commits. `reviewed-by` covers that gap. `-author:@me`
// excludes your own PRs — owl is for tracking PRs you need to review,
// and you can't review your own. Without it, self-comments on your own
// PRs put them in `reviewed-by:@me`.
//
// GitHub's review-requested:@me counts a request to any team you are
// in as a request to you, and a team's maintainer is one of its
// members: whoever manages every team is asked about every pull request
// the repository's code owners route anywhere. Teams narrows that to
// the teams named — the ones whose domains are yours — beside what is
// asked of you by name; written with none, no team's request counts.
func (c PRConfig) Asked() string {
	terms := []string{"review-requested:@me", "reviewed-by:@me"}
	if c.Teams != nil {
		terms[0] = "user-review-requested:@me"
		for _, t := range c.Teams {
			terms = append(terms, "team-review-requested:"+t)
		}
	}
	return orGroup(terms) + " -author:@me"
}

// orGroup is terms as one parenthesised OR, the only spelling GitHub's
// search reads as a union (Scope has the story).
func orGroup(terms []string) string {
	return "(" + strings.Join(terms, " OR ") + ")"
}

// Scope is the repository qualifier the PR searches carry: every owner
// when the list spans them, and the one repo when it does not — no
// owners configured, or `--here` asked for this one.
//
// `user:` and not `org:` for all of them: GitHub treats the two as
// synonyms for the account that owns a repo, so a list of owners needs
// no note of which are people and which are organisations.
//
// Parenthesised, and OR between them, because that is the only spelling
// GitHub's code search reads as a union. Written plainly — `user:a
// user:b` — the qualifiers are ANDed, and a pull request belongs to one
// owner, so the answer is always nothing. The REST search API ORs the
// same string, which is how a query can be verified and still be wrong:
// owl asks GraphQL. Boolean operators and five levels of parentheses
// are documented; the AND is not.
//
// An empty answer would be a search across every repo the account can
// see, which is how work ends up in a personal list — callers must not
// run a PR query without a scope.
func (c PRConfig) Scope(repo string, here bool) string {
	if here || len(c.Owners) == 0 {
		if repo == "" {
			return ""
		}
		return "repo:" + repo
	}
	qs := make([]string, 0, len(c.Owners))
	for _, o := range c.Owners {
		if o != "" {
			qs = append(qs, "user:"+o)
		}
	}
	if len(qs) == 0 {
		if repo == "" {
			return ""
		}
		return "repo:" + repo
	}
	return orGroup(qs)
}

// Spans reports whether the list covers more than the repo you are in.
func (c PRConfig) Spans() bool { return len(c.Owners) > 0 }

// LinearConfig is one Linear workspace: the key, as a reference, the
// team new issues go to, and the teams a branch may file work under.
type LinearConfig struct {
	Name    string   `yaml:"name"`
	Token   string   `yaml:"token"`
	Account string   `yaml:"account"`
	Team    string   `yaml:"team"`
	Teams   []string `yaml:"teams"`
	// RepoLabels routes the workspace's issues by a label rather than by
	// their team.
	RepoLabels RepoLabels `yaml:"repo_labels"`
}

// RepoLabels is a label group whose labels name repositories: an issue
// carrying `owl` in the Repo group opens in the repository the `owl`
// entry names. It is for a team whose work spans repositories, which
// repos cannot route because repos names one. The issue says where it
// goes, so every machine opens it in the same place.
//
// It sits under a workspace and not beside repos because a label group
// belongs to one workspace: two workspaces can each have a Repo group
// with an `app` in it, and those are two different labels.
type RepoLabels struct {
	Group string            `yaml:"group"`
	Repos map[string]string `yaml:"repos"`
}

// dir is the directory the label maps to. Case is ignored, as Linear's
// own label filter ignores it.
func (r RepoLabels) dir(label string) (string, bool) {
	if label == "" {
		return "", false
	}
	for l, d := range r.Repos {
		if strings.EqualFold(l, label) {
			return d, true
		}
	}
	return "", false
}

// labels are the mapped labels, sorted: what the picker offers.
func (r RepoLabels) labels() []string {
	return slices.Sorted(maps.Keys(r.Repos))
}

// labelRoute is the label map an issue is routed by, with its place in
// the config for a message to name. It is the map of the workspace
// whose team the key names, when that workspace has one and repos does
// not name the team. repos wins: a team it names keeps the repository
// it names.
func (c Config) labelRoute(key string) (RepoLabels, string, bool) {
	team, _, _ := strings.Cut(key, "-")
	if _, routed := c.Repos[strings.ToUpper(team)]; routed {
		return RepoLabels{}, "", false
	}
	i, ok := c.Linear.workspaceOf(team)
	if !ok || c.Linear[i].RepoLabels.Group == "" {
		return RepoLabels{}, "", false
	}
	return c.Linear[i].RepoLabels, c.Linear.path(i) + ".repo_labels", true
}

// routesTo reports whether an issue's workspace can be in dir, as the
// config writes directories: the one repos names for its team, or one
// its label map names.
func (c Config) routesTo(key, dir string) bool {
	if key == "" {
		return false
	}
	team, _, _ := strings.Cut(key, "-")
	if d, ok := c.Repos[strings.ToUpper(team)]; ok {
		return d == dir
	}
	rl, _, ok := c.labelRoute(key)
	return ok && slices.Contains(slices.Collect(maps.Values(rl.Repos)), dir)
}

// workspaceOf is the index of the workspace whose teams include the
// team. A lone workspace that names no team takes every key, as
// isIssueKey does.
func (w LinearWorkspaces) workspaceOf(team string) (int, bool) {
	for i, ws := range w {
		if slices.ContainsFunc(ws.TeamKeys(), func(t string) bool { return strings.EqualFold(t, team) }) {
			return i, true
		}
	}
	if len(w) == 1 && len(w[0].TeamKeys()) == 0 {
		return 0, true
	}
	return 0, false
}

// path is the workspace's place in the config, for an error to name:
// `linear` for a lone one, `linear[<name>]` in a list.
func (w LinearWorkspaces) path(i int) string {
	switch {
	case len(w) == 1:
		return "linear"
	case w[i].Name != "":
		return "linear[" + w[i].Name + "]"
	}
	return fmt.Sprintf("linear[%d]", i)
}

// LinearWorkspaces is every Linear workspace owl reads. Written as one
// mapping it is one workspace, which is what every config said before
// a second could be named; written as a list it is several.
//
// Several is not a bigger version of one. Linear does not join
// workspaces — no query, no view and no plan crosses that line — so a
// company's tracker and a personal one are two accounts with two keys,
// and the only place they can be seen together is here.
type LinearWorkspaces []LinearConfig

func (w *LinearWorkspaces) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.SequenceNode {
		var list []LinearConfig
		if err := n.Decode(&list); err != nil {
			return err
		}
		*w = list
		return nil
	}
	var one LinearConfig
	if err := n.Decode(&one); err != nil {
		return err
	}
	*w = LinearWorkspaces{one}
	return nil
}

// TeamKeys is every team key across every workspace: the gate a
// branch's issue key is checked against. A key belongs to whichever
// workspace claims its team, and validate has already refused a config
// where two claim the same one.
func (w LinearWorkspaces) TeamKeys() []string {
	var all []string
	for _, ws := range w {
		all = append(all, ws.TeamKeys()...)
	}
	return all
}

// isIssueKey reports whether key — as issueKeyOf returns one — is an
// issue of a team the config names. With no team named, any key is.
func (c Config) isIssueKey(key string) bool {
	if key == "" {
		return false
	}
	teams := c.Linear.TeamKeys()
	if len(teams) == 0 {
		return true
	}
	team, _, _ := strings.Cut(key, "-")
	return slices.ContainsFunc(teams, func(t string) bool { return strings.EqualFold(t, team) })
}

// Configured reports whether any workspace has a key to read with.
func (w LinearWorkspaces) Configured() bool {
	for _, ws := range w {
		if ws.Token != "" {
			return true
		}
	}
	return false
}

// cacheName is the file the workspace's token is cached under:
// `linear` for a lone workspace, so a config that predates the list
// keeps the token it has already fetched, and `linear-<name>` where
// several would otherwise write over each other's.
func (w LinearWorkspaces) cacheName(i int) string {
	if len(w) == 1 {
		return "linear"
	}
	return "linear-" + w[i].Name
}

// validate refuses the two configs a list of workspaces can be wrong
// in. Both are about telling them apart: without a name a workspace
// has no cache file of its own and nothing to call it by in an error,
// and a team key claimed twice leaves no answer to which workspace
// DEV-12 is in.
//
// A lone workspace needs neither, and is not asked for either.
func (w LinearWorkspaces) validate() error {
	if len(w) < 2 {
		return nil
	}
	seenName := map[string]bool{}
	seenTeam := map[string]string{}
	for i, ws := range w {
		if ws.Name == "" {
			return fmt.Errorf("linear[%d]: every workspace needs a name once there is more than one", i)
		}
		if seenName[ws.Name] {
			return fmt.Errorf("linear: two workspaces are named %q", ws.Name)
		}
		seenName[ws.Name] = true
		for _, team := range ws.TeamKeys() {
			team = strings.ToUpper(team)
			if other, dup := seenTeam[team]; dup {
				return fmt.Errorf("linear: team %s is claimed by both %q and %q; a key like %s-1 belongs to one workspace", team, other, ws.Name, team)
			}
			seenTeam[team] = ws.Name
		}
	}
	return nil
}

// TeamKeys is every team a branch's issue key may belong to: `teams`
// when it is set, else the single `team`, else none.
//
// The two fields answer different questions. `team` is where `owl
// hoot` files a new issue, which can only be one place; `teams` is
// which keys in a branch name are yours to follow, which is every team
// you work in. A workspace with one team wants the same answer to both
// and says `team` alone, as every config did before `teams` existed.
func (c LinearConfig) TeamKeys() []string {
	if len(c.Teams) > 0 {
		return c.Teams
	}
	if c.Team != "" {
		return []string{c.Team}
	}
	return nil
}

type TmuxConfig struct {
	Session         string `yaml:"session"`
	KeepaliveWindow string `yaml:"keepalive_window"`
}

type HerdrConfig struct {
	Socket string `yaml:"socket"`
}

type AgentConfig struct {
	Cmd    string `yaml:"cmd"`
	Prompt string `yaml:"prompt"`
	// StackPrompt is the first prompt of a stack review: {pr} is the
	// line's tip, {prs} every layer, bottom first.
	StackPrompt string   `yaml:"stack_prompt"`
	LinkLocal   []string `yaml:"link_local"`
}

// BindingsConfig is the user's keys on a row, one list per list: what
// a key does to a PR and what it does to an issue are different
// things, and a key may mean one thing here and another there.
type BindingsConfig struct {
	PR    []Binding `yaml:"pr"`
	Mine  []Binding `yaml:"mine"`
	Issue []Binding `yaml:"issue"`
}

// Binding is one key on a row and what it does: a prompt handed to
// the agent — a fresh workspace starts with it, a running Claude
// receives it, a blocked one refuses it — or a URL opened. The help
// view lists bindings by name.
type Binding struct {
	Key     keyNames `yaml:"key"`
	Name    string   `yaml:"name"`
	Prompt  string   `yaml:"prompt"`
	URL     string   `yaml:"url"`
	Pattern string   `yaml:"pattern"` // {id} is its first match in the row's title, body and branch
	When    string   `yaml:"when"`    // conversation: only where a workspace or a prior conversation exists

	re *regexp.Regexp // compiled Pattern; nil when Pattern is empty
}

// whenConversation is the one condition a binding can carry: the key
// applies to work that has been started, never starts it.
const whenConversation = "conversation"

// text is the binding's prompt or URL, whichever it is.
func (b Binding) text() string {
	if b.URL != "" {
		return b.URL
	}
	return b.Prompt
}

// expand fills the binding's placeholders from a row's values, and
// {id} from the pattern's first match in haystack. ok is false when
// the pattern matches nothing — the key then does nothing.
func (b Binding) expand(values map[string]string, haystack string) (string, bool) {
	id := ""
	if b.re != nil {
		if id = b.re.FindString(haystack); id == "" {
			return "", false
		}
	}
	pairs := []string{"{id}", id}
	for k, v := range values {
		pairs = append(pairs, "{"+k+"}", v)
	}
	return strings.NewReplacer(pairs...).Replace(b.text()), true
}

// forPR expands the binding for a PR: {pr}, {repo}, {branch}, {url},
// {id} over title, body and branch.
func (b Binding) forPR(repo string, pr *PR) (string, bool) {
	return b.expand(map[string]string{"pr": strconv.Itoa(pr.Number), "repo": repo, "branch": pr.HeadRefName, "url": pr.URL},
		pr.Title+"\n"+pr.Body+"\n"+pr.HeadRefName)
}

// forIssue expands the binding for an issue: {key}, {repo}, {branch},
// {url}, {id} over title and branch.
func (b Binding) forIssue(repo string, is *Issue) (string, bool) {
	return b.expand(map[string]string{"key": is.Key, "repo": repo, "branch": is.Branch, "url": is.URL},
		is.Title+"\n"+is.Branch)
}

// mergeBindings lays the user's bindings over the defaults by key: a
// user entry with a default's first key replaces it in place, the
// others follow in the user's order.
func mergeBindings(defaults, user []Binding) []Binding {
	out := append([]Binding(nil), defaults...)
	for _, b := range user {
		replaced := false
		for i := range defaults { // only a shipped entry is replaced; two of the user's own collide in validate
			if d := out[i]; len(d.Key) > 0 && len(b.Key) > 0 && d.Key[0] == b.Key[0] {
				out[i] = b
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, b)
		}
	}
	return out
}

// feedbackPrompt is what the shipped `f` binding sends. Two-pass
// self-critique + a RESOLVED taxonomy, calm tenor: encouraging
// language increases deliberation, urgency causes shortcuts.
//
// It opens on whether the code changed at all, because the list cannot
// say: a PR is waiting for you when its head is not the commit your
// review covers, and a rebase moves the head as surely as a fix does.
// How the branch moved is no help either — a fix for review feedback is
// a fixup squashed into its commit, so it arrives as a force push just
// as a rebase does. The PR's whole diff at both commits can tell: with
// no context lines a rebase leaves its patch-id alone, where with them
// a neighbouring line on main would change it. range-diff alone would
// not do, since it reports a squash as changed commits.
const feedbackPrompt = "Please carefully check the feedback since your last review — take your time. The author may have rewritten the branch since, so first find out whether the code changed. gh pr view {pr} --json reviews,headRefOid,baseRefName gives the commit your last review covers (the newest review by the account gh is signed in as), the PR's head and its base branch: fetch all three. Then run git diff -U0 <remote>/<base>...<commit> | git patch-id --stable for the reviewed commit and for the head: the same id means a rebase or a squash moved the code and changed none of it. When the ids differ, git range-diff <remote>/<base> <reviewed commit> <head> shows which commits changed. The worktree may still hold the commit you reviewed, so read the code at the head. First pass: check whether each prior finding is resolved (file:line evidence). Second pass: critique your own conclusions and drop weak claims. Output: SINCE YOUR REVIEW (unchanged only when the ids match; otherwise the commits and files that changed) / RESOLVED / STILL BROKEN / NEW CONCERNS / new verdict."

// reviewPrompt is what the shipped `f` sends on an issue: the other
// side of feedback from the PR list's.
//
// The failure it exists to stop is agreement. An agent handed review
// comments applies them — all of them, in order, without asking
// whether each is right — because complying reads as helpful and
// arguing reads as difficult. But a reviewer can be wrong about what
// the code does, or right about the code and wrong about this
// repository, and a fix built on a wrong premise is worse than the
// finding it answers. So the prompt makes each comment a claim to
// check rather than an instruction to carry out, asks for the evidence
// either way, and says outright that agreeing with everything is the
// failure and not the goal. Same calm tenor as feedbackPrompt: room to
// deliberate, no urgency.
const reviewPrompt = "Please go through the review on {key}'s pull request carefully — take your time, and treat every comment as a claim to check rather than an instruction to follow. First pass: for each comment find the code it is about and decide whether it is right, citing file:line. A reviewer can be wrong about what the code does, or right about the code and wrong about this repository's conventions — check both. Second pass: critique your own verdicts and drop any you cannot evidence. Then change only what survives that, and answer the rest with what you found. Report each comment as AGREED (and what you changed) / DISAGREED (and the evidence) / UNCLEAR (and the question you need answered). Agreeing with all of it is the failure mode, not the goal."

// minePrompt is reviewPrompt aimed at a pull request rather than an
// issue: the same job, and the same failure it exists to stop.
var minePrompt = strings.ReplaceAll(reviewPrompt, "{key}'s pull request", "pull request {pr}")

// defaultBindings are the keys owl ships on a row; a user's entry
// with the same key replaces one.
//
// `f` on both lists, because on both it means deal with the feedback:
// on a PR the review you are giving, on an issue the review you were
// given.
func defaultBindings() BindingsConfig {
	return BindingsConfig{
		PR:    []Binding{{Key: keyNames{"f"}, Name: "check feedback", Prompt: feedbackPrompt, When: whenConversation}},
		Issue: []Binding{{Key: keyNames{"f"}, Name: "check the review", Prompt: reviewPrompt, When: whenConversation}},
		// The mine pane's f is the issue list's, pointed at a PR: the
		// review you were given, checked rather than complied with.
		Mine: []Binding{{Key: keyNames{"f"}, Name: "check the review", Prompt: minePrompt, When: whenConversation}},
	}
}

type HooksConfig struct {
	AfterOpen hookByMux `yaml:"after_open"`
	// Attention runs when `owl pr --check` finds work has arrived. Left
	// empty, owl falls back to the multiplexer's own notification —
	// which is why this is a hook and not a setting: owl knows tmux,
	// herdr and cmux, and everything else is a command with the numbers
	// in its environment.
	Attention hookByMux `yaml:"attention"`
}

// hookByMux is a hook command, one for every multiplexer (a string)
// or one per multiplexer (a mapping keyed tmux, herdr, cmux): a hook
// that focuses a tmux session has no meaning under herdr or cmux.
type hookByMux map[string]string

func (h *hookByMux) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		var s string
		if err := n.Decode(&s); err != nil {
			return err
		}
		if s == "" {
			*h = nil
		} else {
			*h = hookByMux{"": s}
		}
		return nil
	}
	var m map[string]string
	if err := n.Decode(&m); err != nil {
		return err
	}
	*h = m
	return nil
}

// For is the hook for a multiplexer: its own, else the one for all.
func (h hookByMux) For(kind string) string {
	if cmd, ok := h[kind]; ok {
		return cmd
	}
	return h[""]
}

type ThemeConfig struct {
	Working string `yaml:"working"`
	Blocked string `yaml:"blocked"`
	Done    string `yaml:"done"`
}

// KeysConfig binds the TUI actions. Key names are bubbletea's
// (`enter`, `esc`, `pgup`, `ctrl+u`, single characters, ...).
type KeysConfig struct {
	Up       keyNames `yaml:"up"`
	Down     keyNames `yaml:"down"`
	Top      keyNames `yaml:"top"`
	Bottom   keyNames `yaml:"bottom"`
	PageUp   keyNames `yaml:"page_up"`
	PageDown keyNames `yaml:"page_down"`
	Open     keyNames `yaml:"open"`
	Start    keyNames `yaml:"start"`
	Browser  keyNames `yaml:"browser"`
	Yank     keyNames `yaml:"yank"`
	Next     keyNames `yaml:"next"`
	Cleanup  keyNames `yaml:"cleanup"`
	Pane     keyNames `yaml:"pane"`
	PaneBack keyNames `yaml:"pane_back"`
	Drill    keyNames `yaml:"drill"`
	Back     keyNames `yaml:"back"`
	Search   keyNames `yaml:"search"`
	Cancel   keyNames `yaml:"cancel"`
	Refresh  keyNames `yaml:"refresh"`
	Help     keyNames `yaml:"help"`
	Quit     keyNames `yaml:"quit"`
}

// each visits every action with its config name, in help order.
func (k KeysConfig) each(fn func(action string, keys keyNames)) {
	fn("up", k.Up)
	fn("down", k.Down)
	fn("top", k.Top)
	fn("bottom", k.Bottom)
	fn("page_up", k.PageUp)
	fn("page_down", k.PageDown)
	fn("open", k.Open)
	fn("start", k.Start)
	fn("browser", k.Browser)
	fn("yank", k.Yank)
	fn("next", k.Next)
	fn("cleanup", k.Cleanup)
	fn("pane", k.Pane)
	fn("pane_back", k.PaneBack)
	fn("drill", k.Drill)
	fn("back", k.Back)
	fn("search", k.Search)
	fn("cancel", k.Cancel)
	fn("refresh", k.Refresh)
	fn("help", k.Help)
	fn("quit", k.Quit)
}

// validateBindings rejects actions and bindings with no key, and a key
// bound twice within one list — the built-in actions and that list's
// bindings; a key may differ between the PR list and the issue list.
func validateBindings(k KeysConfig, b BindingsConfig) error {
	var errs []error
	scope := func(name string, list []Binding) {
		bound := map[string]string{} // key name → "keys.quit" / "bindings.pr[0]"
		claim := func(owner string, keys keyNames) {
			if len(keys) == 0 {
				errs = append(errs, fmt.Errorf("%s: no key", owner))
			}
			for _, key := range keys {
				if key == "" {
					errs = append(errs, fmt.Errorf("%s: empty key name", owner))
					continue
				}
				if other, dup := bound[key]; dup {
					errs = append(errs, fmt.Errorf("key %q is bound to both %s and %s", key, other, owner))
					continue
				}
				bound[key] = owner
			}
		}
		k.each(func(action string, keys keyNames) { claim("keys."+action, keys) })
		for i, e := range list {
			claim(fmt.Sprintf("bindings.%s[%d]", name, i), e.Key)
		}
	}
	scope("pr", b.PR)
	scope("issue", b.Issue)
	return errors.Join(errs...)
}

// keyNames is one key name or a list of them: `quit: q` or
// `quit: [q, ctrl+c]`.
type keyNames []string

func (k *keyNames) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		var s string
		if err := n.Decode(&s); err != nil {
			return err
		}
		*k = keyNames{s}
		return nil
	}
	var list []string
	if err := n.Decode(&list); err != nil {
		return err
	}
	*k = list
	return nil
}

func defaultConfig() Config {
	var c Config
	c.Mux = "auto"
	// One workspace, unconfigured: the shape a config without a `linear:`
	// block has always had, and what the template's own mapping parses to.
	c.Linear = LinearWorkspaces{{}}
	c.Tmux = TmuxConfig{Session: "reviews", KeepaliveWindow: "scratch"}
	c.Remote = "origin"
	c.Issue = IssueConfig{Session: "features", Prompt: "/owl:feature {key} {repo_label}", Claim: true}
	c.Mine = MineConfig{Prompt: "Please read up on where this work stands before changing anything. The branch is {branch} and its pull request is #{pr}: read the commits against the base, the PR's checks, its review comments and whether it merges cleanly, and anything uncommitted in the worktree. Then tell me what is done, what is left, and what is stopping it from landing — and wait for me. Do not review this PR: it is mine, not one I was asked to look at."}
	c.Project = ProjectConfig{Session: "projects", Prompt: "/owl:project {name}", DimStatuses: []string{"Paused"}}
	c.Groups = GroupsConfig{
		Reviews:  GroupStyle{Color: "#00afff", Icon: "eye"},
		Features: GroupStyle{Color: "#00d75f", Icon: "hammer"},
		Projects: GroupStyle{Color: "#af87ff", Icon: "square.stack.3d.up"},
	}
	c.WorktreesDir = ".worktrees.local"
	c.Agent = AgentConfig{
		Cmd:         "claude --permission-mode auto",
		Prompt:      "/owl:review {pr}",
		StackPrompt: "/owl:review {pr} stack",
		LinkLocal:   []string{".claude/settings.local.json", ".claude/*.local.md", ".claude/skills/*.local"},
	}
	c.Bindings = defaultBindings()
	c.OnOpen = "auto"
	c.Theme = ThemeConfig{Working: "#dbbc7f", Blocked: "214", Done: "42"}
	// Three days, so what landed on Friday is still there on Monday. A
	// day was too short to survive a weekend, which is exactly when the
	// question "did that land?" gets asked.
	c.MergedWindow = window("3d")
	c.DoneWindow = window("3d")
	c.Keys = KeysConfig{
		Up: keyNames{"up", "k"}, Down: keyNames{"down", "j"},
		Top: keyNames{"g", "home"}, Bottom: keyNames{"G", "end"},
		PageUp: keyNames{"pgup", "ctrl+u"}, PageDown: keyNames{"pgdown", "ctrl+d"},
		Open: keyNames{"enter"}, Start: keyNames{"s"}, Browser: keyNames{"o"},
		Yank: keyNames{"y"}, Next: keyNames{"n"}, Cleanup: keyNames{"c"},
		Pane: keyNames{"tab"}, PaneBack: keyNames{"shift+tab"},
		Drill: keyNames{"right"}, Back: keyNames{"left"},
		Search: keyNames{"/"}, Cancel: keyNames{"esc"}, Refresh: keyNames{"r"}, Help: keyNames{"?"},
		Quit: keyNames{"q", "ctrl+c"},
	}
	return c
}

// configOverride is the --config flag, when given.
var configOverride string

// configPath is --config, else $OWL_CONFIG, else
// $XDG_CONFIG_HOME/owl/config.yaml, else ~/.config/owl/config.yaml.
func configPath() (string, error) {
	if configOverride != "" {
		return expandHome(configOverride), nil
	}
	if p := os.Getenv("OWL_CONFIG"); p != "" {
		return p, nil
	}
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "owl", "config.yaml"), nil
}

// loadConfig returns the defaults overlaid with the config file, if any.
func loadConfig() (Config, error) {
	path, err := configPath()
	if err != nil {
		return Config{}, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return parseConfig(nil)
	}
	if err != nil {
		return Config{}, err
	}
	cfg, err := parseConfig(data)
	if err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// moved is what a config from before bindings may still say, and
// where each of it went; said before the strict decode, so the
// message is this and not "field not found".
var moved = []struct{ path, to string }{
	{"links", "links moved to bindings.pr, one entry per link with url:"},
	{"keys.feedback", "keys.feedback moved to bindings.pr: the key of the shipped feedback binding"},
	{"agent.feedback_prompt", "agent.feedback_prompt moved to bindings.pr: the prompt of the shipped feedback binding"},
}

// movedKeys reports the first key of the old shape found in the YAML.
func movedKeys(data []byte) error {
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil // the strict decode reports the real problem
	}
	for _, m := range moved {
		if keyAt(doc, m.path) {
			return errors.New(m.to)
		}
	}
	return nil
}

// teamRe is a team as pr.teams names one: an org's login, a slash, the
// team's slug.
var teamRe = regexp.MustCompile(`^[A-Za-z0-9-]+/[A-Za-z0-9_.-]+$`)

// keyAt reports whether the dotted path is a key the document writes,
// whatever its value.
func keyAt(doc map[string]any, path string) bool {
	node := any(doc)
	for _, part := range strings.Split(path, ".") {
		mp, ok := node.(map[string]any)
		if !ok {
			return false
		}
		if node, ok = mp[part]; !ok {
			return false
		}
	}
	return true
}

// parseConfig overlays YAML onto the defaults and validates the result.
func parseConfig(data []byte) (Config, error) {
	if err := movedKeys(data); err != nil {
		return Config{}, err
	}
	cfg := defaultConfig()
	// The bindings the user writes merge with the shipped ones by key;
	// decoded on their own so the defaults are not simply replaced.
	defaults := cfg.Bindings
	cfg.Bindings = BindingsConfig{}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	// io.EOF: no document at all (empty file, comments only).
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, err
	}
	// Written, pr.teams is a list whatever it holds: `teams:` with every
	// entry commented out decodes to nothing, as `[]` does, and both mean
	// fewer rows, not the widest set there is.
	if cfg.PR.Teams == nil {
		var doc map[string]any
		if yaml.Unmarshal(data, &doc) == nil && keyAt(doc, "pr.teams") {
			cfg.PR.Teams = []string{}
		}
	}
	cfg.Bindings.PR = mergeBindings(defaults.PR, cfg.Bindings.PR)
	cfg.Bindings.Mine = mergeBindings(defaults.Mine, cfg.Bindings.Mine)
	cfg.Bindings.Issue = mergeBindings(defaults.Issue, cfg.Bindings.Issue)
	cfg.DefaultRepo = expandHome(cfg.DefaultRepo)
	repos, err := normalRepos(cfg.Repos)
	if err != nil {
		return Config{}, err
	}
	cfg.Repos = repos
	for _, ws := range cfg.Linear {
		for label, dir := range ws.RepoLabels.Repos {
			ws.RepoLabels.Repos[label] = expandHome(dir)
		}
	}
	for k, v := range cfg.Hooks.AfterOpen {
		cfg.Hooks.AfterOpen[k] = expandHome(v)
	}
	cfg.Herdr.Socket = expandHome(cfg.Herdr.Socket)
	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// validate checks the overlaid config and compiles the link patterns.
func (cfg *Config) validate() error {
	required := []struct{ name, value string }{
		{"tmux.session", cfg.Tmux.Session},
		{"tmux.keepalive_window", cfg.Tmux.KeepaliveWindow},
		{"remote", cfg.Remote},
		{"worktrees_dir", cfg.WorktreesDir},
		{"agent.cmd", cfg.Agent.Cmd},
		{"agent.prompt", cfg.Agent.Prompt},
		{"agent.stack_prompt", cfg.Agent.StackPrompt},
	}
	for _, r := range required {
		if r.value == "" {
			return fmt.Errorf("%s must not be empty", r.name)
		}
	}
	if d := filepath.Clean(cfg.WorktreesDir); filepath.IsAbs(d) || d == "." || d == ".." || strings.HasPrefix(d, "../") {
		return fmt.Errorf("worktrees_dir must be a relative path inside the repo, got %q", cfg.WorktreesDir)
	}
	if err := cfg.Linear.validate(); err != nil {
		return err
	}
	// As GitHub's team-review-requested: takes a team — a slug alone
	// belongs to no org, and a list may span several — and of nothing
	// but what an org's login and a team's slug are made of: a bracket,
	// a comma or a space goes into the query as one, and GitHub answers
	// a term it cannot read with no rows at all.
	for _, t := range cfg.PR.Teams {
		if !teamRe.MatchString(t) {
			return fmt.Errorf("pr.teams: %q is not org/team", t)
		}
	}
	if err := cfg.validateRepos(); err != nil {
		return err
	}
	if err := cfg.validateRepoLabels(); err != nil {
		return err
	}
	switch cfg.OnOpen {
	case "auto", "quit", "stay", "switch":
	default:
		return fmt.Errorf("on_open must be auto, quit, stay or switch, got %q", cfg.OnOpen)
	}
	switch cfg.Mux {
	case "auto", "tmux", "herdr", "cmux":
	default:
		return fmt.Errorf("mux must be auto, tmux, herdr or cmux, got %q", cfg.Mux)
	}
	if cfg.Issue.Session == "" {
		return errors.New("issue.session must name the tmux session for features")
	}
	if cfg.Project.Session == "" {
		return errors.New("project.session must name the tmux session for projects")
	}
	for k := range cfg.Hooks.AfterOpen {
		switch k {
		case "", "tmux", "herdr", "cmux":
		default:
			return fmt.Errorf("hooks.after_open: keys are multiplexers (tmux, herdr, cmux), got %q", k)
		}
	}
	for _, c := range []struct{ name, value string }{
		{"theme.working", cfg.Theme.Working}, {"theme.blocked", cfg.Theme.Blocked}, {"theme.done", cfg.Theme.Done},
	} {
		if !validColor(c.value) {
			return fmt.Errorf("%s: %q is not an ANSI colour number (0-255) or #rrggbb", c.name, c.value)
		}
	}
	for _, scope := range []struct {
		name string
		list []Binding
	}{{"pr", cfg.Bindings.PR}, {"issue", cfg.Bindings.Issue}} {
		for i := range scope.list {
			b := &scope.list[i]
			where := fmt.Sprintf("bindings.%s[%d]", scope.name, i)
			if b.Name == "" {
				return fmt.Errorf("%s: name is required", where)
			}
			if (b.Prompt == "") == (b.URL == "") {
				return fmt.Errorf("%s: exactly one of prompt and url", where)
			}
			if b.When != "" && b.When != whenConversation {
				return fmt.Errorf("%s: when must be conversation or absent, got %q", where, b.When)
			}
			if b.Pattern != "" {
				re, err := regexp.Compile(b.Pattern)
				if err != nil {
					return fmt.Errorf("%s.pattern: %w", where, err)
				}
				b.re = re
			} else if strings.Contains(b.text(), "{id}") {
				return fmt.Errorf("%s: {id} needs a pattern", where)
			}
		}
	}
	return validateBindings(cfg.Keys, cfg.Bindings)
}

// normalRepos is repos as owl looks it up: team keys upper-cased, as
// issue keys are, and ~ expanded. Empty is nil, the default.
func normalRepos(in map[string]string) (map[string]string, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(in))
	for team, dir := range in {
		key := strings.ToUpper(team)
		if _, dup := out[key]; dup {
			return nil, fmt.Errorf("repos: team %s is named twice", key)
		}
		out[key] = expandHome(dir)
	}
	return out, nil
}

// validateRepos refuses a repos entry owl could not act on: a path that
// would mean something different from each directory owl runs in, and a
// team no Linear workspace names, which is a typo rather than a choice.
func (cfg *Config) validateRepos() error {
	teams := cfg.Linear.TeamKeys()
	for _, team := range slices.Sorted(maps.Keys(cfg.Repos)) {
		dir := cfg.Repos[team]
		if !filepath.IsAbs(dir) {
			return fmt.Errorf("repos.%s: %q is not an absolute path (~ is expanded)", team, dir)
		}
		if len(teams) > 0 && !slices.ContainsFunc(teams, func(t string) bool { return strings.EqualFold(t, team) }) {
			return fmt.Errorf("repos.%s: no Linear workspace names that team (teams: %s)", team, strings.Join(teams, ", "))
		}
	}
	return nil
}

// validateRepoLabels refuses a label map owl could not route by: one
// with no group to read the label from, a group with nothing mapped
// (its picker would offer nothing), two labels Linear reads as one, a
// path that would mean something different in each directory owl runs
// in, and a map no issue ever reaches. That last is a workspace among
// several that names no team, which no key is routed to, or one whose
// every team repos names, since repos wins.
func (cfg *Config) validateRepoLabels() error {
	for i, ws := range cfg.Linear {
		rl, where := ws.RepoLabels, cfg.Linear.path(i)+".repo_labels"
		switch {
		case rl.Group == "" && len(rl.Repos) == 0:
			continue
		case rl.Group == "":
			return fmt.Errorf("%s.group: name the label group these labels are in (Repo, say)", where)
		case len(rl.Repos) == 0:
			return fmt.Errorf("%s.repos: map at least one label of %s to a repository", where, rl.Group)
		case len(cfg.Linear) > 1 && len(ws.TeamKeys()) == 0:
			return fmt.Errorf("%s: %s names no team, so no issue is routed by its labels (teams)", where, cfg.Linear.path(i))
		case len(ws.TeamKeys()) > 0 && !slices.ContainsFunc(ws.TeamKeys(), func(t string) bool { return cfg.Repos[strings.ToUpper(t)] == "" }):
			return fmt.Errorf("%s: repos names every team of %s, and repos wins, so no issue is routed by its labels", where, cfg.Linear.path(i))
		}
		seen := map[string]string{}
		for _, label := range rl.labels() {
			if other, dup := seen[strings.ToLower(label)]; dup {
				return fmt.Errorf("%s.repos: %s and %s are one label to Linear, which ignores case", where, other, label)
			}
			seen[strings.ToLower(label)] = label
			if dir := rl.Repos[label]; !filepath.IsAbs(dir) {
				return fmt.Errorf("%s.repos.%s: %q is not an absolute path (~ is expanded)", where, label, dir)
			}
		}
	}
	return nil
}

// repoFor is the repository an issue's work happens in: its team's.
func (c Config) repoFor(key string) (string, error) {
	team, _, _ := strings.Cut(key, "-")
	return c.repoForTeams([]string{team})
}

// repoForTeams is the repository work of these teams happens in: the
// one repos names for them, when it names one and the same for every
// team, else the one owl runs in. owl merges several workspaces into
// one list, and a team with a repository of its own opens there from
// any list, so one company's work never lands in another's repository.
func (c Config) repoForTeams(teams []string) (string, error) {
	if dir, team, ok := c.sharedRepo(teams); ok {
		repo, err := mainRepo(dir)
		if err != nil {
			return "", fmt.Errorf("repos.%s: %s is not a git repository", team, dir)
		}
		return repo, nil
	}
	repo, err := mainRepo(".")
	if err != nil {
		return "", errors.New("not inside a git repository (default_repo makes owl work from anywhere)")
	}
	return repo, nil
}

// sharedRepo is the directory repos names for every one of the teams,
// and the first team, for an error to name; ok is false when there are
// no teams, or one is not named, or two are named different ones.
func (c Config) sharedRepo(teams []string) (dir, team string, ok bool) {
	for i, t := range teams {
		d, named := c.Repos[strings.ToUpper(t)]
		if !named || (i > 0 && d != dir) {
			return "", "", false
		}
		if i == 0 {
			dir, team = d, strings.ToUpper(t)
		}
	}
	return dir, team, dir != ""
}

var colorRe = regexp.MustCompile(`^(#[0-9a-fA-F]{6}|[0-9]{1,3})$`)

// validColor accepts what lipgloss.Color renders: 0-255 or #rrggbb.
func validColor(s string) bool {
	if !colorRe.MatchString(s) {
		return false
	}
	if s[0] == '#' {
		return true
	}
	n, _ := strconv.Atoi(s)
	return n <= 255
}

// expandHome turns a leading ~ into the home directory. YAML has no
// shell, so users writing `~/.local/bin/...` expect this.
func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return home + p[1:]
		}
	}
	return p
}

// runConfig implements `owl config init | path`, writing results
// to w.
func runConfig(args []string, w io.Writer) error {
	if len(args) == 0 {
		return usageError("config: expected init or path")
	}
	switch args[0] {
	case "path":
		path, err := configPath()
		if err != nil {
			return err
		}
		fmt.Fprintln(w, path)
		return nil
	case "init":
		path, err := configPath()
		if err != nil {
			return err
		}
		if _, err := os.Stat(path); err == nil {
			return fmt.Errorf("%s already exists", path)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(configTemplate), 0o644); err != nil {
			return err
		}
		fmt.Fprintln(w, path)
		return nil
	}
	return usageError("config: unknown subcommand " + args[0])
}
