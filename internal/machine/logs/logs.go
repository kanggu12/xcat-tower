// Package logs reads the logs of the machine that starts the nodes, and their consoles.
package logs

import (
	"bufio"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/visible"
)

// files are where the logs are on the systems that xCAT runs on: of rsyslog, of xCAT, of
// Kea, and of the web server.
var files = []string{
	"/var/log/messages", "/var/log/syslog", "/var/log/xcat/cluster.log", "/var/log/xcat/computes.log", "/var/log/kea/kea-dhcp4.log",
	"/var/log/httpd/access_log", "/var/log/apache2/access_log", "/var/log/apache2/access.log", "/var/log/apache2/other_vhosts_access.log",
}

// consoles are the folders that the console servers write to. goconserver, conserver and
// Confluent each have one file for a node.
var consoles = []string{"/var/log/consoles", "/var/log/goconserver/nodes", "/var/log/confluent/consoles"}

// longest is more than a line of a log has. The rest of a longer one is not read.
const longest = 64 << 10

// Read gives line every line from since on that the logs have, one log after the other. when
// reads the time of a line. root is "" but in tests. It returns the logs that it has read,
// and an error for each that is there and could not be read.
func Read(ctx context.Context, root string, since time.Time, when func(line string) time.Time, line func(string)) (read []string, err error) {
	var failed []error
	for _, name := range files {
		path := root + name
		f, err := os.Open(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			failed = append(failed, err)
			continue
		}
		starts, err := from(f, since, when)
		if err == nil && starts == 0 { // What is asked for can begin in the one before it.
			failed = append(failed, before(ctx, path, since, when, line))
		}
		if err == nil {
			_, err = f.Seek(starts, io.SeekStart)
		}
		if err == nil {
			err = lines(ctx, f, line)
		}
		if err = errors.Join(err, f.Close()); err != nil {
			failed = append(failed, err)
			continue
		}
		read = append(read, name)
	}
	return read, errors.Join(append(failed, ctx.Err())...)
}

