package config

import (
	"fmt"

	"github.com/pelletier/go-toml/v2/unstable"
)

// index finds the line of every table and key, under the same paths that the
// checks use: "hook[1].on". count is how many there are of each table that is a
// list, and goes on from one file to the next.
func index(text []byte, at func(int) place, count map[string]int) map[string]place {
	found := map[string]place{}
	var p unstable.Parser
	p.Reset(text)
	table := ""
	for p.NextExpression() {
		e := p.Expression()
		switch e.Kind {
		case unstable.Table, unstable.ArrayTable:
			table = join("", e, count)
			if e.Kind == unstable.ArrayTable {
				count[table]++
				table = fmt.Sprintf("%s[%d]", table, count[table]-1)
			}
			found[table] = at(line(&p, e))
		case unstable.KeyValue:
			value(&p, table, e, count, at, found)
		}
	}
	return found
}

// value notes a key, and the keys of the table that is written in one line.
func value(p *unstable.Parser, table string, e *unstable.Node, count map[string]int, at func(int) place, found map[string]place) {
	path := join(table, e, count)
	found[path] = at(line(p, e))
	inline := func(path string, table *unstable.Node) {
		for it := table.Children(); it.Next(); {
			value(p, path, it.Node(), count, at, found)
		}
	}
	switch v := e.Value(); v.Kind {
	case unstable.InlineTable:
		inline(path, v)
	case unstable.Array:
		for it := v.Children(); it.Next(); { // hook = [{...}, {...}] adds to the same list as [[hook]].
			if it.Node().Kind == unstable.InlineTable {
				count[path]++
				item := fmt.Sprintf("%s[%d]", path, count[path]-1)
				found[item] = at(line(p, e))
				inline(item, it.Node())
			}
		}
	}
}

// join puts the parts of a key after the table it is in. A table below one that
// is a list belongs to the last of that list.
func join(path string, e *unstable.Node, count map[string]int) string {
	for it := e.Key(); it.Next(); {
		if n := count[path]; n > 0 {
			path = fmt.Sprintf("%s[%d]", path, n-1)
		}
		if path != "" {
			path += "."
		}
		path += string(it.Node().Data)
	}
	return path
}

func line(p *unstable.Parser, e *unstable.Node) int {
	it := e.Key()
	it.Next()
	return p.Shape(it.Node().Raw).Start.Line
}
