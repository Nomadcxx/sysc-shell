package services

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	// privacyRetry is the wait before a stopped pw-dump monitor is relaunched.
	privacyRetry          = 500 * time.Millisecond
	maxPipeWireBatchBytes = 16 << 20
)

// PrivacyVideoPath is one active video source-to-capture-stream path. Camera
// is true only when structural PipeWire device metadata identifies a camera.
// Other paths retain their source IDs for correlation with Niri casts.
type PrivacyVideoPath struct {
	SourceNodeID    uint32
	Camera          bool
	ApplicationName string
}

// PrivacySnapshot is the PipeWire portion of privacy state. Known is false
// until a complete graph snapshot has been parsed successfully. Unclassified audio
// capture stays separate from positive microphone evidence. Missing application
// names stay separate because they affect details, not activity confidence.
type PrivacySnapshot struct {
	Known            bool
	MicrophoneActive bool
	// MicrophoneUnknown signals an active audio path that cannot be safely classified.
	MicrophoneUnknown bool
	// MicrophoneDetailsMissing signals a proven microphone path without application.name.
	MicrophoneDetailsMissing bool
	MicrophoneApps           []string
	VideoPaths               []PrivacyVideoPath
}

// Clone returns an immutable copy suitable for crossing the services/shell
// boundary.
func (s PrivacySnapshot) Clone() PrivacySnapshot {
	s.MicrophoneApps = slices.Clone(s.MicrophoneApps)
	s.VideoPaths = slices.Clone(s.VideoPaths)
	return s
}

type pipeWireObjectInfo struct {
	State        *string        `json:"state"`
	Props        map[string]any `json:"props"`
	OutputNodeID *uint32        `json:"output-node-id"`
	InputNodeID  *uint32        `json:"input-node-id"`
}

type pipeWireObject struct {
	ID    *uint32             `json:"id"`
	Type  string              `json:"type"`
	Props map[string]any      `json:"props"`
	Info  *pipeWireObjectInfo `json:"info"`
}

func (e pipeWireObject) props() map[string]any {
	if e.Info != nil && e.Info.Props != nil {
		return e.Info.Props
	}
	return e.Props
}

type privacyDevice struct {
	formFactor string
	api        string
}

type privacyNode struct {
	class, state, formFactor, api string
	applicationName               string
	deviceID                      uint32
	hasDeviceID                   bool
}

type privacyLink struct {
	state        string
	outputNodeID uint32
	inputNodeID  uint32
}

// privacyGraph is the part of the PipeWire graph that privacy depends on.
type privacyGraph map[uint32]pipeWireObject

// apply merges one monitor batch. The first batch of a launch is the complete
// graph and replaces what was there. It reports whether anything relevant
// changed.
func (g privacyGraph) apply(entries []pipeWireObject, first bool) (bool, error) {
	if first {
		clear(g)
	}
	seen := make(map[uint32]struct{}, len(entries))
	changed := first
	for _, entry := range entries {
		if entry.ID == nil {
			return false, fmt.Errorf("services: pw-dump privacy: object is missing id")
		}
		id := *entry.ID
		if _, exists := seen[id]; exists && first {
			return false, fmt.Errorf("services: pw-dump privacy: duplicate object id %d", id)
		}
		seen[id] = struct{}{}
		switch entry.Type {
		case "PipeWire:Interface:Device", "PipeWire:Interface:Node", "PipeWire:Interface:Link":
			g[id] = entry
			changed = true
		default:
			// A removal carries no type, and an id can be reused by another kind.
			if _, known := g[id]; known {
				delete(g, id)
				changed = true
			}
		}
	}
	return changed, nil
}

