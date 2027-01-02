package shell

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/keyring"
	"github.com/Nomadcxx/sysc-shell/internal/privado"
	"github.com/Nomadcxx/sysc-shell/internal/services"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

// vpnFlagW is the column a flag or its stand-in takes, so that names line up.
const vpnFlagW = 28

// vpnLocations is what the panel needs of services.Locations. Tests replace
// it, because the real one reads the keyring and contacts Privado.
type vpnLocations interface {
	Refresh(ctx context.Context) error
	Cached() ([]privado.Country, error)
	Server(uuid string) (privado.Server, bool)
	Pending() (privado.Server, bool)
	Failure(country string) (privado.Server, error)
	Connect(ctx context.Context, servers []privado.Server) error
	SignIn(ctx context.Context, login privado.Login, servers []privado.Server) error
	TurnOn(ctx context.Context) error
	Cancel()
}

// vpnPlace is where a tunnel goes, as far as it is known. An imported profile
// has only its own name, and a country code when the name ends in one.
type vpnPlace struct{ city, country, code string }

func (p vpnPlace) title() string {
	switch {
	case p.country == "" && p.code != "":
		return p.city + ", " + p.code
	case p.country == "":
		return p.city
	case strings.HasPrefix(p.country, p.city):
		return p.country // Singapore, Hong Kong
	}
	return p.city + ", " + p.country
}

func serverPlace(s privado.Server) vpnPlace {
	return vpnPlace{city: s.City, country: s.Country, code: privado.CountryCode(s.Country)}
}

// vpnView is the cached state the VPN tab is drawn from.
type vpnView struct {
	profiles  []services.VPNProfile
	locations vpnLocations
	countries []privado.Country
	listErr   error

	current    *services.VPNProfile // the full tunnel that is up
	connecting *services.VPNProfile // a full tunnel without an answer yet
	pending    *privado.Server      // a location being connected to
	last       string
	proxy      bool // a proxy is set in the config
}

// vpnViewLocked must run under Registry.mu. It reads only cached state.
func (r *Registry) vpnViewLocked() vpnView {
	var v vpnView
	if r == nil || r.network == nil {
		return v
	}
	v.profiles = r.network.CachedVPNProfiles()
	v.last = r.network.LastVPN()
	v.proxy = r.cfg.Network.Proxy.Address() != ""
	for i := range v.profiles {
		p := &v.profiles[i]
		if !p.FullTunnel {
			continue
		}
		switch p.Status {
		case services.VPNConnected, services.VPNSilent:
			v.current = p
		case services.VPNConnecting:
			v.connecting = p
		}
	}
	if r.locations != nil {
		v.locations = r.locations
		v.countries, v.listErr = r.locations.Cached()
		if s, ok := r.locations.Pending(); ok {
			v.pending = &s
		}
	}
	return v
}

func (v vpnView) place(p services.VPNProfile) vpnPlace {
	if v.locations != nil {
		if s, ok := v.locations.Server(p.UUID); ok {
			return serverPlace(s)
		}
	}
	if i := strings.LastIndex(p.Name, ", "); i > 0 && flagText(p.Name[i+2:]) != "" {
		return vpnPlace{city: p.Name[:i], code: strings.ToUpper(p.Name[i+2:])}
	}
	return vpnPlace{city: p.Name}
}

// next is where a connection in progress goes.
func (v vpnView) next() (vpnPlace, bool) {
	switch {
	case v.pending != nil:
		return serverPlace(*v.pending), true
	case v.connecting != nil:
		return v.place(*v.connecting), true
	}
	return vpnPlace{}, false
}

// lastPlace is the location the main switch would turn on.
func (v vpnView) lastPlace() (vpnPlace, bool) {
	if v.locations != nil {
		if s, ok := v.locations.Server(v.last); ok {
			return serverPlace(s), true
		}
	}
	for _, p := range v.profiles {
		if p.UUID == v.last {
			return v.place(p), true
		}
	}
	return vpnPlace{}, false
}

// others are the profiles that the location list does not cover.
func (v vpnView) others() []services.VPNProfile {
	return slices.DeleteFunc(slices.Clone(v.profiles), func(p services.VPNProfile) bool {
		_, listed := v.locations.Server(p.UUID)
		return listed
	})
}

// flagText is a two-letter country code as an emoji flag, or "".
func flagText(code string) string {
	if len(code) != 2 {
		return ""
	}
	var flag []rune
	for _, c := range strings.ToUpper(code) {
		if c < 'A' || c > 'Z' {
			return ""
		}
		flag = append(flag, c-'A'+0x1F1E6)
	}
	return string(flag)
}

func vpnFlag(code string, m theme.Metrics) *ui.Node {
	if flag := flagText(code); flag != "" {
		return &ui.Node{Kind: ui.KindText, Text: flag, TextRole: theme.RoleTitle}
	}
	return &ui.Node{Kind: ui.KindIcon, Icon: "public", IconSize: m.IconNormal}
}

