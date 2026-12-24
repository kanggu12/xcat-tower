package queue

import "testing"

func TestOutAndBusy(t *testing.T) {
	for state, want := range map[string][2]bool{ // Gets no new jobs, has jobs.
		"IDLE":                {false, false},
		"IDLE+DRAIN":          {true, false},
		"ALLOCATED":           {false, true},
		"MIXED+DRAIN":         {true, true},
		"IDLE+COMPLETING":     {false, true},
		"DOWN":                {true, false},
		"IDLE+NOT_RESPONDING": {true, false},
		"IDLE*":               {true, false}, // The same, from an older Slurm.
		"DOWN*":               {true, false},
		"ALLOCATED*":          {true, true},
		"IDLE~":               {false, false}, // Switched off to save power, and started for the next job.
		"IDLE+CLOUD":          {false, false},
		"":                    {false, false},
	} {
		n := Node{State: state}
		if n.Out() != want[0] || n.Busy() != want[1] {
			t.Errorf("%s: out %v, busy %v", state, n.Out(), n.Busy())
		}
	}
}

// Only a drained node is out for good, whatever else keeps it from getting jobs now.
func TestDrain(t *testing.T) {
	for state, want := range map[string]struct{ drain, takes, unfit, restarts bool }{
		"IDLE":                   {takes: true},
		"MIXED":                  {takes: true},
		"IDLE+DRAIN":             {drain: true},
		"IDLE*+DRAIN":            {drain: true},
		"DRAINED":                {drain: true},
		"DOWN+DRAIN":             {drain: true},
		"DOWN":                   {},
		"IDLE*":                  {},
		"IDLE+NOT_RESPONDING":    {},
		"IDLE+DRAIN+INVALID_REG": {drain: true, unfit: true},
		"IDLE+INVALID_REG":       {unfit: true},
		"MIXED+REBOOT_REQUESTED": {takes: true, restarts: true},
		"DOWN+REBOOT_ISSUED":     {restarts: true},
		"MIXED@":                 {takes: true, restarts: true},
		"DOWN^":                  {restarts: true},
	} {
		n := Node{State: state}
		if n.Drain() != want.drain || n.Takes() != want.takes || n.Unfit() != want.unfit || n.Restarts() != want.restarts {
			t.Errorf("%s: drain %v, takes %v, unfit %v, restarts %v", state, n.Drain(), n.Takes(), n.Unfit(), n.Restarts())
		}
	}
}

func TestMarks(t *testing.T) {
	const by = " [root@2026-12-25T01:52:56]"
	for reason, want := range map[string]string{
		Mark("t47", "new image") + by:                       "t47",
		Mark("t47", "new image"):                            "t47",
		Mark("t47", "new image") + " : Not responding" + by: "t47", // As Slurm 24.11 has it after a restart.
		"broken disk" + by:                                  "",
		"see xcat-tower t47: new image" + by:                "",
		"xcat-tower is broken here: look" + by:              "", // A person's words, about this program.
		"":                                                  "",
	} {
		if got := (Node{State: "IDLE+DRAIN", Reason: reason}).Marked(); got != want {
			t.Errorf("%q: got %q", reason, got)
		}
	}
	// Somebody gave it back, and the reason was left behind.
	if got := (Node{State: "IDLE", Reason: Mark("t47", "new image") + by}).Marked(); got != "" {
		t.Errorf("got %q for a node that is in service", got)
	}
}

func TestByHand(t *testing.T) {
	const by = " [slurm@2026-12-25T01:52:56]"
	for reason, want := range map[string]bool{
		"":                                false,
		"Not responding" + by:             false,
		"Node unexpectedly rebooted" + by: false,
		"Low RealMemory (reported:100 < 100.00% of configured:200)" + by: false,
		"gres/gpu count reported lower than configured (3 < 4)" + by:     false,
		"Not responding : reboot timed out" + by:                         false,
		"broken disk" + by:                                               true,
		"broken disk : Not responding" + by:                              true,
		"Low airflow, see ticket 12" + by:                                true,
		"Not responding, called the vendor" + by:                         true,
		"broken [slot 3]" + by:                                           true,
	} {
		if got := (Node{State: "DOWN", Reason: reason}).ByHand(); got != want {
			t.Errorf("%q: got %v", reason, got)
		}
	}
	if got := (Node{Reason: "broken [slot 3]" + by}).Words(); got != "broken [slot 3]" {
		t.Errorf("got %q", got)
	}
	if got := (Node{Reason: "broken [slot 3]"}).Words(); got != "broken [slot 3]" {
		t.Errorf("got %q", got)
	}
}

// A node that gets no jobs, and nobody has said that it should not.
func TestAlone(t *testing.T) {
	for _, c := range []struct{ state, reason, want string }{
		{"IDLE", "", ""},
		{"IDLE", "Not responding [slurm@now]", ""}, // It is back, and the reason was left behind.
		{"DOWN", "Node unexpectedly rebooted [slurm@now]", "Node unexpectedly rebooted"},
		{"DOWN", "none", "DOWN"},
		{"IDLE+NOT_RESPONDING", "", "IDLE+NOT_RESPONDING"},
		{"UNKNOWN+DRAIN+INVALID_REG", "Low RealMemory (reported:1 < 100.00% of configured:2) [slurm@now]", "Low RealMemory (reported:1 < 100.00% of configured:2)"},
		{"DOWN", "bad fan [ann@now]", ""},
		{"IDLE+DRAIN", "bad fan [ann@now]", ""},
		{"IDLE+DRAIN", "", ""}, // Slurm never does that without a word.
		{"IDLE+DRAIN", Mark("t47", "deploy"), ""},
		{"DOWN+REBOOT_ISSUED", "", ""},
	} {
		if got := (Node{State: c.state, Reason: c.reason}).Alone(); got != c.want {
			t.Errorf("%s %q: got %q", c.state, c.reason, got)
		}
	}
}
