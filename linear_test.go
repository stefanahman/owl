package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeLinear serves Linear's GraphQL shapes: the queries the tracker
// sends, answered from canned data, with the key checked.
type fakeLinear struct {
	t              *testing.T
	key            string
	queries        []string
	created        []string
	doneSince      string // the completedAt bound the last Done() sent
	cancelledSince string // the canceledAt bound the last Cancelled() sent

	projectLookups    int    // project(id:) calls, to prove open takes the cheap path
	doneProjectsSince string // the completedAt bound the last DoneProjects() sent

	// updates are the issueUpdate calls, "<id> <stateId> <assigneeId>"
	// with "-" for a field not sent; claimed is what they changed, so a
	// second claim reads the issue as the first one left it.
	updates []string
	claimed map[string]bool

	// labels is each issue's label in the Repo group, by key, as an issue
	// query answers it; labelled are the issueAddLabel calls, "<id>
	// <labelId>", and a label added stays on the issue. readOnly answers
	// a write as Linear answers a key without Write.
	labels   map[string]string
	labelled []string
	readOnly bool
}

// repoLabels are the labels the fake workspace's Repo group holds.
var repoLabels = []string{"app", "mobile", "tools"}

func (f *fakeLinear) handler(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != f.key {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"errors":[{"message":"Authentication required, not authenticated","extensions":{"code":"AUTHENTICATION_ERROR"}}]}`)
		return
	}
	var req struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		f.t.Errorf("bad request body: %v", err)
	}
	f.queries = append(f.queries, req.Query)
	issue := func(key, title, branch, state, stype string) map[string]any {
		n := map[string]any{"id": "uuid-" + key, "identifier": key, "title": title, "branchName": branch, "priority": 2, "priorityLabel": "High", "url": "https://linear.app/x/issue/" + key, "updatedAt": "2026-09-08T13:55:43.474Z", "state": map[string]string{"name": state, "type": stype}, "project": nil, "team": map[string]string{"key": "ENG"}}
		// GraphQL answers the fields asked for, and only those. Every issue
		// carries a label in no group, which no route may take for a Repo.
		if strings.Contains(req.Query, "labels { nodes { name parent { name } } }") {
			nodes := []any{map[string]any{"name": "Feature", "parent": nil}}
			if l := f.labels[key]; l != "" {
				nodes = append(nodes, map[string]any{"name": l, "parent": map[string]string{"name": "Repo"}})
			}
			n["labels"] = map[string]any{"nodes": nodes}
		}
		return n
	}
	// A project, as Linear sends it on the issues that belong to one.
	inProject := func(n map[string]any, slug, name string) map[string]any {
		n["project"] = map[string]string{"id": "uuid-" + slug, "name": name}
		return n
	}
	var data any
	switch {
	case strings.Contains(req.Query, "assignedIssues"):
		if !strings.Contains(req.Query, "orderBy: updatedAt") || !strings.Contains(req.Query, "pageInfo { hasNextPage endCursor }") {
			f.t.Errorf("issues query lacks the order or the page info: %s", req.Query)
		}
		// The filter travels as a variable; which one says whether this
		// is the open list or the done window.
		filter, _ := req.Variables["filter"].(map[string]any)
		state, _ := filter["state"].(map[string]any)
		stype, _ := state["type"].(map[string]any)
		var nodes []any
		page := map[string]any{"hasNextPage": false, "endCursor": nil}
		switch {
		case stype["eq"] == "completed":
			f.doneSince, _ = filter["completedAt"].(map[string]any)["gte"].(string)
			if f.doneSince == "" {
				f.t.Errorf("the done query carries no completedAt bound: %v", filter)
			}
			n := issue("ENG-4286", "Open update-customer fields", "eng-4286-open-update-customer", "Done", "completed")
			n["completedAt"] = "2026-09-09T09:00:00.000Z"
			nodes = []any{inProject(n, "5b16b5f4", "Endpoint Validation")}
		case typesAre(stype["in"], "canceled", "duplicate"):
			// The bound matters more here than anywhere: Linear takes an
			// `or:` of two windowed branches and then applies neither, so
			// a query without its own canceledAt would quietly return
			// everything ever cancelled.
			f.cancelledSince, _ = filter["canceledAt"].(map[string]any)["gte"].(string)
			if f.cancelledSince == "" {
				f.t.Errorf("the cancelled query carries no canceledAt bound: %v", filter)
			}
			n := issue("ENG-4287", "Drop the shadow validation", "eng-4287-drop-shadow-validation", "Cancelled", "canceled")
			n["canceledAt"] = "2026-09-09T12:00:00.000Z"
			// Linear gives Duplicate a state type of its own, and stamps
			// canceledAt on it as it does on a cancellation.
			d := issue("ENG-4288", "Shadow validation, again", "eng-4288-shadow-validation-again", "Duplicate", "duplicate")
			d["canceledAt"] = "2026-09-09T13:00:00.000Z"
			nodes = []any{n, d}
		case typesAre(stype["nin"], "completed", "canceled", "duplicate"):
			// Two pages of one: the client must follow the cursor.
			nodes, page = []any{inProject(issue("ENG-4159", "Address fuzzy match", "eng-4159-address-fuzzy-match", "In Review", "started"), "b00000000008", "Background Indexer redesign")}, map[string]any{"hasNextPage": true, "endCursor": "cursor-1"}
			if after, _ := req.Variables["after"].(string); after == "cursor-1" {
				nodes, page = []any{issue("ENG-4160", "Per-tenant override", "eng-4160-per-tenant-override", "Todo", "unstarted")}, map[string]any{"hasNextPage": false, "endCursor": nil}
			} else if after != "" {
				f.t.Errorf("issues query with an unknown cursor %q", after)
			}
		default:
			f.t.Errorf("assignedIssues with an unexpected filter: %v", filter)
		}
		data = map[string]any{"viewer": map[string]any{"assignedIssues": map[string]any{"nodes": nodes, "pageInfo": page}}}
	case strings.Contains(req.Query, "project(id: $id)"):
		// One lookup, not the whole filtered list: this is the path
		// `owl project open <id>` takes.
		f.projectLookups++
		switch id, _ := req.Variables["id"].(string); id {
		case "b00000000008", "uuid-b00000000008":
			data = map[string]any{"project": map[string]any{
				"id": "uuid-b00000000008", "name": "Background Indexer redesign", "slugId": "b00000000008",
				"url": "https://linear.app/x/project/b00000000008", "progress": 0.62, "scope": 127,
				"updatedAt": "2026-09-08T13:55:43.474Z",
				"status":    map[string]string{"name": "In Progress", "type": "started"},
				"lead":      map[string]string{"name": "Stefan Åhman"},
				"projectMilestones": map[string]any{"nodes": []any{
					map[string]any{"id": "ms-1", "name": "M3.5 — Downstream compatibility", "progress": 0.8},
				}},
			}}
		default:
			// Linear answers a name fragment with a null project, not an
			// error; the caller falls back to the list.
			data = map[string]any{"project": nil}
		}
		// GraphQL answers the fields asked for, and only those: the
		// project's teams come back when the query names them.
		if p, ok := data.(map[string]any)["project"].(map[string]any); ok && strings.Contains(req.Query, "teams { nodes { key } }") {
			p["teams"] = map[string]any{"nodes": []any{map[string]string{"key": "ENG"}}}
		}
	case strings.Contains(req.Query, "projects(first:"):
		// Lead or member, and nothing about issues: Linear's project-level
		// `issues: { some: … }` does not conjoin per issue, so owl asks
		// only what Linear can answer and derives the rest itself.
		for _, want := range []string{"lead: { isMe: { eq: true } }", "members: { isMe: { eq: true } }"} {
			if !strings.Contains(req.Query, want) {
				f.t.Errorf("projects query lacks %q: %s", want, req.Query)
			}
		}
		if strings.Contains(req.Query, "assignee:") {
			f.t.Errorf("the projects query still asks Linear about issues: %s", req.Query)
		}
		project := func(name, slug, state, stype string, progress float64, scope int, milestones []any) map[string]any {
			return map[string]any{
				"id": "uuid-" + slug, "name": name, "slugId": slug,
				"url":      "https://linear.app/x/project/" + slug,
				"progress": progress, "scope": scope, "updatedAt": "2026-09-08T13:55:43.474Z",
				"status":            map[string]string{"name": state, "type": stype},
				"lead":              map[string]string{"name": "Stefan Åhman"},
				"projectMilestones": map[string]any{"nodes": milestones},
			}
		}
		// `$since`, not "completedAt": the field is selected by both
		// queries, so only the variable tells the two apart.
		if strings.Contains(req.Query, "$since") {
			// The Done window. Its bound is recorded for the assertion.
			f.doneProjectsSince, _ = req.Variables["since"].(string)
			done := project("Rule-driven customer grouping", "b0000000000c", "Completed", "completed", 1, 16, nil)
			done["completedAt"] = time.Now().Add(-48 * time.Hour).UTC().Format(time.RFC3339)
			data = map[string]any{"projects": map[string]any{
				"nodes":    []any{done},
				"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
			}}
			break
		}
		// Two pages of one, both the user's: the client must follow the
		// cursor.
		milestone := func(name string, progress float64) map[string]any {
			return map[string]any{"id": "ms-" + name, "name": name, "progress": progress}
		}
		nodes, page := []any{project("Background Indexer redesign", "b00000000008", "In Progress", "started", 0.62, 127,
			[]any{milestone("M3.5 — Downstream compatibility", 0.8), milestone("M5 — Output evaluation", 0.1)})},
			map[string]any{"hasNextPage": true, "endCursor": "proj-1"}
		if after, _ := req.Variables["after"].(string); after == "proj-1" {
			nodes, page = []any{project("Raw-data JSON ingest", "b0000000000b", "Backlog", "backlog", 0.12, 12, nil)},
				map[string]any{"hasNextPage": false, "endCursor": nil}
		} else if after != "" {
			f.t.Errorf("projects query with an unknown cursor %q", after)
		}
		data = map[string]any{"projects": map[string]any{"nodes": nodes, "pageInfo": page}}
	case strings.Contains(req.Query, "states(filter: { type: { eq: \"started\" } })"):
		// A claim's read. The team's started states come In Review
		// first, as the live API sends them: the client must pick by
		// position, not take the first.
		me := map[string]any{"name": "Stefan Åhman", "isMe": true}
		anna := map[string]any{"name": "Anna Berg", "isMe": false}
		at := func(state, stype string, assignee any) map[string]any {
			return map[string]any{
				"state": map[string]string{"name": state, "type": stype}, "assignee": assignee,
				"team": map[string]any{"states": map[string]any{"nodes": []any{
					map[string]any{"id": "state-in-review", "name": "In Review", "position": 1002},
					map[string]any{"id": "state-in-progress", "name": "In Progress", "position": 2},
				}}},
			}
		}
		key, _ := req.Variables["id"].(string)
		var n map[string]any
		switch {
		case key == "ENG-4159":
			n = at("In Review", "started", me)
		case key == "ENG-4160" && f.claimed["uuid-ENG-4160"]:
			n = at("In Progress", "started", me)
		case key == "ENG-4160":
			n = at("Todo", "unstarted", nil)
		case key == "ENG-4161" && f.claimed["uuid-ENG-4161"]:
			n = at("In Progress", "started", anna)
		case key == "ENG-4161":
			n = at("Backlog", "backlog", anna)
		default:
			_, _ = io.WriteString(w, `{"errors":[{"message":"Entity not found: Issue","extensions":{"code":"INVALID_INPUT"}}]}`)
			return
		}
		n["id"] = "uuid-" + key
		data = map[string]any{"viewer": map[string]string{"id": "me-uuid"}, "issue": n}
	case strings.Contains(req.Query, "issueUpdate"):
		id, _ := req.Variables["id"].(string)
		input, _ := req.Variables["input"].(map[string]any)
		field := func(k string) string {
			if v, ok := input[k].(string); ok {
				return v
			}
			return "-"
		}
		f.updates = append(f.updates, id+" "+field("stateId")+" "+field("assigneeId"))
		if f.claimed == nil {
			f.claimed = map[string]bool{}
		}
		f.claimed[id] = true
		data = map[string]any{"issueUpdate": map[string]any{"success": true}}
	case strings.Contains(req.Query, "issueLabels(filter:"):
		// The label by name inside its group, both ignoring case, as the
		// live API takes eqIgnoreCase.
		if !strings.Contains(req.Query, "eqIgnoreCase: $name") || !strings.Contains(req.Query, "parent: { name: { eqIgnoreCase: $group } }") {
			f.t.Errorf("label query does not match by name inside the group: %s", req.Query)
		}
		// The workspace's labels and the issue's own team's, never
		// another team's.
		if !strings.Contains(req.Query, "or: [ { team: { null: true } }, { team: { key: { eq: $team } } } ]") {
			f.t.Errorf("label query is not limited to the workspace and the issue's team: %s", req.Query)
		}
		key, _ := req.Variables["id"].(string)
		group, _ := req.Variables["group"].(string)
		name, _ := req.Variables["name"].(string)
		team, _ := req.Variables["team"].(string)
		nodes := []any{}
		for _, l := range repoLabels {
			if strings.EqualFold(group, "Repo") && strings.EqualFold(l, name) {
				nodes = append(nodes, map[string]string{"id": "label-" + l})
			}
		}
		// web is the WEB team's own label in a Repo group of its own.
		if strings.EqualFold(group, "Repo") && strings.EqualFold(name, "web") && team == "WEB" {
			nodes = append(nodes, map[string]string{"id": "label-web"})
		}
		data = map[string]any{"issue": map[string]string{"id": "uuid-" + key}, "issueLabels": map[string]any{"nodes": nodes}}
	case strings.Contains(req.Query, "issueAddLabel"):
		if f.readOnly {
			_, _ = io.WriteString(w, `{"errors":[{"message":"Invalid scope: `+"`write`"+` required","extensions":{"code":"FORBIDDEN"}}]}`)
			return
		}
		id, _ := req.Variables["id"].(string)
		label, _ := req.Variables["labelId"].(string)
		f.labelled = append(f.labelled, id+" "+label)
		if f.labels == nil {
			f.labels = map[string]string{}
		}
		f.labels[strings.TrimPrefix(id, "uuid-")] = strings.TrimPrefix(label, "label-")
		data = map[string]any{"issueAddLabel": map[string]any{"success": true}}
	case strings.Contains(req.Query, "issue(id: $id)"):
		switch key, _ := req.Variables["id"].(string); key {
		case "ENG-4159":
			data = map[string]any{"issue": issue("ENG-4159", "Address fuzzy match", "eng-4159-address-fuzzy-match", "In Review", "started")}
		case "ENG-4160":
			data = map[string]any{"issue": issue("ENG-4160", "Per-tenant override", "eng-4160-per-tenant-override", "Todo", "unstarted")}
		case "ENG-4161":
			data = map[string]any{"issue": issue("ENG-4161", "Held elsewhere", "eng-4161-held-elsewhere", "Backlog", "backlog")}
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"errors":[{"message":"Entity not found: Issue - Could not find referenced Issue.","extensions":{"code":"INVALID_INPUT"}}]}`)
			return
		}
	case strings.Contains(req.Query, "teams(filter"):
		key, _ := req.Variables["key"].(string)
		nodes := []any{}
		if key == "ENG" {
			nodes = append(nodes, map[string]string{"id": "team-eng"})
		}
		data = map[string]any{"viewer": map[string]string{"id": "me-uuid"}, "teams": map[string]any{"nodes": nodes}}
	case strings.Contains(req.Query, "issueCreate"):
		input, _ := req.Variables["input"].(map[string]any)
		if input["teamId"] != "team-eng" || input["assigneeId"] != "me-uuid" {
			f.t.Errorf("issueCreate input = %v", input)
		}
		title, _ := input["title"].(string)
		f.created = append(f.created, title)
		data = map[string]any{"issueCreate": map[string]any{"success": true, "issue": issue("ENG-9001", title, "eng-9001-"+strings.ToLower(strings.ReplaceAll(title, " ", "-")), "Todo", "unstarted")}}
	default:
		f.t.Errorf("unexpected query: %s", req.Query)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func newFakeLinear(t *testing.T, key string) (*fakeLinear, *httptest.Server) {
	f := &fakeLinear{t: t, key: key}
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	return f, srv
}

