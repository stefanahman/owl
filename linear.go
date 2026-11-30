// Linear as the issue tracker: the issues assigned to the user, one
// issue by its identifier, a new issue, a claim on one. GraphQL over
// HTTPS with a personal API key — Linear's own recommendation for
// personal tools — and the queries verified against the published
// schema and the workspace's live data.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// Tracker is the issue tracker owl reads and writes. Linear is the one
// implementation; the seam is here for a Jira or a GitHub Issues later.
type Tracker interface {
	// Issues lists the open issues assigned to the user, most recently
	// updated first.
	Issues() ([]Issue, error)
	// Done lists the issues assigned to the user completed since the
	// given time — what just left the open list, still worth seeing.
	Done(since time.Time) ([]Issue, error)
	// Cancelled lists the issues assigned to the user cancelled since
	// the given time. A separate call rather than one `or:` beside Done:
	// Linear accepts an `or:` of two branches and then applies neither
	// branch's date bound, so one query would have returned every issue
	// ever cancelled.
	Cancelled(since time.Time) ([]Issue, error)
	// Projects lists the open projects the user works in.
	Projects() ([]Project, error)
	// DoneProjects lists the user's projects completed since the given
	// time — what just left the open list, still worth seeing.
	DoneProjects(since time.Time) ([]Project, error)
	// Project fetches one by Linear's slug id or UUID.
	Project(id string) (Project, error)
	// ProjectIssues lists a project's open issues, whoever they belong
	// to — the project's own view, not the user's slice of it.
	ProjectIssues(id string) ([]Issue, error)
	// Issue fetches one by its identifier (ENG-123).
	Issue(key string) (Issue, error)
	// Create files an issue in the configured team, assigned to the
	// user, and returns it.
	Create(title string) (Issue, error)
	// Claim makes the issue the user's work in progress: one not yet
	// started moves to its team's first started state, and one nobody
	// holds is assigned to the user. Someone else's assignment is left
	// as it is and named in the answer.
	Claim(key string) (Claimed, error)
	// Label adds the label of that name inside the group to the issue:
	// `owl` in the Repo group, which says where the issue's work goes.
	Label(key, group, name string) error
}

// Claimed is what a claim changed. From and To are state names, empty
// when the state was left alone; Assigned is an issue nobody held that
// is now the user's; HeldBy is the someone else who holds it, whom a
// claim never replaces.
type Claimed struct {
	From, To string
	Assigned bool
	HeldBy   string
}

// String says what changed, "" for nothing: "Todo → In Progress,
// assigned to you", or "Backlog → In Progress; assigned to Anna, left
// as it is".
func (c Claimed) String() string {
	var parts []string
	if c.To != "" {
		parts = append(parts, c.From+" → "+c.To)
	}
	if c.Assigned {
		parts = append(parts, "assigned to you")
	}
	s := strings.Join(parts, ", ")
	if c.HeldBy == "" {
		return s
	}
	held := "assigned to " + c.HeldBy + ", left as it is"
	if s == "" {
		return held
	}
	return s + "; " + held
}

