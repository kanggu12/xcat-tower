//go:build linux && throwaway

package cli

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// The logs are those of this machine, which is why it takes one that is thrown away.
func TestDiagnose(t *testing.T) {
	l := newCluster(t, "cn7", "cn8")
	l.write("xcat/hung/cn7", "")
	l.write("xcat/nodes/cn7", "groups=all\nmgt=ipmi\nnetboot=xnba\nprovmethod=r.2\nip=10.0.0.7\nmac=02:00:00:00:00:07\nstatus=netbooting\nstatustime="+
		time.Now().Add(-2*time.Hour).Format("01-02-2006 15:04:05")+"\n")
	l.must(os.MkdirAll("/var/log/httpd", 0o755))
	f, err := os.OpenFile("/var/log/httpd/access_log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	l.must(err)
	at := time.Now().Add(-2 * time.Hour).Format("02/Jan/2006:15:04:05 -0700")
	_, err = fmt.Fprintf(f, "10.0.0.7 - - [%s] \"GET /tftpboot/xcat/osimage/r.2/initrd-stateless.gz HTTP/1.1\" 200 9 \"-\" \"iPXE\"\n"+
		"10.0.0.7 - - [%s] \"GET /install/r.2/rootimg.gz HTTP/1.1\" 403 9 \"-\" \"Wget\"\n", at, at)
	l.must(err, f.Close())

	l.has(l.want(exitSome, "", "diagnose", "cn7"), "it was not given a file: 403 /install/r.2/rootimg.gz", "Last start")
	l.has(l.want(exitSome, "", "diagnose", "cn7,cn8"), "cn7", "403", "cn8", "nothing wrong was found")
	l.has(l.want(exitDone, "", "diagnose", "cn8"), "nothing wrong was found")
	out := l.want(exitSome, "", "diagnose", "cn7,cn8", "--json")
	l.has(out, `"code":"file-refused","about":"403 /install/r.2/rootimg.gz"`, `"command":"diagnose","exit":1`)
	if n := strings.Count(out, `"type":"diagnosis"`); n != 2 {
		t.Errorf("%d nodes in\n%s", n, out)
	}
	// A mistake in the rules is one in the settings.
	l.write("settings/config.toml", "[diagnose]\nrules = \""+l.dir+"/settings/rules.toml\"\n")
	l.write("settings/rules.toml", "[[rule]]\nmatch = \"a(\"\n")
	l.has(l.want(exitUnknown, "", "diagnose", "cn7"), "rules.toml:2: rule[0].match")
}
