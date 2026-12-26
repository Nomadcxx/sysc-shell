package shell

import (
	"slices"
	"strings"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/settings"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
	"github.com/Nomadcxx/sysc-shell/internal/walls"
)

var screensaverEffects = []string{
	"matrix", "matrix-art", "fire", "fire-text", "fireworks", "rain", "rain-art",
	"beams", "beam-text", "decrypt", "pour", "aquarium", "print", "blackhole", "ring-text",
}

var screensaverThemes = []string{
	"dracula", "gruvbox", "nord", "tokyo-night", "catppuccin", "material", "solarized",
	"monochrome", "trainsishardjob", "rama", "eldritch", "dark",
}

var screensaverPositions = []string{"top", "center", "bottom"}

func screensaverSettingsBody(r *Registry, h *PanelHost) *ui.Node {
	snapshot := walls.Snapshot{}
	locked := false
	caffeine := false
	if r != nil {
		snapshot = r.wallsSnapshot
		locked = r.lockerAcquired
		caffeine = r.inhibitWanted
	}
	ensureWallsDraft(h, snapshot)
	syncWallsDraft(h, snapshot)

	lead := []*ui.Node{
		{Kind: ui.KindText, Text: wallsServiceStatus(snapshot, h.tr), Name: "Screensaver service status", TextRole: theme.RoleBody},
		{Kind: ui.KindText, Text: wallsConfigStatus(snapshot), TextRole: theme.RoleCaption, Tone: ui.ToneSubtle},
		{Kind: ui.KindText, Text: h.say("The delay lives under Session → When idle (After idle on Session). Shell blank and suspend timers still apply."), TextRole: theme.RoleCaption, Tone: ui.ToneSubtle},
		{Kind: ui.KindText, Text: h.say("Display coverage is unknown until sysc-walls reports it."), TextRole: theme.RoleCaption, Tone: ui.ToneSubtle},
	}
	if locked {
		lead = append(lead, &ui.Node{Kind: ui.KindText, Text: h.say("Settings and Preview are unavailable while locked."), Tone: ui.ToneError})
	}
	if caffeine && snapshot.Running() {
		lead = append(lead, &ui.Node{Kind: ui.KindText, Text: h.say("Caffeine does not pause the screensaver."), TextRole: theme.RoleCaption, Tone: ui.ToneSubtle})
	}
	if snapshot.Previewing && wallsDraftIsDirty(h) {
		lead = append(lead, &ui.Node{Kind: ui.KindText, Text: h.say("Stop Preview before applying settings."), TextRole: theme.RoleCaption, Tone: ui.ToneSubtle})
	}
	if snapshot.ActionPending {
		message := "Updating screensaver service…"
		if snapshot.PreviewStopping {
			message = "Stopping Preview session…"
		} else if snapshot.Previewing && !snapshot.PreviewReady {
			message = "Starting Preview session…"
		}
		lead = append(lead, &ui.Node{Kind: ui.KindText, Text: h.say(message), TextRole: theme.RoleCaption})
	} else if snapshot.ActionMessage != "" {
		lead = append(lead, &ui.Node{Kind: ui.KindText, Text: snapshot.ActionMessage, TextRole: theme.RoleCaption})
	}
	for _, problem := range []string{snapshot.ActionError, snapshot.PreviewError} {
		if problem != "" {
			lead = append(lead, &ui.Node{Kind: ui.KindText, Text: problem, Tone: ui.ToneError})
		}
	}
	if !snapshot.CanApply {
		lead = append(lead, &ui.Node{Kind: ui.KindText, Text: h.say("Apply unavailable:") + " " + wallsCapabilityReason(snapshot, "apply"), TextRole: theme.RoleCaption, Tone: ui.ToneSubtle})
	}
	if !snapshot.CanPreview && !snapshot.Previewing {
		lead = append(lead, &ui.Node{Kind: ui.KindText, Text: h.say("Preview unavailable:") + " " + wallsCapabilityReason(snapshot, "preview"), TextRole: theme.RoleCaption, Tone: ui.ToneSubtle})
	}
	if snapshot.Previewing && snapshot.PreviewReady {
		lead = append(lead, &ui.Node{Kind: ui.KindText, Text: h.say("Preview process is active; display coverage is unknown."), TextRole: theme.RoleCaption})
	}

	entries := screensaverEntries(h)
	content := settingsPageColumn(h, entries, lead...)
	serviceCard := screensaverServiceCard(h, snapshot, locked)
	content.Children = append([]*ui.Node{serviceCard}, content.Children...)
	actions := screensaverActions(h, snapshot, locked)
	content.Children = append(content.Children, actions)
	if locked {
		setScreensaverDraftControlsDisabled(content)
	}
	return content
}

func setScreensaverDraftControlsDisabled(root *ui.Node) {
	var walk func(*ui.Node)
	walk = func(n *ui.Node) {
		if n == nil {
			return
		}
		if strings.HasPrefix(n.Action, "set:walls.") || strings.HasPrefix(n.Action, "pick:walls.") || strings.HasPrefix(n.Action, "reset:walls.") {
			n.State |= ui.StateDisabled
			n.AriaDisabled = true
		}
		for _, child := range n.Children {
			walk(child)
		}
	}
	walk(root)
}