// Issue is what owl shows and acts on.
type Issue struct {
	ID            string    `json:"id"`         // Linear's UUID
	Key           string    `json:"identifier"` // ENG-123
	Title         string    `json:"title"`
	Branch        string    `json:"branchName"`    // the branch Linear wants the work on
	Priority      int       `json:"priority"`      // 0 none, 1 urgent … 4 low
	PriorityLabel string    `json:"priorityLabel"` // as Linear names it
	URL           string    `json:"url"`
	UpdatedAt     time.Time `json:"updatedAt"`
	// CompletedAt is when the issue was closed; the zero time while it
	// is open. Linear sends null for an open issue, which unmarshals to
	// the zero value.
	CompletedAt time.Time `json:"completedAt"`
	// CanceledAt is when the issue was cancelled — Linear's spelling,
	// one l — and the zero time otherwise.
	CanceledAt time.Time `json:"canceledAt"`
	State      struct {
		Name string `json:"name"` // In Review
		Type string `json:"type"` // triage, backlog, unstarted, started, completed, canceled
	} `json:"state"`
	// Project is the piece of work the issue belongs to; empty for an
	// issue filed outside one. The id is what the project list counts
	// by — two projects may be named alike.
	Project struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"project"`
	// Milestone is the step of the project this issue belongs to, and
	// what the project's own view groups by. Empty for an issue in no
	// milestone, which is common: a project's issues are milestoned as
	// its plan firms up, not when they are filed. SortOrder is the
	// milestone's own, so the sections come out in the project's order
	// rather than alphabetically.
	Milestone struct {
		ID        string  `json:"id"`
		Name      string  `json:"name"`
		SortOrder float64 `json:"sortOrder"`
	} `json:"projectMilestone"`
	// Assignee is whose issue it is. IsMe is Linear's own answer, which
	// beats comparing names: the project's view shows everyone's.
	Assignee struct {
		Name string `json:"name"`
		IsMe bool   `json:"isMe"`
	} `json:"assignee"`
	Team struct {
		Key string `json:"key"` // ENG
	} `json:"team"`
	// Labels are the issue's labels, each with the group it sits in. A
	// label group is a label too, and its labels name it as their parent:
	// `owl` with the parent Repo.
	Labels struct {
		Nodes []IssueLabel `json:"nodes"`
	} `json:"labels"`
	// Workspace is the Linear workspace this came from, stamped by the
	// tracker set as it merges. Empty with one workspace configured,
	// which is what most of them are: there is nothing to tell apart.
	// Linear never sends it; the tag is for the cache, which must give
	// a row back with its workspace.
	Workspace string `json:"workspace,omitempty"`
}

// IssueLabel is one label on an issue; Parent is its group, nil for a
// label in none.
type IssueLabel struct {
	Name   string      `json:"name"`
	Parent *LabelGroup `json:"parent"`
}

// LabelGroup is the group a label sits in, which Linear models as the
// label's parent label.
type LabelGroup struct {
	Name string `json:"name"`
}

// labelIn is the issue's label inside the group, "" when it has none
// there. Linear lets a group be single-select, so the first is the one.
func (is Issue) labelIn(group string) string {
	for _, l := range is.Labels.Nodes {
		if l.Parent != nil && strings.EqualFold(l.Parent.Name, group) {
			return l.Name
		}
	}
	return ""
}

// Milestone is a step inside a project. In a Linear workspace this is
// where the specs and the progress actually live, so it is what the
// project view groups by.
type Milestone struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Progress float64 `json:"progress"` // 0..1
}

// Project is the piece of work an issue belongs to.
type Project struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	SlugID    string    `json:"slugId"` // Linear's short id, the tail of its URL
	URL       string    `json:"url"`
	Progress  float64   `json:"progress"` // 0..1, Linear's own
	Scope     int       `json:"scope"`    // issues in it, whoever they belong to
	Priority  int       `json:"priority"` // 1 urgent … 4 low, 0 none — as an issue's
	UpdatedAt time.Time `json:"updatedAt"`
	// TargetDate is Linear's TimelessDate, `2026-11-16` — a day with no
	// time in it — and "" when the project has no date set.
	TargetDate string `json:"targetDate"`
	// CompletedAt is when the project was closed; the zero time while
	// it is open, since Linear sends null.
	CompletedAt time.Time `json:"completedAt"`
	State       struct {
		Name string `json:"name"` // In Progress
		Type string `json:"type"` // backlog, planned, started, paused, completed, canceled
	} `json:"status"`
	Lead struct {
		Name string `json:"name"`
	} `json:"lead"`
	// Teams are the teams the project belongs to, which is what says
	// which repository its conversation opens in (repos).
	Teams struct {
		Nodes []struct {
			Key string `json:"key"`
		} `json:"nodes"`
	} `json:"teams"`
	// Initiatives is the layer above the project. Linear allows several;
	// the row has space for one, and one is what nearly every project
	// has.
	Initiatives struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	} `json:"initiatives"`
	Milestones struct {
		Nodes []Milestone `json:"nodes"`
	} `json:"projectMilestones"`
	// Workspace is the Linear workspace this came from. A project has
	// no key to say so — an issue carries DEV-12 and a project carries
	// a UUID — so the row is told by this or not at all. Cached with
	// the row, as the issue's is.
	Workspace string `json:"workspace,omitempty"`
}

// TeamKeys are the keys of the project's teams: ENG, OPS.
func (p Project) TeamKeys() []string {
	keys := make([]string, 0, len(p.Teams.Nodes))
	for _, t := range p.Teams.Nodes {
		keys = append(keys, t.Key)
	}
	return keys
}

// Initiative is the initiative the project belongs to, or "".
func (p Project) Initiative() string {
	if len(p.Initiatives.Nodes) == 0 {
		return ""
	}
	return p.Initiatives.Nodes[0].Name
}

// projectFields is what the project query selects. `scope` is the
// issue count: the issues connection caps at fifty, so counting its
// nodes would report 50 for a project of 915.
const projectFields = `id name slugId url progress scope priority targetDate updatedAt completedAt status { name type } lead { name } teams { nodes { key } } initiatives(first: 1) { nodes { name } } projectMilestones(first: 50) { nodes { id name progress } }`

// issueFields is what every issue query selects. The labels are a
// connection inside a connection, and still cheap: the open list of 54
// issues came to a complexity of 1241 on the live API.
const issueFields = `id identifier title branchName priority priorityLabel url updatedAt completedAt canceledAt state { name type } project { id name } projectMilestone { id name sortOrder } assignee { name isMe } team { key } labels { nodes { name parent { name } } }`

// Linear talks to one workspace with one user's key.
type Linear struct {
	Token secret
	Team  string // key of the team new issues go to
	// Endpoint is Linear's GraphQL endpoint; tests point it elsewhere.
	Endpoint string
	Client   *http.Client
}

// linearEndpoint is Linear's GraphQL endpoint; tests point it at a fake.
var linearEndpoint = "https://api.linear.app/graphql"

// errLinearAuth is a key Linear refused.
var errLinearAuth = errors.New("Linear refused the API key")

// query posts one GraphQL request. A refused key is forgotten and
// read again, once: the cache may hold a key that was revoked.
func (l Linear) query(q string, vars map[string]any, out any) error {
	err := l.post(q, vars, out)
	if errors.Is(err, errLinearAuth) && strings.HasPrefix(l.Token.ref, "op://") {
		if ferr := l.Token.forget(); ferr != nil {
			return ferr
		}
		err = l.post(q, vars, out)
	}
	return err
}

func (l Linear) post(q string, vars map[string]any, out any) error {
	token, err := l.Token.value()
	if err != nil {
		return fmt.Errorf("linear: %w", err)
	}
	body, err := json.Marshal(map[string]any{"query": q, "variables": vars})
	if err != nil {
		return err
	}
	endpoint := l.Endpoint
	if endpoint == "" {
		endpoint = linearEndpoint
	}
	client := l.Client
	if client == nil {
		// Linear's latency varies by a factor of fifty on the same query:
		// the project list has been measured at 380ms and, minutes
		// later, at 18.3s. A tight timeout turns that into a failure
		// where waiting would have worked, and every fetch here is
		// either async behind a cache or a one-shot command.
		client = &http.Client{Timeout: 60 * time.Second}
	}
	req, err := http.NewRequest("POST", endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", token)
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("linear: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("linear: %w", err)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("%w (HTTP %d)", errLinearAuth, resp.StatusCode)
	}
	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message    string `json:"message"`
			Extensions struct {
				Code string `json:"code"`
			} `json:"extensions"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return fmt.Errorf("linear: HTTP %d: %s", resp.StatusCode, firstLine(string(data)))
	}
	if len(envelope.Errors) > 0 {
		e := envelope.Errors[0]
		if e.Extensions.Code == "AUTHENTICATION_ERROR" {
			return fmt.Errorf("%w: %s", errLinearAuth, e.Message)
		}
		// A key that can read but not write says so in a message that
		// names a scope and not a remedy. `owl hoot` and the claim an
		// issue's open makes are the writes owl ships, and on a
		// read-only key they fail exactly here, so the message says
		// what to do rather than which scope was absent.
		if strings.Contains(e.Message, "Invalid scope") {
			return fmt.Errorf("linear: %s — the key in linear.token is read-only. A personal API key is scoped when you make it (Linear: Settings → Account → Security & Access); this needs Write, and can be limited to one team", e.Message)
		}
		return fmt.Errorf("linear: %s", e.Message)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("linear: HTTP %d", resp.StatusCode)
	}
	return json.Unmarshal(envelope.Data, out)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

