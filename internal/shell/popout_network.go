package shell

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Nomadcxx/sysc-shell/internal/services"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

// absent is what a figure with no value renders as. An absent metric is not a
// zero: "0.0.0.0" and "no address" are different facts, and the dash keeps the
// column's space so the row does not reflow when a value arrives.
const absent = "—"

// networkFigureRowH is the label-over-value row under the header's rule. It is
// named so the scroll viewport can subtract it without guessing.
const (
	networkFigureRowH = 34
	networkFigureGap  = 8
)

// networkTree builds PanelNetwork: the status header, the tab row, and
// whichever tab body is selected.
//
// Wi-Fi is the default tab, seeded here rather than at open so every entry
// point agrees: IPC, the bar glyph and a keybind all land on the same page.
//
// Every read here is a cached one. This runs under Registry.mu and on the
// Wayland owner, where a bus round trip would stall every bar on the machine.
func networkTree(r *Registry, h *PanelHost) *ui.Node {
	if h.networkTab == "" {
		h.networkTab = "wifi"
	}
	m := h.metrics()

	st := services.NetworkState{}
	snap := services.Snapshot{}
	var aps []services.AccessPoint
	var vpns []services.VPNProfile
	vpnErr := ""
	if r != nil && r.network != nil {
		st = r.network.CachedState()
		aps = r.network.CachedAccessPoints()
		vpns = r.network.CachedVPNProfiles()
		vpnErr = r.network.CachedVPNError()
	}
	if r != nil {
		snap = r.sample
	}

	body := networkWifiTree(aps, st, h, m)
	if h.networkTab == "ethernet" {
		body = networkEthernetTree(st, h, m)
	} else if h.networkTab == "vpn" {
		body = networkVPNTree(vpns, vpnErr, st, h, m)
	}

	panelH := h.place.Panel.H
	if panelH <= 0 {
		panelH = panelTargetSize(PanelNetwork).H
	}
	// A dashboard page sits in the dashboard's own inset.
	padding := m.PanelPadding
	if h.id == PanelControlCenter {
		padding = 0
		panelH = m.Text(ccPageH)
	}
	viewportH := max(panelH-2*padding-networkHeaderHeight(h, st, m)-m.StandardControl-2*theme.MarginL, 0)

	children := []*ui.Node{
		networkHeaderCard(h, st, snap, m),
		networkTabs(h, m),
		{Kind: ui.KindScroll, Key: networkScrollKey, Height: viewportH, Children: []*ui.Node{body}},
	}
	if h.errLabel != "" {
		children = append(children, &ui.Node{
			Kind: ui.KindText, Text: h.errLabel, Tone: ui.ToneError,
			TextRole: theme.RoleCaption,
		})
	}
	return &ui.Node{Kind: ui.KindColumn, Height: m.Text(ccPageH), Gap: theme.MarginL, Padding: padding, Children: children}
}

// networkStatusHeight is the status row: the control height, or the two lines
// of text when they are taller, as the CJK fonts are.
func networkStatusHeight(h *PanelHost, st services.NetworkState, m theme.Metrics) int {
	if h == nil {
		return m.StandardControl
	}
	wired, tr, measure := h.networkTab == "ethernet", hostT(h), settingsMeasure(h)
	_, titleH := measure(headerTitle(st, wired, tr), ui.TextAttrs{Role: theme.RoleTitle})
	_, detailH := measure(headerDetail(st, wired, tr), ui.TextAttrs{Role: theme.RoleCaption})
	return max(m.StandardControl, titleH+theme.MarginXXS+detailH)
}

func networkHeaderHeight(h *PanelHost, st services.NetworkState, m theme.Metrics) int {
	// card padding, the status row, two column gaps, the rule, and the figures
	return 2*m.CardPadding + networkStatusHeight(h, st, m) + theme.MarginL + 1 + theme.MarginL + m.Text(networkFigureRowH)
}

// networkHeaderCard is Direction B's status block: the active connection is
// promoted above the tabs, so "what am I on?" is answered without reading the
// list below it.
// hostT resolves the panel's translate func; a nil host (previews) keeps
// English literals.
func hostT(h *PanelHost) translateFunc {
	if h != nil {
		return h.tr
	}
	return nil
}

// say is an interface phrase in the panel's language. Phrases are keyed by
// their English, so one sentence is translated once however many controls use
// it, and one that a catalog lacks reads in English. Never pass it anything
// that came from a file, a device or a person.
func (h *PanelHost) say(english string) string { return phrase(hostT(h), english) }

