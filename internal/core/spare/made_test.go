package spare

import (
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/image"
)

var noon = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

// Whatever is not exactly as it was made is somebody else's.
func TestOurs(t *testing.T) {
	made := func(change func(*image.Record, *Found)) (*image.Record, Found) {
		id := image.Ident{Dev: 1, Ino: 2, Born: noon}
		r := &image.Record{Name: "r.1", Kind: "build", Folder: "/install/r.1", Ident: id, ID: "u-1"}
		f := Found{Folder: "/install/r.1", Ident: id, ID: "u-1", Packed: true, Files: []string{"kernel", "initrd-stateless.gz", "rootimg.cpio.gz", "rootimg.cpio.gz.sha256"}}
		change(r, &f)
		return r, f
	}
	for _, c := range []struct {
		what   string
		change func(*image.Record, *Found)
		want   bool
	}{
		{"as it was made", func(*image.Record, *Found) {}, true},
		{"a changed copy", func(r *image.Record, _ *Found) { r.Kind = "commit" }, true},
		{"it was brought", func(r *image.Record, _ *Found) { r.Kind = "import" }, false},
		{"a record without a kind", func(r *image.Record, _ *Found) { r.Kind = "" }, false},
		{"its definition has another folder", func(_ *image.Record, f *Found) { f.Folder = "/install/gpu" }, false},
		{"another folder has its name", func(_ *image.Record, f *Found) { f.Ident.Ino = 3 }, false},
		{"the number of its disk is another one", func(_ *image.Record, f *Found) { f.Ident.Dev = 3 }, true},
		{"it was packed again by hand", func(_ *image.Record, f *Found) { f.ID = "u-2" }, false},
		{"it was not finished", func(r *image.Record, f *Found) { r.ID, f.ID, f.Packed = "", "", false }, true},
		{"and somebody has finished it by hand", func(r *image.Record, f *Found) { r.ID, f.ID = "", "" }, false},
		{"somebody keeps a file there that would go, too", func(_ *image.Record, f *Found) { f.Files = append(f.Files, "rootimg.cpio.gz.bak") }, false},
		{"somebody keeps a file there that would stay", func(_ *image.Record, f *Found) { f.Files = append(f.Files, "notes.txt") }, true},
	} {
		if r, f := made(c.change); Ours(r, f) != c.want {
			t.Errorf("%s: not %v", c.what, c.want)
		}
	}
	if Ours(nil, Found{}) {
		t.Error("an image without a record was taken for one of ours")
	}
}

func TestWhatSomebodyCanGoOnWith(t *testing.T) {
	for r, want := range map[*image.Record]bool{
		nil: false, {}: false, {Copied: noon}: true, {Copied: noon, Whole: noon}: false,
	} {
		if Goes(r) != want {
			t.Errorf("%+v: not %v", r, want)
		}
	}
}

func TestNewest(t *testing.T) {
	made := map[string]*image.Record{}
	for i, n := range []string{"r.1", "r.2", "r.3", "r.4", "a.1"} {
		at := noon.Add(time.Duration(i) * time.Hour)
		made[n] = &image.Record{Name: n, Recipe: n[:1], At: at, Whole: at, Checked: at}
	}
	all := func(*image.Record) bool { return true }
	for _, c := range []struct {
		what   string
		change func()
		there  func(*image.Record) bool
		chosen map[string]bool
		keep   int
		want   []string
	}{
		{"the last two of each", func() {}, all, nil, 2, []string{"a.1", "r.3", "r.4"}},
		{"none, if somebody wants it like that", func() {}, all, nil, 0, nil},
		{"the last ones are gone", func() {}, func(r *image.Record) bool { return r.Name != "r.4" && r.Name != "r.3" }, nil, 2, []string{"a.1", "r.1", "r.2"}},
		{"the last one goes now", func() {}, all, map[string]bool{"r.4": true}, 2, []string{"a.1", "r.2", "r.3"}},
		{"the last one was rejected", func() { made["r.4"].Rejected = "no driver" }, all, nil, 2, []string{"a.1", "r.2", "r.3"}},
		{"nobody has judged that one yet", func() { made["r.3"].Checked = time.Time{} }, all, nil, 2, []string{"a.1", "r.2", "r.3"}},
		{"that one was never finished", func() { made["r.3"].Whole = time.Time{} }, all, nil, 2, []string{"a.1", "r.1", "r.2"}},
	} {
		c.change()
		if got := slices.Sorted(maps.Keys(Newest(made, c.keep, c.there, c.chosen))); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v", c.what, got)
		}
	}
}
