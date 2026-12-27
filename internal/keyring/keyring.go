// Package keyring keeps one login per service in the desktop keyring, through
// the Secret Service D-Bus API.
package keyring

import (
	"context"
	"errors"
	"fmt"

	"github.com/godbus/dbus/v5"
)

var (
	ErrNotFound    = errors.New("keyring: no login stored")
	ErrLocked      = errors.New("keyring: the keyring is locked")
	ErrUnavailable = errors.New("keyring: no keyring service")
)

const (
	busName         = "org.freedesktop.secrets"
	servicePath     = dbus.ObjectPath("/org/freedesktop/secrets")
	serviceIface    = "org.freedesktop.Secret.Service"
	collectionIface = "org.freedesktop.Secret.Collection"
	itemIface       = "org.freedesktop.Secret.Item"
	promptIface     = "org.freedesktop.Secret.Prompt"
	// noObject is how the API says that there is no prompt or no collection.
	noObject = dbus.ObjectPath("/")
)

// secret is the API's (oayays) structure. The session is unencrypted: the
// value only crosses the user's own session bus.
type secret struct {
	Session     dbus.ObjectPath
	Parameters  []byte
	Value       []byte
	ContentType string
}

// Store is a connection to the keyring. Its methods wait on the bus, and on
// the user when the keyring is locked.
type Store struct{ conn *dbus.Conn }

func Open() (*Store, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return &Store{conn: conn}, nil
}

func (s *Store) Close() error { return s.conn.Close() }

func (s *Store) object(path dbus.ObjectPath) dbus.BusObject { return s.conn.Object(busName, path) }

// call keeps only the name of a D-Bus error. Its text is the service's own and
// could repeat what it was sent.
func (s *Store) call(ctx context.Context, path dbus.ObjectPath, method string, args []any, out ...any) error {
	err := s.object(path).CallWithContext(ctx, method, 0, args...).Store(out...)
	var failure dbus.Error
	if errors.As(err, &failure) {
		if failure.Name == "org.freedesktop.Secret.Error.IsLocked" {
			return ErrLocked
		}
		return fmt.Errorf("%w: %s", ErrUnavailable, failure.Name)
	}
	if err != nil {
		return fmt.Errorf("%w: %s failed", ErrUnavailable, method)
	}
	return nil
}

func (s *Store) property(ctx context.Context, path dbus.ObjectPath, iface, name string, out any) error {
	var v dbus.Variant
	if err := s.call(ctx, path, "org.freedesktop.DBus.Properties.Get", []any{iface, name}, &v); err != nil {
		return err
	}
	if v.Store(out) != nil {
		return fmt.Errorf("%w: unexpected %s", ErrUnavailable, name)
	}
	return nil
}

func (s *Store) search(ctx context.Context, service string) (unlocked, locked []dbus.ObjectPath, err error) {
	err = s.call(ctx, servicePath, serviceIface+".SearchItems", []any{map[string]string{"service": service}}, &unlocked, &locked)
	return unlocked, locked, err
}

func (s *Store) session(ctx context.Context) (dbus.ObjectPath, error) {
	var ignored dbus.Variant
	var path dbus.ObjectPath
	err := s.call(ctx, servicePath, serviceIface+".OpenSession", []any{"plain", dbus.MakeVariant("")}, &ignored, &path)
	return path, err
}

// unlock asks the service to unlock objects, and waits for the user when it
// answers with a prompt.
func (s *Store) unlock(ctx context.Context, objects []dbus.ObjectPath) error {
	var done []dbus.ObjectPath
	var prompt dbus.ObjectPath
	if err := s.call(ctx, servicePath, serviceIface+".Unlock", []any{objects}, &done, &prompt); err != nil {
		return err
	}
	return s.prompt(ctx, prompt)
}