// snapshot classifies capture consumers by complete PipeWire graph links and
// device metadata. Node and application names never affect class.
func (g privacyGraph) snapshot() (PrivacySnapshot, error) {
	devices := make(map[uint32]privacyDevice)
	nodes := make(map[uint32]privacyNode)
	links := make([]privacyLink, 0)
	for id, entry := range g {
		props := entry.props()
		switch entry.Type {
		case "PipeWire:Interface:Device":
			devices[id] = privacyDevice{
				formFactor: normalizedProp(props, "device.form-factor"),
				api:        normalizedProp(props, "device.api"),
			}
		case "PipeWire:Interface:Node":
			class := stringProp(props, "media.class")
			state := ""
			if entry.Info != nil && entry.Info.State != nil {
				state = *entry.Info.State
			}
			if privacyRelevantNodeClass(class) && state == "" {
				return PrivacySnapshot{}, fmt.Errorf("services: pw-dump privacy: capture node %d is missing info or state", id)
			}
			deviceID, hasDeviceID := pipewireID(props["device.id"])
			nodes[id] = privacyNode{
				class:           class,
				state:           state,
				formFactor:      normalizedProp(props, "device.form-factor"),
				api:             normalizedProp(props, "device.api"),
				applicationName: privacyApplicationName(stringProp(props, "application.name")),
				deviceID:        deviceID,
				hasDeviceID:     hasDeviceID,
			}
		case "PipeWire:Interface:Link":
			if entry.Info == nil || entry.Info.State == nil ||
				entry.Info.OutputNodeID == nil || entry.Info.InputNodeID == nil {
				return PrivacySnapshot{}, fmt.Errorf("services: pw-dump privacy: link %d is missing state or node ids", id)
			}
			links = append(links, privacyLink{
				state:        *entry.Info.State,
				outputNodeID: *entry.Info.OutputNodeID,
				inputNodeID:  *entry.Info.InputNodeID,
			})
		}
	}

	var snapshot PrivacySnapshot
	videoPaths := make(map[PrivacyVideoPath]struct{})
	for _, link := range links {
		if link.state != "active" {
			continue
		}
		source, sourceOK := nodes[link.outputNodeID]
		consumer, consumerOK := nodes[link.inputNodeID]
		if !consumerOK {
			markUnknownPrivacyLink(&snapshot, videoPaths, source, sourceOK, link.outputNodeID, devices)
			continue
		}
		if consumer.state != "running" {
			if consumer.state == "" {
				switch {
				case audioCaptureClass(consumer.class):
					snapshot.MicrophoneUnknown = true
				case videoCaptureClass(consumer.class):
					videoPaths[PrivacyVideoPath{SourceNodeID: link.outputNodeID}] = struct{}{}
				case consumer.class == "" || !knownNonCaptureNodeClass(consumer.class):
					markUnknownPrivacyLink(&snapshot, videoPaths, source, sourceOK, link.outputNodeID, devices)
				}
			}
			continue
		}
		switch {
		case audioCaptureClass(consumer.class):
			if sourceOK && audioOutputNode(source) {
				continue // It records what is playing, not a microphone.
			}
			if !sourceOK || source.state != "running" || !audioSourceNode(source, true) {
				snapshot.MicrophoneUnknown = true
				continue
			}
			formFactor, api := privacyDeviceMetadata(source, devices)
			switch audioSourceKind(formFactor, api) {
			case privacyMicrophone:
				snapshot.MicrophoneActive = true
				if consumer.applicationName == "" {
					snapshot.MicrophoneDetailsMissing = true
				} else {
					snapshot.MicrophoneApps = appendPrivacyApplication(snapshot.MicrophoneApps, consumer.applicationName)
				}
			case privacyNotMicrophone:
			default:
				snapshot.MicrophoneUnknown = true
			}
		case videoCaptureClass(consumer.class):
			path := PrivacyVideoPath{SourceNodeID: link.outputNodeID}
			if sourceOK && source.state == "running" && videoSourceNode(source, true) {
				_, api := privacyDeviceMetadata(source, devices)
				path.Camera = api == "v4l2"
				if path.Camera {
					path.ApplicationName = consumer.applicationName
				}
			}
			videoPaths[path] = struct{}{}
		case consumer.class == "" || !knownNonCaptureNodeClass(consumer.class):
			// An unfamiliar consumer is ambiguous; source metadata alone cannot
			// prove that it is an application capture stream.
			markUnknownPrivacyLink(&snapshot, videoPaths, source, sourceOK, link.outputNodeID, devices)
		}
	}

	snapshot.Known = true
	snapshot.MicrophoneApps = sortedPrivacyApplications(snapshot.MicrophoneApps)
	for path := range videoPaths {
		snapshot.VideoPaths = append(snapshot.VideoPaths, path)
	}
	slices.SortFunc(snapshot.VideoPaths, func(a, b PrivacyVideoPath) int {
		if a.SourceNodeID < b.SourceNodeID {
			return -1
		}
		if a.SourceNodeID > b.SourceNodeID {
			return 1
		}
		if a.Camera != b.Camera && a.Camera {
			return -1
		}
		if a.Camera != b.Camera {
			return 1
		}
		if a.ApplicationName < b.ApplicationName {
			return -1
		}
		if a.ApplicationName > b.ApplicationName {
			return 1
		}
		return 0
	})
	return snapshot, nil
}

