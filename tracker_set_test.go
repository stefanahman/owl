package main

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// stubTracker is a workspace's worth of canned answers. The set does
// no HTTP of its own — it composes Trackers — so this is the level the
// merging and the routing are tested at.
type stubTracker struct {
	issues   []Issue
	projects []Project
	err      error // when set, every read fails with it
	created  []string
	team     string
	claim    Claimed  // what Claim answers
	claims   []string // the keys it was asked to claim
	labels   []string // "<key> <group>/<name>", what Label was asked to add
}

func (s *stubTracker) Issues() ([]Issue, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.issues, nil
}
func (s *stubTracker) Done(time.Time) ([]Issue, error)      { return s.Issues() }
func (s *stubTracker) Cancelled(time.Time) ([]Issue, error) { return s.Issues() }
func (s *stubTracker) Projects() ([]Project, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.projects, nil
}
func (s *stubTracker) DoneProjects(time.Time) ([]Project, error) { return s.Projects() }
func (s *stubTracker) Project(id string) (Project, error) {
	if s.err != nil {
		return Project{}, s.err
	}
	for _, p := range s.projects {
		if p.ID == id || p.SlugID == id {
			return p, nil
		}
	}
	// Linear answers a project of another workspace, and a name, with an
	// error rather than an empty value (measured 2026-10-20).
	return Project{}, errEntityNotFound
}

// errEntityNotFound is what Linear says for a project it does not have.
var errEntityNotFound = errors.New("linear: Entity not found: Project")

func (s *stubTracker) ProjectIssues(id string) ([]Issue, error) {
	if s.err != nil {
		return nil, s.err
	}
	var out []Issue
	for _, i := range s.issues {
		if i.Project.ID == id {
			out = append(out, i)
		}
	}
	return out, nil
}
func (s *stubTracker) Issue(key string) (Issue, error) {
	if s.err != nil {
		return Issue{}, s.err
	}
	for _, i := range s.issues {
		if i.Key == key {
			return i, nil
		}
	}
	return Issue{}, nil
}
func (s *stubTracker) Create(title string) (Issue, error) {
	if s.err != nil {
		return Issue{}, s.err
	}
	s.created = append(s.created, title)
	return Issue{Key: s.team + "-1", Title: title}, nil
}
func (s *stubTracker) Claim(key string) (Claimed, error) {
	if s.err != nil {
		return Claimed{}, s.err
	}
	s.claims = append(s.claims, key)
	return s.claim, nil
}
func (s *stubTracker) Label(key, group, name string) error {
	if s.err != nil {
		return s.err
	}
	s.labels = append(s.labels, key+" "+group+"/"+name)
	return nil
}

func issueAt(key, iso string) Issue {
	t, _ := time.Parse(time.RFC3339, iso)
	return Issue{ID: "uuid-" + key, Key: key, Title: key, UpdatedAt: t}
}

func projectAt(id, name, iso string) Project {
	t, _ := time.Parse(time.RFC3339, iso)
	return Project{ID: id, Name: name, UpdatedAt: t}
}

// twoWorkspaces is a set over a personal workspace with two teams and
// a company one with a third, the shape this was built for.
func twoWorkspaces(a, b *stubTracker, notify func(string)) trackerSet {
	return trackerSet{
		notify: notify,
		workspaces: []workspaceTracker{
			{name: "stefanahman", teams: []string{"DEV", "LIFE"}, tracker: a},
			{name: "norrbrunn", teams: []string{"NOR"}, tracker: b},
		},
	}
}

