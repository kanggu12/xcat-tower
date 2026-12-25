// Package report writes what a command found, for people and for programs.
package report

import (
	"io"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// column is how a table's column is lined up.
type column struct {
	title string
	right bool // Numbers end below each other.
}

// table writes rows below their titles. Nothing is cut off: a name that is cut
// is another name.
func table(w io.Writer, indent string, cols []column, rows [][]string) {
	widths := make([]int, len(cols))
	head := make([]string, len(cols))
	for i, c := range cols {
		head[i], widths[i] = c.title, ansi.StringWidth(c.title)
	}
	for _, r := range rows {
		for i := range r { // A note can have several lines, and a row has one.
			r[i] = strings.ReplaceAll(r[i], "\n", " ")
		}
		for i, cell := range r {
			widths[i] = max(widths[i], ansi.StringWidth(cell))
		}
	}
	for _, r := range append([][]string{head}, rows...) {
		var b strings.Builder
		b.WriteString(indent)
		for i, cell := range r {
			pad := strings.Repeat(" ", widths[i]-ansi.StringWidth(cell))
			if cols[i].right {
				cell = pad + cell
			} else {
				cell += pad
			}
			if i > 0 {
				b.WriteString("  ")
			}
			b.WriteString(cell)
		}
		io.WriteString(w, strings.TrimRight(b.String(), " ")+"\n")
	}
}