// assignedQuery walks the issues assigned to the user under a filter,
// newest change first. The filter travels as a variable rather than
// baked into the string: one query serves both the open list and the
// recently done, and Linear type-checks the shape.
const assignedQuery = `query($first: Int!, $after: String, $filter: IssueFilter) { viewer { assignedIssues(first: $first, after: $after, orderBy: updatedAt, filter: $filter) { nodes { ` + issueFields + ` } pageInfo { hasNextPage endCursor } } } }`

// assigned reads every page of the filter's answer, 100 at a time.
// There is no cap: the list shows the user's work, and a cap would
// silently hide the tail of it.
func (l Linear) assigned(filter map[string]any) ([]Issue, error) {
	var all []Issue
	var after *string
	for {
		var r struct {
			Viewer struct {
				AssignedIssues struct {
					Nodes    []Issue `json:"nodes"`
					PageInfo struct {
						HasNextPage bool   `json:"hasNextPage"`
						EndCursor   string `json:"endCursor"`
					} `json:"pageInfo"`
				} `json:"assignedIssues"`
			} `json:"viewer"`
		}
		if err := l.query(assignedQuery, map[string]any{"first": 100, "after": after, "filter": filter}, &r); err != nil {
			return nil, err
		}
		page := r.Viewer.AssignedIssues
		all = append(all, page.Nodes...)
		if !page.PageInfo.HasNextPage || page.PageInfo.EndCursor == "" {
			return all, nil
		}
		after = &page.PageInfo.EndCursor
	}
}