func TestLinearIssuesIssueAndCreate(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	f, srv := newFakeLinear(t, "lin_key")
	l := Linear{Token: secret{name: "linear", ref: "lin_key"}, Team: "ENG", Endpoint: srv.URL}
	issues, err := l.Issues()
	if err != nil || len(issues) != 2 || issues[0].Key != "ENG-4159" || issues[0].Branch != "eng-4159-address-fuzzy-match" || issues[0].State.Type != "started" || issues[0].PriorityLabel != "High" || issues[0].UpdatedAt.IsZero() {
		t.Fatalf("Issues() = %+v, %v", issues, err)
	}
	if pages := len(f.queries); pages != 2 || issues[1].Key != "ENG-4160" {
		t.Errorf("Issues() read %d pages for two; second issue %q", pages, issues[1].Key)
	}
	// The project comes back where there is one, and an issue outside a
	// project reads as empty rather than failing to parse.
	if issues[0].Project.Name != "Background Indexer redesign" || issues[0].Project.ID == "" || issues[1].Project.Name != "" {
		t.Errorf("projects = %q, %q", issues[0].Project.Name, issues[1].Project.Name)
	}
	// An open issue has no completedAt: Linear sends null.
	if !issues[0].CompletedAt.IsZero() {
		t.Errorf("an open issue completed at %v", issues[0].CompletedAt)
	}
	// Cancelled is its own request with its own bound. One `or:` beside
	// the done filter is a query Linear accepts and then answers by
	// state type alone, ignoring both windows.
	// A duplicate is asked for with it: it left the open list the same
	// way, and Linear stamps canceledAt on it too.
	cancelled, err := l.Cancelled(time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC))
	if err != nil || len(cancelled) != 2 || cancelled[0].Key != "ENG-4287" || cancelled[0].State.Type != "canceled" || cancelled[0].CanceledAt.IsZero() ||
		cancelled[1].Key != "ENG-4288" || cancelled[1].State.Type != "duplicate" {
		t.Fatalf("Cancelled() = %+v, %v", cancelled, err)
	}
	if f.cancelledSince != "2026-09-07T12:00:00Z" {
		t.Errorf("cancelled bound = %q", f.cancelledSince)
	}

	since := time.Date(2026, 9, 8, 12, 0, 0, 0, time.UTC)
	done, err := l.Done(since)
	if err != nil || len(done) != 1 || done[0].Key != "ENG-4286" || done[0].State.Type != "completed" || done[0].CompletedAt.IsZero() {
		t.Fatalf("Done() = %+v, %v", done, err)
	}
	if f.doneSince != "2026-09-08T12:00:00Z" {
		t.Errorf("Done() asked for completedAt >= %q", f.doneSince)
	}
	// Two pages of one: the client must follow the cursor. Nothing is
	// derived — the list is what Linear says the user leads or belongs
	// to, and membership is maintained in Linear.
	projects, err := l.Projects()
	if err != nil || len(projects) != 2 {
		t.Fatalf("Projects() = %+v, %v", projects, err)
	}
	p := projects[0]
	if p.Name != "Background Indexer redesign" || p.SlugID != "b00000000008" || p.State.Type != "started" || p.Lead.Name != "Stefan Åhman" {
		t.Errorf("first project = %+v", p)
	}
	if projects[1].Name != "Raw-data JSON ingest" || len(projects[1].Milestones.Nodes) != 0 {
		t.Errorf("second project = %+v", projects[1])
	}
	// scope is the project's issue count, not the length of a capped
	// connection; progress is Linear's own fraction.
	if p.Scope != 127 || p.Progress != 0.62 || len(p.Milestones.Nodes) != 2 || p.Milestones.Nodes[0].Progress != 0.8 {
		t.Errorf("project numbers = scope %d, progress %v, milestones %+v", p.Scope, p.Progress, p.Milestones.Nodes)
	}

	// The Done window is a week, and its bound reaches Linear.
	doneProjects, err := l.DoneProjects(time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC))
	if err != nil || len(doneProjects) != 1 || doneProjects[0].State.Type != "completed" || doneProjects[0].CompletedAt.IsZero() {
		t.Fatalf("DoneProjects() = %+v, %v", doneProjects, err)
	}
	if f.doneProjectsSince != "2026-09-02T12:00:00Z" {
		t.Errorf("DoneProjects() asked for completedAt >= %q", f.doneProjectsSince)
	}

	one, err := l.Issue("ENG-4159")
	if err != nil || one.Title != "Address fuzzy match" || one.Team.Key != "ENG" {
		t.Errorf("Issue() = %+v, %v", one, err)
	}
	if _, err := l.Issue("ENG-1"); err == nil || !strings.Contains(err.Error(), "Could not find") {
		t.Errorf("unknown issue: %v", err)
	}
	made, err := l.Create("Fix the owl")
	if err != nil || made.Key != "ENG-9001" || made.Branch != "eng-9001-fix-the-owl" {
		t.Errorf("Create() = %+v, %v", made, err)
	}
	if _, err := (Linear{Token: l.Token, Endpoint: srv.URL}).Create("x"); err == nil || !strings.Contains(err.Error(), "no team configured") {
		t.Errorf("create without a team: %v", err)
	}
	if _, err := (Linear{Token: l.Token, Team: "NOPE", Endpoint: srv.URL}).Create("x"); err == nil || !strings.Contains(err.Error(), `no team with key "NOPE"`) {
		t.Errorf("create with an unknown team: %v", err)
	}
}

