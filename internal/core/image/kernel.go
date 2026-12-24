package image

import "slices"

// Installed is what kernels are in an image, the newest first, and what modules each has:
// two lists with the same value are the same.
type Installed struct {
	Versions []string
	Modules  map[string]string
}

// Boots tells which kernel an image starts with after it was changed, and whether its
// initrd has to be made anew. now is what is in the image, before what was in the one
// that it is a copy of, and runs the kernel of that one, or "".
func Boots(runs string, before, now Installed) (kernel string, anew bool) {
	for _, v := range now.Versions {
		if !slices.Contains(before.Versions, v) {
			return v, true // Somebody has installed it to have it used.
		}
	}
	if slices.Contains(now.Versions, runs) {
		// The same kernel with other modules: the initrd has some of them, and those of the
		// image would not go with them.
		return runs, now.Modules[runs] != before.Modules[runs]
	}
	if len(now.Versions) == 0 {
		return "", false
	}
	return now.Versions[0], true
}