func (s *Store) prompt(ctx context.Context, prompt dbus.ObjectPath) error {
	if prompt == noObject {
		return nil
	}
	match := []dbus.MatchOption{dbus.WithMatchObjectPath(prompt), dbus.WithMatchInterface(promptIface), dbus.WithMatchMember("Completed")}
	if err := s.conn.AddMatchSignalContext(ctx, match...); err != nil {
		return fmt.Errorf("%w: watch the prompt", ErrUnavailable)
	}
	defer func() { _ = s.conn.RemoveMatchSignal(match...) }()
	signals := make(chan *dbus.Signal, 8)
	s.conn.Signal(signals)
	defer s.conn.RemoveSignal(signals)

	if err := s.call(ctx, prompt, promptIface+".Prompt", []any{""}); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			s.object(prompt).Go(promptIface+".Dismiss", dbus.FlagNoReplyExpected, nil)
			return ErrLocked
		case signal, ok := <-signals:
			if !ok {
				return ErrUnavailable
			}
			if signal.Path != prompt || signal.Name != promptIface+".Completed" || len(signal.Body) < 1 {
				continue
			}
			if dismissed, _ := signal.Body[0].(bool); dismissed {
				return ErrLocked
			}
			return nil
		}
	}
}

// Lookup returns the login most recently stored for a service.
func (s *Store) Lookup(ctx context.Context, service string) (username, value string, err error) {
	items, locked, err := s.search(ctx, service)
	if err != nil {
		return "", "", err
	}
	if len(items) == 0 && len(locked) > 0 {
		if err := s.unlock(ctx, locked); err != nil {
			return "", "", err
		}
		items = locked
	}
	var newest dbus.ObjectPath
	var newestAt uint64
	for _, item := range items {
		var modified uint64
		if err := s.property(ctx, item, itemIface, "Modified", &modified); err != nil {
			return "", "", err
		}
		if newest == "" || modified > newestAt {
			newest, newestAt = item, modified
		}
	}
	if newest == "" {
		return "", "", ErrNotFound
	}
	var attributes map[string]string
	if err := s.property(ctx, newest, itemIface, "Attributes", &attributes); err != nil {
		return "", "", err
	}
	session, err := s.session(ctx)
	if err != nil {
		return "", "", err
	}
	var stored secret
	if err := s.call(ctx, newest, itemIface+".GetSecret", []any{session}, &stored); err != nil {
		return "", "", err
	}
	if attributes["username"] == "" || len(stored.Value) == 0 {
		return "", "", ErrNotFound
	}
	return attributes["username"], string(stored.Value), nil
}

// Save stores a login and removes any other for the same service.
func (s *Store) Save(ctx context.Context, service, label, username, value string) error {
	var collection dbus.ObjectPath
	if err := s.call(ctx, servicePath, serviceIface+".ReadAlias", []any{"default"}, &collection); err != nil {
		return err
	}
	if collection == noObject {
		return fmt.Errorf("%w: no default keyring", ErrUnavailable)
	}
	var locked bool
	if err := s.property(ctx, collection, collectionIface, "Locked", &locked); err != nil {
		return err
	}
	if locked {
		if err := s.unlock(ctx, []dbus.ObjectPath{collection}); err != nil {
			return err
		}
	}
	session, err := s.session(ctx)
	if err != nil {
		return err
	}
	properties := map[string]dbus.Variant{
		itemIface + ".Label":      dbus.MakeVariant(label),
		itemIface + ".Attributes": dbus.MakeVariant(map[string]string{"service": service, "username": username}),
	}
	var item, prompt dbus.ObjectPath
	err = s.call(ctx, collection, collectionIface+".CreateItem",
		[]any{properties, secret{Session: session, Value: []byte(value), ContentType: "text/plain"}, true}, &item, &prompt)
	if err != nil {
		return err
	}
	if err := s.prompt(ctx, prompt); err != nil {
		return err
	}
	if item == noObject {
		// The item was made by the prompt, so its path is not known here and
		// nothing can be told apart from it. Lookup uses the newest.
		return nil
	}
	unlocked, others, err := s.search(ctx, service)
	if err != nil {
		return err
	}
	for _, old := range append(unlocked, others...) {
		if old == item {
			continue
		}
		var ignored dbus.ObjectPath
		if err := s.call(ctx, old, itemIface+".Delete", nil, &ignored); err != nil {
			return err
		}
	}
	return nil
}
