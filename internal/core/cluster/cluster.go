// Package cluster has the nodes and images as xCAT defines them.
package cluster

import "time"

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
	// The service node it boots from, or "" for the management node.
	ServiceNode string
	NodeType    string // "mn", "service", ... among others, or "".
}

// Image is one osimage definition.
type Image struct {
	Name       string
	Provmethod string // "netboot", "install", "statelite", "raw", ...
	Profile    string
	Arch       string
	OS         string // "rocky9.6".
	RootImgDir string // Of a diskless image: where its files are.
	KernelArgs string // addkcmdline.
}

// Diskless reports whether nodes load the whole image into memory, which is the
// kind that is built and rolled out here.
func (i Image) Diskless() bool { return i.Provmethod == "netboot" }
