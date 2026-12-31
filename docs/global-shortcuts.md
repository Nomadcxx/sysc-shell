# Global shortcuts

An app can ask the desktop portal for shortcuts that work while another window has the keyboard, such
as push to talk in a voice chat. sysc-shell shows a window with the app's name and its shortcuts, and
nothing is bound until you choose **Allow**.

- Select a key to change it, then press the new one. Esc keeps the old key; Backspace leaves the
  shortcut without a key.
- A key that types, such as a letter alone, stops typing in every window while the app has it. The
  shell drops such a key when an app proposes it, and warns when you pick one.
- Your answer is kept per app, so the app is not asked about again at its next start. **Deny** is not
  kept: the app may ask again.

## What it needs

- `xdg-desktop-portal-gnome`, as the portal's `GlobalShortcuts` backend. For sysc-compositor that is this
  line in `~/.config/xdg-desktop-portal/sysc-portals.conf` or the file the package installs:

  ```ini
  [preferred]
  org.freedesktop.impl.portal.GlobalShortcuts=gnome
  ```

- A compositor that lets that portal grab keys. sysc-compositor does; Niri does not.

The shell serves `org.gnome.Settings.GlobalShortcutsProvider` on the session bus and answers the GNOME
portal only. If GNOME Settings already has that name, the shell waits for it.

## Change or remove an answer

The answers are in `$XDG_STATE_HOME/sysc-shell/global-shortcuts.json` (`~/.local/state/…`), by app. Edit a
key there or remove the app's entry, then restart the app: without an entry it is asked about again.

A key that your compositor configuration binds goes to that bind and not to the app.
