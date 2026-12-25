//go:build linux

package tui

import (
	"slices"

	tea "charm.land/bubbletea/v2"

	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/front/mark"
	"github.com/kanggu12/xcat-tower/internal/front/report"
	"github.com/kanggu12/xcat-tower/internal/front/words"
)

// desk reports whether there are tasks and images besides the cluster.
func (m model) desk() bool { return m.o.Desk != nil && m.view != nil }

// does are the keys that do something on this page, in the order in which the last line has
// them, with what they are called.
func (m model) does() [][2]string {
	if !m.desk() {
		return nil
	}
	switch m.page {
	case home:
		return [][2]string{{"h", words.T("key.tasks")}, {"i", words.T("key.builds")}, {"d", words.T("key.deploy")}}
	case list, single:
		return [][2]string{{"d", words.T("key.deploy")}, {"w", words.T("key.power")}, {"f", words.T("key.recover")}, {"y", words.T("key.diagnose")}}
	case builds:
		all := [][2]string{{"d", words.T("key.deploy")}, {"b", words.T("key.build")}, {"e", words.T("key.commit")}, {"v", words.T("key.diff")}, {"x", words.T("key.prune")}}
		if m.selected() == "" {
			return nil
		}
		return all
	case tasks, progress:
		j := m.job()
		if j == nil {
			return nil
		}
		var all [][2]string
		if j.Alive() {
			switch {
			case j.plan != nil && j.Running && j.run.Phase != rollout.Stopping && j.run.Phase != rollout.Aborting:
				all = append(all, [2]string{"p", words.T("key.pause")})
			case j.plan != nil && !j.Running, j.plan != nil && j.run.Phase == rollout.Stopping:
				all = append(all, [2]string{"p", words.T("key.resume")})
			}
			return append(all, [2]string{"a", words.T("key.abort")})
		}
		// Where the nodes of a task are is only read once it is open. Of the others its end is
		// known, and what can be done is in the plan that comes next.
		left, gave := j.Nodes > 0 && report.Went(j.Task) != mark.Done, slices.Contains([]string{task.Deploy, task.Assign, task.Rollback}, j.Kind)
		if j.run != nil {
			left, gave = j.count(rollout.Failed)+j.count(rollout.Skipped)+j.count(rollout.Waiting) > 0, j.plan.Assign
		}
		if left {
			all = append(all, [2]string{"t", words.T("key.retry")})
		}
		if gave {
			all = append(all, [2]string{"u", words.T("key.rollback")})
		}
		return all
	}
	return nil
}

// job is the task that the keys are about: the open one, or the one that the cursor is on.
func (m model) job() *job {
	if m.page == progress {
		return m.one
	}
	id := m.selected()
	for _, j := range m.everyJob() {
		if "task:"+j.ID == id {
			return &j
		}
	}
	return nil
}

// act does what a key is for on this page.
func (m *model) act(key string) tea.Cmd {
	if !slices.ContainsFunc(m.does(), func(k [2]string) bool { return k[0] == key }) {
		return nil
	}
	if why := m.o.Desk.Why; why != nil { // Nobody but root has the records, for one.
		m.sheet = &sheet{title: m.title(key), says: []string{words.Why(why)}, exit: 1, asked: true, why: true}
		m.open(paper)
		return nil
	}
	switch key {
	case "h":
		m.open(tasks)
		return m.records()
	case "i":
		m.chosen = nil
		m.open(builds)
		return m.records()
	}
	switch m.page {
	case home:
		return m.show(m.outward())
	case list, single:
		some := m.meant()
		if len(some) == 0 {
			return nil
		}
		switch key {
		case "d":
			return m.show(m.deploying(m.newest(m.assigned(some[0])), m.named(some)))
		case "w":
			return m.show(m.powering(m.named(some)))
		case "f":
			return m.show(m.readying(m.named(some)))
		case "y":
			return m.show(reading(words.T("key.diagnose")+" "+m.named(some), "diagnose", m.named(some)))
		}
	case builds:
		name := m.pickedImage()
		switch key {
		case "d":
			var some []string
			if m.newest(name) == name { // Whom an older one is for, somebody has to say.
				some = m.elder(name)
			}
			return m.show(m.deploying(name, m.named(some)))
		case "b":
			of, _ := recipe(name)
			if _, ok := m.view.Images[of]; !ok {
				of = name
			}
			return m.show(building(of))
		case "e":
			return m.show(copying(name))
		case "v":
			// An osimage that builds are made from has no record of its own. It is about the last
			// of those then.
			if r := m.made[name]; r == nil && m.newest(name) != name {
				name = m.newest(name)
			}
			args := []string{"diff", name}
			if len(m.chosen) == 2 {
				args = append([]string{"diff"}, m.chosen...)
			}
			return m.show(reading(words.T("key.diff"), args...))
		case "x":
			return m.show(deleting(name))
		}
	case tasks, progress:
		j := m.job()
		switch key {
		case "p":
			if j.Running && j.run.Phase != rollout.Stopping {
				return m.show(telling(rollout.Pause, words.T("key.pause"), words.T("sheet.pause"), *j))
			}
			return m.show(telling(rollout.Resume, words.T("key.resume"), words.T("sheet.resume"), *j))
		case "a":
			does := words.T("sheet.abort")
			if j.plan != nil {
				does = words.T("sheet.abort.nodes")
			}
			return m.show(telling(rollout.Abort, words.T("key.abort"), does, *j))
		case "t":
			return m.show(m.following("retry", *j))
		case "u":
			return m.show(m.following(task.Rollback, *j))
		}
	}
	return nil
}