// phrase is say where there is a language but no panel.
func phrase(tr translateFunc, english string) string {
	if english == "" {
		return ""
	}
	return cardT(tr, "phrase."+english, english)
}

// sayTree puts a finished card in the panel's language: every text in it that
// is a known phrase. It is for cards whose words are the shell's own, and
// must run before anything measures them. Names stay as they are, because
// focus is restored by name.
func (h *PanelHost) sayTree(n *ui.Node) *ui.Node {
	if n == nil || hostT(h) == nil {
		return n
	}
	text := n.Text
	// A card title may carry its symbol in front of the words.
	if symbol, size := utf8.DecodeRuneInString(text); unicode.Is(unicode.Co, symbol) && len(text) > size+1 {
		n.Text = text[:size+1] + h.say(text[size+1:])
	} else {
		n.Text = h.say(text)
	}
	n.Tooltip, n.Placeholder = h.say(n.Tooltip), h.say(n.Placeholder)
	for _, child := range n.Children {
		h.sayTree(child)
	}
	return n
}

// sayf is say for a phrase with values in it.
func (h *PanelHost) sayf(format string, args ...any) string {
	return fmt.Sprintf(h.say(format), args...)
}

func networkHeaderCard(h *PanelHost, st services.NetworkState, snap services.Snapshot, m theme.Metrics) *ui.Node {
	well := m.StandardControl
	closeSz := m.CompactControl
	wired := h != nil && h.networkTab == "ethernet"
	tr := hostT(h)

	icon := &ui.Node{
		Kind: ui.KindCapsule, Width: well, Height: well, Shape: ui.ShapeMedium,
		Fill:     ui.FillContainerHighest,
		Children: []*ui.Node{{Kind: ui.KindIcon, Icon: wifiGlyph(st), IconSize: m.IconNormal}},
	}

	title := &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginXXS, Children: []*ui.Node{
		{
			Kind: ui.KindText, Text: headerTitle(st, wired, tr),
			TextRole: theme.RoleTitle, Name: cardT(tr, "cc.tab.network", "Network"), Role: "heading",
		},
		{Kind: ui.KindText, Text: headerDetail(st, wired, tr), TextRole: theme.RoleCaption},
	}}

	closeBtn := &ui.Node{
		Kind: ui.KindButton, Action: "network-close", Name: cardT(tr, "notify.close", "Close"), Role: "button",
		Focusable: true, Width: closeSz, Height: closeSz, Shape: ui.ShapeCircle,
		Children: []*ui.Node{{Kind: ui.KindIcon, Icon: "close", IconSize: m.IconNormal}},
	}

	trailing := &ui.Node{Kind: ui.KindRow, Gap: theme.MarginM, Height: well}
	if !wired && !st.ReadOnly {
		// The wired link has no radio to switch, so the toggle belongs to the
		// Wi-Fi tab alone; and a tier that can change nothing offers no
		// switch it would refuse.
		trailing.Children = append(trailing.Children, &ui.Node{
			Kind: ui.KindToggle, Value: toggleValue(st.WirelessEnabled),
			Action: "network-radio", Name: cardT(tr, "net.tab.wifi", "Wi-Fi"), Role: "switch", Focusable: true,
		})
	}
	if h == nil || h.id != PanelControlCenter {
		// The dashboard has a close button of its own.
		trailing.Children = append(trailing.Children, closeBtn)
	}

	statusH := networkStatusHeight(h, st, m)
	top := &ui.Node{Kind: ui.KindRow, Gap: theme.MarginL, Height: statusH, PinEnd: true, Children: []*ui.Node{
		{Kind: ui.KindRow, Gap: theme.MarginL, Height: statusH, Children: []*ui.Node{icon, title}},
		trailing,
	}}

	return &ui.Node{
		Kind: ui.KindCapsule, Padding: m.CardPadding, Height: networkHeaderHeight(h, st, m),
		Fill: ui.FillContainerHigh, Shape: ui.ShapeCard,
		Children: []*ui.Node{{Kind: ui.KindColumn, Gap: theme.MarginL, Children: []*ui.Node{
			top,
			{Kind: ui.KindSeparator},
			networkFigures(st, snap, tr, (m.Text(panelTargetSize(PanelNetwork).W)-2*m.PanelPadding-2*m.CardPadding-2*networkFigureGap)/3, m.Text(networkFigureRowH)),
		}}},
	}
}

