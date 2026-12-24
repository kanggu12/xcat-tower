package boot

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 24, 21, 30, 0, 0, time.UTC)

// read gives a reader for one node all of a text.
func read(text string) *Reader {
	r := NewReader([]Who{{Name: "cn3", MACs: MACs("52:54:00:78:01:13!*NOIP*|52-54-00-78-01-AA"), IPs: []string{"10.78.1.13"}}, {Name: "cn2", MACs: []string{"52:54:00:78:01:12"}, IPs: []string{"10.78.1.12"}}}, now)
	for l := range strings.Lines(text) {
		r.Line(strings.TrimRight(l, "\n"))
	}
	return r
}

// say is how far a start came, and what went wrong with it.
func say(s Start) string {
	out := s.Furthest().String()
	for _, e := range s.Wrong() {
		out += fmt.Sprintf(", %s %q at %s", e.Bad, e.What, e.At.Format(time.TimeOnly))
	}
	return out
}

// What xCAT 2.20.1 and its servers wrote when nodes were started, and something was wrong
// on purpose with all but the first.
func TestStarts(t *testing.T) {
	for file, want := range map[string]string{
		"good":      `done`,
		"nodhcp":    `asks, no-offer "network prov0: no free leases" at 21:03:54`,
		"badinitrd": `initrd, kernel-silent "" at 21:07:24`,
		"badpost":   `done, post-failed "fails 3" at 21:08:48, no-postscript "isnotthere" at 21:08:48`,
		"noroot":    `system, file-refused "404 /install/netboot/rocky9.9/x86_64/r9.20261224-1/rootimg.cpio.gz" at 21:05:54`,
		"nokernel":  `boot-file, file-refused "404 /tftpboot/xcat/osimage/r9.20261224-1/kernel" at 21:04:56`,
	} {
		text, err := os.ReadFile("testdata/" + file + ".log")
		if err != nil {
			t.Fatal(err)
		}
		if got := say(Last(read(string(text)).Events("cn3"))); got != want {
			t.Errorf("%s: got %s, want %s", file, got, want)
		}
	}
}

const beforeIt = `Dec 24 20:00:00 mn1 xcat[1]: xcat.updatestatus - cn1 cn3: changing status=powering-on
Dec 24 20:00:05 mn1 dhcpd[1]: DHCPACK on 10.78.1.13 to 52:54:00:78:01:13 via prov0
Dec 24 20:00:06 mn1 in.tftpd[2]: RRQ from 10.78.1.13 filename xcat/xnba.kpxe
10.78.1.13 - - [24/Dec/2026:20:00:07 +0000] "GET /tftpboot/xcat/xnba/nodes/cn3 HTTP/1.1" 200 549 "-" "iPXE/1.20.1+"
10.78.1.13 - - [24/Dec/2026:20:00:07 +0000] "GET /tftpboot/xcat/osimage/r/kernel HTTP/1.1" 200 100 "-" "iPXE/1.20.1+"
10.78.1.13 - - [24/Dec/2026:20:00:08 +0000] "GET /tftpboot/xcat/osimage/r/initrd-stateless.gz HTTP/1.1" 200 200 "-" "iPXE/1.20.1+"
`