// TestLinearLabel: an issue comes back with its labels and the group
// each sits in, and a label is added by its name inside a group. A
// label the group does not have is refused, never made.
func TestLinearLabel(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	f, srv := newFakeLinear(t, "lin_key")
	f.labels = map[string]string{"ENG-4159": "app"}
	l := Linear{Token: secret{name: "linear", ref: "lin_key"}, Endpoint: srv.URL}

	is, err := l.Issue("ENG-4159")
	if err != nil {
		t.Fatal(err)
	}
	// The group by any case, as the config may write it; a label in no
	// group is never one in the group of the same name.
	if got := is.labelIn("repo"); got != "app" {
		t.Errorf("ENG-4159's Repo label = %q, want app (labels %+v)", got, is.Labels.Nodes)
	}
	if got := is.labelIn("Feature"); got != "" {
		t.Errorf("a label in no group read as the group %q", got)
	}
	if is, _ := l.Issue("ENG-4160"); is.labelIn("Repo") != "" {
		t.Errorf("ENG-4160 has a Repo label: %+v", is.Labels.Nodes)
	}

	if err := l.Label("ENG-4160", "repo", "Mobile"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"uuid-ENG-4160 label-mobile"}; !slices.Equal(f.labelled, want) {
		t.Errorf("issueAddLabel calls %q, want %q", f.labelled, want)
	}
	if err := l.Label("ENG-4160", "Repo", "mobil"); err == nil || !strings.Contains(err.Error(), "no label mobil in the Repo group") {
		t.Errorf("a label the group does not have: %v", err)
	}
	// Another team's label of the same name is not one ENG-4160 can carry.
	if err := l.Label("ENG-4160", "Repo", "web"); err == nil || !strings.Contains(err.Error(), "no label web in the Repo group, among the workspace's labels and ENG's") {
		t.Errorf("another team's label: %v", err)
	}
	if len(f.labelled) != 1 {
		t.Errorf("a missing label was written: %q", f.labelled)
	}
	f.readOnly = true
	if err := l.Label("ENG-4160", "Repo", "app"); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("a read-only key: %v, want the remedy", err)
	}
}