// networkTabs is the Wi-Fi / Ethernet segmented control, the same component
// the audio panel's tabs use. Wi-Fi is first because it is the default.
func networkTabs(h *PanelHost, m theme.Metrics) *ui.Node {
	tab := h.networkTab
	tr := hostT(h)
	return &ui.Node{
		Kind: ui.KindSegmented, Key: "network-tab", Gap: theme.MarginXXS, Height: m.StandardControl,
		Children: []*ui.Node{
			networkSegment(m, "network-tab:wifi", cardT(tr, "net.tab.wifi", "Wi-Fi"), tab != "ethernet" && tab != "vpn"),
			networkSegment(m, "network-tab:ethernet", cardT(tr, "net.tab.ethernet", "Ethernet"), tab == "ethernet"),
			networkSegment(m, "network-tab:vpn", cardT(tr, "net.tab.vpn", "VPN"), tab == "vpn"),
		},
	}
}

func networkSegment(m theme.Metrics, action, label string, selected bool) *ui.Node {
	n := &ui.Node{
		Kind: ui.KindButton, Action: action, Name: label, Role: "tab",
		Focusable: true, Height: m.CompactControl,
		Children: []*ui.Node{{Kind: ui.KindText, Text: label}},
	}
	if selected {
		n.State |= ui.StateSelected
	}
	return n
}

// networkWifiTree is the access-point list, or the one state that explains why
// there is no list.
//
// Rows arrive already sorted by band from the service. The panel does not
// re-sort: two orderings would drift, and the list would reshuffle under the
// pointer.
func networkWifiTree(aps []services.AccessPoint, st services.NetworkState, h *PanelHost, m theme.Metrics) *ui.Node {
	tr := hostT(h)
	if h != nil && h.pendingSSID != "" {
		return networkPasswordCard(h)
	}
	if h != nil && h.manualEntry {
		return networkManualCard(h)
	}
	var body *ui.Node
	switch {
	case st.Tier == services.TierKernel:
		// No manager answered. The radio may be fine; what is missing is
		// anything that can list or join a network.
		body = networkNotice(h, cardT(tr, "net.tier.kernel", "NetworkManager is not running"),
			cardT(tr, "net.hint.kernel", "Showing what the kernel reports. Networks can't be listed or joined without it."), m)
	case !st.WirelessEnabled:
		// Not an empty list: an empty list claims "no networks here", which is
		// a different and wrong statement.
		body = networkNotice(h, cardT(tr, "net.wifi_off", "Wi-Fi is off"), cardT(tr, "net.hint.radio_on", "Turn the radio on to scan for networks."), m)
	case st.Scanning && len(aps) == 0:
		body = networkNotice(h, cardT(tr, "net.scanning", "Searching for networks…"), orAbsent(st.Interface), m)
	case len(aps) == 0:
		body = networkNotice(h, cardT(tr, "net.none", "No networks found"), cardT(tr, "net.hint.none", "Nothing is in range on this adapter."), m)
	default:
		rows := make([]*ui.Node, 0, len(aps))
		for _, ap := range aps {
			row := networkAPRow(ap, m, tr)
			row.Height = h.twoLineRowHeight(theme.RoleBody, m.ButtonPadding)
			rows = append(rows, row)
		}
		body = &ui.Node{Kind: ui.KindCapsule, Padding: m.CardPadding,
			Fill: ui.FillContainerHigh, Shape: ui.ShapeCard,
			Children: []*ui.Node{{Kind: ui.KindColumn, Gap: theme.MarginXS, Children: rows}},
		}
	}
	if h == nil || st.Tier == services.TierKernel || st.ReadOnly {
		return body
	}
	return &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginM, Children: []*ui.Node{
		body,
		networkManualEntryButton(h, m),
	}}
}

func networkManualEntryButton(h *PanelHost, m theme.Metrics) *ui.Node {
	tr := hostT(h)
	label := cardT(tr, "net.manual.open", "Join a network by name")
	return &ui.Node{Kind: ui.KindCapsule, Padding: m.CardPadding, Fill: ui.FillContainerHigh, Shape: ui.ShapeCard,
		Children: []*ui.Node{{Kind: ui.KindButton, Action: "network-manual-open", Name: label, Role: "button",
			Focusable: true, Height: m.StandardControl, Padding: m.ButtonPadding,
			Children: []*ui.Node{{Kind: ui.KindText, Text: label}}}},
	}
}

