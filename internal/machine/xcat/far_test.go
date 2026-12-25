//go:build unix

package xcat

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/boot"
)

// The lines are those of a service node of xCAT 2.20.1.
func TestLogsOf(t *testing.T) {
	zipped := func(text string) string {
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		_, _ = z.Write([]byte(text))
		_ = z.Close()
		return b.String()
	}
	asks := func(day int, mac string) string {
		return fmt.Sprintf("Dec %d 21:52:18 sn1 dhcpd[23839]: DHCPDISCOVER from %s via comp0\n", day, mac)
	}
	const mine, other = "52:54:00:78:01:12", "52:54:00:78:01:11"
	web := func(ip, file string) string {
		return ip + ` - - [24/Dec/2026:21:56:07 +0000] "GET ` + file + ` HTTP/1.1" 200 1029 "-" "Wget/1.21.1"` + "\n"
	}
	since := time.Now().Add(-time.Hour)
	for _, shell := range rootShells(t) {
		root := t.TempDir()
		put := func(name, text string, at time.Time) string {
			write(t, filepath.Join(root, name), text)
			touch(t, at, root, name)
			return filepath.Join(root, name)
		}
		now := time.Now()
		files := []string{
			put("messages", asks(24, mine)+asks(24, other)+"Dec 24 21:52:19 sn1 sshd[1]: from "+mine+"\n", now),
			put("web log", web("10.78.11.12", "/install/i/rootimg.cpio.gz")+web("10.78.11.12", "/install/postscripts/repos/x")+web("10.78.11.12", "//tftpboot/mypostscripts/mypostscript.cn2")+web("10.78.11.99", "/install/i/rootimg.cpio.gz"), now),
			filepath.Join(root, "not there"),
			put("silent", asks(20, mine), now.Add(-3*time.Hour)), // Nothing was written to it since.
		}
		put("messages-20261217", asks(17, mine), now.Add(-8*24*time.Hour))
		put("messages-20261224", asks(23, mine), now.Add(-30*time.Minute))
		put("web log.2.gz", zipped(web("10.78.11.12", "/install/i/old")), now.Add(-20*time.Hour))
		put("web log.1.gz", zipped(web("10.78.11.12", "/tftpboot/xcat/xnba/nodes/cn2")), now.Add(-10*time.Minute))
		x := &XCAT{Run: &server{shell: shell}}
		lines, zone, err := x.LogsOf(t.Context(), "sn1", []boot.Who{{Name: "cn2", MACs: []string{mine}, IPs: []string{"10.78.11.12"}}}, files, since)
		want := asks(23, mine) + asks(24, mine) + web("10.78.11.12", "/tftpboot/xcat/xnba/nodes/cn2") + web("10.78.11.12", "/install/i/rootimg.cpio.gz")
		if got := strings.Join(lines, "\n") + "\n"; err != nil || got != want {
			t.Errorf("%s: %v, got\n%swant\n%s", shell, err, got, want)
		}
		if _, off := now.In(zone).Zone(); err == nil {
			if _, here := now.Zone(); off != here {
				t.Errorf("%s: zone %v", shell, zone)
			}
		}
		// Of a site without any log, too, it is known that there is nothing.
		if lines, _, err := x.LogsOf(t.Context(), "sn1", []boot.Who{{Name: "cn2"}}, []string{"/no/such"}, since); err != nil || len(lines) > 0 {
			t.Errorf("%s: got %v, %v", shell, lines, err)
		}
	}
}

func TestLogsOfOneThatDoesNotSayAll(t *testing.T) {
	who := []boot.Who{{Name: "cn1"}}
	for answer, want := range map[string]string{
		"sn1: xt-zone +0900\nsn1: Dec 24 x\n": "cut-short",
		"sn1: sh: grep: not found\n":          "cut-short",
		"":                                    "ask-failed: xdsh: no answer",
	} {
		x, _ := with(map[string]string{"xdsh": answer})
		if _, _, err := x.LogsOf(t.Context(), "sn1", who, nil, time.Now()); err == nil || err.Error() != want {
			t.Errorf("%q: got %v", answer, err)
		}
	}
	x, _ := with(map[string]string{"xdsh": "sn1: xt-zone +0530\nsn1: a\nsn1: xt-end\n"})
	lines, zone, err := x.LogsOf(t.Context(), "sn1", who, nil, time.Now())
	if _, off := time.Now().In(zone).Zone(); err != nil || !slices.Equal(lines, []string{"a"}) || off != 5*3600+1800 {
		t.Errorf("got %v, %v, %v", lines, zone, err)
	}
}
