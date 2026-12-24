// Package reason carries why something is as it is, as a code and what it is
// about. The screen says it in the reader's language, and programs read the code.
package reason

// The codes. They are part of the --json output and do not change.
const (
	Silent       = "silent"          // A node gave no answer and nothing said why.
	SSH          = "ssh"             // About: ssh's own words.
	Refused      = "refused"         // About: what the node or ssh said last.
	HostKey      = "host-key"        // The node has another ssh host key than before.
	CutShort     = "cut-short"       // Its answer ended in the middle.
	Unreadable   = "unreadable"      // About: the answer that was not understood.
	NoBuild      = "no-build-id"     // It does not say which build it runs.
	ImageUnread  = "image-unread"    // About: why the packed image could not be read.
	ImageFolder  = "image-folder"    // About: a rootimgdir that is no folder's path.
	ImageNoID    = "image-no-id"     // The packed image has no IMAGEUUID.
	NotPacked    = "not-packed"      // About: an osimage with nothing packed.
	Undefined    = "undefined"       // About: an osimage that is not defined.
	BootsOther   = "boots-other"     // About: the osimage the boot file starts.
	BootsNothing = "boots-nothing"   // The boot file starts no osimage.
	BootsTwo     = "boots-two"       // The boot file names more than one osimage.
	BootUnread   = "boot-unread"     // About: why the boot file could not be read.
	OnServiceN   = "on-service-node" // About: the service node that has the boot file.
	Netboot      = "netboot"         // About: a netboot method whose files are not known.
	PackedAgain  = "packed-again"    // The image it runs was packed again under the same name.
	Runs         = "runs"            // About: the osimage it runs instead.
	WithoutArgs  = "without-args"    // About: kernel arguments it was started without.
	OneNode      = "one-node"        // About: a noderange that is not a single node.
	NoXCAT       = "no-xcat"         // About: the folder it was looked for in.
	TwoProfiles  = "two-profiles"    // About: a node, and the two profiles it is in.
	NoSlurm      = "no-slurm"        // Nodes run slurmd, and Slurm's commands are not here.
	QueueNames   = "queue-names"     // About: a node's name in the scheduler, where none is the same as in xCAT.
	JobsHidden   = "jobs-hidden"     // The scheduler says it is in use, and shows no job on it.
	PowerWord    = "power-word"      // About: what rpower said instead of on or off.
)

// Reason is an error with a code.
type Reason struct {
	Code  string
	About string // A name, or words of another program; never a sentence of ours.
}

// New returns a Reason. about may be "".
func New(code, about string) error { return &Reason{code, about} }

// Error is for logs. People are shown the catalog's text for the code.
func (r *Reason) Error() string {
	if r.About == "" {
		return r.Code
	}
	return r.Code + ": " + r.About
}