func networkManualCard(h *PanelHost) *ui.Node {
	m, tr := h.metrics(), hostT(h)
	if h.manualSSID == nil {
		h.manualSSID = ui.NewField("")
	}
	if h.manualSecurity == 0 {
		h.manualSecurity = services.ManualSecurityOpen
	}
	ssid := h.manualSSID.Node(cardT(tr, "net.manual.ssid", "Network name (SSID)"))
	ssid.Action, ssid.Key = "network-manual-ssid", "network-manual-ssid"
	security := &ui.Node{Kind: ui.KindSegmented, Key: "network-manual-security", Gap: theme.MarginXXS, Height: m.StandardControl,
		Children: []*ui.Node{
			networkSegment(m, "network-manual-security:open", cardT(tr, "net.manual.open_security", "Open"), h.manualSecurity == services.ManualSecurityOpen),
			networkSegment(m, "network-manual-security:personal", cardT(tr, "net.manual.personal", "WPA-Personal"), h.manualSecurity == services.ManualSecurityWPAPersonal),
		},
	}
	return &ui.Node{Kind: ui.KindCapsule, Padding: m.CardPadding, Fill: ui.FillContainerHigh, Shape: ui.ShapeCard,
		Children: []*ui.Node{{Kind: ui.KindColumn, Gap: theme.MarginL, Children: []*ui.Node{
			{Kind: ui.KindText, Text: cardT(tr, "net.manual.title", "Join a hidden or unlisted network"), TextRole: theme.RoleTitle},
			ssid,
			{Kind: ui.KindColumn, Gap: theme.MarginXS, Children: []*ui.Node{
				{Kind: ui.KindText, Text: cardT(tr, "net.manual.security", "Security"), TextRole: theme.RoleCaption},
				security,
			}},
			{Kind: ui.KindRow, Gap: theme.MarginM, PinEnd: true, Children: []*ui.Node{
				{Kind: ui.KindButton, Action: "network-manual-cancel", Name: cardT(tr, "common.cancel", "Cancel"), Role: "button", Focusable: true,
					Height: m.StandardControl, Children: []*ui.Node{{Kind: ui.KindText, Text: cardT(tr, "common.cancel", "Cancel")}}},
				{Kind: ui.KindButton, Action: "network-manual-submit", Name: cardT(tr, "common.connect", "Connect"), Role: "button", Focusable: true,
					Height: m.StandardControl, Fill: ui.FillAccent, Children: []*ui.Node{{Kind: ui.KindText, Text: cardT(tr, "common.connect", "Connect")}}},
			}},
		}}},
	}
}

func networkPasswordCard(h *PanelHost) *ui.Node {
	m := h.metrics()
	tr := h.tr
	if h.password == nil {
		h.password = ui.NewField("")
		h.password.Masked = true
	}
	field := h.password.Node(cardT(tr, "net.password", "Password"))
	field.Key = "network-password"
	field.Height = m.StandardControl
	revealIcon, revealName := "visibility", cardT(tr, "net.show_password", "Show password")
	if !h.password.Masked {
		revealIcon, revealName = "visibility_off", cardT(tr, "net.hide_password", "Hide password")
	}
	reveal := &ui.Node{
		Kind: ui.KindButton, Action: "network-password-reveal", Name: revealName,
		Role: "button", Focusable: true, Width: m.StandardControl, Height: m.StandardControl,
		Shape:    ui.ShapeCircle,
		Children: []*ui.Node{{Kind: ui.KindIcon, Icon: revealIcon, IconSize: m.IconNormal}},
	}
	buttons := &ui.Node{Kind: ui.KindRow, Gap: theme.MarginM, PinEnd: true, Children: []*ui.Node{
		{Kind: ui.KindButton, Action: "network-password-cancel", Name: cardT(tr, "common.cancel", "Cancel"), Role: "button", Focusable: true,
			Height: m.StandardControl, Children: []*ui.Node{{Kind: ui.KindText, Text: cardT(tr, "common.cancel", "Cancel")}}},
		{Kind: ui.KindButton, Action: "network-password-submit", Name: cardT(tr, "common.connect", "Connect"), Role: "button", Focusable: true,
			Height: m.StandardControl, Fill: ui.FillAccent, Children: []*ui.Node{{Kind: ui.KindText, Text: cardT(tr, "common.connect", "Connect")}}},
	}}
	return &ui.Node{Kind: ui.KindCapsule, Padding: m.CardPadding, Fill: ui.FillContainerHigh, Shape: ui.ShapeCard,
		Children: []*ui.Node{{Kind: ui.KindColumn, Gap: theme.MarginL, Children: []*ui.Node{
			{Kind: ui.KindText, Text: fmt.Sprintf(cardT(tr, "net.join", "Join %s"), h.pendingSSID), TextRole: theme.RoleTitle},
			{Kind: ui.KindRow, Gap: theme.MarginM, PinEnd: true, Children: []*ui.Node{field, reveal}},
			buttons,
		}}},
	}
}