// TestSetMergesNewestFirst is the promise every list makes and the one
// concatenating two sorted answers breaks.
func TestSetMergesNewestFirst(t *testing.T) {
	a := &stubTracker{issues: []Issue{
		issueAt("DEV-12", "2026-09-10T10:00:00Z"),
		issueAt("LIFE-3", "2026-09-01T10:00:00Z"),
	}}
	b := &stubTracker{issues: []Issue{
		issueAt("NOR-7", "2026-09-14T10:00:00Z"),
		issueAt("NOR-2", "2026-09-05T10:00:00Z"),
	}}
	got, err := twoWorkspaces(a, b, nil).Issues()
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, i := range got {
		keys = append(keys, i.Key)
	}
	want := []string{"NOR-7", "DEV-12", "NOR-2", "LIFE-3"}
	if !reflect.DeepEqual(keys, want) {
		t.Errorf("merged order = %v, want %v", keys, want)
	}
	// Every row knows where it came from; a project row is told by this
	// or not at all.
	for _, i := range got {
		if i.Workspace == "" {
			t.Errorf("%s carries no workspace", i.Key)
		}
	}
	if got[0].Workspace != "norrbrunn" || got[1].Workspace != "stefanahman" {
		t.Errorf("workspaces = %q, %q", got[0].Workspace, got[1].Workspace)
	}
}

// TestSetShowsWhatAnswered is the partial answer: one workspace's key
// has expired, and the other's issues are still worth seeing.
func TestSetShowsWhatAnswered(t *testing.T) {
	a := &stubTracker{issues: []Issue{issueAt("DEV-12", "2026-09-10T10:00:00Z")}}
	b := &stubTracker{err: errors.New("Linear refused the API key")}
	var said []string
	got, err := twoWorkspaces(a, b, func(s string) { said = append(said, s) }).Issues()
	if err != nil {
		t.Fatalf("one workspace failing failed the list: %v", err)
	}
	if len(got) != 1 || got[0].Key != "DEV-12" {
		t.Errorf("issues = %+v, want the one workspace that answered", got)
	}
	if len(said) != 1 || !strings.Contains(said[0], "norrbrunn") {
		t.Errorf("notify said %v, want the workspace that failed named", said)
	}
}

// TestSetFailsWhenAllFail: a list with nothing in it and no error
// would read as "no issues", which is a different thing entirely.
func TestSetFailsWhenAllFail(t *testing.T) {
	a := &stubTracker{err: errors.New("boom a")}
	b := &stubTracker{err: errors.New("boom b")}
	_, err := twoWorkspaces(a, b, nil).Issues()
	if err == nil {
		t.Fatal("every workspace failed and the list did not")
	}
	for _, want := range []string{"stefanahman", "norrbrunn"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %s", err, want)
		}
	}
}

// TestSetRoutesByTeam: DEV-12 is asked of the workspace that claims
// DEV, and nothing is asked of the other.
func TestSetRoutesByTeam(t *testing.T) {
	a := &stubTracker{issues: []Issue{issueAt("LIFE-3", "2026-09-01T10:00:00Z")}}
	b := &stubTracker{issues: []Issue{issueAt("NOR-7", "2026-09-14T10:00:00Z")}}
	set := twoWorkspaces(a, b, nil)

	got, err := set.Issue("LIFE-3")
	if err != nil {
		t.Fatal(err)
	}
	if got.Key != "LIFE-3" || got.Workspace != "stefanahman" {
		t.Errorf("LIFE-3 came back as %+v", got)
	}
	got, err = set.Issue("NOR-7")
	if err != nil {
		t.Fatal(err)
	}
	if got.Workspace != "norrbrunn" {
		t.Errorf("NOR-7 came from %q", got.Workspace)
	}
	// A claim writes, so it goes to the one workspace and no other.
	if _, err := set.Claim("NOR-7"); err != nil || len(a.claims) != 0 || !reflect.DeepEqual(b.claims, []string{"NOR-7"}) {
		t.Errorf("Claim(NOR-7) reached %q and %q, %v", a.claims, b.claims, err)
	}
	// So does a label: the group it sits in is that workspace's.
	if err := set.Label("LIFE-3", "Repo", "life"); err != nil || len(b.labels) != 0 || !reflect.DeepEqual(a.labels, []string{"LIFE-3 Repo/life"}) {
		t.Errorf("Label(LIFE-3) reached %q and %q, %v", a.labels, b.labels, err)
	}
	// A team no workspace claims is asked of each rather than refused:
	// the key can be real and `teams` simply incomplete.
	if _, ok := set.forKey("ZZZ-1"); ok {
		t.Error("an unclaimed team routed somewhere")
	}
	// Its label too: the workspace without the issue refuses, the one
	// with it takes the label, and when none takes it the refusals come
	// back.
	without := &stubTracker{err: errors.New("Entity not found: Issue")}
	with := &stubTracker{}
	if err := twoWorkspaces(without, with, nil).Label("ZZZ-1", "Repo", "app"); err != nil || !reflect.DeepEqual(with.labels, []string{"ZZZ-1 Repo/app"}) {
		t.Errorf("Label(ZZZ-1) reached %q, %v", with.labels, err)
	}
	if err := twoWorkspaces(without, without, nil).Label("ZZZ-1", "Repo", "app"); err == nil || !strings.Contains(err.Error(), "Entity not found") {
		t.Errorf("Label(ZZZ-1) with no workspace holding it: %v", err)
	}
}

