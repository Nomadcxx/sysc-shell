package shell

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/Nomadcxx/sysc-shell/internal/files"
	"github.com/Nomadcxx/sysc-shell/internal/services"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
	v1 "github.com/Nomadcxx/sysc-shell/plugin/v1"
)

// vpnAddButton stays below the list, where the tab's own controls are.
func vpnAddButton(h *PanelHost, m theme.Metrics) *ui.Node {
	label := cardT(hostT(h), "net.vpn.add", "Add a VPN")
	return &ui.Node{Kind: ui.KindButton, Action: "network-vpn-add", Name: label, Role: "button", Focusable: true,
		Height: m.StandardControl, Padding: m.ButtonPadding, Fill: ui.FillContainerHigh, Shape: ui.ShapeSmall,
		Children: []*ui.Node{{Kind: ui.KindRow, Gap: theme.MarginM, Children: []*ui.Node{
			{Kind: ui.KindIcon, Icon: "add", IconSize: m.IconNormal}, {Kind: ui.KindText, Text: label},
		}}}}
}

// vpnAddCard asks for what the chosen file leaves open.
func vpnAddCard(h *PanelHost, m theme.Metrics) *ui.Node {
	tr := hostT(h)
	width := max(m.Text(panelTargetSize(PanelNetwork).W)-2*m.PanelPadding-2*m.CardPadding, 1)
	if h.vpnName == nil {
		h.vpnName = ui.NewField(h.vpnAdd.Name)
	}
	body := []*ui.Node{
		{Kind: ui.KindText, Text: cardT(tr, "net.vpn.add", "Add a VPN"), TextRole: theme.RoleTitle, Role: "heading"},
		vpnField(h.vpnName, "network-vpn-name", cardT(tr, "net.vpn.add_name", "Name"), m),
	}
	if h.vpnAdd.NeedsLogin {
		login := h.vpnLoginFields(m)
		body = append(body, login[0], login[1])
	}
	add := vpnButton("network-vpn-login-submit", cardT(tr, "net.vpn.add_save", "Add"), "", ui.FillAccent, m)
	if h.vpnAdding {
		disable(add)
	}
	note := cardT(tr, "net.vpn.add_note", "It stays off until you turn it on.")
	if h.vpnAdd.LeftOut {
		body = append(body, h.wrappedText(cardT(tr, "net.vpn.add_left_out", "Commands in this file were left out."), theme.RoleCaption, ui.ToneNormal, width, 0))
	}
	body = append(body, h.wrappedText(note, theme.RoleCaption, ui.ToneNormal, width, 0),
		&ui.Node{Kind: ui.KindRow, Gap: theme.MarginM, PinEnd: true, Children: []*ui.Node{
			vpnButton("network-vpn-login-cancel", cardT(tr, "common.cancel", "Cancel"), "", ui.FillContainerHighest, m),
			add,
		}})
	return &ui.Node{Kind: ui.KindCapsule, Padding: m.CardPadding, Fill: ui.FillContainerHigh, Shape: ui.ShapeCard,
		Children: []*ui.Node{{Kind: ui.KindColumn, Gap: theme.MarginL, Children: body}}}
}

// vpnRemovable puts a remove button before a row's own control.
func vpnRemovable(p services.VPNProfile, control *ui.Node, tr translateFunc, m theme.Metrics) *ui.Node {
	name := fmt.Sprintf(cardT(tr, "net.vpn.remove_named", "Remove %s"), p.Name)
	return &ui.Node{Kind: ui.KindRow, Gap: theme.MarginM, Height: m.CompactControl, Children: []*ui.Node{
		vpnIconButton("network-vpn-remove:"+p.UUID, "delete", name, m), control,
	}}
}

// vpnRemoveRow takes a profile's place while the user decides.
func vpnRemoveRow(h *PanelHost, icon *ui.Node, p services.VPNProfile, m theme.Metrics) *ui.Node {
	tr := hostT(h)
	yes := cardT(tr, "net.vpn.remove", "Remove")
	row := vpnRow(h, icon, fmt.Sprintf(cardT(tr, "net.vpn.remove_ask", "Remove %s?"), p.Name),
		cardT(tr, "net.vpn.remove_hint", "This can’t be undone."), ui.ToneNormal,
		&ui.Node{Kind: ui.KindRow, Gap: theme.MarginM, Height: m.CompactControl, Children: []*ui.Node{
			vpnButton("network-vpn-remove-cancel", cardT(tr, "common.cancel", "Cancel"), "", ui.FillContainerHighest, m),
			vpnButton("network-vpn-remove-yes:"+p.UUID, yes, fmt.Sprintf(cardT(tr, "net.vpn.remove_named", "Remove %s"), p.Name), ui.FillError, m),
		}}, m)
	row.Key = p.UUID
	return row
}

