// The Repo-label picker: what Enter, s or a prompt key does on an issue
// that its workspace routes by label and that has no label yet. owl
// will not open such an issue where the list runs, and the child that
// opens it runs detached and cannot ask. So the list asks first, and
// hands the answer on as --repo.
package main

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// labelPick is the picker over the list: the labels the issue's
// workspace maps, and what the key that raised it was about to do.
type labelPick struct {
	key      string   // the issue
	group    string   // the label group, for the title
	labels   []string // what can be picked, sorted
	cursor   int
	arrive   bool   // Enter, which goes to the workspace; s and a prompt key stay
	prompt   string // a prompt key's prompt, handed on to start
	inflight string // what the row says while the child runs
}

// needsLabel is the label map an issue row has to be given a label
// from before it opens. That is an issue its workspace routes by label,
// with no label in the group and no worktree to reopen. The labels are
// as the list last read them. A stale read costs one look at the
// picker: open goes by the label it finds in Linear over the one
// picked.
func (m model) needsLabel(r visibleRow) (RepoLabels, bool) {
	if r.issue == nil {
		return RepoLabels{}, false
	}
	rl, _, ok := m.cfg.labelRoute(r.issue.Key)
	if !ok || r.issue.labelIn(rl.Group) != "" || m.localOf(r).Worktree != "" {
		return RepoLabels{}, false
	}
	return rl, true
}

// askLabel raises the picker for the row, unless a child is already
// running for it: launch would refuse the pick, and the choice would be
// asked for and thrown away.
func (m model) askLabel(r visibleRow, rl RepoLabels, arrive bool, prompt, inflight string) (tea.Model, tea.Cmd) {
	if running, ok := m.inflight[r.id()]; ok {
		m.notice = fmt.Errorf("still %s", running)
		return m, nil
	}
	m.pick = &labelPick{key: r.issue.Key, group: rl.Group, labels: rl.labels(), arrive: arrive, prompt: prompt, inflight: inflight}
	return m, nil
}

// pickKey is a key while the picker is up. It takes the keys that move
// and choose, and esc or ← put it away. Everything else is ignored
// rather than reaching the list behind it.
func (m model) pickKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	p := *m.pick
	switch {
	case msg.Text == "" && key.Matches(msg, m.keys.Quit):
		return m, tea.Quit
	case key.Matches(msg, m.keys.Up):
		p.cursor = max(p.cursor-1, 0)
	case key.Matches(msg, m.keys.Down):
		p.cursor = min(p.cursor+1, len(p.labels)-1)
	case key.Matches(msg, m.keys.Home):
		p.cursor = 0
	case key.Matches(msg, m.keys.End):
		p.cursor = len(p.labels) - 1
	case key.Matches(msg, m.keys.Cancel), key.Matches(msg, m.keys.Back):
		m.pick = nil
		return m, nil
	case key.Matches(msg, m.keys.Enter):
		m.pick = nil
		repo := []string{"--repo", p.labels[p.cursor]}
		if p.arrive {
			return m.launch(p.key, p.inflight, m.openWorkspace("issue", p.key, "", repo...), true)
		}
		return m.launch(p.key, p.inflight, m.startWorkspace("issue", p.key, p.prompt, repo...), false)
	}
	m.pick = &p
	return m, nil
}

// pickView is the picker: the issue, the labels with the cursor on
// one, and what choosing does. A long list scrolls with the cursor
// rather than running off a popup.
func (m model) pickView() string {
	p := m.pick
	room := len(p.labels)
	if m.height > 0 {
		room = min(room, max(m.height-12, 3))
	}
	first := min(max(p.cursor-room/2, 0), len(p.labels)-room)
	var lines []string
	for i := first; i < first+room; i++ {
		if i == p.cursor {
			lines = append(lines, styleHeader.Render("▸ "+p.labels[i]))
		} else {
			lines = append(lines, "  "+p.labels[i])
		}
	}
	if room < len(p.labels) {
		lines = append(lines, styleDim.Render(fmt.Sprintf("  %d of %d", p.cursor+1, len(p.labels))))
	}
	body := lipgloss.JoinVertical(lipgloss.Left,
		styleHeader.Render(fmt.Sprintf("%s has no %s label", p.key, p.group)),
		"",
		"Its work goes to the repository of:",
		"",
		strings.Join(lines, "\n"),
		"",
		styleDim.Render("enter picks it, and the agent labels the issue in Linear   esc cancels"),
	)
	box := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(1, 3).Render(body)
	if m.width == 0 || m.height == 0 {
		return box
	}
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box)
}