// networkAPRow is one access point.
//
// The connected row carries a trailing check and no fill: the status block
// above owns the filled highlight, and two primary-filled elements would
// state the same fact twice and fight for the same focal point.
func networkAPRow(ap services.AccessPoint, m theme.Metrics, tr translateFunc) *ui.Node {
	leading := &ui.Node{Kind: ui.KindRow, Gap: theme.MarginL, Children: []*ui.Node{
		{Kind: ui.KindIcon, Icon: wifiBandGlyph(ap.Strength), IconSize: m.IconNormal},
		{Kind: ui.KindColumn, Children: []*ui.Node{{Kind: ui.KindColumn, CenterY: true, Gap: theme.MarginXXS, Children: []*ui.Node{
			{Kind: ui.KindText, Text: ap.SSID},
			{Kind: ui.KindText, Text: apDetail(ap, tr), TextRole: theme.RoleCaption, Tabular: true},
		}}}},
	}}
	trailing := &ui.Node{Kind: ui.KindRow, Gap: theme.MarginM}
	if ap.Secured {
		trailing.Children = append(trailing.Children, &ui.Node{Kind: ui.KindIcon, Icon: "lock", IconSize: m.IconSmall})
	}
	if ap.Active {
		trailing.Children = append(trailing.Children, &ui.Node{Kind: ui.KindIcon, Icon: "check", IconSize: m.IconNormal})
	}
	content := &ui.Node{Kind: ui.KindRow, Gap: theme.MarginL, PinEnd: true, Children: []*ui.Node{leading}}
	if len(trailing.Children) > 0 {
		content.Children = append(content.Children, trailing)
	}
	return &ui.Node{
		Kind: ui.KindButton, Action: "network-ap:" + ap.SSID, Name: ap.SSID,
		Role: "button", Focusable: true, Height: m.StandardControl, Padding: m.ButtonPadding, Shape: ui.ShapeSmall,
		Children: []*ui.Node{content},
	}
}

// apDetail says what tapping the row will do, which is the question the user
// is actually asking: connect, reconnect, or be asked for a password.
func apDetail(ap services.AccessPoint, tr translateFunc) string {
	state := "Open"
	switch {
	case ap.Active:
		state = "Connected"
	case ap.Saved:
		state = "Saved"
	case ap.Secured:
		state = "Secured"
	}
	return cardT(tr, "net.ap."+state, state) + "  " + itoa(int(ap.Strength)) + "%"
}

// networkEthernetTree is the wired tab: one interface, or the absence of one.
func networkEthernetTree(st services.NetworkState, h *PanelHost, m theme.Metrics) *ui.Node {
	tr := hostT(h)
	if st.Kind != services.ConnWired || !st.Connected {
		return networkNotice(h, cardT(tr, "net.no_wired", "No wired connection"), cardT(tr, "net.hint.cable", "Plug in a cable to use this tab."), m)
	}
	row := &ui.Node{
		Kind: ui.KindRow, Gap: theme.MarginL, PinEnd: true, Padding: m.CardPadding,
		Children: []*ui.Node{
			{Kind: ui.KindIcon, Icon: "lan", IconSize: m.IconLarge},
			{Kind: ui.KindColumn, Gap: theme.MarginXXS, Children: []*ui.Node{
				{Kind: ui.KindText, Text: orAbsent(st.Interface)},
				{Kind: ui.KindText, Text: cardT(tr, "net.ap.Connected", "Connected") + "  " + orAbsent(st.IPv4),
					TextRole: theme.RoleCaption, Tabular: true},
			}},
			{Kind: ui.KindIcon, Icon: "check", IconSize: m.IconNormal},
		},
	}
	return &ui.Node{Kind: ui.KindCapsule, Padding: m.CardPadding,
		Fill: ui.FillContainerHigh, Shape: ui.ShapeCard,
		Children: []*ui.Node{row},
	}
}