// applyVPNAdd handles adding and removing, and reports false for anything
// else. It runs under Registry.mu.
func (h *PanelHost) applyVPNAdd(r *Registry, verb, value string) bool {
	tr := hostT(h)
	switch verb {
	case "network-vpn-add":
		h.chooseVPNFile(r)
	case "network-vpn-name":
		if h.vpnAdd != nil && h.vpnAdd.NeedsLogin {
			h.focusByAction("network-vpn-username")
			return true
		}
		h.submitVPNAdd(r)
	case "network-vpn-password", "network-vpn-login-submit":
		if h.vpnAdd == nil {
			return false
		}
		h.submitVPNAdd(r)
	case "network-vpn-remove", "network-vpn-remove-cancel":
		h.vpnRemoving, h.errLabel = value, ""
		r.rebuildPanel(h)
	case "network-vpn-remove-yes":
		h.vpnRemoving, h.errLabel = "", ""
		r.rebuildPanel(h)
		network, failed := r.network, cardT(tr, "net.vpn.remove_failed", "Couldn’t remove that VPN.")
		if network == nil {
			return true
		}
		r.scheduleControl(h, func() error {
			if network.RemoveVPN(value) != nil {
				return errors.New(failed)
			}
			return nil
		})
	default:
		return false
	}
	return true
}

func (h *PanelHost) chooseVPNFile(r *Registry) {
	pick := r.pickVPNFile
	if pick == nil {
		pick = r.browseForVPNFile
	}
	tr := hostT(h)
	title := cardT(tr, "net.vpn.add_pick", "Choose a WireGuard or OpenVPN file")
	h.vpnRemoving = ""
	// Only a problem with the file touches the error line afterwards: another
	// message may have come up while the picker was open.
	r.scheduleControlResult(h, func() (bool, error) {
		path, err := pick(context.Background(), title)
		if errors.Is(err, errFilesCancelled) {
			return false, nil
		}
		var file services.VPNFile
		if err == nil {
			file, err = services.ReadVPNFile(path)
		}
		if err != nil {
			return true, vpnFileProblem(err, tr)
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.panelHosts[h.id] == h {
			h.clearVPNLogin()
			h.vpnAdd, h.errLabel = &file, ""
			r.rebuildPanel(h)
			h.focusByAction("network-vpn-name")
		}
		return false, nil
	})
}

func (r *Registry) browseForVPNFile(ctx context.Context, title string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	result, err := r.openFilesBrowser(ctx, v1.FilesBrowseParams{Root: home, Mode: files.ModePickFile, Title: title})
	return result.Path, err
}

func (h *PanelHost) submitVPNAdd(r *Registry) {
	if h.vpnAdd == nil || h.vpnName == nil || h.vpnAdding || r.network == nil {
		return
	}
	tr := hostT(h)
	file := *h.vpnAdd
	file.Name = strings.TrimSpace(h.vpnName.Text)
	var login services.VPNLogin
	if file.NeedsLogin {
		login = services.VPNLogin{Username: strings.TrimSpace(h.vpnUser.Text), Password: h.vpnPass.Text}
	}
	switch {
	case file.Name == "":
		h.errLabel = cardT(tr, "net.vpn.add_no_name", "Give it a name.")
	case file.NeedsLogin && (login.Username == "" || login.Password == ""):
		h.errLabel = cardT(tr, "net.vpn.sign_in_empty", "Enter your username and password.")
	default:
		// The form stays, with what was typed, until the VPN is there: one
		// that could not be added can then be corrected and sent again.
		h.errLabel, h.vpnAdding = "", true
		network, form := r.network, h.vpnAdd
		r.scheduleControl(h, func() error {
			err := network.AddVPN(context.Background(), file, login)
			r.mu.Lock()
			defer r.mu.Unlock()
			if h.vpnAdd == form {
				h.vpnAdding = false
				if err == nil {
					h.clearVPNLogin()
				}
			}
			if err != nil {
				return vpnFileProblem(err, tr)
			}
			return nil
		})
	}
	r.rebuildPanel(h)
}

// vpnFileProblem puts an error in words. Its own text may name what is in the
// file, so it is not shown.
func vpnFileProblem(err error, tr translateFunc) error {
	text := cardT(tr, "net.vpn.add_failed", "Couldn’t add that VPN.")
	switch {
	case errors.Is(err, services.ErrNotVPNFile):
		text = cardT(tr, "net.vpn.add_unknown", "That isn’t a WireGuard (.conf) or OpenVPN (.ovpn) file.")
	case errors.Is(err, services.ErrVPNFileDamaged):
		text = cardT(tr, "net.vpn.add_damaged", "That file is incomplete, or uses something that isn’t supported.")
	case errors.Is(err, services.ErrNoOpenVPN):
		text = cardT(tr, "net.vpn.add_no_openvpn", "OpenVPN files need NetworkManager’s OpenVPN add-on. Install networkmanager-openvpn.")
	}
	return errors.New(text)
}
