package shell

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/i18n"
	"github.com/Nomadcxx/sysc-shell/internal/plugin"
	"github.com/Nomadcxx/sysc-shell/internal/plugin/store"
	"github.com/Nomadcxx/sysc-shell/internal/settings"
	"github.com/Nomadcxx/sysc-shell/plugin/catalog"
)

const maxPluginScreenshotBytes = 2 << 20

type SortKey uint8

const (
	SortName SortKey = iota
	SortUpdated
	SortAdded
	SortCategory
	SortInstalledFirst
)

func (key SortKey) Next() SortKey {
	if key >= SortInstalledFirst {
		return SortName
	}
	return key + 1
}

type BrowseQuery struct {
	Text, Source, Category string
	HideInstalled          bool
	Sort                   SortKey
	Desc                   bool
	// Locale is the language the cards are shown in, so a search matches the
	// words on screen as well as the catalog's own.
	Locale string
}

// NextSort steps the sort. Dates run newest first, the only order anyone
// opens a store to see.
func (q *BrowseQuery) NextSort() {
	q.Sort = q.Sort.Next()
	q.Desc = q.Sort == SortUpdated || q.Sort == SortAdded
}

func browseListings(listings []store.Listing, query BrowseQuery) []store.Listing {
	filtered := make([]store.Listing, 0, len(listings))
	words := strings.Fields(strings.ToLower(query.Text))
	for _, listing := range listings {
		if query.Source != "" && listing.Source != query.Source {
			continue
		}
		if query.Category != "" && listing.Entry.Category != query.Category {
			continue
		}
		if query.HideInstalled && (listing.Installed != nil || listing.LocalDir != "") {
			continue
		}
		e := listing.Entry
		if !settings.MatchWords(words, e.Name, e.Author, e.Description, e.ID, e.Category,
			e.LocalizedName(query.Locale), e.LocalizedDescription(query.Locale)) {
			continue
		}
		filtered = append(filtered, listing)
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		a, b := filtered[i], filtered[j]
		var order int
		switch query.Sort {
		case SortUpdated:
			order = compareTimes(a.Entry.UpdatedAt, b.Entry.UpdatedAt, query.Desc)
		case SortAdded:
			order = compareTimes(a.Entry.AddedAt, b.Entry.AddedAt, query.Desc)
		case SortCategory:
			order = compareText(a.Entry.Category, b.Entry.Category)
			if query.Desc {
				order = -order
			}
		case SortInstalledFirst:
			aInstalled := a.Installed != nil || a.LocalDir != ""
			bInstalled := b.Installed != nil || b.LocalDir != ""
			if aInstalled != bInstalled {
				if aInstalled {
					return true
				}
				return false
			}
		default:
			order = compareText(a.Entry.Name, b.Entry.Name)
			if query.Desc {
				order = -order
			}
		}
		if order != 0 {
			return order < 0
		}
		return listingTieLess(a, b)
	})
	return filtered
}

func compareText(a, b string) int {
	return strings.Compare(strings.ToLower(a), strings.ToLower(b))
}

func compareTimes(a, b time.Time, descending bool) int {
	if a.IsZero() != b.IsZero() {
		if a.IsZero() {
			return 1
		}
		return -1
	}
	if a.IsZero() {
		return 0
	}
	switch {
	case a.Before(b):
		if descending {
			return 1
		}
		return -1
	case a.After(b):
		if descending {
			return -1
		}
		return 1
	default:
		return 0
	}
}

func listingTieLess(a, b store.Listing) bool {
	if name := compareText(a.Entry.Name, b.Entry.Name); name != 0 {
		return name < 0
	}
	return compareText(a.Source+"/"+a.Entry.ID, b.Source+"/"+b.Entry.ID) < 0
}

type BadgeTone string

const (
	BadgeOfficial  BadgeTone = "official"
	BadgeCommunity BadgeTone = "community"
	BadgeSource    BadgeTone = "source"
	BadgeWarning   BadgeTone = "warning"
	BadgeLocal     BadgeTone = "local"
)

type Badge struct {
	Label string
	Tone  BadgeTone
}

type StoreAction string