// vpnHeaderCard is the status block of the VPN tab: where traffic goes now, and
// the one switch for it.
func vpnHeaderCard(h *PanelHost, v vpnView, snap services.Snapshot, m theme.Metrics) *ui.Node {
	tr := hostT(h)
	icon := &ui.Node{Kind: ui.KindIcon, Icon: "shield", IconSize: m.IconNormal}
	title, detail := cardT(tr, "net.vpn.off", "VPN is off"), cardT(tr, "net.vpn.unused", "Not used yet")
	if place, ok := v.lastPlace(); ok {
		detail = fmt.Sprintf(cardT(tr, "net.vpn.last_used", "Last used %s"), place.city)
	}
	address, iface := "", ""
	if v.current != nil {
		place := v.place(*v.current)
		address, iface = v.current.Address, v.current.Interface
		icon = vpnFlag(place.code, m)
		title, detail = place.title(), cardT(tr, "net.vpn.connected", "Connected")
		if v.current.Status == services.VPNSilent {
			title = fmt.Sprintf(cardT(tr, "net.vpn.silent", "%s isn’t answering"), place.city)
			detail = cardT(tr, "net.vpn.silent_hint", "Traffic is held, not sent unprotected")
		}
	}
	next, waiting := v.next()
	switch {
	case waiting && v.current != nil:
		title = fmt.Sprintf(cardT(tr, "net.vpn.switching", "Switching to %s"), next.city)
		detail = fmt.Sprintf(cardT(tr, "net.vpn.switching_hint", "Still on %s until it answers"), v.place(*v.current).city)
	case waiting:
		icon = vpnFlag(next.code, m)
		title = fmt.Sprintf(cardT(tr, "net.vpn.connecting_to", "Connecting to %s"), next.city)
		detail = cardT(tr, "net.vpn.waiting", "Waiting for a reply")
	}
	power := &ui.Node{
		Kind: ui.KindToggle, Value: toggleValue(v.current != nil || waiting),
		Action: "network-vpn-power", Name: cardT(tr, "net.vpn.title", "VPN"), Role: "switch", Focusable: true,
	}
	figures := networkFigures(cardT(tr, "net.vpn.address", "VPN address"), address, iface, snap, tr, networkFigureWidth(m), m)
	return networkStatusCard(h, icon, title, detail, power, figures, m)
}

// vpnBody returns the parts of the VPN tab: what stays above the list, the
// list, and what stays below it.
func vpnBody(h *PanelHost, v vpnView, st services.NetworkState, loadError string, m theme.Metrics) (top, list, bottom *ui.Node) {
	if st.Tier != services.TierNM {
		return nil, networkVPNTree(v.profiles, loadError, st, h, m), nil
	}
	if h.vpnAdd != nil {
		return nil, vpnAddCard(h, m), nil
	}
	if v.locations == nil {
		return nil, networkVPNTree(v.profiles, loadError, st, h, m), vpnAddButton(h, m)
	}
	if h.vpnSignIn != nil {
		return nil, vpnSignInCard(h, m), nil
	}
	others := v.others()
	if h.vpnOther {
		return vpnOtherHeading(h, m), vpnOtherPage(h, v, others, loadError, st, m), vpnAddButton(h, m)
	}
	if len(v.countries) == 0 {
		return nil, vpnNoLocations(h, v, st, loadError, m), vpnAddButton(h, m)
	}
	bottom = vpnAddButton(h, m)
	if len(others) > 0 || v.proxy {
		bottom = vpnOtherButton(h, v, others, m)
	}
	return vpnSearchRow(h, m, v), vpnCountryList(h, v, m), bottom
}

// vpnNoLocations stands in for the list. What is saved still works without it.
func vpnNoLocations(h *PanelHost, v vpnView, st services.NetworkState, loadError string, m theme.Metrics) *ui.Node {
	tr := hostT(h)
	if v.listErr == nil {
		return networkNotice(h, cardT(tr, "net.vpn.loading", "Loading locations…"), "privadovpn.com", m)
	}
	children := []*ui.Node{
		networkNotice(h, cardT(tr, "net.vpn.no_list", "Couldn’t load locations"),
			cardT(tr, "net.vpn.no_list_hint", "Check your connection. Saved locations still work."), m),
		vpnButton("network-vpn-reload", cardT(tr, "net.vpn.reload", "Try again"), "", ui.FillContainerHighest, m),
	}
	if len(v.profiles) > 0 || loadError != "" {
		children = append(children, networkVPNTree(v.profiles, loadError, st, h, m))
	}
	return &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginM, Children: children}
}

func vpnSearchRow(h *PanelHost, m theme.Metrics, v vpnView) *ui.Node {
	tr := hostT(h)
	if h.search == nil {
		h.search = ui.NewField("")
	}
	// The name is what gives a field its glass and its clear button.
	field := h.search.Node("Search")
	field.Key = "network-vpn-search"
	field.Action = field.Key
	field.Placeholder = cardT(tr, "net.vpn.search", "Search country or city")
	field.Height, field.Padding = m.StandardControl, m.ButtonPadding
	least := vpnButton("network-vpn-least-busy", cardT(tr, "net.vpn.least_busy", "Least busy"), "", ui.FillContainerHighest, m)
	least.Height = m.StandardControl
	if _, waiting := v.next(); waiting {
		disable(least)
	}
	return &ui.Node{Kind: ui.KindRow, Gap: theme.MarginM, Height: m.StandardControl, PinEnd: true, Children: []*ui.Node{field, least}}
}