func markUnknownPrivacyLink(snapshot *PrivacySnapshot, videoPaths map[PrivacyVideoPath]struct{}, source privacyNode, sourceOK bool, sourceNodeID uint32, devices map[uint32]privacyDevice) {
	switch {
	case audioSourceNode(source, sourceOK):
		if source.state == "running" {
			formFactor, api := privacyDeviceMetadata(source, devices)
			if audioSourceKind(formFactor, api) != privacyNotMicrophone {
				snapshot.MicrophoneUnknown = true
			}
		}
	case videoSourceNode(source, sourceOK):
		if source.state == "running" {
			videoPaths[PrivacyVideoPath{SourceNodeID: sourceNodeID}] = struct{}{}
		}
	case !sourceOK || source.class == "":
		snapshot.MicrophoneUnknown = true
		videoPaths[PrivacyVideoPath{SourceNodeID: sourceNodeID}] = struct{}{}
	}
}

func privacyApplicationName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, name)
	name = strings.Join(strings.Fields(name), " ")
	runes := []rune(name)
	if len(runes) > 96 {
		return string(runes[:95]) + "…"
	}
	return name
}

func appendPrivacyApplication(names []string, name string) []string {
	if name == "" || slices.Contains(names, name) {
		return names
	}
	return append(names, name)
}

func sortedPrivacyApplications(names []string) []string {
	slices.Sort(names)
	return slices.Compact(names)
}

func privacyRelevantNodeClass(class string) bool {
	return audioSourceNode(privacyNode{class: class}, true) ||
		videoSourceNode(privacyNode{class: class}, true) ||
		audioCaptureClass(class) || videoCaptureClass(class)
}

func audioSourceNode(node privacyNode, exists bool) bool {
	return exists && (node.class == "Audio/Source" || strings.HasPrefix(node.class, "Audio/Source/"))
}

func audioOutputNode(node privacyNode) bool {
	return node.class == "Audio/Sink" || strings.HasPrefix(node.class, "Stream/Output/")
}

func videoSourceNode(node privacyNode, exists bool) bool {
	return exists && (node.class == "Video/Source" || strings.HasPrefix(node.class, "Video/Source/"))
}

func audioCaptureClass(class string) bool {
	return class == "Stream/Input/Audio" || strings.HasPrefix(class, "Stream/Input/Audio/")
}

func videoCaptureClass(class string) bool {
	return class == "Stream/Input/Video" || strings.HasPrefix(class, "Stream/Input/Video/")
}

func knownNonCaptureNodeClass(class string) bool {
	return strings.HasPrefix(class, "Stream/Output/") ||
		strings.HasSuffix(class, "/Sink") || strings.HasSuffix(class, "/Filter")
}

func normalizedProp(props map[string]any, key string) string {
	return strings.ToLower(strings.TrimSpace(stringProp(props, key)))
}

func pipewireID(value any) (uint32, bool) {
	switch value := value.(type) {
	case string:
		parsed, err := strconv.ParseUint(strings.TrimSpace(value), 10, 32)
		return uint32(parsed), err == nil
	case float64:
		if value < 0 || value > float64(^uint32(0)) || value != float64(uint32(value)) {
			return 0, false
		}
		return uint32(value), true
	default:
		return 0, false
	}
}

func privacyDeviceMetadata(node privacyNode, devices map[uint32]privacyDevice) (formFactor, api string) {
	formFactor, api = node.formFactor, node.api
	if node.hasDeviceID {
		device := devices[node.deviceID]
		if formFactor == "" {
			formFactor = device.formFactor
		}
		if api == "" {
			api = device.api
		}
	}
	return formFactor, api
}

