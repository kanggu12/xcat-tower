//go:build linux

package deploy

import (
	"cmp"
	"context"
	"sync"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// Serves is what a service node has for nodes.
type Serves struct {
	Why error // Why it does not answer, or nil.
	// Has tells by osimage why nodes cannot load it from there, or nil.
	Has map[string]error
}

// far are the questions to service nodes.
type far interface {
	Served(ctx context.Context, e xcat.Errand) xcat.Served
	Packed(i cluster.Image) xcat.Packed
}

// servings is how many service nodes are asked side by side.
const servings = 16

// serving asks service nodes for osimages. tftp are the folders with their kernels, or none
// when these are on this machine.
func serving(ctx context.Context, on far, servers []string, images []cluster.Image, tftp []string) map[string]Serves {
	if len(tftp) == 0 {
		tftp = []string{""}
	}
	var loads []xcat.Load
	for _, i := range images {
		packed := on.Packed(i)
		for _, dir := range tftp {
			loads = append(loads, xcat.Load{Image: i, Packed: packed, TFTP: dir})
		}
	}
	all := make(map[string]Serves, len(servers))
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, servings)
	for _, s := range servers {
		wg.Go(func() {
			slots <- struct{}{}
			got := on.Served(ctx, xcat.Errand{Server: s, Images: loads})
			<-slots
			is := Serves{Why: got.Why, Has: map[string]error{}}
			for _, l := range loads {
				is.Has[l.Name] = cmp.Or(is.Has[l.Name], got.Loads[xcat.LoadedBy{TFTP: l.TFTP, Image: l.Name}])
			}
			mu.Lock()
			defer mu.Unlock()
			all[s] = is
		})
	}
	wg.Wait()
	return all
}