func screensaverEntries(h *PanelHost) []settings.Entry {
	get := func(key string) settings.Getter {
		return func(config.Config) string { return h.wallsDraft[key] }
	}
	return []settings.Entry{
		screensaverChoiceEntry(h, get, "effect", "Effect", "Choose the animation used by sysc-walls.", "Appearance", screensaverEffects),
		screensaverChoiceEntry(h, get, "theme", "Theme", "Choose the animation palette.", "Appearance", screensaverThemes),
		{Path: "walls.file", Label: h.say("Artwork"), Describe: h.say("Enter a readable image path under ~/.local/share, ~/.config, /usr/share, or /usr/local/share. Leave empty to use built-in artwork."), Section: "Screensaver", Group: "Appearance", Kind: settings.KindString, Get: get("file")},
		screensaverBooleanEntry(h, get),
		screensaverChoiceEntry(h, get, "datetime-position", "Date and time position", "Choose where date and time appears.", "Appearance", screensaverPositions),
	}
}

func screensaverChoiceEntry(h *PanelHost, get func(string) settings.Getter, key, label, description, group string, options []string) settings.Entry {
	kind := settings.KindEnum
	if value := h.wallsDraft[key]; !slices.Contains(options, value) {
		kind = settings.KindString
		description = h.sayf("Saved value “%s” is unsupported. Enter one of: %s.", value, strings.Join(options, ", "))
	}
	return settings.Entry{
		Path: "walls." + key, Label: h.say(label), Describe: h.say(description), Section: "Screensaver",
		Group: group, Kind: kind, Options: options, Get: get(key),
	}
}

func screensaverBooleanEntry(h *PanelHost, get func(string) settings.Getter) settings.Entry {
	value := h.wallsDraft["datetime"]
	entry := settings.Entry{
		Path: "walls.datetime", Label: h.say("Show date and time"), Section: "Screensaver",
		Group: "Appearance", Kind: settings.KindBool, Get: get("datetime"),
	}
	if value != "true" && value != "false" {
		entry.Kind = settings.KindString
		entry.Describe = h.sayf("Saved value “%s” is invalid. Enter true or false to correct it.", value)
	}
	return entry
}

func screensaverServiceCard(h *PanelHost, snapshot walls.Snapshot, locked bool) *ui.Node {
	enabled := snapshot.EnabledAtLogin()
	allowed := snapshot.ServiceAvailable && snapshot.UnitKnown && !snapshot.UnitStale && !snapshot.Previewing &&
		(snapshot.UnitFileState == "enabled" || snapshot.UnitFileState == "disabled") &&
		!snapshot.ActionPending && !locked
	toggle := &ui.Node{
		Kind: ui.KindToggle, Value: wallsBoolValue(enabled), Action: "walls:enable",
		Focusable: true, Name: "Enable screensaver", Role: "switch",
	}
	if !allowed {
		toggle.State |= ui.StateDisabled
		toggle.AriaDisabled = true
	}
	row := &ui.Node{Kind: ui.KindRow, PinEnd: true, Children: []*ui.Node{
		{Kind: ui.KindColumn, Width: max(settingsBodyWidth(h)-h.metrics().BaseWidget-theme.MarginL, 0), Children: []*ui.Node{
			{Kind: ui.KindText, Text: h.say("Enable screensaver"), Name: "Enable screensaver"},
			{Kind: ui.KindText, Text: wallsUnitEnabledState(snapshot, h.tr) + " · " + wallsUnitRunningState(snapshot, h.tr), TextRole: theme.RoleCaption, Tone: ui.ToneSubtle},
		}},
		toggle,
	}}
	children := []*ui.Node{row}
	if snapshot.Previewing {
		children = append(children, &ui.Node{Kind: ui.KindText, Text: h.say("Stop Preview before changing service enablement."), TextRole: theme.RoleCaption, Tone: ui.ToneSubtle})
	}
	return settingsGroupCard(h, "Service", children)
}

func screensaverActions(h *PanelHost, snapshot walls.Snapshot, locked bool) *ui.Node {
	dirty := wallsDraftIsDirty(h)
	applyDisabled := locked || !snapshot.CanApply || snapshot.ActionPending || snapshot.Previewing || !dirty
	apply := screensaverButton(h, h.say("Apply"), "walls:apply", applyDisabled)
	reset := screensaverButton(h, h.say("Reset"), "walls:reset", locked || snapshot.ActionPending || !dirty)
	previewLabel, previewAction, previewName := "Preview", "walls:preview", "Preview"
	previewDisabled := locked || snapshot.ActionPending || !snapshot.CanPreview
	if dirty {
		previewLabel, previewName = "Preview saved settings", "Preview saved settings"
	}
	if snapshot.Previewing {
		previewLabel, previewName = "Stop preview", "Stop preview"
		previewAction = "walls:stop"
		previewDisabled = locked || snapshot.PreviewStopping
	}
	preview := screensaverButton(h, previewLabel, previewAction, previewDisabled)
	preview.Name = previewName
	return settingsGroupCard(h, "Actions", []*ui.Node{{
		Kind: ui.KindRow, Gap: theme.MarginS, Children: []*ui.Node{preview, reset, apply},
	}})
}

func screensaverButton(h *PanelHost, text, action string, disabled bool) *ui.Node {
	n := settingsButton(h, text, action)
	if disabled {
		n.State |= ui.StateDisabled
		n.AriaDisabled = true
	}
	return n
}

// settingsButton is one action row's button at standard height. A caller that
// cannot run the action turns it into a disabled one.
func settingsButton(h *PanelHost, text, action string) *ui.Node {
	return &ui.Node{
		Kind: ui.KindButton, Text: text, Action: action, Name: text, Role: "button",
		Focusable: true, Height: h.metrics().StandardControl, Padding: h.metrics().ButtonPadding,
		Fill: ui.FillOutline, Shape: ui.ShapeMedium,
	}
}

func wallsBoolValue(value bool) float64 {
	if value {
		return 1
	}
	return 0
}
