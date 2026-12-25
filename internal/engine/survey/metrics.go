//go:build linux

package survey

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/core/watch"
)

// Metrics is what was seen, for the textfile collector of Prometheus' node_exporter. shown is
// what somebody should look at by now. When xCAT did not answer it says that and nothing about
// the nodes: numbers from before would look as if they were still so.
func (s *Seen) Metrics(shown []watch.Finding) string {
	var b strings.Builder
	metric := func(name, help string) {
		fmt.Fprintf(&b, "# HELP xcat_tower_%s %s\n# TYPE xcat_tower_%s gauge\n", name, help, name)
	}
	one := func(name, labels string, value any) { fmt.Fprintf(&b, "xcat_tower_%s%s %v\n", name, labels, value) }
	metric("up", "Whether xCAT could be asked, 1 or 0.")
	up := 0
	if s.Err == nil {
		up = 1
	}
	one("up", "", up)
	metric("read_timestamp_seconds", "When that was, or was tried.")
	one("read_timestamp_seconds", "", s.At.Unix())
	metric("tasks_waiting", "Tasks that have not ended and that nobody works at.")
	waiting := 0
	for _, t := range s.Tasks {
		if stands(t) != "" {
			waiting++
		}
	}
	one("tasks_waiting", "", waiting)
	if s.Err != nil {
		return b.String()
	}

	states := map[string]int{}
	for i := state.Unread; i <= state.Unassigned; i++ { // Also those that no node is in: a line that comes and goes is no line.
		states[i.String()] = 0
	}
	type on struct{ image, state string }
	images := map[on]int{}
	jobs, known := 0, s.View.QueueErr == nil && s.View.Scheduler != ""
	for _, n := range s.View.Nodes {
		if n.Device() {
			continue
		}
		states[n.State.String()]++
		if n.Assigned != "" {
			images[on{n.Assigned, n.State.String()}]++
		}
		if q, ok := n.Queue.Get(); ok && !q.Takes() {
			jobs++
		}
	}
	metric("nodes", "Nodes by what they are doing, compared with what they are assigned.")
	for _, name := range slices.Sorted(maps.Keys(states)) {
		one("nodes", labels("state", name), states[name])
	}
	metric("assigned_nodes", "Nodes by the osimage that they are assigned.")
	for _, k := range slices.SortedFunc(maps.Keys(images), func(a, b on) int { return strings.Compare(a.image+" "+a.state, b.image+" "+b.state) }) {
		one("assigned_nodes", labels("osimage", k.image, "state", k.state), images[k])
	}
	metric("needs_look", "What somebody should look at, 1 for each.")
	for _, f := range shown {
		one("needs_look", labels("what", f.What, "name", f.Name, "state", f.State, "code", f.Code), 1)
	}
	if known {
		metric("scheduler_nodes_out", "Nodes that the scheduler gives no jobs.")
		one("scheduler_nodes_out", "", jobs)
	}
	if s.FreeErr == nil {
		metric("images_free_bytes", "Room where the images are.")
		one("images_free_bytes", labels("folder", s.Folder), s.Free)
	}
	return b.String()
}

// labels are pairs of a name and its value.
func labels(pairs ...string) string {
	var all []string
	for i := 0; i < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			all = append(all, pairs[i]+`="`+strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(pairs[i+1])+`"`)
		}
	}
	return "{" + strings.Join(all, ",") + "}"
}
