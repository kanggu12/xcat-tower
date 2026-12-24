package report

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/nodes"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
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
	Image  string    `json:"image"`
	ID     string    `json:"id"`
	BootID string    `json:"boot_id"`
	Since  time.Time `json:"since"`
	Disk   bool      `json:"disk"`
}

type node struct {
	Type     string     `json:"type"`
	Name     string     `json:"name"`
	State    string     `json:"state"`
	Why      *why       `json:"why"`
	Assigned string     `json:"assigned"`
	Running  *running   `json:"running"` // null when the node did not say.
	On       *bool      `json:"on"`      // null when nobody asked, or nobody answered.
	Status   string     `json:"xcat_status"`
	StatusAt *time.Time `json:"xcat_status_at"`
}

// Nodes writes a line for each node.
func (l Lines) Nodes(v *look.View) {
	for _, n := range v.Nodes {
		o := node{Type: "node", Name: n.Name, State: n.State.String(), Why: whyOf(n.Why), Assigned: n.Assigned, On: pointer(n.Power), Status: n.Status}
		if r, ok := n.Running.Get(); ok {
			o.Running = &running{r.Image, r.ID, r.BootID, r.Since.UTC().Truncate(time.Second), r.Disk}
		}
		if !n.StatusAt.IsZero() {
			at := n.StatusAt.UTC()
			o.StatusAt = &at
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

type image struct {
	Type     string         `json:"type"`
	Name     string         `json:"name"` // "" for the nodes that are assigned none.
	Nodes    int            `json:"nodes"`
	States   map[string]int `json:"states"`
	ID       *string        `json:"id"`
	PackedAt *time.Time     `json:"packed_at"`
	Size     int64          `json:"size"`
}

// Assigned writes a line for each osimage that nodes are given.
func (l Lines) Assigned(v *look.View) {
	counts := Counts(v)
	for _, name := range slices.SortedFunc(maps.Keys(counts), nodes.Compare) {
		o := image{Type: "image", Name: name, States: map[string]int{}}
		for s, n := range counts[name] {
			o.States[s.String()] = n
			o.Nodes += n
		}
		p := v.Images[name].Packed
		o.ID, o.Size = pointer(p.ID), p.Size
		if !p.At.IsZero() {
			at := p.At.UTC().Truncate(time.Second)
			o.PackedAt = &at
		}
		_ = l.enc.Encode(o)
	}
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
}

// Result writes the last line. v and err may be nil.
func (l Lines) Result(command string, exit int, v *look.View, err error) {
	r := Result{Type: "result", Format: Format, Command: command, Exit: exit, Error: whyOf(err)}
	if v != nil {
		at, n := v.At.UTC().Truncate(time.Second), len(v.Nodes)
		r.XCAT, r.At, r.Nodes, r.States = v.Version, &at, &n, map[string]int{}
		for _, n := range v.Nodes {
			r.States[n.State.String()]++
		}
	}
	_ = l.enc.Encode(r)
}