// choose picks the selected row, or lets it go.
func (m *model) choose() {
	id := m.selected()
	if id == "" || m.page != list && m.page != builds {
		return
	}
	if m.page == builds {
		id = m.pickedImage()
	}
	m.chosen = slices.Clone(m.chosen) // An older model on the way still has the list.
	if i := slices.Index(m.chosen, id); i >= 0 {
		m.chosen = slices.Delete(m.chosen, i, i+1)
		return
	}
	if m.chosen = append(m.chosen, id); m.page == builds && len(m.chosen) > 2 { // Two are compared.
		m.chosen = m.chosen[1:]
	}
}

// meant are the nodes that a key is about: the open one, those that were picked, or the one
// that the cursor is on.
func (m model) meant() []string {
	switch {
	case m.page == single:
		return []string{m.node}
	case len(m.chosen) > 0:
		return m.chosen
	case m.selected() != "":
		return []string{m.selected()}
	}
	return nil
}

func (m model) assigned(node string) string {
	for _, n := range m.view.Nodes {
		if n.Name == node {
			return n.Assigned
		}
	}
	return ""
}

func (m model) pickedImage() string {
	id := m.selected()
	for _, r := range m.rows() {
		if r.id == id {
			return r.pick.name
		}
	}
	return ""
}

// elder are the nodes that have another build of the same osimage. Those are what a new one
// is made for.
func (m model) elder(image string) []string {
	of, _ := recipe(image)
	var all []string
	for _, n := range m.view.Nodes {
		if r, _ := recipe(n.Assigned); r == of && n.Assigned != image {
			all = append(all, n.Name)
		}
	}
	return all
}

// outward is the sheet for a deployment from the first page: the last build of the image that
// the cursor is on, for the nodes that do not have it.
func (m model) outward() *sheet {
	id := m.selected()
	for _, r := range m.homeAll() {
		if r.id != id {
			continue
		}
		switch r.pick.kind {
		case "image":
			last := m.newest(r.pick.name)
			some := m.elder(last)
			if len(some) == 0 || r.pick.name != last { // Only those that the cursor is on.
				some = m.of(r.pick)
			}
			return m.deploying(last, m.named(some))
		case "group", "some":
			some := m.of(r.pick)
			return m.deploying(m.newest(m.assigned(some[0])), m.named(some))
		}
	}
	all := m.diskless()
	if len(all) == 0 {
		all = []string{""}
	}
	return m.deploying(all[0], "")
}

// of are the nodes of a pick.
func (m model) of(p pick) []string {
	var all []string
	for _, n := range m.view.Nodes {
		if p.has(n) {
			all = append(all, n.Name)
		}
	}
	return all
}

// title is what a key is called on this page.
func (m model) title(key string) string {
	for _, k := range m.does() {
		if k[0] == key {
			return k[1]
		}
	}
	return ""
}
