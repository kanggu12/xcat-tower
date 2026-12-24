package state

import (
	"path"
	"strings"
)

// Root is where a diskless node's root came from.
type Root struct {
	Folder    string // The osimage's folder on the server, or "" when the line does not say.
	Statelite bool   // Some of its files are kept elsewhere.
}

// RootOf reads it from a kernel command line, or from the same line in a boot file,
// where the server's name can still be a word that the boot loader fills in.
func RootOf(cmdline string) Root {
	var r Root
	for _, a := range words(cmdline) {
		key, value, _ := strings.Cut(a, "=")
		switch key {
		case "STATEMNT":
			r.Statelite = true
		case "imgurl": // http://10.0.0.1:80//install/netboot/x/rootimg.cpio.gz
			if _, rest, ok := strings.Cut(value, "://"); ok {
				if _, file, ok := strings.Cut(rest, "/"); ok {
					r.Folder = path.Dir(path.Clean("/" + file))
				}
			}
		case "NFSROOT": // 10.0.0.1:/install/netboot/x
			r.Folder = exported(value)
		case "root": // nfs:10.0.0.1:/install/netboot/x/rootimg:ro
			if value, ok := strings.CutPrefix(value, "nfs:"); ok {
				r.Folder = strings.TrimSuffix(exported(value), "/rootimg")
			}
		}
	}
	return r
}

// exported is the folder in "server:/folder:options". An address of IPv6 has colons
// of its own, and stands in brackets.
func exported(value string) string {
	at := strings.Index(value, ":/")
	if at < 0 {
		return ""
	}
	dir, _, _ := strings.Cut(value[at+1:], ":")
	return path.Clean(dir)
}