// TestSetFindsAProjectWhereverItIs: a project is a UUID or a slug and
// says nothing about which workspace it lives in, so each is asked in
// turn — and an empty answer is not the answer.
func TestSetFindsAProjectWhereverItIs(t *testing.T) {
	a := &stubTracker{projects: []Project{projectAt("p-a", "Saga", "2026-09-10T10:00:00Z")}}
	b := &stubTracker{projects: []Project{projectAt("p-b", "The Vake", "2026-09-14T10:00:00Z")}}
	set := twoWorkspaces(a, b, nil)

	got, err := set.Project("p-b")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "The Vake" || got.Workspace != "norrbrunn" {
		t.Errorf("project = %+v, want The Vake from norrbrunn", got)
	}
	// One that exists nowhere is every workspace's error, and nothing.
	if got, err := set.Project("nope"); err == nil || got.ID != "" {
		t.Errorf("a missing project = %+v, %v", got, err)
	}
}

// Asked for one project, every workspace but its own answers with an
// error, and that is the expected answer rather than a failure: the set
// says nothing while a workspace has the project, and hands the errors
// back, still without a notification, only when none does. findProject
// then falls back to the names, as it always has.
func TestSetLooksUpAProjectQuietly(t *testing.T) {
	other := &stubTracker{err: errEntityNotFound}
	is := issueAt("NOR-1", "2026-09-14T10:00:00Z")
	is.Project.ID = "p-b"
	own := &stubTracker{projects: []Project{projectAt("p-b", "The Vake", "2026-09-14T10:00:00Z")}, issues: []Issue{is}}
	var said []string
	notify := func(s string) { said = append(said, s) }

	set := twoWorkspaces(other, own, notify)
	if p, err := set.Project("p-b"); err != nil || p.Workspace != "norrbrunn" {
		t.Errorf("Project = %+v, %v", p, err)
	}
	if issues, err := set.ProjectIssues("p-b"); err != nil || len(issues) != 1 {
		t.Errorf("ProjectIssues = %+v, %v", issues, err)
	}
	if len(said) != 0 {
		t.Errorf("a project one workspace has notified %q", said)
	}

	set = twoWorkspaces(other, &stubTracker{err: errEntityNotFound}, notify)
	_, err := set.Project("unfold")
	if err == nil || !strings.Contains(err.Error(), "stefanahman") || !strings.Contains(err.Error(), "norrbrunn") {
		t.Errorf("a project no workspace has: %v, want each workspace's error", err)
	}
	if len(said) != 0 {
		t.Errorf("a project no workspace has notified %q; the caller decides what it means", said)
	}
}