type audioSourceClassification uint8

const (
	privacyUnclassifiedSource audioSourceClassification = iota
	privacyMicrophone
	privacyNotMicrophone
)

// audioSourceKind treats a hardware input as a microphone unless its form factor
// says otherwise: built-in audio reports "internal", a webcam "webcam", and many
// USB microphones report nothing. A virtual source stays unclassified; the
// capture that feeds it is a link of its own.
func audioSourceKind(formFactor, api string) audioSourceClassification {
	switch formFactor {
	case "microphone", "headset", "hands-free", "handsfree", "handset", "internal", "webcam":
		return privacyMicrophone
	case "headphone", "headphones", "speaker", "line", "monitor", "tv", "radio", "streaming":
		return privacyNotMicrophone
	}
	if api == "alsa" || api == "bluez5" {
		return privacyMicrophone
	}
	return privacyUnclassifiedSource
}

// Privacy follows the PipeWire graph through one long-lived pw-dump monitor for
// the persistent bar indicator.
type Privacy struct {
	mu       sync.Mutex
	bin      string
	retry    time.Duration
	snapshot PrivacySnapshot
	changes  chan PrivacySnapshot
	stop     chan struct{}
	done     chan struct{}
	close    sync.Once
}

// NewPrivacy starts the monitor. retry is the wait before relaunching one that
// stopped.
func NewPrivacy(retry time.Duration, path string) *Privacy {
	if retry <= 0 {
		retry = privacyRetry
	}
	bin, _ := resolveBin(path, "pw-dump")
	p := &Privacy{
		bin:     bin,
		retry:   retry,
		changes: make(chan PrivacySnapshot, 1),
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
	}
	if bin == "" {
		close(p.done)
		return p
	}
	go p.run()
	return p
}

func (p *Privacy) Snapshot() PrivacySnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.snapshot.Clone()
}

func (p *Privacy) Changes() <-chan PrivacySnapshot { return p.changes }

func (p *Privacy) Close() {
	p.close.Do(func() { close(p.stop) })
	<-p.done
}

func (p *Privacy) run() {
	defer close(p.done)
	ctx, cancel := context.WithCancel(context.Background())
	type update struct {
		objects []pipeWireObject
		first   bool
		down    bool
	}
	updates := make(chan update)
	send := func(u update) {
		select {
		case updates <- u:
		case <-ctx.Done():
		}
	}
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		watchPipeWire(ctx, p.bin, p.retry,
			func(objects []pipeWireObject, first bool) { send(update{objects: objects, first: first}) },
			func() { send(update{down: true}) })
	}()
	defer func() {
		cancel()
		<-watched
	}()

	graph := make(privacyGraph)
	var settle <-chan time.Time
	unknown := func() {
		clear(graph)
		settle = nil
		p.publish(PrivacySnapshot{})
	}
	for {
		select {
		case <-p.stop:
			return
		case u := <-updates:
			if u.down {
				unknown()
				continue
			}
			changed, err := graph.apply(u.objects, u.first)
			if err != nil {
				unknown()
				continue
			}
			// The timer is not pushed back by later batches, so a busy graph
			// still reports within one settle.
			if changed && settle == nil {
				settle = time.After(pipeWireSettle)
			}
		case <-settle:
			settle = nil
			next, err := graph.snapshot()
			if err != nil {
				next = PrivacySnapshot{}
			}
			p.publish(next)
		}
	}
}

func (p *Privacy) publish(next PrivacySnapshot) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if samePrivacySnapshot(p.snapshot, next) {
		return
	}
	p.snapshot = next.Clone()
	select {
	case p.changes <- next.Clone():
	default:
		select {
		case <-p.changes:
		default:
		}
		p.changes <- next.Clone()
	}
}

func samePrivacySnapshot(a, b PrivacySnapshot) bool {
	return a.Known == b.Known && a.MicrophoneActive == b.MicrophoneActive &&
		a.MicrophoneUnknown == b.MicrophoneUnknown && a.MicrophoneDetailsMissing == b.MicrophoneDetailsMissing &&
		slices.Equal(a.MicrophoneApps, b.MicrophoneApps) &&
		slices.Equal(a.VideoPaths, b.VideoPaths)
}