// Linear's state types for an issue no longer open. Duplicate is a type
// of its own rather than a kind of canceled, though Linear stamps
// canceledAt on it: an issue marked a duplicate leaves the open list the
// way a cancelled one does, and is listed with them.
var (
	cancelledTypes = []string{"canceled", "duplicate"}
	closedTypes    = []string{"completed", "canceled", "duplicate"}
)

// Issues: the user's open issues — every state but the closed ones —
// newest change first.
func (l Linear) Issues() ([]Issue, error) {
	return l.assigned(map[string]any{
		"state": map[string]any{"type": map[string]any{"nin": closedTypes}},
	})
}

// Done: the issues completed since the given time. Canceled ones stay
// out — cancelling is not finishing, and seeing it again is noise.
func (l Linear) Done(since time.Time) ([]Issue, error) {
	return l.assigned(map[string]any{
		"state":       map[string]any{"type": map[string]any{"eq": "completed"}},
		"completedAt": map[string]any{"gte": since.UTC().Format(time.RFC3339)},
	})
}

// Cancelled: the issues cancelled, or marked a duplicate, since the
// given time. Cancelling is not finishing — which is why these have a
// section of their own rather than joining the Done one — but it is
// still something that happened to your work, and often not by your
// hand.
//
// Its own request, and deliberately. `or: [{completed, completedAt},
// {canceled, canceledAt}]` is a filter Linear accepts and then answers
// by state type alone, ignoring both date bounds: verified against the
// live API, where it returned issues cancelled two months back.
func (l Linear) Cancelled(since time.Time) ([]Issue, error) {
	return l.assigned(map[string]any{
		"state":      map[string]any{"type": map[string]any{"in": cancelledTypes}},
		"canceledAt": map[string]any{"gte": since.UTC().Format(time.RFC3339)},
	})
}

// mineFilter says the project is the user's: they lead it, or they are
// a member. That is the whole definition, and membership in Linear is
// where it is maintained — owl does not infer it.
//
// It once also asked for "a project I have an open issue in", to catch
// a project nobody had added the user to. That clause cannot be
// expressed: `issues: { some: { assignee: { isMe }, state: { type: {
// nin: … } } } }` does not conjoin per issue — Linear matches when
// *some* issue is the user's and *some* issue is open, which in a
// project of 920 is always true, and `and:` inside `some` is no
// different. Deriving it client-side worked but bought a filter that
// disagreed with the project's own membership. Joining the project is
// the fix, and it fixes it for everyone reading Linear, not just here.
const mineFilter = `or: [ { lead: { isMe: { eq: true } } }, { members: { isMe: { eq: true } } } ]`