func TestWhereAStartEnds(t *testing.T) {
	for name, c := range map[string]struct{ more, want string }{
		"nothing after the kernel": {"", `initrd, kernel-silent "" at 20:00:08`},
		"another node is about another": {"Dec 24 20:10:00 mn1 xcat[1]: xcat.updatestatus - cn1: changing status=failed\n10.78.1.130 - - [24/Dec/2026:20:20:07 +0000] \"GET /tftpboot/xcat/osimage/r/kernel HTTP/1.1\" 404 1 \"-\" \"-\"\n",
			`initrd, kernel-silent "" at 20:00:08`},
		"it has loaded its root image": {`10.78.1.13 - - [24/Dec/2026:20:00:20 +0000] "GET //install/netboot/r/rootimg.cpio.gz HTTP/1.1" 200 1000 "-" "curl/7.76.1"
Dec 24 20:00:12 cn3 xcat.deployment INFO =============deployment starting====================
`, `root, root-stuck "" at 20:00:20`},
		"it asks for its root image in vain": {`Dec 24 20:00:12 cn3.cluster.test xcat.deployment INFO =============deployment starting====================
10.78.1.13 - - [24/Dec/2026:20:00:20 +0000] "GET //install/netboot/r/rootimg.cpio.gz HTTP/1.1" 404 196 "-" "curl/7.76.1"
10.78.1.13 - - [24/Dec/2026:20:00:30 +0000] "GET //install/netboot/r/rootimg.cpio.gz HTTP/1.1" 404 196 "-" "curl/7.76.1"
`, `system, file-refused "404 /install/netboot/r/rootimg.cpio.gz" at 20:00:20`},
		"it got it the second time": {`10.78.1.13 - - [24/Dec/2026:20:00:20 +0000] "GET //install/netboot/r/rootimg.cpio.gz HTTP/1.1" 503 196 "-" "curl/7.76.1"
10.78.1.13 - - [24/Dec/2026:20:00:30 +0000] "GET //install/netboot/r/rootimg.cpio.gz HTTP/1.1" 200 1000 "-" "curl/7.76.1"
`, `root, root-stuck "" at 20:00:30`},
		"half of a root image": {`10.78.1.13 - - [24/Dec/2026:20:00:20 +0000] "GET //install/netboot/r/rootimg.cpio.gz HTTP/1.1" 200 400 "-" "curl/7.76.1"
`, `root, file-short "/install/netboot/r/rootimg.cpio.gz" at 20:00:20`},
		"half of it, and then all": {`10.78.1.13 - - [24/Dec/2026:20:00:20 +0000] "GET //install/netboot/r/rootimg.cpio.gz HTTP/1.1" 200 400 "-" "curl/7.76.1"
10.78.1.13 - - [24/Dec/2026:20:00:40 +0000] "GET //install/netboot/r/rootimg.cpio.gz HTTP/1.1" 200 1000 "-" "curl/7.76.1"
`, `root, root-stuck "" at 20:00:40`},
		"the system says nothing": {"Dec 24 20:00:12 cn3 xcat.deployment INFO Exiting xcatroot...\n", `leaves, system-silent "" at 20:00:12`},
		"it works at a postscript": {`Dec 24 20:01:12 cn3 xcat.deployment.postscript INFO postscript start..: syslog
Dec 24 20:01:13 cn3 xcat.deployment.postscript INFO postscript end...:syslog return with 0
Dec 24 20:01:14 cn3 xcat.deployment.postbootscript INFO postbootscript start..: mount-data -a
`, `services, in-script "mount-data" at 20:01:14`},
		"between two postscripts": {`Dec 24 20:01:12 cn3 xcat.deployment.postscript INFO postscript start..: syslog
Dec 24 20:01:13 cn3 xcat.deployment.postscript INFO postscript end...:syslog return with 0
`, `services, in-script "" at 20:01:13`},
		"postscripts of an older xCAT": {`Dec 24 20:01:12 cn3 xcat.deployment: Running postscript: syslog
Dec 24 20:01:13 cn3 xcat.deployment: postscript end...:syslog return with 0
Dec 24 20:01:14 cn3 xcat.deployment: Running postbootscript: otherpkgs
Dec 24 20:01:15 cn3 xcat.deployment: postbootscript otherpkgs return with 1
Dec 24 20:01:16 cn3 xcat.deployment: provision completed.(cn3)
`, `done, post-failed "otherpkgs 1" at 20:01:15`},
		"a postscript fails and another is missing": {`Dec 24 20:01:14 cn3 xcat.deployment.postbootscript INFO postbootscript start..: fails
Dec 24 20:01:15 cn3 xcat.deployment.postbootscript INFO postbootscript end...:fails return with 3
Dec 24 20:01:15 cn3 xcat.deployment.postbootscript ERR postbootscript isnotthere does NOT exist.
Dec 24 20:01:16 cn3 xcat.deployment ERR provision completed with error.(cn3)
Dec 24 20:01:16 mn1 xcat[1]: INFO xcat.updatestatus - cn3: changing status=failed
`, `done, post-failed "fails 3" at 20:01:15, no-postscript "isnotthere" at 20:01:15`},
		"it only says that it failed": {"Dec 24 20:01:16 mn1 xcat[1]: INFO xcat.updatestatus - cn3: changing status=failed\n", `done, boot-failed "" at 20:01:16`},
		"its initrd says why": {`Dec 24 20:00:12 cn3 xcat.deployment INFO =============deployment starting====================
Dec 24 20:00:13 cn3 xcat.deployment ERROR rootimg.cpio.gz does not match its checksum, retrying...
`, `system, initrd-says "rootimg.cpio.gz does not match its checksum, retrying..." at 20:00:13`},
		"it has started again by itself": {`Dec 24 20:02:00 mn1 dhcpd[1]: DHCPDISCOVER from 52:54:00:78:01:13 via prov0
Dec 24 20:02:00 mn1 dhcpd[1]: DHCPACK on 10.78.1.13 to 52:54:00:78:01:13 via prov0
Dec 24 20:02:01 mn1 in.tftpd[2]: RRQ from 10.78.1.13 filename xcat/xnba.kpxe
`, `loader, no-boot-file "" at 20:02:01`},
		"it asks again, and is still the same start": {`Dec 24 20:00:12 mn1 dhcpd[1]: DHCPDISCOVER from 52:54:00:78:01:13 via prov0
Dec 24 20:00:12 mn1 dhcpd[1]: DHCPACK on 10.78.1.13 to 52:54:00:78:01:13 via prov0
`, `initrd, kernel-silent "" at 20:00:12`},
		"it was switched on, and nothing came": {"Dec 24 20:30:00 mn1 xcat[1]: xcat.updatestatus - cn3: changing status=powering-on\n", `on, no-request "" at 20:30:00`},
		"it was offered an address": {`Dec 24 20:30:00 mn1 xcat[1]: xcat.updatestatus - cn3: changing status=powering-on
Dec 24 20:30:04 mn1 dhcpd[1]: DHCPDISCOVER from 52:54:00:78:01:13 (cn3) via 10.78.1.254
Dec 24 20:30:04 mn1 dhcpd[1]: DHCPOFFER on 10.78.1.13 to 52:54:00:78:01:13 (cn3) via 10.78.1.254
`, `asks, not-accepted "10.78.1.13" at 20:30:04`},
		"it has an address and stops": {`Dec 24 20:30:00 mn1 xcat[1]: xcat.updatestatus - cn3: changing status=powering-on
2026-12-24T20:30:04.123456+00:00 mn1 dhcpd[1]: DHCPACK on 10.78.1.13 to 52:54:00:78:01:AA (cn3) via prov0
`, `address, loads-nothing "10.78.1.13" at 20:30:04`},
		"Kea": {`Dec 24 20:30:00 mn1 xcat[1]: xcat.updatestatus - cn3: changing status=powering-on
2026-12-24 20:30:03.501 INFO  [kea-dhcp4.leases/1234.139] DHCP4_LEASE_OFFER [hwtype=1 52:54:00:78:01:13], cid=[no info], tid=0x1: lease 10.78.1.13 will be offered
2026-12-24 20:30:04.501 INFO  [kea-dhcp4.leases/1234.139] DHCP4_LEASE_ALLOC [hwtype=1 52:54:00:78:01:13], cid=[no info], tid=0x1: lease 10.78.1.13 has been allocated for 43200 seconds
`, `address, loads-nothing "10.78.1.13" at 20:30:04`},
	} {
		s := Last(read(beforeIt + c.more).Events("cn3"))
		s.Whole(func(file string, _ time.Time) int64 {
			if strings.Contains(file, "rootimg") {
				return 1000
			}
			return -1
		})
		if got := say(s); got != c.want {
			t.Errorf("%s: got %s, want %s", name, got, c.want)
		}
	}
	if s := Last(nil); say(s) != "nowhere" || !s.Heard().IsZero() {
		t.Errorf("a node that no log has is %s", say(s))
	}
}

