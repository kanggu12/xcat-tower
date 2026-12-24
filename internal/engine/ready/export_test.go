package ready

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/settings"
)

func TestExport(t *testing.T) {
	steps := map[string]settings.Step{
		"fs":   {Check: "mountpoint -q /data", Run: "mount /data", Timeout: settings.Duration{Duration: 3 * time.Minute}},
		"tool": {Check: "true", Script: "/etc/x.sh", Timeout: settings.Duration{Duration: time.Minute}},
		"far":  {Check: "true", Here: []string{"x"}}, "away": {Check: "true", Here: []string{"y"}},
	}
	none := errors.New("not there")
	script := func(string) ([]byte, error) { return []byte("#!/bin/sh\n"), nil }
	got, err := Export("compute", []string{"fs", "tool"}, steps, script, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"#!/bin/sh\n", "profile export compute", "% 30))", "step 'fs' 180 1 'mountpoint -q /data' 'mount /data'\nstep 'tool' 60 1 'true' '", " " + Lock + " sh"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	for _, left := range []string{"PROFILE", "SPREAD", "LOCK", "ASKING", "BETWEEN", "REST", "# STEPS"} {
		if strings.Contains(got, left) {
			t.Errorf("%s is still in it", left)
		}
	}
	if _, err := Export("compute", []string{"far", "fs", "away"}, steps, script, 0); err == nil || err.Error() != "here-steps: far, away" {
		t.Errorf("got %v", err)
	}
	if _, err := Export("compute", []string{"tool"}, steps, func(string) ([]byte, error) { return nil, none }, 0); !errors.Is(err, none) {
		t.Errorf("got %v", err)
	}
}