const openProjectsQuery = `query($first: Int!, $after: String) {
  projects(first: $first, after: $after, orderBy: updatedAt, filter: {
    status: { type: { nin: ["completed", "canceled"] } }, ` + mineFilter + `
  }) { nodes { ` + projectFields + ` } pageInfo { hasNextPage endCursor } }
}`

const doneProjectsQuery = `query($first: Int!, $after: String, $since: DateTimeOrDuration!) {
  projects(first: $first, after: $after, orderBy: updatedAt, filter: {
    status: { type: { eq: "completed" } }, completedAt: { gte: $since }, ` + mineFilter + `
  }) { nodes { ` + projectFields + ` } pageInfo { hasNextPage endCursor } }
}`

// projectsWhere reads every page of a projects query.
func (l Linear) projectsWhere(query string, vars map[string]any) ([]Project, error) {
	var all []Project
	var after *string
	for {
		var r struct {
			Projects struct {
				Nodes    []Project `json:"nodes"`
				PageInfo struct {
					HasNextPage bool   `json:"hasNextPage"`
					EndCursor   string `json:"endCursor"`
				} `json:"pageInfo"`
			} `json:"projects"`
		}
		page := map[string]any{"first": 50, "after": after}
		for k, v := range vars {
			page[k] = v
		}
		if err := l.query(query, page, &r); err != nil {
			return nil, err
		}
		all = append(all, r.Projects.Nodes...)
		if !r.Projects.PageInfo.HasNextPage || r.Projects.PageInfo.EndCursor == "" {
			return all, nil
		}
		after = &r.Projects.PageInfo.EndCursor
	}
}

// Projects: the open projects the user leads or belongs to, newest
// change first, every page of them. One query.
func (l Linear) Projects() ([]Project, error) {
	return l.projectsWhere(openProjectsQuery, nil)
}

// DoneProjects: the projects the user leads or belongs to that were
// completed since the given time.
func (l Linear) DoneProjects(since time.Time) ([]Project, error) {
	return l.projectsWhere(doneProjectsQuery, map[string]any{"since": since.UTC().Format(time.RFC3339)})
}

// Project looks one up by Linear's slug id (the tail of its URL) or
// its UUID — 90ms, against the seconds the filtered list can take, and
// the whole of what `owl project open <id>` needs.
func (l Linear) Project(id string) (Project, error) {
	var r struct {
		Project Project `json:"project"`
	}
	q := `query($id: String!) { project(id: $id) { ` + projectFields + ` } }`
	if err := l.query(q, map[string]any{"id": id}, &r); err != nil {
		return Project{}, err
	}
	return r.Project, nil
}

// projectIssuesQuery walks one project's open issues. Everyone's, not
// the user's: what a project is waiting on is rarely all on one desk,
// and the count that matters on a project row is yours over this.
const projectIssuesQuery = `query($id: String!, $first: Int!, $after: String) {
  project(id: $id) {
    issues(first: $first, after: $after, orderBy: updatedAt, filter: { state: { type: { nin: ["completed", "canceled", "duplicate"] } } }) {
      nodes { ` + issueFields + ` } pageInfo { hasNextPage endCursor }
    }
  }
}`

// ProjectIssues: the project's open issues, newest change first, every
// page.
func (l Linear) ProjectIssues(id string) ([]Issue, error) {
	var all []Issue
	var after *string
	for {
		var r struct {
			Project struct {
				Issues struct {
					Nodes    []Issue `json:"nodes"`
					PageInfo struct {
						HasNextPage bool   `json:"hasNextPage"`
						EndCursor   string `json:"endCursor"`
					} `json:"pageInfo"`
				} `json:"issues"`
			} `json:"project"`
		}
		if err := l.query(projectIssuesQuery, map[string]any{"id": id, "first": 100, "after": after}, &r); err != nil {
			return nil, err
		}
		page := r.Project.Issues
		all = append(all, page.Nodes...)
		if !page.PageInfo.HasNextPage || page.PageInfo.EndCursor == "" {
			return all, nil
		}
		after = &page.PageInfo.EndCursor
	}
}

