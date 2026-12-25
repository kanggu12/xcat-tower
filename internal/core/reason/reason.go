// Package reason carries why something is as it is, as a code and what it is
// about. The screen has words for it, and programs read the code.
package reason

// The codes. They are part of the --json output and do not change.
const (
	Silent          = "silent"           // A node gave no answer and nothing said why.
	SSH             = "ssh"              // About: ssh's own words.
	Refused         = "refused"          // About: what the node or ssh said last.
	HostKey         = "host-key"         // The node has another ssh host key than before.
	AskFailed       = "ask-failed"       // The command that asks the nodes failed. About: what it said.
	Stopped         = "stopped"          // Somebody stopped it before everything was read.
	CutShort        = "cut-short"        // Its answer ended in the middle.
	Unreadable      = "unreadable"       // About: the answer that was not understood.
	NoBuild         = "no-build-id"      // It does not say which build it runs.
	ImageUnread     = "image-unread"     // About: why the packed image could not be read.
	NoFolder        = "no-folder"        // About: an osimage without a rootimgdir or what xCAT makes one from.
	ImageFolder     = "image-folder"     // About: a rootimgdir that is no folder's path.
	ImageNoID       = "image-no-id"      // The packed image has no IMAGEUUID.
	Packing         = "packing"          // The packed file is from before the IMAGEUUID, or not whole.
	NotPacked       = "not-packed"       // About: an osimage with nothing packed.
	Undefined       = "undefined"        // About: an osimage that is not defined.
	BootsOther      = "boots-other"      // About: the osimage the boot file starts.
	BootsNothing    = "boots-nothing"    // The boot file starts no osimage.
	BootsTwo        = "boots-two"        // The boot file names more than one osimage.
	OldKernel       = "old-kernel"       // About: an osimage whose kernel or initrd is no longer the one that nodes load.
	NewKernel       = "new-kernel"       // About: the image. Its kernel was made after its files were packed.
	NoKernel        = "no-kernel"        // About: an osimage whose kernel or initrd is not where nodes load it.
	BootUnread      = "boot-unread"      // About: why the boot file could not be read.
	ServerSilent    = "server-silent"    // About: the service nodes of a node, of which none answers.
	ServerLacks     = "server-lacks"     // About: the service node that does not have an image as it is packed here.
	OnServiceN      = "on-service-node"  // About: the service node that has the boot file.
	Netboot         = "netboot"          // About: a netboot method whose files are not known.
	PackedAgain     = "packed-again"     // The image it runs was packed again under the same name.
	Runs            = "runs"             // About: the osimage it runs instead.
	WithoutArgs     = "without-args"     // About: kernel arguments it was started without.
	WithArgs        = "with-args"        // About: kernel arguments it was started with and is not given any more.
	NoArgsYet       = "no-args-yet"      // About: kernel arguments of its osimage that its boot file does not have.
	OneNode         = "one-node"         // About: a noderange that is not a single node.
	NoXCAT          = "no-xcat"          // About: the folder it was looked for in.
	TwoProfiles     = "two-profiles"     // About: a node, and the two profiles it is in.
	NoSlurm         = "no-slurm"         // Nodes run slurmd, and Slurm's commands are not here.
	NoSlurmSeen     = "no-slurm-seen"    // Slurm's commands are not here, and without an answer it cannot be told whether there is one.
	NotListed       = "not-listed"       // It runs slurmd, and the scheduler does not list it.
	Outside         = "outside"          // The scheduler does not have it, so there is nothing to return it to.
	SameName        = "same-name"        // About: the name in the scheduler that this node shares with another.
	JobsHidden      = "jobs-hidden"      // The scheduler says it is in use, and shows no job on it.
	QueueNames      = "queue-names"      // About: a node's name in the scheduler, where none is the same as in xCAT.
	PowerWord       = "power-word"       // About: what rpower said instead of on or off.
	Aborted         = "aborted"          // Somebody asked the task to stop. About: who.
	NotStarted      = "not-started"      // The process of a task ended before it began. About: what it said last.
	IsBuild         = "is-build"         // About: the recipe of an image that is a build itself.
	NotDiskless     = "not-diskless"     // About: the provmethod of an osimage that is not netboot.
	OtherArch       = "other-arch"       // About: the osarch of an image that this machine cannot make.
	NotPlain        = "not-plain"        // About: a name or a folder that xCAT's shell commands would break.
	NoRoom          = "no-room"          // About: how much is needed and how much there is.
	LowRoom         = "low-room"         // About: how much is left where the images are.
	NoRequest       = "no-request"       // About: "". Where the start of a node has ended, from here on.
	NoOffer         = "no-offer"         // About: what the DHCP server says about that, or "".
	NotAccepted     = "not-accepted"     // About: the address that it was offered.
	LoadsNothing    = "loads-nothing"    // About: the address that it has.
	NoBootFile      = "no-boot-file"     // About: "".
	NoKernelYet     = "no-kernel-yet"    // About: "".
	NoInitrd        = "no-initrd"        // About: "".
	KernelSilent    = "kernel-silent"    // About: "".
	NoRoot          = "no-root"          // About: "".
	RootStuck       = "root-stuck"       // About: "".
	SystemSilent    = "system-silent"    // About: "".
	InScript        = "in-script"        // About: the postscript that it runs, or "".
	FileRefused     = "file-refused"     // About: the status of HTTP, and the file.
	FileShort       = "file-short"       // About: the file.
	InitrdSays      = "initrd-says"      // About: an error, in the words of xCAT's part in the initrd.
	PostFailed      = "post-failed"      // About: the postscript, and what it returned.
	NoPostscript    = "no-postscript"    // About: the postscript.
	BootFailed      = "boot-failed"      // About: "".
	StaysOff        = "stays-off"        // It was switched on, and its BMC says that it is off.
	BMCSilent       = "bmc-silent"       // About: why.
	WentSilent      = "went-silent"      // About: when its start was done.
	NoTrace         = "no-trace"         // About: since when the logs were read.
	Elsewhere       = "elsewhere"        // About: the service node that starts a node.
	ServersUnseen   = "servers-unseen"   // About: a service node that does not say which images it starts nodes with, and why.
	CopiesStay      = "copies-stay"      // About: the service nodes that still have files of a deleted image, and why.
	NotCarried      = "not-carried"      // About: the service node that an image could not be copied to, and why.
	LogsUnread      = "logs-unread"      // About: the service node whose logs could not be read, and why.
	ConsoleSays     = "console-says"     // About: a line, or what a rule of the site makes of it.
	UnitsFailed     = "units-failed"     // About: their names.
	UnitsUnknown    = "units-unknown"    // About: why a node does not say which of its services have failed.
	LeftOut         = "left-out"         // About: the task that has left a node out of the scheduler, and has ended.
	SlurmOut        = "slurm-out"        // About: why Slurm gives a node no jobs, when nobody has told it to.
	WasOut          = "was-out"          // About: why the scheduler gave a node no jobs before a task took it.
	PostsLate       = "posts-late"       // About: how far xCAT's scripts have come on a node.
	LongStart       = "long-start"       // A node has been starting for longer than any should take.
	NotRoot         = "not-root"         // It takes root.
	HalfPacked      = "half-packed"      // About: how many files of an image packimage has left out, and one of them.
	PackedLate      = "packed-late"      // An image was packed after its build had stopped.
	Incomplete      = "incomplete"       // About: the file that an image lacks.
	OtherImage      = "other-image"      // About: the name that the packed files have instead.
	StillUsed       = "still-used"       // About: the processes that still work in the folder of an image.
	NotOurs         = "not-ours"         // About: an osimage that this program did not make.
	Replaced        = "replaced"         // About: an osimage whose definition or folder is not the one that was made.
	Refusal         = "refused-by-hook"  // About: the command of a hook, and what it said.
	Demo            = "demo"             // The cluster is made up, and nothing can be changed.
	Busy            = "busy"             // About: an image that another process works at.
	Finished        = "finished"         // About: an image that is whole, and is not changed any more.
	NotCopied       = "not-copied"       // About: an image that has nothing in it that could be changed.
	ScriptFailed    = "script"           // About: how what was run in an image ended.
	GivenTo         = "assigned"         // About: the nodes and groups that an image is assigned to.
	InBootFile      = "in-boot-file"     // About: the boot file that names an image.
	RunsOn          = "runs-on"          // About: the nodes that run an image.
	InTask          = "in-task"          // About: the task that works with an image.
	SharedWith      = "shared"           // About: the osimages that have files in the folder of another one.
	IsNewest        = "newest"           // It is one of the last ones of its recipe.
	NodesUnseen     = "nodes-unseen"     // About: nodes of which it is not known what they run.
	NoNodes         = "no-nodes"         // xCAT names no node at all.
	Pattern         = "pattern"          // About: a group whose osimage is a pattern, and that has no node.
	OtherRmimage    = "other-rmimage"    // About: the SHA-256 of an rmimage that nobody has read.
	OtherDaemon     = "other-daemon"     // About: the machine whose xCAT is asked, which is not this one.
	GoneUnseen      = "gone-unseen"      // About: why it is not known what a deleted image is assigned to.
	NoRealFolder    = "no-real-folder"   // About: what should be the folder of an image.
	OddFile         = "odd-file"         // About: a file of an image that is none, or a link that leads out of it.
	PackedElsewhere = "packed-elsewhere" // About: the file by which another machine shows that it packs an image.
	WideFolder      = "wide-folder"      // About: a folder that has more in it than one image.
	NotLoaded       = "not-loaded"       // About: the provmethod of an osimage that nodes do not load.
	NoRootimg       = "no-rootimg"       // About: what is left of an image that has no rootimg any more.
	Touched         = "touched"          // Somebody has done something to an image since it was made here.
	BeingDeleted    = "being-deleted"    // About: an image that is deleted, or that is half gone.
	HalfGone        = "half-gone"        // About: what is still there of an image after it was deleted.
	NotGone         = "not-gone"         // About: an osimage whose definition is still there after rmdef.
	GivenLate       = "assigned-late"    // About: the nodes that a deleted image was assigned to meanwhile.
	Orphan          = "orphan"           // About: the folder of an osimage that xCAT does not know any more.
	Pruning         = "pruning"          // Another process deletes images.
	Continues       = "continues"        // It is not finished, and somebody can go on with it.
	NoneBefore      = "none-before"      // About: an image that is the first one of its recipe.
	NoTask          = "no-task"          // About: the task that there is no record of.
	NotAtWork       = "not-at-work"      // About: a task that no process works at.
	NewerRecords    = "newer-records"    // The records are of a later version.
	GivenBack       = "given-back"       // Somebody gave the node back to the scheduler, or a job is on it again.
	DownByHand      = "down-by-hand"     // About: why somebody has set the node down in the scheduler.
	SlurmRestarts   = "slurm-restarts"   // Slurm restarts the node by itself as soon as it has no job.
	JobsStay        = "jobs-stay"        // About: how many jobs were still there when the time was up.
	NotAssigned     = "not-assigned"     // About: what a node is assigned after nodeset.
	AssignedOther   = "assigned-other"   // About: the osimage that somebody else has assigned meanwhile.
	NotUndone       = "not-undone"       // About: the osimage that a node still has, though it does not run it.
	NoWayBack       = "no-way-back"      // About: the osimage that a node has, where nothing is known to go back to.
	NotRestarted    = "not-restarted"    // It was told to, and still is in the boot from before.
	NotOff          = "not-off"          // It was told to switch itself off, and is still on.
	NotReady        = "not-ready"        // About: the step that did not come to what it checks, and its last words.
	NotBack         = "not-back"         // About: what xCAT heard last from a node that did not come back.
	NoNode          = "no-node"          // xCAT does not have the node any more.
	NotRead         = "not-read"         // Nobody can tell how a node is. About: why.
	XCATSilent      = "xcat-silent"      // xCAT has not told anything for a while.
	KeepsRestarting = "keeps-restarting" // It has restarted by itself again and again.
	NoPower         = "no-power"         // About: why the BMC of a node could not be asked.
	LowReg          = "low-reg"          // About: what Slurm says is missing of a node.
	NotTaken        = "not-taken"        // About: the state that a node has in the scheduler after it was given back.
	NoDaemon        = "no-slurmd"        // It was given back to Slurm, and does not run Slurm's daemon.
	QueueSilent     = "queue-silent"     // The scheduler has not answered for long.
	CanaryFailed    = "canary-failed"    // About: the node.
	NoCanary        = "no-canary"        // There is no node that could go first.
	CanaryIsReady   = "canary-ready"     // The first nodes are ready, and it was asked to stop there.
	TooMany         = "too-many"         // About: how many nodes have failed.
	TooSlow         = "too-slow"         // About: the command that did not end in time.
	Changed         = "image-changed"    // About: the osimage that is not what it was when the task began.
	Already         = "already"          // It is as it should be, and nothing has to be done to it.
	HasIt           = "has-it"           // The node is assigned the osimage already.
	Protected       = "protected"        // About: the reason that the settings give.
	Manages         = "management-node"  // It is the management node.
	Serves          = "service-node"     // It is a service node.
	NoServer        = "device"           // It is a switch or another device, and no server.
	OnDisk          = "on-disk"          // It runs from its disk.
	Installs        = "installs"         // About: the osimage by which xCAT installs a node.
	Unscheduled     = "unscheduled"      // The scheduler does not have it.
	Unseen          = "unseen"           // It does not answer, and nobody has ever seen it run an image.
	NodeArch        = "node-arch"        // About: the architecture of a node, which is not that of the image.
	IsOn            = "is-on"            // It is on already.
	IsOff           = "is-off"           // It is off already.
	Works           = "works"            // The scheduler gives it jobs.
	KeptOut         = "kept-out"         // About: why somebody has taken a node out of the scheduler.
	HereSteps       = "here-steps"       // About: steps that this machine does for the nodes.
	NoSteps         = "no-steps"         // Nothing is set that would make it ready.
	NoStart         = "no-start"         // About: the mgt of a node that cannot be started from here.
	HandStart       = "by-hand"          // Somebody has to switch it on.
	Count           = "count"            // About: how many there are.
	NotEnded        = "not-ended"        // About: a task that can still go on.
	Rejected        = "rejected"         // About: what a build.done hook said about an image.
	Unfinished      = "unfinished"       // About: an image that is not whole, or that nobody has checked.
	NotFirst        = "not-first"        // About: a node that is to go first, and cannot take part.
	Taken           = "taken"            // About: the tasks that have some of the nodes, and which.
	OneGo           = "one-go"           // About: a task that cannot be paused or gone on with.
	AtWork          = "at-work"          // About: a task that has not stopped.
	GoesBack        = "goes-back"        // About: a task that was aborted, and is on its way back.
	GaveNone        = "gave-none"        // About: a task that has not given nodes an osimage.
	WayBack         = "way-back"         // About: the tasks before which nodes ran an image.
	Other           = "error"            // About: the words of whatever failed.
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
