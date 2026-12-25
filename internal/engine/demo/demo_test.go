package demo

import (
	"slices"
	"testing"
	"time"
)

// Whoever tries the demo types ranges of nodes as xCAT has them, and the screen makes such.
func TestTheRangesOfTheDemo(t *testing.T) {
	c := New(time.Now(), 200)
	for noderange, want := range map[string][]string{
		"c017":                    {"c017"},
		"c009-c011":               {"c009", "c010", "c011"},
		"gpu01-gpu02,sn2":         {"gpu01", "gpu02", "sn2"},
		"service":                 {"sn1", "sn2"},
		"service,-sn1":            {"sn2"},
		"gpu01-gpu04,-gpu02-gpu3": {"gpu01", "gpu04"},
	} {
		if got, err := c.Range(t.Context(), noderange); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %v, %v", noderange, got, err)
		}
	}
	if all, err := c.Range(t.Context(), "compute"); err != nil || len(all) != 200 {
		t.Errorf("compute: %d nodes, %v", len(all), err)
	}
	for _, wrong := range []string{"c900", "nobody", "c001-gpu02", "c900-c910", ""} {
		if got, err := c.Range(t.Context(), wrong); err == nil {
			t.Errorf("%q is %v", wrong, got)
		}
	}
}