func disable(n *ui.Node) {
	n.State |= ui.StateDisabled
	n.AriaDisabled = true
}

// vpnButton is a labelled button. name is what it is called on its own, when
// the label alone would not say what it acts on.
func vpnButton(action, label, name string, fill ui.Fill, m theme.Metrics) *ui.Node {
	if name == "" {
		name = label
	}
	return &ui.Node{Kind: ui.KindButton, Action: action, Name: name, Role: "button", Focusable: true,
		Height: m.CompactControl, Padding: m.ButtonPadding, Fill: fill,
		Children: []*ui.Node{{Kind: ui.KindText, Text: label}}}
}

// vpnCountryList shows the connected country first, then one that is
// connecting or has failed, then the rest by name.
func vpnCountryList(h *PanelHost, v vpnView, m theme.Metrics) *ui.Node {
	tr := hostT(h)
	query := ""
	if h.search != nil {
		query = strings.ToLower(strings.TrimSpace(h.search.Text))
	}
	matches := func(name string) bool { return strings.Contains(strings.ToLower(name), query) }

	var current privado.Server
	if v.current != nil {
		current, _ = v.locations.Server(v.current.UUID)
	}
	rank := func(c privado.Country) int {
		if c.Name == current.Country {
			return 0
		}
		if v.pending != nil && v.pending.Country == c.Name {
			return 1
		}
		if _, err := v.locations.Failure(c.Name); err != nil {
			return 2
		}
		return 3
	}
	countries := slices.Clone(v.countries)
	slices.SortStableFunc(countries, func(a, b privado.Country) int { return rank(a) - rank(b) })

	list := &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginS}
	for _, c := range countries {
		inCity := query != "" && slices.ContainsFunc(c.Cities, func(city privado.City) bool { return matches(city.Name) })
		if !inCity && !matches(c.Name) {
			continue
		}
		many := len(c.Cities) > 1
		open := many && (inCity || h.vpnExpanded == c.Name)
		list.Children = append(list.Children, vpnCountryRow(h, v, c, current, open, many && !inCity, m))
		if !open {
			continue
		}
		for _, city := range c.Cities {
			list.Children = append(list.Children, vpnCityRow(h, v, c, city, current, m))
		}
	}
	if len(list.Children) == 0 {
		return networkNotice(h, cardT(tr, "net.vpn.no_match", "No country or city matches that."), "", m)
	}
	return list
}

func vpnCountryRow(h *PanelHost, v vpnView, c privado.Country, current privado.Server, open, expander bool, m theme.Metrics) *ui.Node {
	tr := hostT(h)
	var all []privado.Server
	for _, city := range c.Cities {
		all = append(all, city.Servers...)
	}
	best, _ := privado.Pick(all, func(string) bool { return false })
	detail := vpnBusy(best.City, best.Load, tr)
	if len(c.Cities) > 1 {
		detail = vpnBusy(fmt.Sprintf(cardT(tr, "net.vpn.cities", "%d cities"), len(c.Cities)), best.Load, tr)
	}
	tone := ui.ToneNormal
	action := vpnConnectButton("network-vpn-country:"+c.Name, c.Name, v, tr, m)
	failed, err := v.locations.Failure(c.Name)
	switch {
	case v.pending != nil && v.pending.Country == c.Name:
		detail = fmt.Sprintf(cardT(tr, "net.vpn.row_connecting", "%s · connecting"), v.pending.City)
		cancel := cardT(tr, "common.cancel", "Cancel")
		action = vpnButton("network-vpn-power", cancel, "", ui.FillContainerHighest, m)
		// The header's switch has this action too, and a key tells the two
		// apart when focus is restored.
		action.Key = "network-vpn-cancel"
	case c.Name == current.Country:
		detail, action = vpnBusy(current.City, current.Load, tr), vpnCheck(m)
		if err != nil {
			detail, tone = vpnFailure(failed.City, err, tr), ui.ToneError
		}
	case err != nil:
		detail, tone = vpnFailure(failed.City, err, tr), ui.ToneError
		action = vpnRetryButton("network-vpn-country:"+c.Name, c.Name, v, tr, m)
	}
	trailing := &ui.Node{Kind: ui.KindRow, Gap: theme.MarginM, Height: m.CompactControl}
	if expander {
		// The same pair the process list uses: right is closed, down is open.
		icon, name := "chevron_right", fmt.Sprintf(cardT(tr, "net.vpn.show_cities", "Show cities in %s"), c.Name)
		if open {
			icon, name = "expand_more", fmt.Sprintf(cardT(tr, "net.vpn.hide_cities", "Hide cities in %s"), c.Name)
		}
		trailing.Children = append(trailing.Children, vpnIconButton("network-vpn-expand:"+c.Name, icon, name, m))
	}
	trailing.Children = append(trailing.Children, action)
	row := vpnRow(h, vpnFlag(c.Code, m), c.Name, detail, tone, trailing, m)
	return &ui.Node{Kind: ui.KindCapsule, Height: row.Height, Fill: ui.FillContainerHigh, Shape: ui.ShapeSmall, Children: []*ui.Node{row}}
}