func networkVPNTree(profiles []services.VPNProfile, loadError string, st services.NetworkState, h *PanelHost, m theme.Metrics) *ui.Node {
	tr := hostT(h)
	if st.Tier != services.TierNM {
		hint := cardT(tr, "net.vpn.unavailable", "VPN profiles require NetworkManager.")
		if st.Tier == services.TierKernel {
			hint = cardT(tr, "net.vpn.kernel", "The kernel network view is read-only and cannot control VPN profiles.")
		} else if st.Tier == services.TierIWD {
			hint = cardT(tr, "net.vpn.iwd", "VPN controls are unavailable while iwd manages Wi-Fi.")
		}
		return networkNotice(h, cardT(tr, "net.vpn.title", "VPN"), hint, m)
	}
	if loadError != "" {
		return networkNotice(h, cardT(tr, "net.vpn.load_error", "Could not load VPN profiles"), loadError, m)
	}
	if len(profiles) == 0 {
		return networkNotice(h, cardT(tr, "net.vpn.empty", "No installed VPN profiles"),
			cardT(tr, "net.vpn.empty_hint", "Installed NetworkManager VPN profiles appear here."), m)
	}
	rows := make([]*ui.Node, 0, len(profiles))
	for _, profile := range profiles {
		rows = append(rows, networkVPNRow(profile, m, tr))
	}
	return &ui.Node{Kind: ui.KindCapsule, Padding: m.CardPadding, Fill: ui.FillContainerHigh, Shape: ui.ShapeCard,
		Children: []*ui.Node{{Kind: ui.KindColumn, Gap: theme.MarginXS, Children: rows}},
	}
}

func networkVPNRow(profile services.VPNProfile, m theme.Metrics, tr translateFunc) *ui.Node {
	state := cardT(tr, "net.vpn.disconnected", "Disconnected")
	disabled := false
	action := "network-vpn-connect:"
	button := cardT(tr, "net.vpn.connect", "Connect")
	switch profile.Status {
	case services.VPNConnecting:
		state = cardT(tr, "net.vpn.connecting", "Connecting")
		action = "network-vpn-disconnect:"
		button = cardT(tr, "common.cancel", "Cancel")
	case services.VPNConnected:
		state = cardT(tr, "net.vpn.connected", "Connected")
		action = "network-vpn-disconnect:"
		button = cardT(tr, "net.vpn.disconnect", "Disconnect")
	case services.VPNDisconnecting:
		state, disabled = cardT(tr, "net.vpn.disconnecting", "Disconnecting"), true
		action = "network-vpn-disconnect:"
		button = cardT(tr, "net.vpn.disconnect", "Disconnect")
	}
	shortID := profile.UUID
	if len(shortID) > 8 {
		shortID = shortID[:8]
	}
	detail := fmt.Sprintf(cardT(tr, "net.vpn.profile_id", "Profile %s"), shortID) + " · " + state
	label := fmt.Sprintf(cardT(tr, "net.vpn.action_named", "%s %s"), button, profile.Name)
	control := &ui.Node{Kind: ui.KindButton, Action: action + profile.UUID, Name: label, Role: "button",
		Focusable: true, Height: m.CompactControl, Padding: m.ButtonPadding,
		Children: []*ui.Node{{Kind: ui.KindText, Text: button}}}
	if disabled {
		control.State |= ui.StateDisabled
		control.AriaDisabled = true
	}
	return &ui.Node{Kind: ui.KindRow, Key: profile.UUID, Gap: theme.MarginM, Height: m.StandardControl, PinEnd: true, Padding: m.ButtonPadding,
		Children: []*ui.Node{
			{Kind: ui.KindColumn, Gap: theme.MarginXXS, Children: []*ui.Node{
				{Kind: ui.KindText, Text: profile.Name},
				{Kind: ui.KindText, Text: detail, TextRole: theme.RoleCaption},
			}},
			control,
		},
	}
}

// networkNotice is the shared empty state: a title that names the situation
// and a line that says what to do about it.
func networkNotice(h *PanelHost, title, hint string, m theme.Metrics) *ui.Node {
	// The hint wraps inside the card: the kernel tier's is a sentence, and a
	// translation is longer still. The width is the card's content box, sized
	// from the panel the same way the header's figures are.
	width := max(m.Text(panelTargetSize(PanelNetwork).W)-2*m.PanelPadding-2*m.CardPadding, 1)
	return &ui.Node{Kind: ui.KindCapsule, Padding: m.CardPadding,
		Fill: ui.FillContainerHigh, Shape: ui.ShapeCard,
		Children: []*ui.Node{{Kind: ui.KindColumn, Gap: theme.MarginXS, Children: []*ui.Node{
			{Kind: ui.KindText, Text: title, TextRole: theme.RoleLabel, MaxWidth: width},
			h.wrappedText(hint, theme.RoleCaption, ui.ToneNormal, width, 0),
		}}},
	}
}