// TestLinearClaim: an issue not yet started moves to the team's first
// started state, an issue nobody holds becomes the user's, and nothing
// else is written — not an issue already in review, not someone else's
// assignment, and not a second time.
func TestLinearClaim(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	f, srv := newFakeLinear(t, "lin_key")
	l := Linear{Token: secret{name: "linear", ref: "lin_key"}, Endpoint: srv.URL}

	got, err := l.Claim("ENG-4160")
	if want := (Claimed{From: "Todo", To: "In Progress", Assigned: true}); err != nil || got != want {
		t.Fatalf("Claim(ENG-4160) = %+v, %v; want %+v", got, err, want)
	}
	// In Progress at position 2, not In Review, which Linear lists first.
	if want := []string{"uuid-ENG-4160 state-in-progress me-uuid"}; !slices.Equal(f.updates, want) {
		t.Errorf("updates = %q, want %q", f.updates, want)
	}
	if got, err := l.Claim("ENG-4160"); err != nil || got != (Claimed{}) || len(f.updates) != 1 {
		t.Errorf("a second claim = %+v, %v, %d updates; want nothing written", got, err, len(f.updates))
	}

	// In review and the user's: read, and left exactly where it is.
	if got, err := l.Claim("ENG-4159"); err != nil || got != (Claimed{}) || len(f.updates) != 1 {
		t.Errorf("Claim(ENG-4159) = %+v, %v, %d updates; want nothing written", got, err, len(f.updates))
	}

	// Someone else's: the state moves, the assignee stays and is named.
	got, err = l.Claim("ENG-4161")
	if want := (Claimed{From: "Backlog", To: "In Progress", HeldBy: "Anna Berg"}); err != nil || got != want {
		t.Fatalf("Claim(ENG-4161) = %+v, %v; want %+v", got, err, want)
	}
	if last := f.updates[len(f.updates)-1]; last != "uuid-ENG-4161 state-in-progress -" {
		t.Errorf("update = %q: the assignee was sent", last)
	}
	if got, err := l.Claim("ENG-4161"); err != nil || got != (Claimed{HeldBy: "Anna Berg"}) || len(f.updates) != 2 {
		t.Errorf("a second claim on someone else's = %+v, %v, %d updates", got, err, len(f.updates))
	}

	if _, err := l.Claim("ENG-1"); err == nil || !strings.Contains(err.Error(), "Entity not found") {
		t.Errorf("unknown issue: %v", err)
	}
}

