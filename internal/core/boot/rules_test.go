package boot

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestFind(t *testing.T) {
	missing, err := os.ReadFile("testdata/noroot.console")
	if err != nil {
		t.Fatal(err)
	}
	panics, err := os.ReadFile("testdata/badinitrd.console")
	if err != nil {
		t.Fatal(err)
	}
	full, err := os.ReadFile("testdata/fullroot.console")
	if err != nil {
		t.Fatal(err)
	}
	rules := []Rule{{Match: regexp.MustCompile(`fw: slot (\d+) (?:dead|gone)`), Says: "the board in slot $1 is broken"}}
	for name, c := range map[string]struct{ text, want string }{
		"a root image that is not there":    {string(missing), "[    1.689309] dracut-initqueue[496]: curl: (22) The requested URL returned error: 404="},
		"an initrd that ends in the middle": {string(panics), "[    0.411842] Kernel panic - not syncing: VFS: Unable to mount root fs on unknown-block(0,0)="},
		"an image that is too large for the node": {string(full), "[   29.335105] dracut-initqueue[423]: /bin/cpio: write error: No space left on device=" +
			"|[   29.443222] dracut-initqueue[394]: /usr/sbin/xcatroot: line 366: echo: write error: No space left on device=" +
			"|[   29.445695] dracut-initqueue[394]: /usr/sbin/xcatroot: line 367: echo: write error: No space left on device=" +
			"|[   29.448271] dracut-initqueue[394]: /usr/sbin/xcatroot: line 368: echo: write error: No space left on device=" +
			"|[  !!  ] Failed to execute /sbin/init="},
		"a rule of the site":             {"fw: slot 3 dead\nfw: ok", "fw: slot 3 dead=the board in slot 3 is broken"},
		"nothing wrong":                  {"[    0.0] Linux version 5.14\nlogin:", ""},
		"what was wrong the time before": {"[   10.0] Kernel panic - not syncing: x\n[    0.000000] Linux version 5.14\n[    1.0] ok", ""},
		"this time": {"[    0.000000] Linux version 5.14\n[    3.1] Initramfs unpacking failed: broken padding\n[    3.2] Kernel panic - not syncing: VFS: Unable to mount root fs on unknown-block(0,0)",
			"[    3.1] Initramfs unpacking failed: broken padding=|[    3.2] Kernel panic - not syncing: VFS: Unable to mount root fs on unknown-block(0,0)="},
	} {
		var got []string
		for _, h := range Find(strings.Split(c.text, "\n"), rules, true) {
			got = append(got, h.Line+"="+h.Says)
		}
		if strings.Join(got, "|") != c.want {
			t.Errorf("%s: got %q", name, got)
		}
	}
	if got := Find([]string{"PXE-E51: a", "PXE-E52: a", "PXE-E53: a", "PXE-E54: a", "PXE-E55: a", "PXE-E56: a"}, nil, true); len(got) != most {
		t.Errorf("%d lines were kept", len(got))
	}
	if got := Find([]string{"[    3.2] Kernel panic - not syncing: x", "PXE-E51: No DHCP offers"}, nil, false); len(got) != 1 || got[0].Line != "PXE-E51: No DHCP offers" {
		t.Errorf("got %+v from a node that has no kernel yet", got)
	}
}