// lines reads to the end. The last line can be half written, and is not passed on.
func lines(ctx context.Context, f io.Reader, line func(string)) error {
	in := bufio.NewReaderSize(f, longest)
	for n := 0; ; n++ {
		text, err := in.ReadSlice('\n')
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			line(string(text))
			for errors.Is(err, bufio.ErrBufferFull) {
				_, err = in.ReadSlice('\n')
			}
			if err != nil && !errors.Is(err, io.EOF) {
				return err
			}
		case errors.Is(err, io.EOF):
			return nil
		case err != nil:
			return err
		default:
			line(string(bytes.TrimRight(text, "\r\n")))
		}
		if n%4096 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

// from finds where the lines from a time on begin: a log can have gigabytes, and what is
// asked for is at its end. 0 also when the whole log is later than that.
func from(f *os.File, since time.Time, when func(string) time.Time) (int64, error) {
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	low, high := int64(0), st.Size() // What is asked for begins between them.
	for high-low > longest {
		middle := low + (high-low)/2
		at, err := after(f, middle, high, when)
		if err != nil {
			return 0, err
		}
		if !at.IsZero() && at.Before(since) {
			low = middle
		} else {
			high = middle
		}
	}
	if low == 0 {
		return 0, nil
	}
	// It can be in the middle of a line, which has no time then and is passed over.
	return low, nil
}

// some is how many lines are read to tell what time it is at a place in a log. Nodes write
// into it as well, and the clock of one that starts can be hours behind: it is the latest
// time that counts, and a start has hundreds of lines.
const some = 4000

// after is the latest time in the lines after a place, or zero.
func after(f *os.File, place, end int64, when func(string) time.Time) (time.Time, error) {
	in := bufio.NewReaderSize(io.NewSectionReader(f, place, end-place), longest)
	if _, err := in.ReadString('\n'); err != nil { // The rest of the line it is in.
		return time.Time{}, ignoreEnd(err)
	}
	var last time.Time
	for range some {
		text, err := in.ReadString('\n')
		if err != nil {
			return last, ignoreEnd(err)
		}
		if at := when(strings.TrimRight(text, "\r\n")); at.After(last) {
			last = at
		}
	}
	return last, nil
}

func ignoreEnd(err error) error {
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// before reads what logrotate has made of a log since then, the oldest first: NAME-20261220,
// NAME.1, with or without .gz.
func before(ctx context.Context, path string, since time.Time, when func(string) time.Time, line func(string)) error {
	type old struct {
		name string
		at   time.Time // When it was written to last.
	}
	var olds []old
	for _, pattern := range []string{path + "-[0-9]*", path + ".[0-9]*"} {
		all, err := filepath.Glob(pattern)
		if err != nil {
			return err
		}
		for _, name := range all {
			if st, err := os.Stat(name); err == nil && st.Mode().IsRegular() && !st.ModTime().Before(since) {
				olds = append(olds, old{name, st.ModTime()})
			}
		}
	}
	slices.SortFunc(olds, func(a, b old) int { return cmp.Or(a.at.Compare(b.at), cmp.Compare(b.name, a.name)) }) // NAME.2 is older than NAME.1.
	var failed []error
	for _, o := range olds { // One that cannot be read is no reason to pass over the others.
		failed = append(failed, one(ctx, o.name, since, when, line))
	}
	return errors.Join(failed...)
}

// one reads a log that was put away.
func one(ctx context.Context, last string, since time.Time, when func(string) time.Time, line func(string)) error {
	f, err := os.Open(last)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if strings.HasSuffix(last, ".gz") {
		z, err := gzip.NewReader(f)
		if err != nil {
			return &fs.PathError{Op: "read", Path: last, Err: err}
		}
		return lines(ctx, z, line)
	}
	starts, err := from(f, since, when)
	if err == nil {
		_, err = f.Seek(starts, io.SeekStart)
	}
	if err != nil {
		return err
	}
	return lines(ctx, f, line)
}

// Console is the end of what a node has written to its console.
type Console struct {
	Path  string
	At    time.Time // When something was written last.
	Lines []string
}

// tail is how much of a console is read.
const tail = 128 << 10

// Last reads the end of a node's console. dir is the folder of the site, or "" for those
// of the known console servers. nil: there is none.
func Last(root, dir, node string) (*Console, error) {
	if node != filepath.Base(node) { // A name is never a path.
		return nil, nil
	}
	dirs := consoles
	if dir != "" {
		dirs = []string{dir}
	}
	for _, d := range dirs {
		for _, name := range []string{node, node + ".log"} {
			c, err := console(root + filepath.Join(d, name))
			if err != nil || c != nil {
				return c, err
			}
		}
	}
	return nil, nil
}

var (
	// places move to another line. Firmware writes its screens that way, without any newline.
	places = regexp.MustCompile(`\x1b\[\d*;?\d*[Hf]|\x1b\[\d*[JEF]`)
	// controls are colours, titles and the like.
	controls = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[()*+][0-9A-Za-z]|\x1b[=>78cDEHMNOZ]`)
)

func console(path string) (*Console, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, nil
	}
	text, err := io.ReadAll(io.NewSectionReader(f, max(0, st.Size()-tail), tail))
	if err != nil {
		return nil, err
	}
	c := &Console{Path: path, At: st.ModTime()}
	for l := range strings.SplitSeq(controls.ReplaceAllString(places.ReplaceAllString(string(text), "\n"), ""), "\n") {
		// A line that is written over again and again is what it was last.
		l = strings.TrimRight(l, "\r")
		l = l[strings.LastIndexByte(l, '\r')+1:]
		if l = strings.TrimRight(visible.Text(l), " \t"); strings.TrimSpace(l) != "" {
			c.Lines = append(c.Lines, l)
		}
	}
	return c, nil
}

// Files are where the logs are looked for.
func Files() []string { return slices.Clone(files) }

// Where are the folders that consoles are looked for in.
func Where() []string { return slices.Clone(consoles) }
