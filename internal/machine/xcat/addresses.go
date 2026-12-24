package xcat

import (
	"context"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/boot"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

// Addresses is by what the logs of the servers know nodes: their network cards, and the
// addresses that they are given.
func (x *XCAT) Addresses(ctx context.Context, names []string) ([]boot.Who, error) {
	attrs := []string{"ip", "mac"}
	out, err := x.call(ctx, answer, "lsdef", "-t", "node", "-l", "-i", strings.Join(attrs, ","), "-o", strings.Join(names, ","))
	if err != nil {
		return nil, err
	}
	objects, err := stanzas(out, attrs)
	if err != nil {
		return nil, err
	}
	all := make([]boot.Who, 0, len(objects))
	at := map[string]int{}
	ask := []string{"getent", "hosts"}
	for _, o := range objects {
		short, _, _ := strings.Cut(o.name, ".")
		at[o.name], at[short] = len(all), len(all)
		all = append(all, boot.Who{Name: o.name, MACs: boot.MACs(o.attrs["mac"]), IPs: list(o.attrs["ip"])})
		ask = append(ask, o.name)
	}
	// xCAT may have the address only in the way in which this machine finds names. One that
	// it does not find ends getent with an error, and the others are there all the same.
	found, _ := x.Run.Run(ctx, run.Cmd{Args: ask, Timeout: time.Minute})
	for line := range strings.Lines(found.Stdout) { // "10.0.0.11       cn1.cluster.test cn1"
		f := strings.Fields(line)
		for _, name := range f[min(1, len(f)):] {
			if i, ok := at[name]; ok {
				all[i].IPs = append(all[i].IPs, f[0])
				break
			}
		}
	}
	return all, nil
}