const (
	ActionInstall   StoreAction = "install"
	ActionInstalled StoreAction = "installed"
	ActionUpdate    StoreAction = "update"
	ActionDisabled  StoreAction = "disabled"
	ActionRemove    StoreAction = "remove"
)

type Card struct {
	Title          string
	Byline         string
	Description    string
	Badges         []Badge
	Screenshot     store.MediaKey
	ScreenshotPath string
	Glyph          string
	Action         StoreAction
	Reason         string
}

func cardFor(listing store.Listing, media map[string]store.MediaState, locale string) Card {
	version := listing.Entry.Version
	if listing.Resolution.Release != nil {
		version = listing.Resolution.Release.Version
	}
	byline := listing.Entry.Author
	if version != "" && byline != "" {
		byline = "v" + version + " · " + byline
	} else if version != "" {
		byline = "v" + version
	}
	card := Card{
		Title: listing.Entry.LocalizedName(locale), Byline: byline, Description: listing.Entry.LocalizedDescription(locale),
		Badges: listingBadges(listing), Glyph: categoryGlyph(listing.Entry.Category),
	}
	if listing.Entry.Screenshot != nil {
		card.Screenshot = store.MediaKey{
			URL: listing.Entry.Screenshot.URL, SHA256: listing.Entry.Screenshot.SHA256,
			Max: maxPluginScreenshotBytes,
		}
		if cached, ok := media[card.Screenshot.SHA256]; ok && cached.Err == nil {
			card.ScreenshotPath = cached.Path
		}
	}
	card.Action, card.Reason = cardAction(listing)
	return card
}

func listingBadges(listing store.Listing) []Badge {
	var badges []Badge
	switch listing.Source {
	case "sysc":
		badges = append(badges, Badge{Label: "Official", Tone: BadgeOfficial})
	case "community":
		badges = append(badges, Badge{Label: "Community", Tone: BadgeCommunity})
	case "":
	default:
		badges = append(badges, Badge{Label: listing.Source, Tone: BadgeSource})
	}
	if listing.Entry.Deprecated {
		badges = append(badges, Badge{Label: "Deprecated", Tone: BadgeWarning})
	}
	if listing.Status == store.StatusHeldBack || listing.Resolution.Compat == store.HeldBack {
		badges = append(badges, Badge{Label: "Held back", Tone: BadgeWarning})
	}
	if listing.Installed != nil && listing.LocalDir != "" {
		badges = append(badges, Badge{Label: "Local override", Tone: BadgeLocal})
	}
	return badges
}

func cardAction(listing store.Listing) (StoreAction, string) {
	if listing.UpdateAvailable {
		return ActionUpdate, ""
	}
	switch listing.Status {
	case store.StatusAvailable:
		return ActionInstall, ""
	case store.StatusInstalled, store.StatusShadowed:
		return ActionInstalled, ""
	case store.StatusHeldBack:
		return ActionDisabled, protocolReason(listing)
	case store.StatusIncompatible:
		if listing.Resolution.NoAsset {
			return ActionDisabled, "no release for this machine"
		}
		return ActionDisabled, protocolReason(listing)
	case store.StatusLocalOnly:
		return ActionDisabled, "local copy"
	case store.StatusUnlisted:
		return ActionDisabled, "not listed by an enabled source"
	default:
		return ActionDisabled, string(listing.Status)
	}
}

func protocolReason(listing store.Listing) string {
	return "needs protocol " + strconv.Itoa(listing.Resolution.Needs.Major) + "." + strconv.Itoa(listing.Resolution.Needs.Minor)
}

var categoryGlyphs = map[string]string{
	"utilities": "widgets", "monitoring": "memory", "system": "desktop_windows",
	"appearance": "palette", "productivity": "schedule", "media": "music_note",
	"audio": "graphic_eq", "networking": "wifi", "weather": "partly_cloudy_day",
	"finance": "balance", "social": "person",
}

func categoryGlyph(category string) string {
	if glyph := categoryGlyphs[category]; glyph != "" {
		return glyph
	}
	return "extension"
}

