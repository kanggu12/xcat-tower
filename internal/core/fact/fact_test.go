package fact

import (
	"errors"
	"testing"
)

func TestTheThreeAnswersStayApart(t *testing.T) {
	broken := errors.New("squeue: connection refused")
	var forgotten Of[int]
	for _, c := range []struct {
		name            string
		o               Of[int]
		known, none, ok bool
		why             error
	}{
		{"a value", Some(3), true, false, true, nil},
		// Zero jobs is an answer like any other.
		{"the value zero", Some(0), true, false, true, nil},
		{"none", None[int](), true, true, false, nil},
		{"unknown", Unknown[int](broken), false, false, false, broken},
		{"unknown for no reason given", Unknown[int](nil), false, false, false, ErrNotAsked},
		{"never set", forgotten, false, false, false, ErrNotAsked},
	} {
		_, ok := c.o.Get()
		if ok != c.ok || c.o.Known() != c.known || c.o.IsNone() != c.none || !errors.Is(c.o.Why(), c.why) {
			t.Errorf("%s: ok %v, known %v, none %v, why %v", c.name, ok, c.o.Known(), c.o.IsNone(), c.o.Why())
		}
	}
}

// Neither question may be answered with yes for a value that is not known.
func TestUnknownIsNeitherEqualNorDifferent(t *testing.T) {
	u := Unknown[int](errors.New("timed out"))
	if Is(u, 0) || IsNot(u, 0) {
		t.Errorf("unknown: Is %v, IsNot %v, want false for both", Is(u, 0), IsNot(u, 0))
	}
	if !Is(Some(0), 0) || IsNot(Some(0), 0) || Is(Some(1), 0) || !IsNot(Some(1), 0) {
		t.Error("known values compare wrong")
	}
	if Is(None[int](), 0) || !IsNot(None[int](), 0) {
		t.Error("none was taken for the zero value")
	}
}