// Issue looks one up by identifier; Linear's issue(id:) takes the
// identifier as well as the UUID.
func (l Linear) Issue(key string) (Issue, error) {
	var r struct {
		Issue Issue `json:"issue"`
	}
	q := `query($id: String!) { issue(id: $id) { ` + issueFields + ` } }`
	if err := l.query(q, map[string]any{"id": key}, &r); err != nil {
		return Issue{}, err
	}
	return r.Issue, nil
}

// Create files an issue in the team, assigned to the user.
func (l Linear) Create(title string) (Issue, error) {
	if l.Team == "" {
		return Issue{}, errors.New("linear: no team configured (linear.team, the key in ENG-123)")
	}
	var ids struct {
		Viewer struct {
			ID string `json:"id"`
		} `json:"viewer"`
		Teams struct {
			Nodes []struct {
				ID string `json:"id"`
			} `json:"nodes"`
		} `json:"teams"`
	}
	q := `query($key: String!) { viewer { id } teams(filter: { key: { eq: $key } }) { nodes { id } } }`
	if err := l.query(q, map[string]any{"key": l.Team}, &ids); err != nil {
		return Issue{}, err
	}
	if len(ids.Teams.Nodes) == 0 {
		return Issue{}, fmt.Errorf("linear: no team with key %q", l.Team)
	}
	var r struct {
		IssueCreate struct {
			Success bool  `json:"success"`
			Issue   Issue `json:"issue"`
		} `json:"issueCreate"`
	}
	m := `mutation($input: IssueCreateInput!) { issueCreate(input: $input) { success issue { ` + issueFields + ` } } }`
	input := map[string]any{"teamId": ids.Teams.Nodes[0].ID, "title": title, "assigneeId": ids.Viewer.ID}
	if err := l.query(m, map[string]any{"input": input}, &r); err != nil {
		return Issue{}, err
	}
	if !r.IssueCreate.Success {
		return Issue{}, errors.New("linear: issueCreate did not succeed")
	}
	return r.IssueCreate.Issue, nil
}

// claimQuery reads what a claim decides on: where the issue stands,
// who holds it, and the states its team counts as started. Linear
// answers those in no particular order — In Review before In Progress,
// on the live API — so the first is found by position.
const claimQuery = `query($id: String!) { viewer { id } issue(id: $id) { id state { name type } assignee { name isMe } team { states(filter: { type: { eq: "started" } }) { nodes { id name position } } } } }`

// Claim is one read and at most one update: an issue already started
// and already the user's is left untouched.
func (l Linear) Claim(key string) (Claimed, error) {
	var r struct {
		Viewer struct {
			ID string `json:"id"`
		} `json:"viewer"`
		Issue struct {
			ID    string `json:"id"`
			State struct {
				Name string `json:"name"`
				Type string `json:"type"`
			} `json:"state"`
			// nil when nobody holds the issue.
			Assignee *struct {
				Name string `json:"name"`
				IsMe bool   `json:"isMe"`
			} `json:"assignee"`
			Team struct {
				States struct {
					Nodes []struct {
						ID       string  `json:"id"`
						Name     string  `json:"name"`
						Position float64 `json:"position"`
					} `json:"nodes"`
				} `json:"states"`
			} `json:"team"`
		} `json:"issue"`
	}
	if err := l.query(claimQuery, map[string]any{"id": key}, &r); err != nil {
		return Claimed{}, err
	}
	var c Claimed
	input := map[string]any{}
	// Forward only. An issue in review, done or cancelled is where its
	// owner put it, and opening its workspace is no reason to move it.
	switch r.Issue.State.Type {
	case "triage", "backlog", "unstarted":
		states := r.Issue.Team.States.Nodes
		first := -1
		for i, s := range states {
			if first < 0 || s.Position < states[first].Position {
				first = i
			}
		}
		if first >= 0 {
			input["stateId"] = states[first].ID
			c.From, c.To = r.Issue.State.Name, states[first].Name
		}
	}
	switch a := r.Issue.Assignee; {
	case a == nil:
		input["assigneeId"] = r.Viewer.ID
		c.Assigned = true
	case !a.IsMe:
		c.HeldBy = a.Name
	}
	if len(input) == 0 {
		return c, nil
	}
	var u struct {
		IssueUpdate struct {
			Success bool `json:"success"`
		} `json:"issueUpdate"`
	}
	m := `mutation($id: String!, $input: IssueUpdateInput!) { issueUpdate(id: $id, input: $input) { success } }`
	if err := l.query(m, map[string]any{"id": r.Issue.ID, "input": input}, &u); err != nil {
		return Claimed{}, err
	}
	if !u.IssueUpdate.Success {
		return Claimed{}, errors.New("linear: issueUpdate did not succeed")
	}
	return c, nil
}