// applyNetworkControl consumes the panel's own actions. It returns false for
// anything it does not own, including "network-close", which the shared close
// path handles.
//
// Every write goes through scheduleControl: this runs under Registry.mu, and a
// bus round trip taken here would stall the owner.
func (h *PanelHost) applyNetworkControl(r *Registry, n *ui.Node) bool {
	switch {
	case n.Action == "network-password-reveal":
		if h.password == nil {
			h.password = ui.NewField("")
			h.password.Masked = true
		} else {
			h.password.Masked = !h.password.Masked
		}
		r.rebuildPanel(h)
		return true
	case n.Action == "network-password-submit":
		psk := ""
		if h.password != nil {
			psk = h.password.Text
		}
		if r.network == nil {
			h.errLabel = cardT(hostT(h), "net.manual.unavailable", "Network service is unavailable.")
			r.rebuildPanel(h)
			return true
		}
		err := r.network.SubmitSecret(h.pendingSecretGen, psk)
		if errors.Is(err, services.ErrSecretPromptClosed) {
			// The prompt this card was for is gone: it timed out, was
			// withdrawn, or a later prompt already took the slot. The
			// card has to go with it, because nothing waits for the
			// secret anymore.
			psk = ""
			h.clearNetworkSecret()
			h.errLabel = cardT(hostT(h), "net.password.expired", "This request expired. Try again.")
			r.rebuildPanel(h)
			return true
		}
		if err != nil {
			h.errLabel = cardT(hostT(h), "net.password.invalid", "Use 8–63 characters or 64 hexadecimal digits.")
			r.rebuildPanel(h)
			return true
		}
		psk = ""
		h.clearNetworkSecret()
		h.errLabel = ""
		r.rebuildPanel(h)
		return true
	case n.Action == "network-password-cancel":
		gen := h.pendingSecretGen
		h.clearNetworkSecret()
		if r.network != nil {
			r.network.CancelSecret(gen)
		}
		r.rebuildPanel(h)
		return true
	case n.Action == "network-tab:wifi":
		h.networkTab = "wifi"
		r.rebuildPanel(h)
		return true
	case n.Action == "network-tab:ethernet":
		h.networkTab = "ethernet"
		r.rebuildPanel(h)
		return true
	case n.Action == "network-tab:vpn":
		h.networkTab = "vpn"
		r.rebuildPanel(h)
		return true
	case n.Action == "network-manual-open":
		h.manualEntry = true
		if h.manualSecurity == 0 {
			h.manualSecurity = services.ManualSecurityOpen
		}
		h.errLabel = ""
		r.rebuildPanel(h)
		h.focusByName(cardT(hostT(h), "net.manual.ssid", "Network name (SSID)"))
		return true
	case n.Action == "network-manual-cancel":
		h.clearManualEntry()
		h.errLabel = ""
		r.rebuildPanel(h)
		return true
	case n.Action == "network-manual-submit":
		req := services.ManualNetworkRequest{Security: h.manualSecurity}
		if h.manualSSID != nil {
			req.SSID = h.manualSSID.Text
		}
		if err := req.Validate(); err != nil {
			h.errLabel = cardT(hostT(h), "net.manual.invalid", "Enter a network name of up to 32 bytes and choose Open or WPA-Personal.")
			r.rebuildPanel(h)
			return true
		}
		svc := r.network
		if svc == nil {
			h.errLabel = cardT(hostT(h), "net.manual.unavailable", "Network service is unavailable.")
			r.rebuildPanel(h)
			return true
		}
		h.errLabel = ""
		h.manualEntry = false
		r.scheduleControl(h, func() error { return svc.ConnectManual(req) })
		r.rebuildPanel(h)
		return true
	case n.Action == "network-radio":
		svc := r.network
		if svc == nil {
			return true
		}
		want := !svc.CachedState().WirelessEnabled
		r.scheduleLatest(h, n.Action, func() error { return svc.SetWirelessEnabled(want) })
		return true
	}
	if security, ok := strings.CutPrefix(n.Action, "network-manual-security:"); ok {
		switch security {
		case "open":
			h.manualSecurity = services.ManualSecurityOpen
		case "personal":
			h.manualSecurity = services.ManualSecurityWPAPersonal
		default:
			return true
		}
		r.rebuildPanel(h)
		return true
	}
	if uuid, ok := strings.CutPrefix(n.Action, "network-vpn-connect:"); ok {
		if r.network != nil {
			svc := r.network
			r.scheduleControl(h, func() error { return svc.ConnectVPN(uuid) })
		}
		return true
	}
	if uuid, ok := strings.CutPrefix(n.Action, "network-vpn-disconnect:"); ok {
		if r.network != nil {
			svc := r.network
			r.scheduleControl(h, func() error { return svc.DisconnectVPN(uuid) })
		}
		return true
	}

	ssid, ok := strings.CutPrefix(n.Action, "network-ap:")
	if !ok {
		return false
	}
	svc := r.network
	if svc == nil {
		return true
	}
	var target services.AccessPoint
	for _, ap := range svc.CachedAccessPoints() {
		if ap.SSID == ssid {
			target = ap
			break
		}
	}
	if target.SSID == "" {
		return true
	}
	r.scheduleControl(h, func() error { return svc.Activate(target) })
	return true
}

