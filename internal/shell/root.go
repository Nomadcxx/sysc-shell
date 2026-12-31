package shell

// The process allows one interactive root at a time. A root is the top-level
// owner of keyboard focus and pointer interactivity: a panel group, tray menu,
// tray drawer, or running-app menu. A root may own one attached child, such as
// a tray popup opened from a drawer.
//
// Opening an unrelated root replaces the whole chain. The replaced chain's
// cleanup runs before the new owner is published, so keyboard interactivity,
// text input, saved serials, and tooltip visibility are released while the old
// owner is still the current one and can never be released twice.
//
// Every method is called with Registry.mu held.

// rootKind names the sort of surface that can own the chain.
type rootKind uint8

const (
	rootNone rootKind = iota
	rootPanel
	rootPanelGroup
	rootTrayMenu
	rootTrayDrawer
	rootRunningApps
	rootWindowSwitcher
	rootPolkit
	rootMediaStrip
	rootShortcuts
)

// rootID identifies one interactive root. Two roots are the same only when
// both the kind and the key match.
type rootID struct {
	kind rootKind
	key  uint64
}

func panelRoot(id PanelID) rootID { return rootID{kind: rootPanel, key: uint64(id)} }

// panelGroupRoot represents every open panel as one interactive modal root.
// Opening another panel joins this group; opening any other root releases it.
func panelGroupRoot() rootID { return rootID{kind: rootPanelGroup} }

// trayMenuRoot keys a tray menu root by the wl_registry global of the output
// it is open on. One chain exists at a time, so one menu per output is enough
// to make a replacement unambiguous.
func trayMenuRoot(outputGlobal uint32) rootID {
	return rootID{kind: rootTrayMenu, key: uint64(outputGlobal)}
}

func trayDrawerRoot(outputGlobal uint32) rootID {
	return rootID{kind: rootTrayDrawer, key: uint64(outputGlobal)}
}

func runningAppsMenuRoot(outputGlobal uint32) rootID {
	return rootID{kind: rootRunningApps, key: uint64(outputGlobal)}
}

func windowSwitcherRoot(outputGlobal uint32) rootID {
	return rootID{kind: rootWindowSwitcher, key: uint64(outputGlobal)}
}

func polkitAuthRoot(outputGlobal uint32) rootID {
	return rootID{kind: rootPolkit, key: uint64(outputGlobal)}
}

func shortcutsRoot(outputGlobal uint32) rootID {
	return rootID{kind: rootShortcuts, key: uint64(outputGlobal)}
}

func mediaStripRoot(outputGlobal uint32) rootID {
	return rootID{kind: rootMediaStrip, key: uint64(outputGlobal)}
}

// rootChain is the single interactive root and its optional attached child.
//
// generation advances on every open. A close request naming an older
// generation describes a chain that has already gone and does nothing, which
// is what makes a late close from a dwell timer or a compositor event safe.
type rootChain struct {
	generation uint64
	open       bool
	// onEmpty runs after an explicit root close, never during openRoot's replacement.
	onEmpty func()

	owner        rootID
	ownerCleanup []func()

	child        rootID
	hasChild     bool
	childCleanup []func()
}

// openRoot publishes id as the chain owner and returns its generation. Any
// chain already open is released first, child before owner.
func (c *rootChain) openRoot(id rootID) uint64 {
	c.release()
	c.generation++
	c.open = true
	c.owner = id
	return c.generation
}

// attach binds a child to the current owner. It reports false when there is no
// owner or the generation has moved on, so a child can never outlive the root
// it was opened from.
func (c *rootChain) attach(generation uint64, id rootID) bool {
	if !c.open || generation != c.generation {
		return false
	}
	c.releaseChild()
	c.child = id
	c.hasChild = true
	return true
}

// onClose registers cleanup for the current owner. Cleanup runs in reverse
// registration order, so a later step is undone before the step it built on.
func (c *rootChain) onClose(generation uint64, fn func()) bool {
	if !c.open || generation != c.generation || fn == nil {
		return false
	}
	c.ownerCleanup = append(c.ownerCleanup, fn)
	return true
}

// onChildClose registers cleanup for the attached child.
func (c *rootChain) onChildClose(generation uint64, fn func()) bool {
	if !c.open || !c.hasChild || generation != c.generation || fn == nil {
		return false
	}
	c.childCleanup = append(c.childCleanup, fn)
	return true
}

// closeRoot releases the whole chain when the generation still matches.
func (c *rootChain) closeRoot(generation uint64) bool {
	if !c.open || generation != c.generation {
		return false
	}
	c.release()
	if c.onEmpty != nil {
		c.onEmpty()
	}
	return true
}

// closeChild releases only the attached child, leaving its owner open.
func (c *rootChain) closeChild(generation uint64) bool {
	if !c.open || !c.hasChild || generation != c.generation {
		return false
	}
	c.releaseChild()
	return true
}

// gen reports the current generation, whether or not a chain is open. A
// caller correlating a request against the chain compares this: any change
// means the gesture it belongs to is over.
func (c *rootChain) gen() uint64 { return c.generation }

// current reports the chain owner and its generation.
func (c *rootChain) current() (rootID, uint64, bool) {
	if !c.open {
		return rootID{}, 0, false
	}
	return c.owner, c.generation, true
}

// currentChild reports the attached child.
func (c *rootChain) currentChild() (rootID, bool) {
	if !c.open || !c.hasChild {
		return rootID{}, false
	}
	return c.child, true
}

// owns reports whether id is the chain owner.
func (c *rootChain) owns(id rootID) bool { return c.open && c.owner == id }

// release runs the whole chain's cleanup exactly once, child first.
func (c *rootChain) release() {
	if !c.open {
		return
	}
	c.releaseChild()
	cleanup := c.ownerCleanup
	c.ownerCleanup = nil
	c.open = false
	c.owner = rootID{}
	runReverse(cleanup)
}

func (c *rootChain) releaseChild() {
	if !c.hasChild {
		return
	}
	cleanup := c.childCleanup
	c.childCleanup = nil
	c.hasChild = false
	c.child = rootID{}
	runReverse(cleanup)
}

// runReverse undoes steps in the opposite order to the one that built them.
func runReverse(cleanup []func()) {
	for i := len(cleanup) - 1; i >= 0; i-- {
		cleanup[i]()
	}
}
