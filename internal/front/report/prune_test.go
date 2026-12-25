//go:build linux

package report

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/engine/prune"
)

func item(name string, why error) *prune.Item {
	return &prune.Item{Deletion: image.Deletion{Name: name, Folder: "/install/" + name, Files: []string{"kernel", "rootimg.gz"}}, Root: true, Why: why}
}

func TestSpare(t *testing.T) {
	big, named, kept := item("r.1", nil), item("mine", nil), item("r.9", reason.New(reason.RunsOn, "cn1,cn2"))
	big.Size, big.Made, big.Record = 3<<30, noon, &image.Record{Whole: noon, Rejected: "no"}
	named.Named, named.Size, kept.Named = true, 1<<30, true
	named.Temps, named.Copies = []string{".packimage-mn1+abcdefgh"}, "/tftpboot/xcat/osimage/mine"
	gone := item("r.0", nil) // Only copies are left of it.
	gone.Only, gone.Named, gone.Far, gone.Files = true, true, []string{"sn2"}, nil
	p := &prune.Plan{Servers: []string{"sn1", "sn2"}, Images: []*prune.Item{big, named, gone, kept, item("r.2", reason.New(reason.GivenTo, "cn1")), item("r.3", reason.New(reason.IsNewest, "")),
		item("r.4", reason.New(reason.IsNewest, "")), item("r.5", reason.New(reason.Touched, "")), item("r.6", errors.New("it cannot be read"))}}
	for all, want := range map[bool]string{
		false: `To delete
  OSIMAGE  STATE        SIZE    BUILT
  r.1      rejected     3.0G  1 h ago
  mine                  1.0G
  r.0      only on sn2
  3 images, 4.0G
  /install/mine: rootimg/, kernel, rootimg.gz, .packimage-mn1+abcdefgh
  /tftpboot/xcat/osimage/mine: all of it
Not deleted
  - r.9  running on cn1,cn2
5 kept: 1 in use, 2 among the newest of their osimage, 2 for other reasons. --all shows them
Their copies on sn1,sn2 are deleted, too.
`,
		true: `To delete
  OSIMAGE  STATE        SIZE    BUILT
  r.1      rejected     3.0G  1 h ago
  mine                  1.0G
  r.0      only on sn2
  3 images, 4.0G
  /install/mine: rootimg/, kernel, rootimg.gz, .packimage-mn1+abcdefgh
  /tftpboot/xcat/osimage/mine: all of it
Not deleted
  - r.9  running on cn1,cn2
  - r.2  assigned to cn1
  - r.3  among the newest of its osimage
  - r.4  among the newest of its osimage
  - r.5  it was changed after it was built. It is deleted only when named
  - r.6  it cannot be read
Their copies on sn1,sn2 are deleted, too.
`,
	} {
		var b bytes.Buffer
		Text{W: &b, ASCII: true}.Spare(p, all, noon.Add(time.Hour))
		if b.String() != want {
			t.Errorf("got\n%s\nwant\n%s", b.String(), want)
		}
	}
	var b bytes.Buffer
	Text{W: &b}.Spare(&prune.Plan{Servers: []string{"sn1"}}, false, noon)
	if b.String() != "Nothing to delete.\n" {
		t.Errorf("got %q", b.String())
	}
	b.Reset()
	NewLines(&b).Spare(&prune.Plan{Images: []*prune.Item{big, kept}})
	lines := strings.Split(b.String(), "\n")
	if want := `{"type":"prune","image":"r.1","folder":"/install/r.1","goes":true,"why":null,"half_gone":false,"size":3221225472,"made":"2026-12-24T12:00:00Z","files":["kernel","rootimg.gz"],"copies":"","copies_on":[],"only_copies":false}`; lines[0] != want {
		t.Errorf("got %s", lines[0])
	}
	if !strings.Contains(lines[1], `"goes":false,"why":{"code":"runs-on","about":"cn1,cn2"},"half_gone":false,"size":0,"made":null`) {
		t.Errorf("got %s", lines[1])
	}
}
