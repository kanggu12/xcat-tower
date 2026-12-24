//go:build linux

package inside

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestARoomArrivesAsItWasGiven(t *testing.T) {
	r := Room{Root: "/install/a", Dev: 1 << 40, Ino: 1<<63 + 1, Host: "compute", Copy: []Copy{{From: "/a b", To: "/opt/"}},
		Repos: []string{"/install/os"}, Install: []string{"tmux"}, Script: "/x", Shell: true}
	args, err := r.Args()
	if err != nil || len(args) != 3 || args[1] != Command {
		t.Fatalf("got %q, %v", args, err)
	}
	var got Room
	if err := json.Unmarshal([]byte(args[2]), &got); err != nil || !reflect.DeepEqual(got, r) {
		t.Errorf("got %+v, %v", got, err)
	}
}

// The environment of whoever starts it can have passwords, and paths that are not there.
func TestLittleOfTheEnvironmentGoesIn(t *testing.T) {
	got := Environ([]string{"PATH=/opt/xcat/bin", "XCATROOT=/opt/xcat", "TOKEN=secret", "TERM=xterm", "LD_PRELOAD=/x.so", "HOME=/home/a"}, []string{"proxy=http://p b"})
	if !slices.Contains(got, "TERM=xterm") || !slices.Contains(got, "HOME=/root") || got[len(got)-1] != "proxy=http://p b" {
		t.Errorf("got %q", got)
	}
	if all := strings.Join(got, " "); strings.Contains(all, "xcat") || strings.Contains(all, "secret") || strings.Contains(all, "LD_") {
		t.Errorf("got %q", got)
	}
}

func TestHost(t *testing.T) {
	for image, want := range map[string]string{"compute": "compute", "": "image", strings.Repeat("a", 62) + ".-b": strings.Repeat("a", 62)} {
		if got := Host(image); got != want {
			t.Errorf("%q: got %q", image, got)
		}
	}
}

// A script that goes on after a command that failed leaves an image that looks right.
func TestInterpreter(t *testing.T) {
	at := filepath.Join(t.TempDir(), "script")
	for text, want := range map[string]string{
		"touch /a\n":                        "/bin/sh -e",
		"":                                  "/bin/sh -e",
		"#!/bin/bash\ntrue\n":               "/bin/bash -e",
		"#! /bin/bash -x\n":                 "/bin/bash -x -e",
		"#!/usr/bin/env bash\n":             "/usr/bin/env bash -e",
		"#!/usr/bin/python3\nprint()\n":     "/usr/bin/python3",
		"#!/usr/bin/env python3\n":          "/usr/bin/env python3",
		"#!\n":                              "/bin/sh -e",
		"#!/bin/sh":                         "/bin/sh -e",
		"# " + strings.Repeat("long ", 100): "/bin/sh -e",
	} {
		if err := os.WriteFile(at, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(interpreter(at), " "); got != want+" "+at {
			t.Errorf("%q: got %q", text, got)
		}
	}
}
