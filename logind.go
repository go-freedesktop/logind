// Package logind watches systemd-logind (org.freedesktop.login1) for the
// signals that mean "the user is gone or about to be": the session is locked
// or unlocked, the machine goes to sleep or wakes, the machine shuts down.
//
// It speaks D-Bus through github.com/godbus/dbus/v5, with no cgo. Only
// logind's own signals are believed (the sender is checked against logind's
// unique bus name), and the session signals only for the login session this
// process belongs to.
//
// Reference: org.freedesktop.login1(5),
// https://www.freedesktop.org/software/systemd/man/latest/org.freedesktop.login1.html
package logind

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/godbus/dbus/v5"
)

// Event is something logind announced.
type Event int

// The events, in the order of the table in the README.
const (
	// Lock: the session was asked to lock (Session.Lock) or its LockedHint
	// became true.
	Lock Event = iota + 1
	// Unlock: Session.Unlock, or the LockedHint became false.
	Unlock
	// Sleep: Manager.PrepareForSleep(true).
	Sleep
	// Resume: Manager.PrepareForSleep(false).
	Resume
	// Shutdown: Manager.PrepareForShutdown(true).
	Shutdown
)

// String names the event: "lock", "unlock", "sleep", "resume", "shutdown".
func (e Event) String() string {
	switch e {
	case Lock:
		return "lock"
	case Unlock:
		return "unlock"
	case Sleep:
		return "sleep"
	case Resume:
		return "resume"
	case Shutdown:
		return "shutdown"
	}
	return fmt.Sprintf("Event(%d)", int(e))
}

// ErrUnsupported is returned on a system that has no logind.
var ErrUnsupported = errors.New("logind: not supported on this operating system")

// busConn is what the watcher needs of a bus connection.
type busConn interface {
	AddMatchSignalContext(ctx context.Context, options ...dbus.MatchOption) error
	Signal(ch chan<- *dbus.Signal)
	RemoveSignal(ch chan<- *dbus.Signal)
	Object(dest string, path dbus.ObjectPath) dbus.BusObject
	Close() error
}

// asBus keeps a nil *dbus.Conn from becoming a non-nil interface.
func asBus(c *dbus.Conn, err error) (busConn, error) {
	if err != nil {
		return nil, err
	}
	return c, nil
}

const (
	logindName = "org.freedesktop.login1"
	loginPath  = "/org/freedesktop/login1"
	managerIf  = "org.freedesktop.login1.Manager"
	sessionIf  = "org.freedesktop.login1.Session"
	propsIf    = "org.freedesktop.DBus.Properties"
	busName    = "org.freedesktop.DBus"
	busPath    = "/org/freedesktop/DBus"
)

// Replaced by tests: the process id and the environment that name this
// process's own login session.
var (
	selfPID = os.Getpid
	getenv  = os.Getenv
)

// matches are the signals that are listened to: only logind's, and the session
// ones only for the session this process belongs to.
func matches(session dbus.ObjectPath) [][]dbus.MatchOption {
	from := dbus.WithMatchSender(logindName)
	return [][]dbus.MatchOption{
		{from, dbus.WithMatchObjectPath(loginPath), dbus.WithMatchInterface(managerIf), dbus.WithMatchMember("PrepareForSleep")},
		{from, dbus.WithMatchObjectPath(loginPath), dbus.WithMatchInterface(managerIf), dbus.WithMatchMember("PrepareForShutdown")},
		{from, dbus.WithMatchObjectPath(session), dbus.WithMatchInterface(sessionIf), dbus.WithMatchMember("Lock")},
		{from, dbus.WithMatchObjectPath(session), dbus.WithMatchInterface(sessionIf), dbus.WithMatchMember("Unlock")},
		{from, dbus.WithMatchObjectPath(session), dbus.WithMatchInterface(propsIf), dbus.WithMatchMember("PropertiesChanged")},
	}
}

// source is whom a signal is believed from: logind's unique bus name (a
// well-known name cannot be read off a signal) and this process's session.
type source struct {
	sender  string
	session dbus.ObjectPath
}

// ownSession finds the login session this process belongs to: logind's answer
// for its pid, else the session XDG_SESSION_ID names.
func ownSession(conn busConn) (dbus.ObjectPath, error) {
	mgr := conn.Object(logindName, loginPath)
	var p dbus.ObjectPath
	err := mgr.Call(managerIf+".GetSessionByPID", 0, uint32(selfPID())).Store(&p)
	if err == nil {
		return p, nil
	}
	id := getenv("XDG_SESSION_ID")
	if id == "" {
		return "", fmt.Errorf("logind: this process belongs to no logind session: %w", err)
	}
	if err2 := mgr.Call(managerIf+".GetSession", 0, id).Store(&p); err2 != nil {
		return "", fmt.Errorf("logind: session %q: %w", id, err2)
	}
	return p, nil
}

