//go:build linux

package disk

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestInstalled(t *testing.T) {
	dir := t.TempDir()
	for file, text := range map[string]string{
		"usr/lib/modules/5.14.0-70.el9/modules.dep":  "a",
		"boot/vmlinuz-5.14.0-70.el9":                 "",
		"usr/lib/modules/5.14.0-503.el9/modules.dep": "b",
		"usr/lib/modules/5.14.0-503.el9/vmlinuz":     "",
		"usr/lib/modules/5.14.0-9.el9/modules.dep":   "c", // Its kernel has been removed, and its drivers were left.
		"usr/lib/modules/5.14.0-999.el9/extra/x.ko":  "d", // A driver for a kernel that is not there.
		"boot/vmlinuz-5.14.0-999.el9":                "",
	} {
		write(t, filepath.Join(dir, file), text)
	}
	got, err := Installed(t.Context(), dir)
	if err != nil || !slices.Equal(got.Versions, []string{"5.14.0-503.el9", "5.14.0-70.el9"}) {
		t.Fatalf("got %v, %v", got, err)
	}
	if a, b := got.Modules["5.14.0-503.el9"], got.Modules["5.14.0-70.el9"]; a == b || len(a) != 64 {
		t.Errorf("got %q and %q", a, b)
	}
	if got, err := Installed(t.Context(), filepath.Join(dir, "boot")); err == nil {
		t.Errorf("a folder without modules: %v", got)
	}
}

func TestRepos(t *testing.T) {
	dir := t.TempDir()
	for _, repo := range []string{"os9.4/BaseOS", "os9.4/AppStream", "other/x86_64"} {
		write(t, filepath.Join(dir, repo, "repodata", "repomd.xml"), "")
	}
	write(t, filepath.Join(dir, "os9.4", "BaseOS", "Packages", "a.rpm"), "")
	if err := os.Symlink("os9.4", filepath.Join(dir, "os9")); err != nil {
		t.Fatal(err)
	}
	got := Repos(t.Context(), []string{filepath.Join(dir, "os9"), "http://mn1/addons", filepath.Join(dir, "none"), "", "relative", filepath.Join(dir, "other")})
	want := []string{filepath.Join(dir, "os9.4", "AppStream"), filepath.Join(dir, "os9.4", "BaseOS"), "http://mn1/addons", filepath.Join(dir, "other", "x86_64")}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}
