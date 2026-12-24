package ready

import (
	_ "embed"
	"fmt"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// atBoot is a script that takes the node that it runs on through steps, as a Crew does it.
//
//go:embed atboot.sh
var atBoot string

// Export returns a script with which a node takes itself through the steps of a profile when
// it boots. Whoever restarts a node by other means has it ready then, too.
//
// spread is over how long nodes that boot together begin with it. script has those of the
// steps.
func Export(profile string, steps []string, of map[string]settings.Step, script func(step string) ([]byte, error), spread time.Duration) (string, error) {
	var here []string
	var b strings.Builder
	for _, name := range steps {
		s := of[name]
		if len(s.Here) > 0 { // The node cannot do that by itself.
			here = append(here, name)
			continue
		}
		run := s.Run
		if s.Script != "" {
			text, err := script(name)
			if err != nil {
				return "", err
			}
			run = file(text)
		}
		most := 1
		if s.Retry != nil {
			most += *s.Retry
		}
		fmt.Fprintf(&b, "step %s %d %d %s %s\n", xcat.Quote(name), seconds(s.Timeout.Duration), most, xcat.Quote(s.Check), xcat.Quote(run))
	}
	if len(here) > 0 {
		return "", reason.New(reason.HereSteps, strings.Join(here, ", "))
	}
	head, foot, _ := strings.Cut(atBoot, "# STEPS\n")
	head = strings.NewReplacer("PROFILE", profile, "SPREAD", fmt.Sprint(int(spread.Seconds())), "LOCK", Lock,
		"ASKING", fmt.Sprint(seconds(checking)), "BETWEEN", fmt.Sprint(seconds(between)), "REST", fmt.Sprint(seconds(rest))).Replace(head)
	return head + b.String() + foot, nil
}

func seconds(d time.Duration) int { return max(1, int(d.Seconds())) }