// decode says what a signal means; ok is false when it means nothing, did not
// come from logind, concerns another session, or has a body of the wrong
// shape. It never panics, whatever the body holds.
func decode(s *dbus.Signal, from source) (ev Event, ok bool) {
	if s == nil || s.Sender != from.sender {
		return 0, false
	}
	switch s.Name {
	case managerIf + ".PrepareForSleep":
		if b, isBool := boolBody(s); isBool && s.Path == loginPath {
			if b {
				return Sleep, true
			}
			return Resume, true
		}
	case managerIf + ".PrepareForShutdown":
		if b, isBool := boolBody(s); isBool && s.Path == loginPath && b {
			return Shutdown, true
		}
	case sessionIf + ".Lock":
		if s.Path == from.session {
			return Lock, true
		}
	case sessionIf + ".Unlock":
		if s.Path == from.session {
			return Unlock, true
		}
	case propsIf + ".PropertiesChanged":
		if s.Path == from.session && len(s.Body) >= 2 && s.Body[0] == sessionIf {
			if m, isMap := s.Body[1].(map[string]dbus.Variant); isMap {
				if v, has := m["LockedHint"]; has {
					if b, isBool := v.Value().(bool); isBool {
						if b {
							return Lock, true
						}
						return Unlock, true
					}
				}
			}
		}
	}
	return 0, false
}

// boolBody reads a signal whose body is exactly one boolean.
func boolBody(s *dbus.Signal) (v, ok bool) {
	if len(s.Body) != 1 {
		return false, false
	}
	v, ok = s.Body[0].(bool)
	return v, ok
}

// lockedHint reads the session's LockedHint property.
func lockedHint(conn busConn, session dbus.ObjectPath) (bool, error) {
	v, err := conn.Object(logindName, session).GetProperty(sessionIf + ".LockedHint")
	if err != nil {
		return false, fmt.Errorf("logind: LockedHint of %s: %w", session, err)
	}
	b, ok := v.Value().(bool)
	if !ok {
		return false, fmt.Errorf("logind: LockedHint of %s is %T, not a boolean", session, v.Value())
	}
	return b, nil
}

// identify resolves logind's unique name and this process's session. Failing
// is the point: a caller that cannot be told would believe it is protected.
func identify(conn busConn) (source, error) {
	var owner string
	if err := conn.Object(busName, busPath).Call(busName+".GetNameOwner", 0, logindName).Store(&owner); err != nil {
		return source{}, fmt.Errorf("logind: who is %s: %w", logindName, err)
	}
	session, err := ownSession(conn)
	if err != nil {
		return source{}, err
	}
	return source{sender: owner, session: session}, nil
}

// locked reads the LockedHint of this process's session on a connection.
func locked(open func() (busConn, error)) (bool, error) {
	conn, err := open()
	if err != nil {
		return false, err
	}
	defer conn.Close()
	from, err := identify(conn)
	if err != nil {
		return false, err
	}
	return lockedHint(conn, from.session)
}

// watchBus subscribes on a bus and forwards events until ctx ends or the bus
// goes away. When the session is already locked the first event is Lock. A
// Lock is reported only when the session was not already known locked, and an
// Unlock only when it was: Session.Lock and the LockedHint change that follows
// it are one event.
func watchBus(ctx context.Context, open func() (busConn, error)) (<-chan Event, error) {
	conn, err := open()
	if err != nil {
		return nil, err
	}
	fail := func(err error) (<-chan Event, error) {
		conn.Close()
		return nil, err
	}
	from, err := identify(conn)
	if err != nil {
		return fail(err)
	}
	sigs := make(chan *dbus.Signal, 16)
	conn.Signal(sigs)
	for _, m := range matches(from.session) {
		if err := conn.AddMatchSignalContext(ctx, m...); err != nil {
			conn.RemoveSignal(sigs)
			return fail(err)
		}
	}
	out := make(chan Event, 16)
	// Read after the matches are in place: a lock between the two is heard.
	isLocked, _ := lockedHint(conn, from.session) // unreadable is not a lock
	if isLocked {
		out <- Lock
	}
	go func() {
		defer close(out)
		defer conn.Close()
		defer conn.RemoveSignal(sigs)
		for {
			select {
			case <-ctx.Done():
				return
			case s, ok := <-sigs:
				if !ok {
					return
				}
				ev, ok := decode(s, from)
				if !ok {
					continue
				}
				switch ev {
				case Lock:
					if isLocked {
						continue
					}
					isLocked = true
				case Unlock:
					if !isLocked {
						continue
					}
					isLocked = false
				}
				select {
				case out <- ev:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out, nil
}

// Watch reports logind's events until ctx is done or the system bus goes away,
// then closes the channel. It fails, with nothing watched, when the system bus
// or logind cannot be reached or this process belongs to no login session.
// A slow reader holds the watcher back; it never loses an event.
func Watch(ctx context.Context) (<-chan Event, error) {
	return watchBus(ctx, openSystem)
}

// Locked reports the LockedHint of this process's login session.
func Locked() (bool, error) {
	return locked(openSystem)
}