type Detail struct {
	ID               string
	Title            string
	Author           string
	Category         string
	Glyph            string
	Version          string
	ReleaseRef       store.ReleaseRef
	License          string
	Source           string
	SourceBadge      string
	CatalogCommit    string
	SHA256Prefix     string
	Description      string
	Readme           string
	Homepage         string
	ReleaseNotes     string
	Capabilities     []string
	RequiredCommands []string
	// MissingCommands are the required commands not on PATH right now.
	MissingCommands  []string
	Screenshot       store.MediaKey
	ScreenshotPath   string
	Badges           []Badge
	Action           StoreAction
	Reason           string
	NeedsConsent     bool
	StartImmediately bool
	InstalledVersion string
	ConsentLines     []string
}

func detailFor(listing store.Listing, enabled bool, media map[string]store.MediaState, readme string, locale string) Detail {
	say := func(english string) string { return i18n.T(locale, "phrase."+english, english) }
	card := cardFor(listing, media, locale)
	release := listing.Resolution.Release
	if release == nil {
		release = &listing.Entry.Release
	}
	version := release.Version
	if version == "" {
		version = listing.Entry.Version
	}
	sha := release.Assets[listing.Resolution.AssetKey].SHA256
	shaPrefix := sha
	if len(shaPrefix) > 12 {
		shaPrefix = shaPrefix[:12]
	}
	action, reason := detailAction(listing)
	needsConsent := action == ActionInstall
	if action == ActionUpdate && listing.Installed != nil {
		needsConsent = !plugin.SameGrants(listing.Installed.Capabilities, release.Capabilities) ||
			!catalog.SameSet(listing.Installed.Requires, release.Requires.Commands)
	}
	description := listing.Entry.LongDescription
	if description == "" {
		description = listing.Entry.LocalizedDescription(locale)
	}
	detail := Detail{
		ID: listing.Entry.ID, Title: listing.Entry.LocalizedName(locale), Author: listing.Entry.Author,
		Category: listing.Entry.Category, Glyph: categoryGlyph(listing.Entry.Category),
		Version: version, ReleaseRef: store.ReleaseRef{Version: version, SHA256: sha},
		License: listing.Entry.License, Source: listing.Source,
		SourceBadge: badgeLabel(listing.Source), CatalogCommit: listing.CatalogCommit,
		SHA256Prefix: shaPrefix, Description: description, Readme: readme,
		Homepage: listing.Entry.Homepage, ReleaseNotes: release.ReleaseNotes,
		Capabilities:     slices.Clone(release.Capabilities),
		RequiredCommands: slices.Clone(release.Requires.Commands),
		// Looked up on every build, as the plugin manager does, so a
		// command installed while the detail is open is seen.
		MissingCommands: plugin.Manifest{Requires: release.Requires.Commands}.MissingCommands(),
		Screenshot:      card.Screenshot, ScreenshotPath: card.ScreenshotPath, Badges: card.Badges,
		Action: action, Reason: reason, NeedsConsent: needsConsent, StartImmediately: enabled,
	}
	if listing.Installed != nil {
		detail.InstalledVersion = listing.Installed.Version
	}
	if action == ActionInstall || action == ActionUpdate {
		versionLine := say("Version") + ": " + version
		if action == ActionUpdate && listing.Installed != nil {
			versionLine = say("Version") + ": " + listing.Installed.Version + " → " + version
		}
		detail.ConsentLines = []string{
			say("Source") + ": " + detail.SourceBadge,
			versionLine,
			say("Catalog commit") + ": " + listing.CatalogCommit,
			"SHA-256: " + sha,
			say("Capabilities") + ": " + say(joinOrNone(describeCapabilities(detail.Capabilities, say))),
			say("Required commands") + ": " + say(joinOrNone(markMissing(detail.RequiredCommands, detail.MissingCommands, say))),
		}
		if len(detail.MissingCommands) > 0 {
			detail.ConsentLines = append(detail.ConsentLines, fmt.Sprintf(say("It won't start until %s is installed."), strings.Join(detail.MissingCommands, ", ")))
		}
		if action == ActionUpdate && listing.Installed != nil {
			if !plugin.SameGrants(listing.Installed.Capabilities, detail.Capabilities) {
				detail.ConsentLines = append(detail.ConsentLines, changeLines(say, "Capabilities", listing.Installed.Capabilities, detail.Capabilities)...)
			}
			detail.ConsentLines = append(detail.ConsentLines, changeLines(say, "Required commands", listing.Installed.Requires, detail.RequiredCommands)...)
		}
		detail.ConsentLines = append(detail.ConsentLines, boundaryLine(release.Filesystem, plugin.LandlockABI(), say))
		if enabled && len(detail.MissingCommands) == 0 {
			detail.ConsentLines = append(detail.ConsentLines, say("It is still enabled, so it will start immediately."))
		}
	}
	return detail
}

