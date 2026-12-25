package report

import (
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/nodes"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/engine/doctor"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/machine/config"
)

// Format is the version of the --json output. A change that a program could
// trip over makes a new one; a field that is added does not.
const Format = 1

// Lines writes one JSON object to a line. The last one of every command is its
// Result.
type Lines struct{ enc *json.Encoder }

// NewLines returns Lines that write to w.
func NewLines(w io.Writer) Lines {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return Lines{enc}
}

// why is a reason for programs.
type why struct {
	Code  string `json:"code"`
	About string `json:"about,omitempty"`
}

func whyOf(err error) *why {
	if err == nil {
		return nil
	}
	var r *reason.Reason
	if errors.As(err, &r) {
		return &why{r.Code, r.About}
	}
	return &why{"error", err.Error()}
}

type running struct {
	Image  *string   `json:"image"` // null when it is none that is known here.
	ID     *string   `json:"id"`
	BootID string    `json:"boot_id"`
	Since  time.Time `json:"since"`
	Disk   bool      `json:"disk"`
}

type node struct {
	Type     string     `json:"type"`
	Name     string     `json:"name"`
	State    string     `json:"state"`
	Why      *why       `json:"why"`
	Late     bool       `json:"late"` // It has waited for its next boot for more than a day.
	Assigned string     `json:"assigned"`
	PlacedAt *time.Time `json:"assigned_at"` // The later one of its boot file and the image.
	Boot     *boots     `json:"boot"`        // null when it is assigned nothing.
	Running  *running   `json:"running"`     // null when the node did not say.
	On       *bool      `json:"on"`          // null when nobody asked, or nobody answered.
	Status   string     `json:"xcat_status"`
	StatusAt *time.Time `json:"xcat_status_at"`
	Queue    *queued    `json:"scheduler"` // null when it is not known, or not there.
	QueueNo  *why       `json:"scheduler_why"`
	Servers  []string   `json:"service_nodes"` // Those that start it. [] is this machine.
}

// boots is what a node starts next. Without an image and a reason it starts none.
type boots struct {
	Image *string `json:"image"`
	Why   *why    `json:"why"` // Why that is not known, or what is wrong with it.
}

type queued struct {
	State  string `json:"state"`
	Reason string `json:"reason"`
	Jobs   *int   `json:"jobs"` // null when they are not known. That is not 0.
	Out    bool   `json:"out"`
}

// Nodes writes a line for each node.
func (l Lines) Nodes(v *look.View) {
	for _, n := range v.Nodes {
		o := node{Type: "node", Name: n.Name, State: n.State.String(), Why: whyOf(n.Why), Late: n.Late, Assigned: n.Assigned, On: pointer(n.Power), Status: n.Status, Servers: append([]string{}, n.Servers...)}
		if r, ok := n.Running.Get(); ok {
			o.Running = &running{named(n.Runs), named(r.ID), r.BootID, r.Since.UTC().Truncate(time.Second), r.Disk}
		}
		if !n.StatusAt.IsZero() {
			at := n.StatusAt.UTC()
			o.StatusAt = &at
		}
		if q, ok := n.Queue.Get(); ok {
			o.Queue, o.QueueNo = &queued{q.State, q.Reason, pointer(q.Jobs), q.Out()}, whyOf(q.Jobs.Why())
		} else if n.Queue.Why() != fact.ErrNotAsked {
			o.QueueNo = whyOf(n.Queue.Why())
		}
		if n.Assigned != "" {
			o.Boot = &boots{pointer(n.Boot.Image), whyOf(cmp.Or(n.Boot.Image.Why(), n.Loads))}
		}
		if !n.Placed.IsZero() {
			at := n.Placed.UTC().Truncate(time.Second)
			o.PlacedAt = &at
		}
		_ = l.enc.Encode(o)
	}
}

// pointer is null for what is not known.
func pointer[T any](o fact.Of[T]) *T {
	if v, ok := o.Get(); ok {
		return &v
	}
	return nil
}

