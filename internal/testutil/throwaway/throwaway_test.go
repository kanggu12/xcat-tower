//go:build linux

package throwaway

import (
	"strings"
	"testing"
)

// TestAFolderOfTheMachineIsSeen gives what the kernel tells of mounts in containers.
func TestAFolderOfTheMachineIsSeen(t *testing.T) {
	const plain = `621 552 0:68 / / rw,relatime master:196 - overlay overlay rw,lowerdir=/var/lib/docker/overlay2/l/A,upperdir=/b
622 621 0:71 / /proc rw,nosuid,nodev,noexec,relatime - proc proc rw
623 621 0:72 / /dev rw,nosuid - tmpfs tmpfs rw,size=65536k,mode=755
624 622 0:72 /null /proc/kcore rw,nosuid - tmpfs tmpfs rw,size=65536k,mode=755
630 621 8:48 /var/lib/docker/containers/c/resolv.conf /etc/resolv.conf rw,relatime - ext4 /dev/sdd rw
631 621 8:48 /var/lib/docker/volumes/xcat-tower-go-mod/_data /go/pkg/mod rw,relatime master:1 - ext4 /dev/sdd rw
`
	for add, fine := range map[string]bool{
		"": true,
		"640 621 8:48 /root/work /src ro,relatime - ext4 /dev/sdd rw\n":                  true,
		"640 621 8:48 /root/work /src rw,relatime - ext4 /dev/sdd rw\n":                  false,
		"640 621 0:90 / /mnt/c rw,noatime - 9p C:\\134 rw,dirsync\n":                     false,
		"640 621 8:48 /root/rose /src rw,relatime shared:1 - ext4 /dev/sdd ro\n":         false,
		"640 621 0:24 /docker.sock /run/docker.sock rw,nosuid - tmpfs tmpfs rw,size=1\n": false,
		// The /tmp of the machine is a filesystem of its own there.
		"640 621 0:40 / /tmp rw,nosuid - tmpfs tmpfs rw,size=1\n":        false,
		"640 621 0:90 / /dev/shm rw,nosuid - tmpfs shm rw,size=65536k\n": true,
		"640 621 8:48\n": false,
	} {
		if err := lent(strings.NewReader(plain + add)); (err == nil) != fine {
			t.Errorf("%q: %v", add, err)
		}
	}
	if lent(strings.NewReader("21 1 8:48 / / rw,relatime - ext4 /dev/sdd rw\n")) == nil {
		t.Error("a machine's own root passed")
	}
}
