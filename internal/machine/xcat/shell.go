package xcat

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
)

// Answer is what a line of shell came to on a node.
type Answer struct {
	Exit int      // As a shell has it.
	Said []string // Its lines, those of errors among them.
}

// Late reports whether it was stopped because it did not end in time.
func (a Answer) Late() bool { return a.Exit == 124 || a.Exit == 137 }

// Last is the last thing it said, which is what an error is about as a rule.
func (a Answer) Last() string {
	for _, l := range slices.Backward(a.Said) {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return fmt.Sprintf("it ended with %d and said nothing", a.Exit)
}

// Shell runs a line of shell on nodes. It is not known what it came to on one that did not
// answer, or that was lost on the way.
func (x *XCAT) Shell(ctx context.Context, names []string, line string, limit time.Duration) map[string]fact.Of[Answer] {
	// The node ends it itself: one that is only cut off here would go on there. A second
	// shell reads the line, so that no quote or comment in it reaches what comes after.
	//
	// What it says goes to a file first. A daemon that it starts can keep that open for as
	// long as it runs, and ssh would wait for it. The last line need not have an end.
	line = fmt.Sprintf("f=$(mktemp /run/xcat-tower.XXXXXX) || f=/dev/null; timeout -k 5 %d sh -c %s </dev/null >$f 2>&1; e=$?;"+
		" tail -c 20000 $f; [ $f = /dev/null ] || rm -f $f; echo; echo xt-exit $e", max(1, int(limit.Seconds())), Quote(line))
	all := make(map[string]fact.Of[Answer], len(names))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for part := range slices.Chunk(names, batch) {
		wg.Go(func() {
			said, why := x.dsh(ctx, part, line, limit+10*time.Second)
			mu.Lock()
			defer mu.Unlock()
			for _, n := range part {
				all[n] = exit(said[n], why(n))
			}
		})
	}
	wg.Wait()
	return all
}

// exit reads what a node has said.
func exit(lines []string, why error) fact.Of[Answer] {
	if len(lines) == 0 {
		return fact.Unknown[Answer](why)
	}
	code, ok := strings.CutPrefix(lines[len(lines)-1], "xt-exit ")
	n, err := strconv.Atoi(code)
	if !ok || err != nil {
		return fact.Unknown[Answer](reason.New(reason.CutShort, ""))
	}
	return fact.Some(Answer{Exit: n, Said: lines[:len(lines)-1]})
}

// Quote makes one word of a shell.
func Quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
