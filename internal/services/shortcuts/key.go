package shortcuts

import (
	"regexp"
	"strings"
)

// Modifiers in the order a key is written.
var modifiers = []struct{ written, label string }{
	{"Control", "Ctrl"}, {"Alt", "Alt"}, {"Shift", "Shift"}, {"Super", "Super"},
}

var modifierNames = map[string]string{
	"control": "Control", "ctrl": "Control", "ctl": "Control", "primary": "Control",
	"alt": "Alt", "mod1": "Alt", "shift": "Shift", "shft": "Shift", "super": "Super", "mod4": "Super",
}

var (
	keyName = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)
	// Keys that type nothing and move nothing, so one can be taken alone.
	loneKey = regexp.MustCompile(`^(F[0-9]{1,2}|(XF86)?(Audio|Launch|Mon|Camera|Mic)[A-Za-z0-9]*|XF86[A-Za-z0-9]+|Pause|Scroll_Lock|Print|Menu)$`)
)

// Key writes a key the way GNOME does, such as <Control><Shift>F9. held names
// the modifiers; name is the key's xkb name.
func Key(held map[string]bool, name string) string {
	if !keyName.MatchString(name) {
		return ""
	}
	var b strings.Builder
	for _, m := range modifiers {
		if held[m.written] {
			b.WriteString("<" + m.written + ">")
		}
	}
	return b.String() + name
}

func parse(key string) (held map[string]bool, name string, ok bool) {
	held = map[string]bool{}
	for strings.HasPrefix(key, "<") {
		token, rest, closed := strings.Cut(key[1:], ">")
		modifier, known := modifierNames[strings.ToLower(token)]
		if !closed || !known {
			return nil, "", false
		}
		held[modifier], key = true, rest
	}
	return held, key, keyName.MatchString(key)
}

// valid returns key in its one spelling, or "" when it is no key.
func valid(key string) string {
	held, name, ok := parse(key)
	if !ok {
		return ""
	}
	return Key(held, name)
}

// suggested is the key an app proposed, or "" for one the user must pick: a
// plain letter would stop working in every other window.
func suggested(key string) string {
	key = valid(key)
	if TakesTyping(key) {
		return ""
	}
	return key
}

// TakesTyping reports a key that other windows need for typing.
func TakesTyping(key string) bool {
	held, name, ok := parse(key)
	return ok && !held["Control"] && !held["Alt"] && !held["Super"] && !loneKey.MatchString(name)
}

// Label is a key as the user reads it: Ctrl+Shift+F9.
func Label(key string) string {
	held, name, ok := parse(key)
	if !ok {
		return ""
	}
	var parts []string
	for _, m := range modifiers {
		if held[m.written] {
			parts = append(parts, m.label)
		}
	}
	name = strings.ReplaceAll(strings.TrimPrefix(name, "XF86"), "_", " ")
	if len(name) == 1 {
		name = strings.ToUpper(name)
	}
	return strings.Join(append(parts, name), "+")
}
