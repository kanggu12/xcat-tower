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
