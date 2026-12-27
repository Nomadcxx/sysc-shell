package shell

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/Nomadcxx/sysc-shell/internal/services"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

// The detail view's value columns: the command line gets the room, the
// byte counts a fixed right column.
const (
	detailWideValueW   = 420
	detailNarrowValueW = 160
)

// processDetailCard replaces the info card while a process is selected, as
// the reference's process view does. It returns nil with no selection.
func processDetailCard(h *PanelHost, in monitorView, snap services.ProcessSnapshot) *ui.Node {
	id := h.processSelected
	if id == (services.ProcessIdentity{}) {
		return nil
	}
	var p services.Process
	found := false
	for _, candidate := range snap.Processes {
		if candidate.Identity == id {
			p, found = candidate, true
			break
		}
	}
	suffix := fmt.Sprintf(":%d:%d", id.PID, id.StartTimeTicks)
	own := found && p.UIDValid && p.UID == in.UID
	action := func(icon, act, name string) *ui.Node {
		n := centreIconButton(icon, act+suffix, name)
		n.Tone = ui.ToneError
		if !own {
			n.AriaDisabled = true
			n.State |= ui.StateDisabled
		}
		return n
	}
	buttons := &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginXS, Children: []*ui.Node{
		action("disabled_by_default", "process:int", "Kill (SIGINT)"),
		action("skull", "process:kill", "Force kill (SIGKILL)"),
		centreIconButton("cancel", "monitor:detail:close", "Close process view"),
	}}
	if !found {
		return h.sayTree(detailFrame(in.Metrics, buttons, &ui.Node{Kind: ui.KindText, Text: "Process exited", Tone: ui.ToneSubtle}, nil))
	}
	cpu := ccDash
	if p.CPU.Valid {
		cpu = fmt.Sprintf("%.1f%%", p.CPU.Fraction*100)
	}
	mem := ccDash
	if p.ResidentValid {
		mem = formatProcessBytes(p.ResidentBytes)
	}
	swap := ccDash
	if s, ok := processSwap(p); ok {
		swap = formatProcessBytes(s)
	}
	exe := processExecutable(p)
	if exe == "" {
		exe = ccDash
	}
	ioRead, ioWrite := ccDash, ccDash
	if p.IO.Valid {
		ioRead = formatProcessBytes(uint64(p.IO.ReadBytesPerSecond)) + "/s"
		ioWrite = formatProcessBytes(uint64(p.IO.WriteBytesPerSecond)) + "/s"
	}
	private, shared := ccDash, ccDash
	if h.processMemoryOf == id {
		private = formatProcessBytes(h.processMemory.PrivateBytes)
		shared = formatProcessBytes(h.processMemory.SharedBytes)
	}
	left := detailPairs([][2]string{
		{"comm:", p.Name}, {"PID:", strconv.Itoa(p.Identity.PID)}, {"PPID:", strconv.Itoa(p.ParentPID)},
		{"exe:", exe}, {"cmdline:", strings.Join(p.Args, " ")}, {"cpu:", cpu},
	}, h.textShare(detailWideValueW))
	right := detailPairs([][2]string{
		{"private:", private}, {"shared:", shared}, {"mem:", mem},
		{"swap:", swap}, {"io read:", ioRead}, {"io write:", ioWrite},
	}, h.textShare(detailNarrowValueW))
	return detailFrame(in.Metrics, buttons, left, right)
}

func detailPairs(pairs [][2]string, valueWidth int) *ui.Node {
	col := &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginXXS}
	for _, kv := range pairs {
		value := kv[1]
		if value == "" {
			value = ccDash
		}
		field := strings.TrimSuffix(kv[0], ":")
		valueNode := &ui.Node{
			Kind: ui.KindText, Text: value, MaxWidth: valueWidth, Tabular: true, Name: field + " value",
		}
		if value != ccDash {
			valueNode.Action = "monitor:copy:" + url.QueryEscape(value)
			valueNode.Name = "Copy " + field + " value"
			valueNode.Role = "button"
			valueNode.Focusable = true
		}
		col.Children = append(col.Children, &ui.Node{Kind: ui.KindRow, Gap: theme.MarginS, Children: []*ui.Node{
			{Kind: ui.KindText, Text: kv[0], Tone: ui.ToneSubtle, MinWidthText: "io write:"},
			valueNode,
		}})
	}
	return col
}

func detailFrame(m theme.Metrics, buttons, left, right *ui.Node) *ui.Node {
	children := []*ui.Node{buttons, {Kind: ui.KindSeparator}, left}
	if right != nil {
		children = append(children, &ui.Node{Kind: ui.KindSeparator}, right)
	}
	return &ui.Node{Kind: ui.KindCapsule, Height: m.Text(monitorInfoH), Padding: m.CardPadding,
		Fill: ui.FillContainerHigh, Shape: ui.ShapeCard, Children: []*ui.Node{
			{Kind: ui.KindRow, Gap: theme.MarginL, Children: children},
		}}
}
