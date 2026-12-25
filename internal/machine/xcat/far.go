package xcat

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/boot"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
)

// reading is how long a service node may take to look through its logs.
const reading = time.Minute

// search is a line of shell that finds the lines about starts in logs, and in what logrotate
// has made of them since. $1 is from when on they matter, $2 the names of the nodes, a line
// for each, and the rest are the logs. What the nodes load for their postscripts is most of
// what a web server logs, and says nothing here.
const search = `search() { since=$1 names=$2; shift 2; echo "xt-zone $(date +%z)"
for f; do { ls -tr "$f"-[0-9]* "$f".[0-9]* 2>/dev/null; printf '%s\n' "$f"; } | while IFS= read -r l; do
if [ -f "$l" ] && [ "$(stat -c %Y "$l")" -ge "$since" ]; then zcat -f "$l"; fi
done | grep -aF "$names" | grep -aE 'DHCP|BOOTRE|tftpd|xcat[.]| HTTP/' | grep -avE ' /+(install|tftpboot)/+(postscripts|mypostscripts)/' | tail -n 100000
done; echo xt-end; }
`

// LogsOf returns the lines that the logs of a service node have about the starts of some
// nodes since a time, and its time zone.
func (x *XCAT) LogsOf(ctx context.Context, server string, who []boot.Who, files []string, since time.Time) ([]string, *time.Location, error) {
	var all []string
	zone := time.Local
	for part := range slices.Chunk(who, some) {
		var names []string
		for _, w := range part {
			names = append(append(append(names, w.Name), w.MACs...), w.IPs...)
		}
		line := "export LC_ALL=C\n" + search + "search " + strconv.FormatInt(since.Unix(), 10) + " " + Quote(strings.Join(names, "\n"))
		for _, f := range files {
			line += " " + Quote(f)
		}
		limit := strconv.Itoa(int(reading.Seconds()))
		said, silent := x.dsh(ctx, []string{server}, "timeout "+limit+" sh -c "+Quote(line), reading+10*time.Second)
		lines := said[server]
		if len(lines) == 0 {
			return nil, nil, silent(server)
		}
		at, ok := strings.CutPrefix(lines[0], "xt-zone ")
		if last := len(lines) - 1; !ok || last == 0 || lines[last] != "xt-end" {
			return nil, nil, reason.New(reason.CutShort, "")
		}
		if t, err := time.Parse("-0700", at); err == nil {
			zone = t.Location()
		}
		all = append(all, lines[1:len(lines)-1]...)
	}
	return all, zone, nil
}