// labelQuery finds the issue and the label in one request. By name and
// parent, both ignoring case, because that is how the config names
// them, and Linear's ids are nothing anyone writes down. Only the
// workspace's labels and the issue's own team's: another team may have
// a Repo group with an `owl` of its own, and its label is not one this
// issue can carry. Verified on the live API, the `or:` included: a
// name it does not have comes back empty, not as the whole group.
const labelQuery = `query($id: String!, $group: String!, $name: String!, $team: String!) { issue(id: $id) { id } issueLabels(filter: { name: { eqIgnoreCase: $name }, parent: { name: { eqIgnoreCase: $group } }, or: [ { team: { null: true } }, { team: { key: { eq: $team } } } ] }) { nodes { id } } }`

// Label is one read and one write. A label the group does not have is
// an error, not a label made on the spot: a typo would otherwise become
// a label every issue's picker offers from then on.
func (l Linear) Label(key, group, name string) error {
	var r struct {
		Issue struct {
			ID string `json:"id"`
		} `json:"issue"`
		IssueLabels struct {
			Nodes []struct {
				ID string `json:"id"`
			} `json:"nodes"`
		} `json:"issueLabels"`
	}
	team, _, _ := strings.Cut(key, "-")
	if err := l.query(labelQuery, map[string]any{"id": key, "group": group, "name": name, "team": strings.ToUpper(team)}, &r); err != nil {
		return err
	}
	if len(r.IssueLabels.Nodes) == 0 {
		return fmt.Errorf("linear: no label %s in the %s group, among the workspace's labels and %s's", name, group, strings.ToUpper(team))
	}
	var u struct {
		IssueAddLabel struct {
			Success bool `json:"success"`
		} `json:"issueAddLabel"`
	}
	m := `mutation($id: String!, $labelId: String!) { issueAddLabel(id: $id, labelId: $labelId) { success } }`
	if err := l.query(m, map[string]any{"id": r.Issue.ID, "labelId": r.IssueLabels.Nodes[0].ID}, &u); err != nil {
		return err
	}
	if !u.IssueAddLabel.Success {
		return errors.New("linear: issueAddLabel did not succeed")
	}
	return nil
}

// newTracker is the tracker for this configuration: one workspace's
// client, or a set that reads every one of them as a single tracker.
//
// One workspace gets the client itself rather than a set of one. The
// set is worth its indirection where there is something to merge, and
// where there is not it would only stand between the list and the
// error it is trying to report.
// trackerFor is the tracker a command works with. What it does on the
// user's behalf, such as reading a key from 1Password, it says on stderr
// and as a notification too, since owl may be running in a popup the
// user is about to close.
func trackerFor(cfg Config) Tracker {
	return newTracker(cfg, func(text string) {
		fmt.Fprintln(os.Stderr, text)
		newWindows(cfg, features).Notify(text)
	})
}

func newTracker(cfg Config, notify func(string)) Tracker {
	if len(cfg.Linear) == 0 {
		return Linear{Token: secret{name: "linear", notify: notify}}
	}
	if len(cfg.Linear) == 1 {
		ws := cfg.Linear[0]
		return Linear{
			Token: secret{name: cfg.Linear.cacheName(0), ref: ws.Token, account: ws.Account, notify: notify},
			Team:  ws.Team,
		}
	}
	return newTrackerSet(cfg, notify)
}
