// Package cluster has the nodes and images as xCAT defines them.
package cluster

import (
	"slices"
	"strings"
	"time"
)

// Node is one node of xCAT's database, with what its groups give it.
type Node struct {
	Name     string
	Groups   []string
	Arch     string
	Mgt      string // How xCAT turns it on and off: "ipmi", "openbmc", ... or "".
	Netboot  string // "xnba", "petitboot", "grub2", ...
	Assigned string // The osimage it is given at its next boot, or "".
	// What xCAT last heard about it and when, or "" and zero. It stays as it was
	// when a node goes down by itself.
	Status   string
	StatusAt time.Time
	// The service nodes that it is started and reached by, with commas between them, or ""
	// for the management node.
	ServiceNode string
	TFTPServer  string // The machine that it loads its files from, when somebody has set one.
	NodeType    string // "mn", "service", ... among others, or "".
	HWType      string // "blade", "lpar", "cec", ... or "".
	TFTPDir     string // Where its boot files are, when that is not the site's folder.
}

// Servers are the service nodes that a node is started and reached by. Any of them can do
// it where there is more than one.
func (n Node) Servers() []string {
	return strings.FieldsFunc(n.ServiceNode, func(r rune) bool { return r == ',' || r == ' ' })
}

// Device reports whether it is a switch, a power strip or a management controller:
// something in xCAT's list of nodes that no shell can be opened on.
func (n Node) Device() bool {
	// mgt says what turns a node on. A partition of a Power machine has "hmc" or "fsp"
	// there and is a node like any other. Only these two manage nothing but themselves.
	if n.Mgt == "switch" || n.Mgt == "pdu" {
		return true
	}
	kinds := strings.FieldsFunc(n.NodeType+","+n.HWType, func(r rune) bool { return r == ',' || r == ' ' })
	return slices.ContainsFunc(kinds, func(k string) bool {
		switch k {
		case "switch", "pdu", "cec", "bpa", "fsp", "hmc", "frame", "cmm", "mp", "ivm":
			return true
		}
		return false
	})
}

// Image is one osimage definition.
type Image struct {
	Name       string
	Provmethod string // "netboot", "install", "statelite", "raw", ...
	Profile    string
	Arch       string
	OS         string // "rocky9.6".
	RootImgDir string // Of a diskless image: where its files are.
	RootFS     string // Of a statelite image: "ramdisk", or "nfs" or "" for one that is mounted.
	KernelArgs string // addkcmdline.
}

// Diskless reports whether nodes load the whole image into memory, which is the
// kind that is built and rolled out here.
func (i Image) Diskless() bool { return i.Provmethod == "netboot" }

// Statelite reports whether some of the files of its nodes are kept elsewhere.
func (i Image) Statelite() bool { return i.Provmethod == "statelite" }

// Mounted reports whether nodes mount the image's folder as their root. Nothing is
// packed then, and a change in the folder reaches them at once.
func (i Image) Mounted() bool { return i.Statelite() && i.RootFS != "ramdisk" }

// Packs reports whether nodes load a file that has to be packed first.
func (i Image) Packs() bool { return i.Diskless() || i.Statelite() && !i.Mounted() }
