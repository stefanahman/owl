package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The template is the user-facing documentation of the defaults, so
// the two must never drift apart.
func TestTemplateMatchesDefaults(t *testing.T) {
	got, err := parseConfig([]byte(configTemplate))
	if err != nil {
		t.Fatalf("template does not parse: %v", err)
	}
	if want := defaultConfig(); !reflect.DeepEqual(got, want) {
		t.Errorf("template parses to\n%+v\nwant defaults\n%+v", got, want)
	}
}

func TestParseConfigOverlaysDefaults(t *testing.T) {
	cfg, err := parseConfig([]byte(`
tmux:
  session: reviews
theme:
  done: "#00ff00"
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Tmux.Session != "reviews" {
		t.Errorf("tmux.session = %q, want reviews", cfg.Tmux.Session)
	}
	if cfg.Tmux.KeepaliveWindow != "scratch" {
		t.Errorf("tmux.keepalive_window = %q, want default scratch", cfg.Tmux.KeepaliveWindow)
	}
	if cfg.Theme.Done != "#00ff00" || cfg.Theme.Working != "#dbbc7f" {
		t.Errorf("theme = %+v, want done overridden and working default", cfg.Theme)
	}
	if got := len(cfg.Agent.LinkLocal); got != 3 {
		t.Errorf("agent.link_local has %d entries, want the 3 defaults", got)
	}
}

func TestBindings(t *testing.T) {
	cfg, err := parseConfig([]byte(`
bindings:
  pr:
    - key: d
      name: Dependabot
      prompt: "/owl:dependabot {pr}"
    - key: l
      name: Linear
      pattern: 'PROJ-\d+'
      url: https://tracker.example/{id}
    - key: [b, B]
      name: CI
      url: https://ci.example/{repo}/{pr}/{branch}?from={url}
  issue:
    - key: p
      name: Continue
      prompt: "Continue {key} on {branch}"
      when: conversation
    - key: l
      name: Ticket
      url: "{url}"
`))
	if err != nil {
		t.Fatal(err)
	}
	// The shipped f comes first, the user's follow in their order.
	var names []string
	for _, b := range cfg.Bindings.PR {
		names = append(names, b.Name)
	}
	if want := []string{"check feedback", "Dependabot", "Linear", "CI"}; !reflect.DeepEqual(names, want) {
		t.Errorf("pr bindings = %v, want %v", names, want)
	}
	if f := cfg.Bindings.PR[0]; f.Key[0] != "f" || f.When != whenConversation || f.Prompt != feedbackPrompt {
		t.Errorf("shipped f = %+v", f)
	}
	pr := &PR{Number: 42, Title: "fix PROJ-7 crash", HeadRefName: "fix/crash", URL: "https://gh/x/pull/42"}
	if text, ok := cfg.Bindings.PR[1].forPR("acme/app", pr); !ok || text != "/owl:dependabot 42" {
		t.Errorf("dependabot prompt: %q, %v", text, ok)
	}
	if url, ok := cfg.Bindings.PR[2].forPR("acme/app", pr); !ok || url != "https://tracker.example/PROJ-7" {
		t.Errorf("linear link: got %q, %v", url, ok)
	}
	if _, ok := cfg.Bindings.PR[2].forPR("acme/app", &PR{Title: "no ticket"}); ok {
		t.Error("a binding with a pattern should be a no-op when nothing matches")
	}
	if url, ok := cfg.Bindings.PR[3].forPR("acme/app", pr); !ok || url != "https://ci.example/acme/app/42/fix/crash?from=https://gh/x/pull/42" {
		t.Errorf("ci link: got %q, %v", url, ok)
	}
	// By key, not by index: the shipped bindings come first, so an
	// index here would move every time owl ships another one.
	byKey := func(list []Binding, key string) Binding {
		for _, b := range list {
			if len(b.Key) > 0 && b.Key[0] == key {
				return b
			}
		}
		t.Fatalf("no binding on %q in %+v", key, list)
		return Binding{}
	}
	is := &Issue{Key: "ENG-9", Title: "Fix the owl", Branch: "eng-9-fix-the-owl", URL: "https://linear.app/x/issue/ENG-9"}
	if text, ok := byKey(cfg.Bindings.Issue, "p").forIssue("acme/app", is); !ok || text != "Continue ENG-9 on eng-9-fix-the-owl" {
		t.Errorf("issue prompt: %q, %v", text, ok)
	}
	if url, ok := byKey(cfg.Bindings.Issue, "l").forIssue("acme/app", is); !ok || url != is.URL {
		t.Errorf("issue url: %q, %v", url, ok)
	}
	// The shipped review key is there, on both lists, and only where a
	// conversation exists to send it to.
	review := byKey(cfg.Bindings.Issue, "f")
	if review.When != whenConversation || !strings.Contains(review.Prompt, "failure mode") {
		t.Errorf("shipped issue f = %+v", review)
	}

	// A user's f replaces the shipped one, in place.
	cfg, err = parseConfig([]byte("bindings:\n  pr:\n    - key: f\n      name: mine\n      prompt: again\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Bindings.PR) != 1 || cfg.Bindings.PR[0].Name != "mine" || cfg.Bindings.PR[0].When != "" {
		t.Errorf("f replaced: %+v", cfg.Bindings.PR)
	}
	// The same key may mean different things on the two lists.
	if _, err := parseConfig([]byte("bindings:\n  pr:\n    - {key: x, name: a, url: https://a}\n  issue:\n    - {key: x, name: b, url: https://b}\n")); err != nil {
		t.Errorf("one key on both lists: %v", err)
	}
}

func TestParseConfigSaysWhereOldKeysMoved(t *testing.T) {
	for data, want := range map[string]string{
		"links:\n  - key: l\n    name: x\n    url: https://x\n": "links moved to bindings.pr",
		"keys:\n  feedback: f\n":                                "keys.feedback moved to bindings.pr",
		"agent:\n  feedback_prompt: x\n":                        "agent.feedback_prompt moved to bindings.pr",
	} {
		_, err := parseConfig([]byte(data))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %q", data, err, want)
		}
	}
}

func TestParseConfigKeys(t *testing.T) {
	cfg, err := parseConfig([]byte("keys:\n  quit: x\n  yank: [Y, ctrl+y]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg.Keys.Quit, keyNames{"x"}) {
		t.Errorf("scalar key: got %v, want [x]", cfg.Keys.Quit)
	}
	if !reflect.DeepEqual(cfg.Keys.Yank, keyNames{"Y", "ctrl+y"}) {
		t.Errorf("list key: got %v, want [Y ctrl+y]", cfg.Keys.Yank)
	}
	if !reflect.DeepEqual(cfg.Keys.Up, keyNames{"up", "k"}) {
		t.Errorf("untouched action lost its default: %v", cfg.Keys.Up)
	}
}

func TestKeyLabel(t *testing.T) {
	cases := map[string]keyNames{
		"↑/k":  {"up", "k"},
		"↵":    {"enter"},
		"q":    {"q", "ctrl+c"},
		"pgdn": {"pgdown", "ctrl+d"},
		"g":    {"g", "home"},
		"l/L":  {"l", "L"},
	}
	for want, keys := range cases {
		if got := keys.label(); got != want {
			t.Errorf("%v.label() = %q, want %q", keys, got, want)
		}
	}
}

func TestParseConfigEmptyIsDefaults(t *testing.T) {
	for _, data := range []string{"", "\n", "# only a comment\n"} {
		cfg, err := parseConfig([]byte(data))
		if err != nil {
			t.Fatalf("%q: %v", data, err)
		}
		if !reflect.DeepEqual(cfg, defaultConfig()) {
			t.Errorf("%q: got %+v, want defaults", data, cfg)
		}
	}
}

func TestParseConfigRejects(t *testing.T) {
	cases := map[string]string{
		"unknown key":            "tmux:\n  sesion: x\n",
		"empty session":          "tmux:\n  session: ''\n",
		"absolute worktrees":     "worktrees_dir: /tmp/wt\n",
		"repo root worktrees":    "worktrees_dir: .\n",
		"parent worktrees":       "worktrees_dir: ../wt\n",
		"hidden parent":          "worktrees_dir: wt/../../x\n",
		"bad colour":             "theme:\n  done: green\n",
		"colour out of range":    "theme:\n  done: \"256\"\n",
		"bad on_open":            "on_open: close\n",
		"not a mapping":          "- a\n- b\n",
		"unbound action":         "keys:\n  quit: []\n",
		"empty key name":         "keys:\n  quit: ''\n",
		"key bound twice":        "keys:\n  quit: r\n",
		"binding without name":   "bindings:\n  pr:\n    - key: l\n      url: https://x\n",
		"binding without action": "bindings:\n  pr:\n    - key: l\n      name: x\n",
		"binding both actions":   "bindings:\n  pr:\n    - key: l\n      name: x\n      url: https://x\n      prompt: y\n",
		"binding without key":    "bindings:\n  pr:\n    - name: x\n      url: https://x\n",
		"binding bad regexp":     "bindings:\n  pr:\n    - key: l\n      name: x\n      pattern: '('\n      url: https://x/{id}\n",
		"binding id no pattern":  "bindings:\n  pr:\n    - key: l\n      name: x\n      prompt: \"see {id}\"\n",
		"binding bad when":       "bindings:\n  pr:\n    - key: l\n      name: x\n      prompt: y\n      when: always\n",
		"binding key collides":   "bindings:\n  pr:\n    - key: q\n      name: x\n      url: https://x\n",
		"bindings collide":       "bindings:\n  pr:\n    - {key: l, name: a, url: https://a}\n    - {key: l, name: b, url: https://b}\n",
		"issue binding collides": "bindings:\n  issue:\n    - {key: s, name: a, url: https://a}\n",
	}
	for name, data := range cases {
		if _, err := parseConfig([]byte(data)); err == nil {
			t.Errorf("%s: expected an error for %q", name, data)
		}
	}
	if _, err := parseConfig([]byte("worktrees_dir: ..hidden\n")); err != nil {
		t.Errorf("..hidden is a valid directory name: %v", err)
	}
}

func TestParseConfigExpandsHome(t *testing.T) {
	t.Setenv("HOME", "/home/owl")
	cfg, err := parseConfig([]byte("default_repo: ~/src/app\nhooks:\n  after_open: ~/bin/focus\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DefaultRepo != "/home/owl/src/app" || cfg.Hooks.AfterOpen.For("tmux") != "/home/owl/bin/focus" {
		t.Errorf("got default_repo=%q after_open=%q", cfg.DefaultRepo, cfg.Hooks.AfterOpen)
	}
}

func TestConfigPath(t *testing.T) {
	t.Setenv("HOME", "/home/owl")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("OWL_CONFIG", "")
	assertPath := func(want string) {
		t.Helper()
		got, err := configPath()
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("configPath() = %q, want %q", got, want)
		}
	}
	assertPath("/home/owl/.config/owl/config.yaml")
	t.Setenv("XDG_CONFIG_HOME", "/xdg")
	assertPath("/xdg/owl/config.yaml")
	t.Setenv("OWL_CONFIG", "/explicit.yaml")
	assertPath("/explicit.yaml")
}

func TestLoadConfigMissingFileIsDefaults(t *testing.T) {
	t.Setenv("OWL_CONFIG", filepath.Join(t.TempDir(), "nope.yaml"))
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, defaultConfig()) {
		t.Errorf("got %+v, want defaults", cfg)
	}
}

func TestLoadConfigNamesFileInErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("bogus: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OWL_CONFIG", path)
	_, err := loadConfig()
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Errorf("error %v should name %s", err, path)
	}
}

func TestConfigInit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "config.yaml")
	t.Setenv("OWL_CONFIG", path)
	var out strings.Builder
	if err := runConfig([]string{"init"}, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != path+"\n" {
		t.Errorf("init printed %q, want the path", out.String())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != configTemplate {
		t.Error("init did not write the template")
	}
	if err := runConfig([]string{"init"}, io.Discard); err == nil {
		t.Error("second init should refuse to overwrite")
	}
}

func TestRunConfigUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"bogus"}, {"get"}, {"get", "a", "b"}} {
		err := runConfig(args, io.Discard)
		var ue usageError
		if !errors.As(err, &ue) {
			t.Errorf("%v: got %v, want a usageError", args, err)
		}
	}
}

// TestWindowsParseAndKeepTheirWords: a window is written the way it is
// spoken — 3d, 12h — and keeps that text, because the section header
// says it back and "72h" is nobody's idea of three days.
func TestWindowsParseAndKeepTheirWords(t *testing.T) {
	if got := defaultConfig().MergedWindow; got.Text != "3d" || got.D != 72*time.Hour {
		t.Errorf("default merged_window = %+v, want 3d", got)
	}
	if got := defaultConfig().DoneWindow; got.Text != "3d" || got.D != 72*time.Hour {
		t.Errorf("default done_window = %+v, want 3d", got)
	}
	for _, c := range []struct {
		text string
		want time.Duration
	}{
		{"1d", 24 * time.Hour},
		{"3d", 72 * time.Hour},
		{"0.5d", 12 * time.Hour},
		{"12h", 12 * time.Hour},
		{"90m", 90 * time.Minute},
	} {
		cfg, err := parseConfig([]byte("merged_window: " + c.text + "\n"))
		if err != nil {
			t.Errorf("merged_window: %s: %v", c.text, err)
			continue
		}
		if cfg.MergedWindow.D != c.want || cfg.MergedWindow.Text != c.text {
			t.Errorf("merged_window: %s parsed to %+v, want %s", c.text, cfg.MergedWindow, c.want)
		}
	}
	for _, bad := range []string{"3 days", "soon", "d", "3x", ""} {
		if _, err := parseConfig([]byte("done_window: " + strconv.Quote(bad) + "\n")); err == nil {
			t.Errorf("done_window: %q was accepted", bad)
		}
	}
}

// TestOnOpenDefaultsToAuto: the default follows the multiplexer (see
// TestOnOpenAutoFollowsTheMultiplexer); the four words parse, others
// don't.
func TestOnOpenDefaultsToAuto(t *testing.T) {
	if got := defaultConfig().OnOpen; got != "auto" {
		t.Errorf("default on_open = %q, want auto", got)
	}
	for _, word := range []string{"auto", "quit", "stay", "switch"} {
		if cfg, err := parseConfig([]byte("on_open: " + word + "\n")); err != nil || cfg.OnOpen != word {
			t.Errorf("on_open: %s: %v", word, err)
		}
	}
}

// TestLinearOneOrSeveral covers the two shapes `linear:` takes. A
// mapping is one workspace, which is what every config said before a
// second could be named; a list is several.
func TestLinearOneOrSeveral(t *testing.T) {
	one, err := parseConfig([]byte(`
linear:
  token: lin_key
  team: ENG
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(one.Linear) != 1 || one.Linear[0].Team != "ENG" || one.Linear[0].Token != "lin_key" {
		t.Fatalf("a mapping parsed to %+v, want one workspace", one.Linear)
	}
	// A lone workspace keeps the cache file it already fetched into, so
	// upgrading owl does not ask 1Password for a key it has.
	if got := one.Linear.cacheName(0); got != "linear" {
		t.Errorf("cacheName = %q, want linear", got)
	}

	several, err := parseConfig([]byte(`
linear:
  - name: stefanahman
    token: op://Private/linear-stefanahman/credential
    teams: [DEV, LIFE]
  - name: norrbrunn
    token: op://Private/linear-norrbrunn/credential
    teams: [NOR]
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(several.Linear) != 2 {
		t.Fatalf("a list parsed to %d workspaces, want 2", len(several.Linear))
	}
	// The gate spans every workspace: a branch carrying either one's key
	// is work of yours.
	want := []string{"DEV", "LIFE", "NOR"}
	if got := several.Linear.TeamKeys(); !reflect.DeepEqual(got, want) {
		t.Errorf("TeamKeys() = %v, want %v", got, want)
	}
	// And they cache apart, or the second would write over the first.
	if got := several.Linear.cacheName(1); got != "linear-norrbrunn" {
		t.Errorf("cacheName(1) = %q, want linear-norrbrunn", got)
	}
}

// TestLinearRefusesTheAmbiguous covers the two ways a list of
// workspaces cannot be told apart.
func TestLinearRefusesTheAmbiguous(t *testing.T) {
	for _, c := range []struct{ name, yaml, want string }{
		{"a workspace with no name", `
linear:
  - token: a
    teams: [DEV]
  - name: norrbrunn
    token: b
    teams: [NOR]
`, "needs a name"},
		{"two workspaces named alike", `
linear:
  - name: same
    token: a
    teams: [DEV]
  - name: same
    token: b
    teams: [NOR]
`, "named"},
		{"one team in two workspaces", `
linear:
  - name: stefanahman
    token: a
    teams: [DEV, LIFE]
  - name: norrbrunn
    token: b
    teams: [NOR, DEV]
`, "claimed by both"},
	} {
		_, err := parseConfig([]byte(c.yaml))
		if err == nil {
			t.Errorf("%s: parsed fine, want an error", c.name)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %q does not say %q", c.name, err, c.want)
		}
	}

	// A lone workspace is asked for neither a name nor a team.
	if _, err := parseConfig([]byte("linear:\n  token: lin_key\n")); err != nil {
		t.Errorf("one nameless workspace: %v", err)
	}
}

// repos sends a team's issues to its own repository. The keys are team
// keys in any case, the paths are absolute after ~, and a team no
// workspace names is a typo.
func TestReposRouteTeamsToRepositories(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := parseConfig([]byte("linear:\n  team: OPS\nrepos:\n  ops: ~/src/infrastructure\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := cfg.Repos["OPS"], filepath.Join(home, "src/infrastructure"); got != want {
		t.Errorf("repos.OPS = %q, want %q", got, want)
	}
	for _, c := range []struct{ yaml, want string }{
		{"linear:\n  team: OPS\nrepos:\n  OPS: src/infrastructure\n", "not an absolute path"},
		{"linear:\n  team: OPS\nrepos:\n  ENG: /src/app\n", "no Linear workspace names that team"},
		{"repos:\n  ops: /a\n  OPS: /b\n", "named twice"},
	} {
		if _, err := parseConfig([]byte(c.yaml)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want an error saying %q", c.yaml, err, c.want)
		}
	}
}

// repo_labels routes a workspace's issues by a label in a group. It is
// the workspace's own, a team repos names keeps its repository, and a
// map owl could not route by is refused when the config is read.
func TestRepoLabelsRouteByLabel(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := parseConfig([]byte(`
linear:
  - name: personal
    teams: [DEV, LIFE]
    repo_labels:
      group: Repo
      repos:
        owl: ~/src/owl
        App: /src/app
  - name: company
    teams: [NOR]
repos:
  LIFE: /src/life
`))
	if err != nil {
		t.Fatal(err)
	}
	rl, where, ok := cfg.labelRoute("DEV-106")
	if !ok || where != "linear[personal].repo_labels" || rl.Group != "Repo" {
		t.Fatalf("DEV-106 routes by %+v at %q, %v", rl, where, ok)
	}
	if got, ok := rl.dir("owl"); !ok || got != filepath.Join(home, "src/owl") {
		t.Errorf("owl maps to %q, %v; want ~ expanded", got, ok)
	}
	// Linear ignores a label's case, so the map does too.
	if got, ok := rl.dir("app"); !ok || got != "/src/app" {
		t.Errorf("app maps to %q, %v", got, ok)
	}
	for _, label := range []string{"", "mobile"} {
		if got, ok := rl.dir(label); ok {
			t.Errorf("label %q maps to %q", label, got)
		}
	}
	if got := rl.labels(); !slices.Equal(got, []string{"App", "owl"}) {
		t.Errorf("labels() = %v", got)
	}
	// repos wins for a team it names, even in a workspace with a label
	// map; a workspace without a map routes nothing by label.
	for _, key := range []string{"LIFE-3", "NOR-7", "ZZZ-1"} {
		if _, _, ok := cfg.labelRoute(key); ok {
			t.Errorf("%s routes by label", key)
		}
	}
	// A lone workspace that names no team takes every key.
	lone, err := parseConfig([]byte("linear:\n  repo_labels: {group: Repo, repos: {app: /src/app}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, where, ok := lone.labelRoute("ENG-1"); !ok || where != "linear.repo_labels" {
		t.Errorf("a lone workspace's ENG-1: %q, %v", where, ok)
	}

	for _, c := range []struct{ yaml, want string }{
		{"linear:\n  repo_labels: {repos: {app: /src/app}}\n", "linear.repo_labels.group: name the label group"},
		{"linear:\n  repo_labels: {group: Repo}\n", "linear.repo_labels.repos: map at least one label of Repo"},
		{"linear:\n  repo_labels: {group: Repo, repos: {app: src/app}}\n", `linear.repo_labels.repos.app: "src/app" is not an absolute path`},
		{"linear:\n  repo_labels: {group: Repo, repos: {app: /a, App: /b}}\n", "App and app are one label to Linear"},
		// Maps no issue ever reaches.
		{"linear:\n  - {name: a, repo_labels: {group: Repo, repos: {app: /src/app}}}\n  - {name: b, teams: [NOR]}\n", "linear[a].repo_labels: linear[a] names no team"},
		{"linear:\n  teams: [DEV]\n  repo_labels: {group: Repo, repos: {app: /src/app}}\nrepos:\n  DEV: /src/dev\n", "linear.repo_labels: repos names every team of linear, and repos wins"},
	} {
		if _, err := parseConfig([]byte(c.yaml)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want an error saying %q", c.yaml, err, c.want)
		}
	}
}

// TestPRAsked: without pr.teams, a request to any team you are in is a
// request to you, as GitHub's review-requested:@me has it. With them,
// only those teams' requests count beside your own — a maintainer of
// every team is a member of every team, and their requests are not
// all one person's to review.
func TestPRAsked(t *testing.T) {
	if got := (PRConfig{}).Asked(); got != "(review-requested:@me OR reviewed-by:@me) -author:@me" {
		t.Errorf("no teams: %q", got)
	}
	// An empty list is a list: no team's request is one to you.
	if got := (PRConfig{Teams: []string{}}).Asked(); got != "(user-review-requested:@me OR reviewed-by:@me) -author:@me" {
		t.Errorf("no team of yours: %q", got)
	}
	got := PRConfig{Teams: []string{"acme/web", "acme/api"}}.Asked()
	want := "(user-review-requested:@me OR reviewed-by:@me OR team-review-requested:acme/web OR team-review-requested:acme/api) -author:@me"
	if got != want {
		t.Errorf("teams:\n got %q\nwant %q", got, want)
	}
}

// TestParseConfigTeams: a team is named as GitHub's search names one,
// org/slug, since a list may span several orgs and a slug alone
// belongs to none of them.
func TestParseConfigTeams(t *testing.T) {
	cfg, err := parseConfig([]byte("pr:\n  teams: [acme/web, acme/api]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.PR.Teams, []string{"acme/web", "acme/api"}) {
		t.Errorf("pr.teams = %v", cfg.PR.Teams)
	}
	// Written, the list is a list whatever it holds: empty, or with
	// every entry commented out, it names no team. Only unset is every
	// team you are in.
	byName := "(user-review-requested:@me OR reviewed-by:@me) -author:@me"
	every := "(review-requested:@me OR reviewed-by:@me) -author:@me"
	for doc, want := range map[string]string{
		"pr:\n  teams: []\n":                byName,
		"pr:\n  teams:\n":                   byName,
		"pr:\n  teams:\n    # - acme/web\n": byName,
		"pr: {}\n":                          every,
		"pr:\n  owners: [acme]\n":           every,
	} {
		cfg, err := parseConfig([]byte(doc))
		if err != nil {
			t.Fatalf("%q: %v", doc, err)
		}
		if got := cfg.PR.Asked(); got != want {
			t.Errorf("%q asks %q, want %q", doc, got, want)
		}
	}
	// Anything but a name would go into the query as an operator, and
	// GitHub answers a term it cannot read with no rows at all.
	for _, bad := range []string{"web", "acme/", "/web", "acme/web/x", "@acme/web",
		"acme/web)", "acme/web,api", "acme/*", "acme/web OR x", "acme/web\nOR x"} {
		if _, err := parseConfig([]byte("pr:\n  teams: [\"" + bad + "\"]\n")); err == nil || !strings.Contains(err.Error(), "pr.teams") {
			t.Errorf("pr.teams %q: %v, want an error naming pr.teams", bad, err)
		}
	}
}

// A project has teams rather than a key, and goes where repos sends all
// of them: to one repository named for every team, else where owl runs.
func TestSharedRepo(t *testing.T) {
	c := Config{Repos: map[string]string{"ENG": "/src/app", "WEB": "/src/app", "OPS": "/src/infrastructure"}}
	for _, tc := range []struct {
		teams []string
		want  string
	}{
		{[]string{"ENG"}, "/src/app"},
		{[]string{"eng", "WEB"}, "/src/app"},
		{[]string{"ENG", "OPS"}, ""},
		{[]string{"ENG", "DATA"}, ""},
		{[]string{"DATA"}, ""},
		{nil, ""},
	} {
		if got, _, _ := c.sharedRepo(tc.teams); got != tc.want {
			t.Errorf("sharedRepo(%v) = %q, want %q", tc.teams, got, tc.want)
		}
	}
}