// markMissing labels each command in missing as not found.
func markMissing(commands, missing []string, say func(string) string) []string {
	out := make([]string, len(commands))
	for i, c := range commands {
		out[i] = c
		if slices.Contains(missing, c) {
			out[i] = c + " (" + say("not found") + ")"
		}
	}
	return out
}

// changeLines names what an update adds to and removes from one list of
// asks, so a consent to changed asks reads as the change, not as a list to
// compare by eye.
func changeLines(say func(string) string, what string, from, to []string) []string {
	var added, removed []string
	for _, v := range to {
		if !slices.Contains(from, v) {
			added = append(added, v)
		}
	}
	for _, v := range from {
		if !slices.Contains(to, v) {
			removed = append(removed, v)
		}
	}
	var lines []string
	if len(added) > 0 {
		lines = append(lines, say(what+" added")+": "+strings.Join(added, ", "))
	}
	if len(removed) > 0 {
		lines = append(lines, say(what+" removed")+": "+strings.Join(removed, ", "))
	}
	return lines
}

// unconfinedLine is what a consent says when nothing holds a plugin's files.
const unconfinedLine = "It runs as your user with full file and network access."

// boundaryLine states the boundary a release will run inside on this
// kernel. It never claims more than the launcher enforces: a declaration a
// kernel without Landlock cannot hold reads as unconfined; below the socket
// right (ABI 9) the session stays reachable, and through it the programs it
// can start; below the scopes (ABI 6), and when declared, so do signals to
// other programs; and the network, which no boundary restricts, is always
// said to be open.
func boundaryLine(fs *catalog.Filesystem, abi int, say func(string) string) string {
	switch {
	case fs == nil:
		return say(unconfinedLine)
	case abi < 1:
		return say("This kernel provides no filesystem confinement.") + " " + say(unconfinedLine)
	}
	var reach []string
	if len(fs.Read) > 0 {
		reach = append(reach, fmt.Sprintf(say("It can read %s."), strings.Join(fs.Read, ", ")))
	}
	if len(fs.ReadWrite) > 0 {
		reach = append(reach, fmt.Sprintf(say("It can change %s."), strings.Join(fs.ReadWrite, ", ")))
	}
	line := say("It can reach only its own files.")
	if len(reach) > 0 {
		line = strings.Join(append(reach, say("It can reach no other files of yours.")), " ")
	}
	if len(fs.Sockets) > 0 {
		line += " " + fmt.Sprintf(say("It can connect to %s."), strings.Join(fs.Sockets, ", "))
	}
	if !plugin.EnforcesSockets(abi) {
		line += " " + say("This kernel cannot hold it to its declared sockets, so it can still reach your session and start programs through it.")
	}
	if fs.SignalAny() || !plugin.EnforcesScopes(abi) {
		line += " " + say("It can also signal your other programs.")
	}
	return line + " " + say("Network access is not restricted.")
}

func describeCapabilities(names []string, say func(string) string) []string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = say(plugin.DescribeCapability(name))
	}
	return out
}

func joinOrNone(values []string) string {
	if len(values) == 0 {
		return "none"
	}
	return strings.Join(values, ", ")
}

func detailAction(listing store.Listing) (StoreAction, string) {
	if listing.UpdateAvailable {
		return ActionUpdate, ""
	}
	if listing.Installed != nil {
		return ActionRemove, ""
	}
	if listing.Status == store.StatusAvailable {
		return ActionInstall, ""
	}
	return cardAction(listing)
}

func badgeLabel(source string) string {
	switch source {
	case "sysc":
		return "Official"
	case "community":
		return "Community"
	default:
		return source
	}
}
