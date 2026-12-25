package image

import "testing"

func TestExlist(t *testing.T) {
	l := Exlist("./boot*\n# all of it\n\n-./usr/share/man/*  # nobody reads there\n+./usr/share/man/man1/ls*\n./usr/lib/[a-c]?/x\n./odd\\*\n", "./usr/share/[!e]*/LC*\n./[z-a]\n")
	for path, out := range map[string]bool{
		"boot":                      true,
		"boot/vmlinuz":              true, // A star goes over slashes.
		"etc/boot":                  false,
		"usr/share/man":             false,
		"usr/share/man/man1/cp.1":   true,
		"usr/share/man/man1/ls.1":   false,
		"usr/lib/b1/x":              true,
		"usr/lib/d1/x":              false,
		"usr/lib/b1/xy":             false,
		"odd*":                      true,
		"oddly":                     false,
		"usr/share/locale/LC_TIME":  true,
		"usr/share/en/LC_TIME":      false,
		".statelite/litefile.save":  true,
		"etc/init.d/statelite":      true,
		"etc/init.d/statelite.more": false,
		"z":                         false,
	} {
		if got := l.Out(path); got != out {
			t.Errorf("%s is left out: %v", path, got)
		}
	}
}
