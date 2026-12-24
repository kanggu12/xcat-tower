package report

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/front/words"
	"github.com/kanggu12/xcat-tower/internal/machine/config"
)

// Problems writes what is wrong with the settings, as compilers do: editors jump
// to a line that begins with a file and a number.
func (t Text) Problems(all []config.Problem) {
	for _, p := range all {
		at := p.File
		if p.Line > 0 {
			at += fmt.Sprintf(":%d", p.Line)
		}
		if p.Path != "" {
			at += ": " + p.Path
		}
		text := words.T("setting." + p.Code)
		if p.About != "" {
			text = words.T("setting."+p.Code, p.About)
		}
		fmt.Fprintln(t.W, at+": "+text)
	}
}

// Fine says which files were read and that nothing is wrong with them.
func (t Text) Fine(dir string, names []string) {
	if len(names) == 0 {
		fmt.Fprintln(t.W, words.T("config.none", dir))
		return
	}
	fmt.Fprintln(t.W, words.T("config.fine", strings.Join(names, ", ")))
}

// Settings writes every setting with its value and where it is written.
func (t Text) Settings(items []settings.Item, where func(string) string) {
	path, value := 0, 0
	for _, i := range items {
		path = max(path, ansi.StringWidth(i.Path))
		if w := ansi.StringWidth(i.Value); w <= 40 { // One long command does not move all the others.
			value = max(value, w)
		}
	}
	for _, i := range items {
		fmt.Fprintln(t.W, strings.TrimRight(pad(i.Path, path)+"  "+pad(i.Value, value)+"  "+where(i.Path), " "))
	}
}