func (h *PanelHost) clearNetworkSecret() {
	if h.password != nil {
		h.password.Clear()
		h.password.Masked = true
	}
	h.pendingSSID = ""
	h.pendingSecretGen = 0
}

func (h *PanelHost) clearManualEntry() {
	if h.manualSSID != nil {
		h.manualSSID.Clear()
	}
	h.manualEntry = false
	h.manualSecurity = services.ManualSecurityOpen
}

// networkFigures is the three-column row under the separator. Every value is
// tabular so the row does not jitter as figures change.
//
// Throughput stays with the existing metrics owner rather than expanding
// NetworkState. A missing sample or interface is an absent figure, not zero.

func networkFigures(st services.NetworkState, snap services.Snapshot, tr translateFunc, columnW, height int) *ui.Node {
	down, up := absent, absent
	if rate, ok := snap.Rate(services.Selector{Source: services.SourceNetwork, Subject: st.Interface, Direction: "rx"}); ok {
		down = formatRate(rate)
	}
	if rate, ok := snap.Rate(services.Selector{Source: services.SourceNetwork, Subject: st.Interface, Direction: "tx"}); ok {
		up = formatRate(rate)
	}
	return &ui.Node{Kind: ui.KindRow, Gap: networkFigureGap, Height: height, Children: []*ui.Node{
		networkFigure("IPv4", orAbsent(st.IPv4), columnW),
		networkFigure(cardT(tr, "net.down", "Down"), down, columnW),
		networkFigure(cardT(tr, "net.up", "Up"), up, columnW),
	}}
}

func networkFigure(label, value string, width int) *ui.Node {
	return &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginXXS, Width: width, Children: []*ui.Node{
		{Kind: ui.KindText, Text: label, TextRole: theme.RoleCaption},
		{Kind: ui.KindText, Text: value, TextRole: theme.RoleLabel, Tabular: true},
	}}
}

// headerTitle names what the panel is looking at: the network, the interface,
// or the reason there is neither.
func headerTitle(st services.NetworkState, wired bool, tr translateFunc) string {
	if wired {
		if st.Connected {
			return cardT(tr, "net.wired_connection", "Wired connection")
		}
		return cardT(tr, "net.no_wired_link", "No wired link")
	}
	if !st.WirelessEnabled {
		return cardT(tr, "net.wifi_off", "Wi-Fi is off")
	}
	if st.Connected && st.SSID != "" {
		return st.SSID
	}
	if st.Connected && st.Interface != "" {
		// The kernel tier carries traffic it cannot name a network for.
		return fmt.Sprintf(cardT(tr, "net.connected_via", "Connected via %s"), st.Interface)
	}
	if st.Resolving {
		return cardT(tr, "net.connecting", "Connecting…")
	}
	return cardT(tr, "net.not_connected", "Not connected")
}

// headerDetail is the caption under the title: the interface, and the signal
// when there is one to report.
func headerDetail(st services.NetworkState, wired bool, tr translateFunc) string {
	if wired {
		return orAbsent(st.Interface)
	}
	if !st.WirelessEnabled {
		return cardT(tr, "net.radio_off", "Radio off")
	}
	iface := orAbsent(st.Interface)
	if st.Connected {
		return iface + " · " + strings.Replace(cardT(tr, "net.signal", "%d signal"), "%d", itoa(int(st.Strength))+"%", 1)
	}
	return iface
}

// toggleValue maps a flag onto ui.Node.Value, which is a float64 the renderer
// reads for every control kind, as the settings panel's toggles do.
func toggleValue(on bool) float64 {
	if on {
		return 1
	}
	return 0
}

func orAbsent(s string) string {
	if s == "" {
		return absent
	}
	return s
}

// itoa avoids pulling strconv in for two call sites.
func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var buf [4]byte
	i := len(buf)
	for v > 0 && i > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