// TestSetMergesProjectsNewestFirst covers the other merged list, whose
// rows carry no key to say where they came from.
func TestSetMergesProjectsNewestFirst(t *testing.T) {
	a := &stubTracker{projects: []Project{projectAt("p-a", "Saga", "2026-09-10T10:00:00Z")}}
	b := &stubTracker{projects: []Project{projectAt("p-b", "The Vake", "2026-09-14T10:00:00Z")}}
	got, err := twoWorkspaces(a, b, nil).Projects()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "The Vake" || got[0].Workspace != "norrbrunn" {
		t.Fatalf("projects = %+v", got)
	}
	if got[1].Workspace != "stefanahman" {
		t.Errorf("second project came from %q", got[1].Workspace)
	}
}

// TestTitleNamesTheWorkspaces: the issue and project lists are not
// scoped by a repo, so with several workspaces the title names every
// one, in the order Tab visits them, with the one showing lit and the
// rest dim — where you are, and where else there is to go.
func TestTitleNamesTheWorkspaces(t *testing.T) {
	two := Config{Linear: LinearWorkspaces{{Name: "stefanahman"}, {Name: "norrbrunn"}}}
	m := model{cfg: two, kind: "project", width: 120, onlyWorkspace: "norrbrunn"}
	raw := m.titleLine("acme/app")
	title := stripANSI(raw)
	if strings.Contains(title, "acme/app") {
		t.Errorf("the title names a repo over a workspace's list: %q", title)
	}
	if !strings.Contains(title, "owl · projects · stefanahman  norrbrunn") {
		t.Errorf("the title does not name both workspaces in order: %q", title)
	}
	if !strings.Contains(raw, styleTabCurrent.Render("norrbrunn")) || !strings.Contains(raw, styleDim.Render("stefanahman")) {
		t.Errorf("the title does not light norrbrunn and dim stefanahman: %q", raw)
	}

	// One workspace keeps the repo: it is the context you are standing
	// in, and a lone workspace is often not even named.
	one := model{cfg: Config{Linear: LinearWorkspaces{{}}}, kind: "project", width: 120}
	if got := one.titleLine("acme/app"); !strings.Contains(got, "acme/app") {
		t.Errorf("one workspace lost the repo from its title: %q", got)
	}

	// And the PR list is repo-scoped whatever the tracker holds.
	pr := model{cfg: two, kind: "pr", width: 120}
	if got := pr.titleLine("acme/app"); !strings.Contains(got, "acme/app") {
		t.Errorf("the PR list lost its repo: %q", got)
	}
}

// twoWorkspaceProjects is the fixture's projects split across the two
// workspaces of the personal config: the first two stefanahman's, the
// last two norrbrunn's.
func twoWorkspaceProjects() []Project {
	ps := fixtureProjects()
	for i := range ps {
		ps[i].Workspace = "stefanahman"
		if i >= 2 {
			ps[i].Workspace = "norrbrunn"
		}
	}
	return ps
}

func twoWorkspaceConfig() Config {
	cfg := defaultConfig()
	cfg.Linear = LinearWorkspaces{{Name: "stefanahman", Teams: []string{"DEV"}}, {Name: "norrbrunn", Teams: []string{"NOR"}}}
	return cfg
}

func tab(t *testing.T, m model) model {
	t.Helper()
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	return next.(model)
}

// shownProjects is the names of the project rows showing, in order.
func shownProjects(m model) []string {
	var names []string
	for _, row := range m.visibleProjectRows() {
		if row.project != nil {
			names = append(names, row.project.Name)
		}
	}
	return names
}

var (
	stefanahmanProjects = []string{"Background Indexer redesign", "Admin Console (BACKEND)"}
	norrbrunnProjects   = []string{"Endpoint Validation w. LLM readable errors", "Lint v2 — Deterministic harness"}
)