func vpnCityRow(h *PanelHost, v vpnView, c privado.Country, city privado.City, current privado.Server, m theme.Metrics) *ui.Node {
	tr := hostT(h)
	count := cardT(tr, "net.vpn.one_server", "1 server")
	if n := len(city.Servers); n != 1 {
		count = fmt.Sprintf(cardT(tr, "net.vpn.servers", "%d servers"), n)
	}
	action := vpnConnectButton("network-vpn-city:"+c.Name+"|"+city.Name, city.Name, v, tr, m)
	detail, tone := vpnBusy(count, city.Servers[0].Load, tr), ui.ToneNormal
	if failed, err := v.locations.Failure(c.Name); err != nil && failed.City == city.Name {
		detail, tone = vpnFailure(failed.City, err, tr), ui.ToneError
		action = vpnRetryButton("network-vpn-city:"+c.Name+"|"+city.Name, city.Name, v, tr, m)
	}
	if current.Country == c.Name && current.City == city.Name {
		action = vpnCheck(m)
	}
	return vpnRow(h, nil, city.Name, detail, tone, action, m)
}

// vpnIconColumn holds a flag or an icon in a fixed width. A row ignores its
// own Width; a column does not.
func vpnIconColumn(icon *ui.Node) *ui.Node {
	col := &ui.Node{Kind: ui.KindColumn, Width: vpnFlagW}
	if icon != nil {
		icon.CenterY = true
		col.Children = []*ui.Node{icon}
	}
	return col
}

// vpnRow is a two-line row with a control at its end. The caller gives it a
// fill; without one it reads as part of the row above.
func vpnRow(h *PanelHost, icon *ui.Node, title, detail string, tone ui.Tone, trailing *ui.Node, m theme.Metrics) *ui.Node {
	height := max(h.twoLineRowHeight(theme.RoleBody, 0), m.CompactControl)
	leading := &ui.Node{Kind: ui.KindRow, Gap: theme.MarginM, Height: height, Children: []*ui.Node{
		vpnIconColumn(icon),
		{Kind: ui.KindColumn, Children: []*ui.Node{{Kind: ui.KindColumn, CenterY: true, Gap: theme.MarginXXS, Children: []*ui.Node{
			{Kind: ui.KindText, Text: title},
			{Kind: ui.KindText, Text: detail, TextRole: theme.RoleCaption, Tone: tone, Tabular: true},
		}}}},
	}}
	return &ui.Node{Kind: ui.KindRow, Gap: theme.MarginM, PinEnd: true, Padding: m.ButtonPadding, Height: height + 2*m.ButtonPadding,
		Children: []*ui.Node{leading, trailing}}
}

func vpnConnectButton(action, place string, v vpnView, tr translateFunc, m theme.Metrics) *ui.Node {
	return vpnPlaceButton(action, cardT(tr, "net.vpn.connect", "Connect"), place, v, tr, m)
}

func vpnRetryButton(action, place string, v vpnView, tr translateFunc, m theme.Metrics) *ui.Node {
	return vpnPlaceButton(action, cardT(tr, "net.vpn.retry", "Retry"), place, v, tr, m)
}

func vpnPlaceButton(action, label, place string, v vpnView, tr translateFunc, m theme.Metrics) *ui.Node {
	n := vpnButton(action, label, fmt.Sprintf(cardT(tr, "net.vpn.action_named", "%s %s"), label, place), ui.FillAccent, m)
	if _, waiting := v.next(); waiting {
		disable(n)
	}
	return n
}

func vpnCheck(m theme.Metrics) *ui.Node {
	return &ui.Node{Kind: ui.KindIcon, Icon: "check", IconSize: m.IconNormal}
}

func vpnIconButton(action, icon, name string, m theme.Metrics) *ui.Node {
	return &ui.Node{Kind: ui.KindButton, Action: action, Name: name, Role: "button", Focusable: true,
		Width: m.CompactControl, Height: m.CompactControl, Shape: ui.ShapeCircle, Fill: ui.FillContainerHighest,
		Children: []*ui.Node{{Kind: ui.KindIcon, Icon: icon, IconSize: m.IconNormal}}}
}

func vpnBusy(what string, load int, tr translateFunc) string {
	return what + " · " + fmt.Sprintf(cardT(tr, "net.vpn.busy", "%d%% busy"), load)
}