// It loads its boot loader again and again.
func TestTries(t *testing.T) {
	text := ""
	for m := range 5 {
		text += fmt.Sprintf("Dec 24 20:%02d:00 mn1 in.tftpd[2]: RRQ from 10.78.1.13 filename xcat/xnba.kpxe\n", m)
	}
	if s := Last(read(text).Events("cn3")); s.Tries != 5 {
		t.Errorf("it was counted %d times", s.Tries)
	}
	if s := Last(read(beforeIt + text).Events("cn3")); s.Tries != 4 { // The first is before the kernel.
		t.Errorf("it was counted %d times", s.Tries)
	}
}

func TestWhen(t *testing.T) {
	r := NewReader(nil, time.Date(2027, 1, 1, 0, 30, 0, 0, time.UTC))
	for line, want := range map[string]string{
		"Dec 31 23:59:58 mn1 x: y":                                         "2026-12-31T23:59:58Z",
		"Jan  1 00:10:00 mn1 x: y":                                         "2027-01-01T00:10:00Z",
		"2026-12-31T23:59:58.123+09:00 mn1 x: y":                           "2026-12-31T14:59:58Z",
		`1.2.3.4 - - [31/Dec/2026:23:59:58 +0900] "GET /x HTTP/1.1" 200 5`: "2026-12-31T14:59:58Z",
		"a line without a time":                                            "",
		"":                                                                 "",
	} {
		at, _ := r.When(line)
		got := at.UTC().Format(time.RFC3339)
		if at.IsZero() {
			got = ""
		}
		if got != want {
			t.Errorf("%q: got %s, want %s", line, got, want)
		}
	}
}
