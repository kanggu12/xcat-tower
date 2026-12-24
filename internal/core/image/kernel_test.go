package image

import "testing"

func TestBoots(t *testing.T) {
	have := func(pairs ...string) Installed {
		i := Installed{Modules: map[string]string{}}
		for n := 0; n < len(pairs); n += 2 {
			i.Versions = append(i.Versions, pairs[n])
			i.Modules[pairs[n]] = pairs[n+1]
		}
		return i
	}
	for _, c := range []struct {
		what        string
		runs        string
		before, now Installed
		kernel      string
		anew        bool
	}{
		{"nothing has changed", "5.1", have("5.1", "a"), have("5.1", "a"), "5.1", false},
		{"a new kernel", "5.1", have("5.1", "a"), have("5.2", "b", "5.1", "a"), "5.2", true},
		{"an older one, on purpose", "5.1", have("5.1", "a"), have("5.1", "a", "5.0", "b"), "5.0", true},
		{"a new one in place of the old", "5.1", have("5.1", "a"), have("5.2", "b"), "5.2", true},
		{"a new driver", "5.1", have("5.1", "a"), have("5.1", "b"), "5.1", true},
		{"one of two is gone", "5.2", have("5.2", "b", "5.1", "a"), have("5.1", "a"), "5.1", true},
		{"it had two, and used the older one", "5.1", have("5.2", "b", "5.1", "a"), have("5.2", "b", "5.1", "a"), "5.1", false},
		{"which one it used is not known", "", have("5.1", "a"), have("5.1", "a"), "5.1", true},
		{"none is left", "5.1", have("5.1", "a"), have(), "", false},
	} {
		if kernel, anew := Boots(c.runs, c.before, c.now); kernel != c.kernel || anew != c.anew {
			t.Errorf("%s: got %q, %v", c.what, kernel, anew)
		}
	}
}