func vpnFailure(city string, err error, tr translateFunc) string {
	reason := cardT(tr, "net.vpn.fail.other", "couldn’t connect")
	switch {
	case errors.Is(err, privado.ErrLoginRefused):
		reason = cardT(tr, "net.vpn.fail.login", "login refused")
	case errors.Is(err, privado.ErrKeyUnavailable):
		reason = cardT(tr, "net.vpn.fail.key", "couldn’t get a key")
	case errors.Is(err, services.ErrNoAnswer):
		reason = cardT(tr, "net.vpn.fail.answer", "didn’t answer")
	case errors.Is(err, services.ErrTunnelInWay):
		reason = cardT(tr, "net.vpn.fail.in_way", "turn off the current VPN first")
	case errors.Is(err, keyring.ErrLocked):
		reason = cardT(tr, "net.vpn.fail.keyring", "keyring is locked")
	}
	return city + " · " + reason
}

// vpnProxyState is what the last check of the proxy found.
type vpnProxyState int

const (
	proxyUnchecked vpnProxyState = iota
	proxyAnswering
	proxySilent
)

// vpnOtherButton says what is on besides the main VPN, and opens the page.
func vpnOtherButton(h *PanelHost, v vpnView, others []services.VPNProfile, m theme.Metrics) *ui.Node {
	tr := hostT(h)
	var parts []string
	if v.proxy {
		switch h.proxyState {
		case proxyAnswering:
			parts = append(parts, cardT(tr, "net.proxy.on", "Proxy answering"))
		case proxySilent:
			parts = append(parts, cardT(tr, "net.proxy.off", "Proxy not answering"))
		}
	}
	for _, p := range others {
		if !p.FullTunnel && p.Status == services.VPNConnected {
			parts = append(parts, fmt.Sprintf(cardT(tr, "net.vpn.private_on", "%s on"), p.Name))
		}
	}
	name := cardT(tr, "net.vpn.other", "Other connections")
	label := name
	if len(parts) > 0 {
		label = strings.Join(parts, " · ")
	}
	return &ui.Node{Kind: ui.KindButton, Action: "network-vpn-other", Name: name, Role: "button", Focusable: true,
		Height: m.StandardControl, Padding: m.ButtonPadding, Fill: ui.FillContainerHigh, Shape: ui.ShapeSmall,
		Children: []*ui.Node{{Kind: ui.KindRow, Gap: theme.MarginM, PinEnd: true, Children: []*ui.Node{
			{Kind: ui.KindRow, Gap: theme.MarginM, Children: []*ui.Node{
				vpnIconColumn(&ui.Node{Kind: ui.KindIcon, Icon: "swap_vert", IconSize: m.IconNormal}),
				{Kind: ui.KindText, Text: label},
			}},
			{Kind: ui.KindIcon, Icon: "chevron_right", IconSize: m.IconNormal},
		}}}}
}

// vpnOtherPage lists the proxy and every profile the location list does not
// cover. A private tunnel has a switch, because it runs beside the main VPN.
func vpnOtherPage(h *PanelHost, v vpnView, others []services.VPNProfile, loadError string, st services.NetworkState, m theme.Metrics) *ui.Node {
	tr := hostT(h)
	page := &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginM}
	if v.proxy {
		detail, tone := cardT(tr, "net.proxy.checking", "Checking…"), ui.ToneNormal
		switch h.proxyState {
		case proxyAnswering:
			detail = cardT(tr, "net.proxy.answering", "Answering · set up in qBittorrent")
		case proxySilent:
			detail, tone = cardT(tr, "net.proxy.silent", "Not answering"), ui.ToneError
		}
		row := vpnRow(h, &ui.Node{Kind: ui.KindIcon, Icon: "swap_vert", IconSize: m.IconNormal},
			cardT(tr, "net.proxy.title", "Privado proxy"), detail, tone, &ui.Node{Kind: ui.KindRow}, m)
		page.Children = append(page.Children, vpnCard([]*ui.Node{row}, m))
	}
	if loadError != "" || (len(others) == 0 && !v.proxy) {
		page.Children = append(page.Children, networkVPNTree(others, loadError, st, h, m))
		return page
	}
	var rows []*ui.Node
	for _, p := range others {
		if p.FullTunnel {
			rows = append(rows, networkVPNRow(h, p, m, tr))
		} else {
			rows = append(rows, vpnPrivateRow(h, p, m))
		}
	}
	if len(rows) > 0 {
		page.Children = append(page.Children, vpnCard(rows, m))
	}
	return page
}

func vpnPrivateRow(h *PanelHost, p services.VPNProfile, m theme.Metrics) *ui.Node {
	tr := hostT(h)
	detail := cardT(tr, "net.vpn.private", "Private network only")
	if p.Networks != "" {
		detail = fmt.Sprintf(cardT(tr, "net.vpn.only", "Only %s"), p.Networks)
	}
	on := p.Status != services.VPNDisconnected && p.Status != services.VPNDisconnecting
	action := "network-vpn-connect:"
	if on {
		action = "network-vpn-disconnect:"
	}
	toggle := &ui.Node{Kind: ui.KindToggle, Value: toggleValue(on), Action: action + p.UUID, Name: p.Name, Role: "switch", Focusable: true}
	if p.Status == services.VPNDisconnecting {
		disable(toggle)
	}
	icon := &ui.Node{Kind: ui.KindIcon, Icon: "home", IconSize: m.IconNormal}
	if h.vpnRemoving == p.UUID {
		return vpnRemoveRow(h, icon, p, m)
	}
	row := vpnRow(h, icon, p.Name, detail, ui.ToneNormal, vpnRemovable(p, toggle, tr, m), m)
	row.Key = p.UUID
	return row
}