// TestTabStepsThroughWorkspaces: with several workspaces the project
// list shows one at a time, the first configured until Tab moves it,
// and Tab after the last comes back to the first — never all of them
// at once. The counts are the workspace's, not the desk's.
func TestTabStepsThroughWorkspaces(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	m := newProjectModel(twoWorkspaceConfig(), "acme/app", nil, nil)
	m.projects, m.ready, m.width, m.height = twoWorkspaceProjects(), true, 200, 30
	m.resizeViewport()
	if got := shownProjects(m); !reflect.DeepEqual(got, stefanahmanProjects) {
		t.Errorf("before Tab: %v, want stefanahman's two", got)
	}
	if got := stripANSI(m.projectCountsSummary()); !strings.HasPrefix(got, "2 projects") {
		t.Errorf("counts: %q, want 2 projects", got)
	}
	if h := m.keys.Pane.Help(); !m.keys.Pane.Enabled() || h.Key != "tab/shift+tab" || h.Desc != "next/previous Linear workspace" {
		t.Errorf("Tab's help reads %q %q, enabled %v", h.Key, h.Desc, m.keys.Pane.Enabled())
	}

	m = tab(t, m)
	if got := shownProjects(m); !reflect.DeepEqual(got, norrbrunnProjects) {
		t.Errorf("first Tab: %v, want norrbrunn's two", got)
	}
	m = tab(t, m)
	if got := shownProjects(m); !reflect.DeepEqual(got, stefanahmanProjects) {
		t.Errorf("second Tab: %v, want stefanahman's two again", got)
	}
}

// TestTabNarrowsTheIssueList: the same key on the issue list, which
// reads the same workspaces.
func TestTabNarrowsTheIssueList(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	mine := mkIssue("DEV-12", "yours", "dev-12-x", "In Progress", "started", 2, time.Hour)
	mine.Workspace = "stefanahman"
	theirs := mkIssue("NOR-7", "the company's", "nor-7-x", "In Progress", "started", 2, 2*time.Hour)
	theirs.Workspace = "norrbrunn"
	m := newIssueModel(twoWorkspaceConfig(), "acme/app", nil, nil)
	m.issues, m.ready, m.width, m.height = []Issue{mine, theirs}, true, 160, 30
	m.resizeViewport()

	keys := func(m model) []string {
		var out []string
		for _, row := range m.visibleIssueRows() {
			if row.issue != nil {
				out = append(out, row.issue.Key)
			}
		}
		return out
	}
	if got := keys(m); !reflect.DeepEqual(got, []string{"DEV-12"}) {
		t.Errorf("before Tab: %v, want stefanahman's DEV-12", got)
	}
	m = tab(t, m)
	if got := keys(m); !reflect.DeepEqual(got, []string{"NOR-7"}) {
		t.Errorf("after Tab: %v, want norrbrunn's NOR-7", got)
	}
	if got := stripANSI(m.issueCountsSummary()); !strings.HasPrefix(got, "1 open") {
		t.Errorf("counts: %q, want 1 open", got)
	}
}

// TestTabWithOneWorkspace: nothing to step through, so the key is off
// and out of the help, and the list stays whole.
func TestTabWithOneWorkspace(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	m := newProjectModel(defaultConfig(), "acme/app", nil, nil)
	m.projects, m.ready = fixtureProjects(), true
	if m.keys.Pane.Enabled() || m.keys.PaneBack.Enabled() {
		t.Error("one workspace: Tab or Shift+Tab is still live")
	}
	if m = tab(t, m); m.onlyWorkspace != "" || len(shownProjects(m)) != 4 {
		t.Errorf("one workspace: Tab narrowed the list to %q", m.onlyWorkspace)
	}
}

