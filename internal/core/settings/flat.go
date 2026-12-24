package settings

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// Item is one setting with the value that holds.
type Item struct{ Path, Value string }

// Flat lists every setting under the paths that Check uses, in the order they
// are described in.
func (s *Settings) Flat() []Item {
	var all []Item
	flat(&all, "", reflect.ValueOf(*s))
	return all
}

func flat(all *[]Item, path string, v reflect.Value) {
	if d, ok := v.Interface().(Duration); ok {
		*all = append(*all, Item{path, d.String()})
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			flat(all, path, v.Elem())
		}
	case reflect.Struct:
		for i := range v.NumField() {
			flat(all, strings.TrimPrefix(path+"."+v.Type().Field(i).Tag.Get("toml"), "."), v.Field(i))
		}
	case reflect.Map:
		names := make([]string, 0, v.Len())
		for _, k := range v.MapKeys() {
			names = append(names, k.String())
		}
		for _, name := range slices.Sorted(slices.Values(names)) {
			flat(all, path+"."+name, v.MapIndex(reflect.ValueOf(name)))
		}
	case reflect.Slice:
		if words, ok := v.Interface().([]string); ok {
			if len(words) > 0 {
				*all = append(*all, Item{path, fmt.Sprintf("%q", words)})
			}
			return
		}
		for i := range v.Len() {
			flat(all, fmt.Sprintf("%s[%d]", path, i), v.Index(i))
		}
	default:
		// What is empty is what nobody set, and has no value to show.
		text := fmt.Sprint(v.Interface())
		if path == "rollout.stop_after_failures" && text == "0" {
			text = "min(5, 10%)"
		}
		if text != "" {
			*all = append(*all, Item{path, text})
		}
	}
}

// Of leaves only what concerns the nodes of one profile: that profile, the steps
// it uses and the parts of the settings that are for every node.
func (s *Settings) Of(profile string) *Settings {
	c := *s
	c.Profile, c.Step = map[string]Profile{}, map[string]Step{}
	if p, ok := s.Profile[profile]; ok {
		c.Profile[profile] = p
		for _, name := range slices.Concat(p.Leave, p.Steps) {
			c.Step[name] = s.Step[name]
		}
	}
	c.Step = maps.Clone(c.Step)
	return &c
}
