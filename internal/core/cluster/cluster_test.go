package cluster

import "testing"

func TestDevice(t *testing.T) {
	for _, c := range []struct {
		what string
		node Node
		want bool
	}{
		{"a server with a BMC", Node{Mgt: "ipmi", NodeType: "osi"}, false},
		{"nothing is set", Node{}, false},
		// As the manual pages of xCAT define the partitions of a Power machine: mgt is
		// only the way to its power.
		{"a partition behind an FSP", Node{Mgt: "fsp", NodeType: "ppc,osi", HWType: "lpar"}, false},
		{"a partition behind an HMC", Node{Mgt: "hmc", NodeType: "ppc,osi", HWType: "lpar"}, false},
		{"a partition behind an IVM", Node{Mgt: "ivm", NodeType: "ppc,osi"}, false},
		{"a blade", Node{Mgt: "blade", NodeType: "osi", HWType: "blade"}, false},
		{"the FSP itself", Node{Mgt: "fsp", NodeType: "ppc", HWType: "fsp"}, true},
		{"the HMC itself", Node{Mgt: "hmc", NodeType: "ppc", HWType: "hmc"}, true},
		{"a machine of partitions", Node{Mgt: "fsp", NodeType: "ppc", HWType: "cec"}, true},
		{"the module of a chassis", Node{Mgt: "blade", NodeType: "mp", HWType: "cmm"}, true},
		{"a switch, by its type", Node{NodeType: "switch"}, true},
		{"a switch, by what manages it", Node{Mgt: "switch"}, true},
		{"a switch among other types", Node{NodeType: "osi, switch"}, true},
		{"a PDU", Node{Mgt: "pdu"}, true},
	} {
		if got := c.node.Device(); got != c.want {
			t.Errorf("%s: got %v", c.what, got)
		}
	}
}