func vpnCard(rows []*ui.Node, m theme.Metrics) *ui.Node {
	return &ui.Node{Kind: ui.KindCapsule, Padding: m.CardPadding, Fill: ui.FillContainerHigh, Shape: ui.ShapeCard,
		Children: []*ui.Node{{Kind: ui.KindColumn, Gap: theme.MarginXS, Children: rows}}}
}

func vpnOtherHeading(h *PanelHost, m theme.Metrics) *ui.Node {
	tr := hostT(h)
	return &ui.Node{Kind: ui.KindRow, Gap: theme.MarginM, Height: m.StandardControl, Children: []*ui.Node{
		vpnIconButton("network-vpn-back", "chevron_left", cardT(tr, "net.vpn.back", "Back to locations"), m),
		{Kind: ui.KindText, Text: cardT(tr, "net.vpn.other", "Other connections"), TextRole: theme.RoleTitle, Role: "heading"},
	}}
}

func vpnSignInCard(h *PanelHost, m theme.Metrics) *ui.Node {
	tr := hostT(h)
	place := serverPlace(*h.vpnSignIn)
	width := max(m.Text(panelTargetSize(PanelNetwork).W)-2*m.PanelPadding-2*m.CardPadding, 1)
	login := h.vpnLoginFields(m)
	submit := cardT(tr, "net.vpn.sign_in_connect", "Sign in and connect")
	return &ui.Node{Kind: ui.KindCapsule, Padding: m.CardPadding, Fill: ui.FillContainerHigh, Shape: ui.ShapeCard,
		Children: []*ui.Node{{Kind: ui.KindColumn, Gap: theme.MarginL, Children: []*ui.Node{
			{Kind: ui.KindRow, Gap: theme.MarginM, Children: []*ui.Node{
				vpnIconColumn(vpnFlag(place.code, m)),
				{Kind: ui.KindColumn, Gap: theme.MarginXXS, Children: []*ui.Node{
					h.wrappedText(fmt.Sprintf(cardT(tr, "net.vpn.sign_in", "Sign in to connect to %s"), place.city), theme.RoleTitle, ui.ToneNormal, width-vpnFlagW-theme.MarginM, 0),
					h.wrappedText(cardT(tr, "net.vpn.sign_in_hint", "Your PrivadoVPN login, not the SOCKS5 one"), theme.RoleCaption, ui.ToneNormal, width-vpnFlagW-theme.MarginM, 0),
				}},
			}},
			login[0], login[1],
			h.wrappedText(cardT(tr, "net.vpn.sign_in_note", "Saved in your desktop keyring. Only used to get a key from servers you connect to."), theme.RoleCaption, ui.ToneNormal, width, 0),
			{Kind: ui.KindRow, Gap: theme.MarginM, PinEnd: true, Children: []*ui.Node{
				vpnButton("network-vpn-login-cancel", cardT(tr, "common.cancel", "Cancel"), "", ui.FillContainerHighest, m),
				vpnButton("network-vpn-login-submit", submit, "", ui.FillAccent, m),
			}},
		}}},
	}
}

// vpnLoginFields are the username and the password of either form.
func (h *PanelHost) vpnLoginFields(m theme.Metrics) [2]*ui.Node {
	tr := hostT(h)
	if h.vpnUser == nil {
		h.vpnUser, h.vpnPass = ui.NewField(""), ui.NewField("")
		h.vpnPass.Masked = true
	}
	return [2]*ui.Node{
		vpnField(h.vpnUser, "network-vpn-username", cardT(tr, "net.vpn.username", "Username"), m),
		vpnField(h.vpnPass, "network-vpn-password", cardT(tr, "net.password", "Password"), m),
	}
}

func vpnField(f *ui.Field, action, label string, m theme.Metrics) *ui.Node {
	field := f.Node(label)
	field.Action, field.Key, field.Height = action, action, m.StandardControl
	field.Padding = m.ButtonPadding
	// Without a placeholder an empty field paints its name, which the label
	// above it already says.
	field.Placeholder = " "
	return &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginXS, Children: []*ui.Node{
		{Kind: ui.KindText, Text: label, TextRole: theme.RoleCaption}, field,
	}}
}

// clearVPNLogin drops the forms and what was typed in them.
func (h *PanelHost) clearVPNLogin() {
	h.vpnUser.Clear()
	h.vpnPass.Clear()
	h.vpnUser, h.vpnPass, h.vpnSignIn = nil, nil, nil
	h.vpnAdd, h.vpnName, h.vpnRemoving, h.vpnAdding = nil, nil, "", false
}

// leaveVPNTab ends what belongs to the VPN tab alone.
func (h *PanelHost) leaveVPNTab() {
	h.clearVPNLogin()
	if h.stopProxy != nil {
		h.stopProxy()
		h.stopProxy = nil
	}
}

