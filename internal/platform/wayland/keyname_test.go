package wayland

import "testing"

// A shortcut names the key, not the symbol its modifiers select.
func TestKeyNameIsTheUnmodifiedKey(t *testing.T) {
	k := loadResolver(t, "keymap-de.xkb")
	for _, tc := range []struct {
		name string
		mask uint32
		code uint32
		want string
	}{
		{"plain", 0, evY, "z"},
		{"Shift+2", maskShift, ev2, "2"},
		{"Ctrl+Shift+A", maskShift | maskCtrl, evA, "a"},
		{"AltGr+Q", maskMod5, evQ, "q"},
		{"umlaut", maskShift, evApostrophe, "adiaeresis"},
		{"Shift+Tab", maskShift, 15, "Tab"},
		{"F9", maskCtrl, 67, "F9"},
		{"a modifier is no key", maskCtrl, 29, ""},
	} {
		k.setMask(tc.mask, 0, 0, 0)
		if got := k.keyName(tc.code); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
		if sym, _ := k.peek(ev2); tc.mask == maskShift && sym != '"' {
			t.Errorf("%s: naming the key lost the held modifiers", tc.name)
		}
	}
}

func TestKeyEventsCarryTheKeyName(t *testing.T) {
	o := &owner{keymap: loadResolver(t, "keymap-de.xkb")}
	o.setModifiers(maskShift, 0, 0, 0)
	if e := o.keyEvent(EventKeyPress, ev2, 1); e.KeyName != "2" || e.Sym != '"' {
		t.Fatalf("event = %+v", e)
	}
	o.keymap = nil
	if e := o.keyEvent(EventKeyPress, ev2, 1); e.KeyName != "2" {
		t.Fatalf("without a keymap: %+v", e)
	}
}