func TestClaimedSaysWhatChanged(t *testing.T) {
	for c, want := range map[Claimed]string{
		{}:                                "",
		{From: "Todo", To: "In Progress"}: "Todo → In Progress",
		{Assigned: true}:                  "assigned to you",
		{From: "Todo", To: "In Progress", Assigned: true}:         "Todo → In Progress, assigned to you",
		{HeldBy: "Anna Berg"}:                                     "assigned to Anna Berg, left as it is",
		{From: "Backlog", To: "In Progress", HeldBy: "Anna Berg"}: "Backlog → In Progress; assigned to Anna Berg, left as it is",
	} {
		if got := c.String(); got != want {
			t.Errorf("%+v = %q, want %q", c, got, want)
		}
	}
}

func TestLinearForgetsARefusedKeyOnce(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	calls := fakeOp(t, "lin_key")
	_, srv := newFakeLinear(t, "lin_key")
	// A stale key in the cache: Linear refuses it, the cache goes, the
	// key is read again, the call succeeds.
	path := filepath.Join(state, "owl", "linear.token")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("revoked\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	l := Linear{Token: secret{name: "linear", ref: "op://Vault/Linear/credential"}, Endpoint: srv.URL}
	issues, err := l.Issues()
	if err != nil || len(issues) != 2 {
		t.Fatalf("Issues() after a refused key = %v, %v", issues, err)
	}
	if calls() != 1 {
		t.Errorf("op read called %d times, want once", calls())
	}
	if v, _ := readCached(path); v != "lin_key" {
		t.Errorf("cache holds %q, want the new key", v)
	}
	// Refused again with a fresh key: the error, no loop.
	_, bad := newFakeLinear(t, "other")
	l.Endpoint = bad.URL
	if _, err := l.Issues(); err == nil || !strings.Contains(err.Error(), "refused the API key") || calls() != 2 {
		t.Errorf("still refused: %v, op calls %d", err, calls())
	}
}

// TestLinearScopeErrorNamesTheRemedy: `owl hoot` is the one write owl
// ships, and on a read-only key it fails with a message that names a
// scope rather than what to do about it. Confirmed against the live
// API with a create that could not have succeeded — an invalid team —
// which Linear refused on scope before it looked at the input.
func TestLinearScopeErrorNamesTheRemedy(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query string `json:"query"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if strings.Contains(req.Query, "issueCreate") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"errors": []any{map[string]any{"message": "Invalid scope: `write` or `issues:create` required"}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
			"viewer": map[string]any{"id": "uuid-me"},
			"teams":  map[string]any{"nodes": []any{map[string]any{"id": "uuid-team"}}},
		}})
	}))
	t.Cleanup(srv.Close)
	l := Linear{Token: secret{name: "linear", ref: "lin_key"}, Team: "ENG", Endpoint: srv.URL}

	_, err := l.Create("a title")
	if err == nil {
		t.Fatal("a read-only key filed an issue")
	}
	for _, want := range []string{"Invalid scope", "read-only", "Write"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

// typesAre reports whether a filter's list of state types, as the fake
// decodes it from JSON, holds exactly these, in any order.
func typesAre(v any, want ...string) bool {
	list, _ := v.([]any)
	if len(list) != len(want) {
		return false
	}
	for _, w := range want {
		if !slices.Contains(list, any(w)) {
			return false
		}
	}
	return true
}

// A project's issue list is a query string rather than a filter the
// client builds, so this is what keeps it leaving out every closed type
// the open list does: Linear's Duplicate among them, a type of its own.
func TestProjectIssuesQueryLeavesOutEveryClosedType(t *testing.T) {
	for _, typ := range closedTypes {
		if !strings.Contains(projectIssuesQuery, strconv.Quote(typ)) {
			t.Errorf("projectIssuesQuery keeps %s issues: %s", typ, projectIssuesQuery)
		}
	}
}