const proxyCheckInterval = 30 * time.Second

// watchProxy checks the proxy now and then every interval, until the tab is
// left or the panel closes. It runs under Registry.mu; the checks do not.
func (h *PanelHost) watchProxy(r *Registry) {
	if h.stopProxy != nil || r.cfg.Network.Proxy.Address() == "" {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.stopProxy = cancel
	probe, interval := r.probeSOCKS, r.proxyInterval
	if probe == nil {
		probe = services.ProbeSOCKS
	}
	if interval == 0 {
		interval = proxyCheckInterval
	}
	address := r.cfg.Network.Proxy.Address()
	go func() {
		for {
			state := proxyAnswering
			if err := probe(ctx, address); err != nil {
				state = proxySilent
			}
			r.mu.Lock()
			if ctx.Err() != nil || r.panelHosts[h.id] != h {
				r.mu.Unlock()
				return
			}
			address = r.cfg.Network.Proxy.Address() // it can change while open
			changed := h.proxyState != state
			if changed {
				h.proxyState = state
				r.rebuildPanel(h)
			}
			output, id := h.output, panelSurfaceID(h.id)
			r.mu.Unlock()
			if changed {
				r.publishSurface(output, id)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(interval):
			}
		}
	}()
}

func (h *PanelHost) openVPNSignIn(r *Registry, server privado.Server) {
	h.clearVPNLogin()
	h.vpnSignIn, h.errLabel = &server, ""
	r.rebuildPanel(h)
	h.focusByAction("network-vpn-username")
}

// applyVPNControl handles the VPN tab's controls, and reports false for any
// other. It runs under Registry.mu, so everything that waits is scheduled.
func (h *PanelHost) applyVPNControl(r *Registry, action string) bool {
	verb, value, _ := strings.Cut(action, ":")
	if h.applyVPNAdd(r, verb, value) {
		return true
	}
	svc, v := r.network, r.vpnViewLocked()
	switch verb {
	case "network-vpn-connect", "network-vpn-disconnect":
		if svc == nil {
			return true
		}
		h.errLabel = ""
		run := svc.ConnectVPN
		if verb == "network-vpn-disconnect" {
			run = svc.DisconnectVPN
		}
		h.scheduleVPN(r, func() error { return run(value) })
	case "network-vpn-power":
		h.vpnPower(r, v)
	case "network-vpn-reload":
		h.refreshLocations(r)
	case "network-vpn-expand":
		if h.vpnExpanded == value {
			value = ""
		}
		h.vpnExpanded = value
		r.rebuildPanel(h)
	case "network-vpn-least-busy":
		var all []privado.Server
		for _, c := range v.countries {
			all = append(all, countryServers(c)...)
		}
		h.connectVPN(r, all)
	case "network-vpn-country":
		if v.locations == nil {
			return true
		}
		if h.signInAgain(r, v, value) {
			return true
		}
		for _, c := range v.countries {
			if c.Name == value {
				h.connectVPN(r, countryServers(c))
			}
		}
	case "network-vpn-city":
		country, name, _ := strings.Cut(value, "|")
		if v.locations == nil {
			return true
		}
		if failed, _ := v.locations.Failure(country); failed.City == name && h.signInAgain(r, v, country) {
			return true
		}
		for _, c := range v.countries {
			for _, city := range c.Cities {
				if c.Name == country && city.Name == name {
					h.connectVPN(r, city.Servers)
				}
			}
		}
	case "network-vpn-other", "network-vpn-back":
		h.vpnOther = verb == "network-vpn-other"
		r.rebuildPanel(h)
	case "network-vpn-username":
		h.focusByAction("network-vpn-password")
	case "network-vpn-password", "network-vpn-login-submit":
		h.submitVPNLogin(r)
	case "network-vpn-login-cancel":
		h.clearVPNLogin()
		h.errLabel = ""
		r.rebuildPanel(h)
	default:
		return false
	}
	return true
}

// signInAgain opens the sign-in form when Privado refused the stored login for
// a country, because sending it again would be refused too.
func (h *PanelHost) signInAgain(r *Registry, v vpnView, country string) bool {
	failed, err := v.locations.Failure(country)
	if !errors.Is(err, privado.ErrLoginRefused) {
		return false
	}
	h.openVPNSignIn(r, failed)
	return true
}

func countryServers(c privado.Country) (servers []privado.Server) {
	for _, city := range c.Cities {
		servers = append(servers, city.Servers...)
	}
	return servers
}

// vpnPower is the main switch. While a connection waits, it cancels that and
// leaves the tunnel that is up alone.
func (h *PanelHost) vpnPower(r *Registry, v vpnView) {
	svc := r.network
	switch {
	case v.pending != nil:
		r.scheduleControl(h, func() error { v.locations.Cancel(); return nil })
	case v.connecting != nil:
		h.scheduleVPN(r, func() error { return svc.DisconnectVPN(v.connecting.UUID) })
	case v.current != nil:
		h.scheduleVPN(r, func() error { return svc.DisconnectVPN(v.current.UUID) })
	case v.locations != nil:
		h.scheduleVPN(r, func() error { return v.locations.TurnOn(context.Background()) })
	case v.last != "":
		h.scheduleVPN(r, func() error { return svc.ConnectVPN(v.last) })
	}
}

func (h *PanelHost) connectVPN(r *Registry, servers []privado.Server) {
	if r.locations == nil || len(servers) == 0 {
		return
	}
	locations := r.locations
	h.errLabel = ""
	// The row that was chosen moves to the top of the list, so go there.
	h.scrollNetworkToTop()
	h.scheduleVPN(r, func() error { return locations.Connect(context.Background(), servers) })
}

func (h *PanelHost) scrollNetworkToTop() {
	if s := keyedScroll(h.root, networkScrollKey); s != nil {
		s.ScrollOffset = 0
	}
}

func (h *PanelHost) submitVPNLogin(r *Registry) {
	if h.vpnSignIn == nil || r.locations == nil {
		return
	}
	login := privado.Login{Username: strings.TrimSpace(h.vpnUser.Text), Password: h.vpnPass.Text}
	if login.Username == "" || login.Password == "" {
		h.errLabel = cardT(hostT(h), "net.vpn.sign_in_empty", "Enter your username and password.")
		r.rebuildPanel(h)
		return
	}
	locations, servers := r.locations, []privado.Server{*h.vpnSignIn}
	h.clearVPNLogin()
	h.errLabel = ""
	r.rebuildPanel(h)
	h.scheduleVPN(r, func() error { return locations.SignIn(context.Background(), login, servers) })
}

// enterVPNTab fetches what the tab shows. Without NetworkManager it can show
// nothing, so nothing is contacted.
func (h *PanelHost) enterVPNTab(r *Registry) {
	if r.network == nil || r.network.CachedState().Tier != services.TierNM {
		return
	}
	h.refreshLocations(r)
	h.watchProxy(r)
}

func (h *PanelHost) refreshLocations(r *Registry) {
	if r.locations == nil {
		return
	}
	locations := r.locations
	// The list shows its own error.
	r.scheduleControl(h, func() error { _ = locations.Refresh(context.Background()); return nil })
}

// scheduleVPN runs a connection change and puts its result where the user is
// looking: a location's own row, the sign-in form, or the line under the list.
func (h *PanelHost) scheduleVPN(r *Registry, run func() error) {
	tr := hostT(h)
	notSaved := cardT(tr, "net.vpn.not_saved", "Connected, but your login couldn’t be saved in the keyring.")
	noAnswer := cardT(tr, "net.vpn.no_answer", "The VPN server didn’t answer.")
	inWay := cardT(tr, "net.vpn.in_way", "Turn off the current VPN first.")
	busy := cardT(tr, "net.vpn.busy_connecting", "Another VPN connection is in progress.")
	locations := r.locations
	r.scheduleControl(h, func() error {
		err := run()
		if err == nil {
			return nil
		}
		var needed *services.SignInError
		if errors.As(err, &needed) {
			r.mu.Lock()
			if r.panelHosts[h.id] == h {
				h.openVPNSignIn(r, needed.Server)
			}
			r.mu.Unlock()
			return nil
		}
		if locations != nil {
			if countries, _ := locations.Cached(); slices.ContainsFunc(countries, func(c privado.Country) bool {
				_, failed := locations.Failure(c.Name)
				return failed != nil && errors.Is(err, failed)
			}) {
				return nil // its row says so
			}
		}
		switch {
		case errors.Is(err, services.ErrLoginNotSaved):
			return errors.New(notSaved)
		case errors.Is(err, services.ErrNoAnswer):
			return errors.New(noAnswer)
		case errors.Is(err, services.ErrTunnelInWay):
			return errors.New(inWay)
		case errors.Is(err, services.ErrVPNBusy):
			return errors.New(busy)
		}
		return err
	})
}

// networkVPNTree lists saved profiles, or says why there are none.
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
		return networkNotice(h, cardT(tr, "net.vpn.none", "No VPN yet"),
			cardT(tr, "net.vpn.none_hint", "Add one from a file, or switch on a service in Settings, under Network."), m)
	}
	rows := make([]*ui.Node, 0, len(profiles))
	for _, profile := range profiles {
		rows = append(rows, networkVPNRow(h, profile, m, tr))
	}
	return vpnCard(rows, m)
}

func networkVPNRow(h *PanelHost, profile services.VPNProfile, m theme.Metrics, tr translateFunc) *ui.Node {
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
	case services.VPNSilent:
		state = cardT(tr, "net.proxy.silent", "Not answering")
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
	icon := &ui.Node{Kind: ui.KindIcon, Icon: "vpn_key", IconSize: m.IconNormal}
	if place := (vpnView{}).place(profile); place.code != "" {
		icon = vpnFlag(place.code, m)
	}
	if h != nil && h.vpnRemoving == profile.UUID {
		return vpnRemoveRow(h, icon, profile, m)
	}
	row := vpnRow(h, icon, profile.Name, detail, ui.ToneNormal, vpnRemovable(profile, control, tr, m), m)
	row.Key = profile.UUID
	return row
}