// named is null for "".
func named(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

type osimage struct {
	Type     string         `json:"type"`
	Name     string         `json:"name"` // "" for the nodes that are assigned none.
	Kind     string         `json:"kind,omitempty"`
	Nodes    int            `json:"nodes"`
	Runs     int            `json:"runs"`
	States   map[string]int `json:"states"`
	ID       *string        `json:"id"`
	Why      *why           `json:"why"`
	PackedAt *time.Time     `json:"packed_at"`
	Size     *int64         `json:"size"` // null when it is not packed, or that is not known.
	Folder   string         `json:"folder,omitempty"`
}

func (l Lines) image(v *look.View, name string, counts map[string]map[state.State]int, used map[string]*Uses) {
	i := v.Images[name]
	o := osimage{Type: "image", Name: name, Kind: i.Provmethod, States: map[string]int{}, Folder: i.RootImgDir}
	for s, n := range counts[name] {
		o.States[s.String()] = n
		o.Nodes += n
	}
	if u := used[name]; u != nil {
		o.Runs = len(u.Running)
	}
	o.ID = pointer(i.Packed.ID)
	if i.Packed.Size > 0 {
		o.Size = &i.Packed.Size
	}
	if i.Packs() && !i.Packed.ID.Known() {
		o.Why = whyOf(i.Packed.ID.Why())
	}
	if !i.Packed.At.IsZero() {
		at := i.Packed.At.UTC().Truncate(time.Second)
		o.PackedAt = &at
	}
	_ = l.enc.Encode(o)
}

// Assigned writes a line for each osimage that nodes are given.
func (l Lines) Assigned(v *look.View) {
	counts, used := Counts(v), Used(v)
	for _, name := range slices.SortedFunc(maps.Keys(counts), nodes.Compare) {
		l.image(v, name, counts, used)
	}
}

// Images writes a line for each osimage there is.
func (l Lines) Images(v *look.View) {
	counts, used := Counts(v), Used(v)
	for _, i := range Sorted(v) {
		l.image(v, i.Name, counts, used)
	}
}

// Image writes the line of one osimage.
func (l Lines) Image(v *look.View, i look.Image) { l.image(v, i.Name, Counts(v), Used(v)) }

// Doctor writes a line for each check.
func (l Lines) Doctor(all []doctor.Check) {
	for _, c := range all {
		_ = l.enc.Encode(struct {
			Type  string `json:"type"`
			Name  string `json:"name"`
			OK    *bool  `json:"ok"` // null when it could not be found out.
			About string `json:"about"`
			Why   *why   `json:"why"`
		}{"check", c.Name, pointer(c.OK), c.About, whyOf(c.Err)})
	}
}

// Setting writes the line of a setting.
func (l Lines) Setting(path, value, from string) {
	_ = l.enc.Encode(struct {
		Type  string `json:"type"`
		Path  string `json:"path"`
		Value string `json:"value"`
		From  string `json:"from"` // "" is what holds without a file.
	}{"setting", path, value, from})
}

// Problem writes the line of something wrong in the settings.
func (l Lines) Problem(p config.Problem) {
	_ = l.enc.Encode(struct {
		Type  string `json:"type"`
		File  string `json:"file"`
		Line  int    `json:"line"`
		Path  string `json:"path"`
		Code  string `json:"code"`
		About string `json:"about,omitempty"`
	}{"problem", p.File, p.Line, p.Path, p.Code, p.About})
}

// Result is the last line of every command.
type Result struct {
	Type    string         `json:"type"`
	Format  int            `json:"format"`
	Command string         `json:"command"`
	Exit    int            `json:"exit"`
	Error   *why           `json:"error,omitempty"`
	XCAT    string         `json:"xcat,omitempty"`
	At      *time.Time     `json:"at,omitempty"`
	Nodes   *int           `json:"nodes,omitempty"`
	States  map[string]int `json:"states,omitempty"`
	Queue   string         `json:"scheduler,omitempty"`
	QueueNo *why           `json:"scheduler_why,omitempty"`
	Task    string         `json:"task,omitempty"`
	Changed *bool          `json:"changed,omitempty"`     // For a command that can change something.
	BootNo  int            `json:"boot_unread,omitempty"` // How many nodes have a boot file that was not read.
	Counts  map[string]int `json:"counts,omitempty"`      // How many nodes of a task are in each state.
}

// Result writes the last line. v and err may be nil.
func (l Lines) Result(command string, exit int, v *look.View, err error) {
	_ = l.enc.Encode(result(command, exit, v, err))
}

func result(command string, exit int, v *look.View, err error) Result {
	r := Result{Type: "result", Format: Format, Command: command, Exit: exit, Error: whyOf(err)}
	if v != nil {
		at, n := v.At.UTC().Truncate(time.Second), len(v.Nodes)
		r.XCAT, r.At, r.Nodes, r.States = v.Version, &at, &n, map[string]int{}
		r.Queue, r.QueueNo, r.BootNo = v.Scheduler, whyOf(v.QueueErr), len(v.Unread())
		for _, n := range v.Nodes {
			r.States[n.State.String()]++
		}
	}
	return r
}

// Watched is the last line of a look at the whole cluster. err is why xCAT did not answer.
func (l Lines) Watched(command string, exit int, v *look.View, counts map[string]int, err error) {
	r := result(command, exit, v, err)
	r.Counts = counts
	_ = l.enc.Encode(r)
}
