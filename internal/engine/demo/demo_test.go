package demo

import (
	"slices"
	"strings"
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

// A name has the day on which the image was made, whatever day it is. Somebody who looks at
// the demo sees both side by side.
func TestTheNamesFitTheDays(t *testing.T) {
	now := time.Date(2027, 3, 2, 9, 0, 0, 0, time.Local)
	c := New(now, 200)
	known, err := c.Records(func() time.Time { return now }).Images()
	if err != nil || len(known) != 5 {
		t.Fatalf("%d images are known, %v", len(known), err)
	}
	for _, i := range c.images {
		if known[i.Name] == nil { // An osimage that is no build of another one.
			continue
		}
		at := c.Packed(i).At
		if day := at.Format("20060102"); !strings.Contains(i.Name, "."+day+"-") || !known[i.Name].At.Equal(at) {
			t.Errorf("%s was packed on %s, and is known to be made on %s", i.Name, day, known[i.Name].At)
		}
	}
}