// TestTabRemembersTheWorkspace: the next start opens on the workspace
// Tab left, with the cursor on the row it was on there; a workspace the
// config no longer has opens on the first configured rather than on
// nothing.
func TestTabRemembersTheWorkspace(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	cfg := twoWorkspaceConfig()
	m := newProjectModel(cfg, "acme/app", nil, nil)
	m.projects, m.ready = twoWorkspaceProjects(), true
	m = tab(t, m) // norrbrunn
	m.moveCursor(1)
	m.persistCache()

	resumed := newProjectModel(cfg, "acme/app", nil, loadProjectCache())
	if resumed.onlyWorkspace != "norrbrunn" {
		t.Fatalf("resumed on %q, want norrbrunn", resumed.onlyWorkspace)
	}
	if p := resumed.selectedProject(); p == nil || p.Name != "Lint v2 — Deterministic harness" {
		t.Errorf("resumed cursor on %+v, want norrbrunn's second project", p)
	}

	cfg.Linear = LinearWorkspaces{{Name: "stefanahman"}, {Name: "work"}}
	if gone := newProjectModel(cfg, "acme/app", nil, loadProjectCache()); gone.onlyWorkspace != "stefanahman" {
		t.Errorf("a workspace no longer configured opened on %q, want the first, stefanahman", gone.onlyWorkspace)
	}
}

// TestEmptyWorkspaceSaysWhere: a workspace with nothing in it must not
// read as an empty desk, so the empty line names the workspace and the
// key to the next one.
func TestEmptyWorkspaceSaysWhere(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	m := newProjectModel(twoWorkspaceConfig(), "acme/app", nil, nil)
	m.projects, m.ready, m.width, m.height = twoWorkspaceProjects()[:2], true, 120, 30
	m.resizeViewport()
	m = tab(t, m) // norrbrunn, which holds none of these
	if got := stripANSI(m.View().Content); !strings.Contains(got, "no open projects of yours in norrbrunn — tab for the next workspace.") {
		t.Errorf("empty workspace reads:\n%s", got)
	}
}

// TestTabInADrillDoesNothing: a drilled project is one workspace
// already, and moving the list behind it would surprise on the way
// back.
func TestTabInADrillDoesNothing(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	m := newProjectModel(twoWorkspaceConfig(), "acme/app", nil, nil)
	m.projects, m.ready = twoWorkspaceProjects(), true
	m.drill = &m.projects[0]
	if m = tab(t, m); m.onlyWorkspace != "stefanahman" {
		t.Errorf("Tab in a drill moved the list to %q", m.onlyWorkspace)
	}
}

func shiftTab(t *testing.T, m model) model {
	t.Helper()
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	return next.(model)
}

// TestShiftTabStepsBack: Shift+Tab is Tab the other way, wrapping at
// either end. Three workspaces, because with two the two directions
// land in the same place.
func TestShiftTabStepsBack(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	cfg := defaultConfig()
	cfg.Linear = LinearWorkspaces{{Name: "a"}, {Name: "b"}, {Name: "c"}}
	m := newProjectModel(cfg, "acme/app", nil, nil)
	m.ready = true
	var got []string
	for _, step := range []func(*testing.T, model) model{shiftTab, shiftTab, shiftTab, tab, tab} {
		m = step(t, m)
		got = append(got, m.onlyWorkspace)
	}
	if want := []string{"c", "b", "a", "b", "c"}; !reflect.DeepEqual(got, want) {
		t.Errorf("from a, shift+tab ×3 then tab ×2 visits %v, want %v", got, want)
	}
}

// TestShiftTabSwitchesPanes: on the PR list there are two panes, and
// the other one is the other one whichever way round you go.
func TestShiftTabSwitchesPanes(t *testing.T) {
	m := newModel(defaultConfig(), "acme/app", nil)
	m.me = "me"
	m.prs = []PR{{Number: 1, Title: "theirs", HeadRefName: "a"}}
	m.mine = []PR{ownPR(9, "APPROVED", "SUCCESS", "MERGEABLE", 0, false)}
	m.width, m.height, m.ready = 140, 30, true
	m.resizeViewport()
	if m = shiftTab(t, m); !m.mineFocus {
		t.Error("shift+tab did not move to the mine pane")
	}
	if m = shiftTab(t, m); m.mineFocus {
		t.Error("shift+tab did not move back to the review pane")
	}
}
