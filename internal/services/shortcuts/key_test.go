package shortcuts

import "testing"

func TestSuggestedKeys(t *testing.T) {
	for in, want := range map[string]string{
		"<ctrl><shift>F9":   "<Control><Shift>F9",
		"<shift><ctrl>a":    "<Control><Shift>a",
		"<Super>space":      "<Super>space",
		"<alt>Return":       "<Alt>Return",
		"F9":                "F9",
		"Pause":             "Pause",
		"XF86AudioPlay":     "XF86AudioPlay",
		"AudioPlay":         "AudioPlay",
		"<shift>F1":         "<Shift>F1",
		"a":                 "", // would stop the letter working everywhere
		"<shift>a":          "",
		"space":             "",
		"Return":            "",
		"":                  "",
		"<ctrl>":            "",
		"<ctrl":             "",
		"<nope>a":           "",
		"<mod2>a":           "",
		"<ctrl>a b":         "",
		"<ctrl>a<shift>":    "",
		"<ctrl>\u202egpj":   "",
		"<ctrl><ctrl>a":     "<Control>a",
		"<Primary><alt>End": "<Control><Alt>End",
	} {
		if got := suggested(in); got != want {
			t.Errorf("suggested(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestKeyLabels(t *testing.T) {
	for in, want := range map[string]string{
		"<Control><Shift>F9": "Ctrl+Shift+F9",
		"<Super>m":           "Super+M",
		"<Alt>Page_Up":       "Alt+Page Up",
		"XF86AudioPlay":      "AudioPlay",
		"":                   "",
	} {
		if got := Label(in); got != want {
			t.Errorf("Label(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestKeysThatTakeOverTyping(t *testing.T) {
	for key, want := range map[string]bool{"a": true, "<Shift>a": true, "space": true, "Return": true,
		"F9": false, "<Control>a": false, "Pause": false, "": false} {
		if got := TakesTyping(key); got != want {
			t.Errorf("TakesTyping(%q) = %t", key, got)
		}
	}
}
