package logind

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	mySession    = dbus.ObjectPath("/org/freedesktop/login1/session/_31")
	otherSession = dbus.ObjectPath("/org/freedesktop/login1/session/_3999")
	logindOwner  = ":1.7"
)

func TestEventString(t *testing.T) {
	for ev, want := range map[Event]string{
		Lock: "lock", Unlock: "unlock", Sleep: "sleep", Resume: "resume",
		Shutdown: "shutdown", 0: "Event(0)", 99: "Event(99)",
	} {
		if got := ev.String(); got != want {
			t.Errorf("%d: %q want %q", int(ev), got, want)
		}
	}
}

func TestDecode(t *testing.T) {
	from := source{sender: logindOwner, session: mySession}
	v := func(b bool) []any { return []any{b} }
	props := func(iface string, m map[string]dbus.Variant) []any { return []any{iface, m, []string{}} }
	hint := func(b bool) []any {
		return props(sessionIf, map[string]dbus.Variant{"LockedHint": dbus.MakeVariant(b)})
	}
	for _, tc := range []struct {
		s    dbus.Signal
		want Event
	}{
		{dbus.Signal{Name: managerIf + ".PrepareForSleep", Body: v(true)}, Sleep},
		{dbus.Signal{Name: managerIf + ".PrepareForSleep", Body: v(false)}, Resume},
		{dbus.Signal{Name: managerIf + ".PrepareForSleep"}, 0},
		{dbus.Signal{Name: managerIf + ".PrepareForSleep", Body: []any{"yes"}}, 0},
		{dbus.Signal{Name: managerIf + ".PrepareForSleep", Body: []any{true, true}}, 0},
		{dbus.Signal{Name: managerIf + ".PrepareForShutdown", Body: v(true)}, Shutdown},
		{dbus.Signal{Name: managerIf + ".PrepareForShutdown", Body: v(false)}, 0},
		{dbus.Signal{Name: managerIf + ".PrepareForShutdown", Body: []any{1}}, 0},
		{dbus.Signal{Name: sessionIf + ".Lock"}, Lock},
		{dbus.Signal{Name: sessionIf + ".Unlock"}, Unlock},
		{dbus.Signal{Name: propsIf + ".PropertiesChanged", Body: hint(true)}, Lock},
		{dbus.Signal{Name: propsIf + ".PropertiesChanged", Body: hint(false)}, Unlock},
		{dbus.Signal{Name: propsIf + ".PropertiesChanged", Body: props(sessionIf, map[string]dbus.Variant{"LockedHint": dbus.MakeVariant("x")})}, 0},
		{dbus.Signal{Name: propsIf + ".PropertiesChanged", Body: props(sessionIf, map[string]dbus.Variant{"Other": dbus.MakeVariant(true)})}, 0},
		{dbus.Signal{Name: propsIf + ".PropertiesChanged", Body: props("other.Iface", map[string]dbus.Variant{"LockedHint": dbus.MakeVariant(true)})}, 0},
		{dbus.Signal{Name: propsIf + ".PropertiesChanged", Body: []any{sessionIf, "not a map"}}, 0},
		{dbus.Signal{Name: propsIf + ".PropertiesChanged"}, 0},
		{dbus.Signal{Name: "x.Y"}, 0},
	} {
		tc.s.Sender = logindOwner
		tc.s.Path = mySession
		if tc.s.Name == managerIf+".PrepareForSleep" || tc.s.Name == managerIf+".PrepareForShutdown" {
			tc.s.Path = loginPath
		}
		got, ok := safeDecode(t, &tc.s, from)
		if got != tc.want || ok != (tc.want != 0) {
			t.Errorf("%s %v: %v,%v want %v", tc.s.Name, tc.s.Body, got, ok, tc.want)
		}
	}
	if _, ok := safeDecode(t, nil, from); ok {
		t.Error("nil signal decoded")
	}
}

// A signal that does not come from logind, or that is about another session,
// means nothing.
func TestDecodeIgnoresSenderAndSession(t *testing.T) {
	from := source{sender: logindOwner, session: mySession}
	locked := []any{sessionIf, map[string]dbus.Variant{"LockedHint": dbus.MakeVariant(true)}, []string{}}
	for _, tc := range []dbus.Signal{
		{Sender: ":1.999", Path: mySession, Name: sessionIf + ".Lock"},
		{Sender: logindOwner, Path: otherSession, Name: sessionIf + ".Lock"},
		{Sender: ":1.999", Path: mySession, Name: sessionIf + ".Unlock"},
		{Sender: logindOwner, Path: otherSession, Name: sessionIf + ".Unlock"},
		{Sender: ":1.999", Path: mySession, Name: propsIf + ".PropertiesChanged", Body: locked},
		{Sender: logindOwner, Path: otherSession, Name: propsIf + ".PropertiesChanged", Body: locked},
		{Sender: ":1.999", Path: loginPath, Name: managerIf + ".PrepareForSleep", Body: []any{true}},
		{Sender: logindOwner, Path: "/x", Name: managerIf + ".PrepareForSleep", Body: []any{true}},
		{Sender: ":1.999", Path: loginPath, Name: managerIf + ".PrepareForShutdown", Body: []any{true}},
		{Sender: logindOwner, Path: "/x", Name: managerIf + ".PrepareForShutdown", Body: []any{true}},
	} {
		if ev, ok := safeDecode(t, &tc, from); ok {
			t.Errorf("%s from %s about %s: %v", tc.Name, tc.Sender, tc.Path, ev)
		}
	}
}

// Every match names logind as the sender.
func TestMatchesNameTheSender(t *testing.T) {
	want := dbus.WithMatchSender(logindName)
	for i, m := range matches(mySession) {
		found := false
		for _, o := range m {
			if o == want {
				found = true
			}
		}
		if !found {
			t.Errorf("match %d does not restrict the sender to %s", i, logindName)
		}
	}
}

// fakeObject answers the bus calls the watcher makes.
type fakeObject struct {
	dbus.BusObject
	conn *fakeBus
	path dbus.ObjectPath
}

func (o fakeObject) Call(method string, _ dbus.Flags, args ...any) *dbus.Call {
	reply := func(body any, err error) *dbus.Call {
		c := &dbus.Call{Err: err}
		if err == nil {
			c.Body = []any{body}
		}
		return c
	}
	switch method {
	case busName + ".GetNameOwner":
		return reply(o.conn.owner, o.conn.ownerErr)
	case managerIf + ".GetSessionByPID":
		o.conn.pidAsked = args[0].(uint32)
		return reply(o.conn.byPID, o.conn.byPIDErr)
	case managerIf + ".GetSession":
		o.conn.idAsked = args[0].(string)
		return reply(o.conn.byID, o.conn.byIDErr)
	}
	return &dbus.Call{Err: errors.New("unexpected " + method)}
}

func (o fakeObject) GetProperty(name string) (dbus.Variant, error) {
	o.conn.propAsked = o.path
	if o.conn.hintErr != nil {
		return dbus.Variant{}, o.conn.hintErr
	}
	if name != sessionIf+".LockedHint" {
		return dbus.Variant{}, errors.New("no property " + name)
	}
	if o.conn.hintValue != nil {
		return dbus.MakeVariant(o.conn.hintValue), nil
	}
	return dbus.MakeVariant(o.conn.hint), nil
}

type fakeBus struct {
	ch       chan<- *dbus.Signal
	matchErr error
	matches  int
	removed  bool
	closed   bool

	owner                       string
	byPID, byID                 dbus.ObjectPath
	ownerErr, byPIDErr, byIDErr error
	hint                        bool
	hintValue                   any
	hintErr                     error
	pidAsked                    uint32
	idAsked                     string
	propAsked                   dbus.ObjectPath
}

func newFakeBus() *fakeBus {
	return &fakeBus{owner: logindOwner, byPID: mySession}
}

func (b *fakeBus) AddMatchSignalContext(_ context.Context, _ ...dbus.MatchOption) error {
	b.matches++
	return b.matchErr
}
func (b *fakeBus) Signal(ch chan<- *dbus.Signal)    { b.ch = ch }
func (b *fakeBus) RemoveSignal(chan<- *dbus.Signal) { b.removed = true }
func (b *fakeBus) Close() error                     { b.closed = true; return nil }
func (b *fakeBus) Object(_ string, path dbus.ObjectPath) dbus.BusObject {
	return fakeObject{conn: b, path: path}
}

func open(b *fakeBus) func() (busConn, error) { return func() (busConn, error) { return b, nil } }

func recv(t *testing.T, ch <-chan Event) (Event, bool) {
	t.Helper()
	select {
	case ev, ok := <-ch:
		return ev, ok
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for an event")
		return 0, false
	}
}

func sig(name string, path dbus.ObjectPath, body ...any) *dbus.Signal {
	return &dbus.Signal{Name: name, Sender: logindOwner, Path: path, Body: body}
}

func TestWatchBusStream(t *testing.T) {
	b := newFakeBus()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out, err := watchBus(ctx, open(b))
	if err != nil || b.matches != len(matches(mySession)) {
		t.Fatal(err, b.matches)
	}
	if b.propAsked != mySession {
		t.Fatalf("LockedHint read on %q, not the own session", b.propAsked)
	}
	b.ch <- &dbus.Signal{Name: "irrelevant.Signal", Sender: logindOwner}
	b.ch <- &dbus.Signal{Name: sessionIf + ".Lock", Sender: ":1.999", Path: mySession}
	b.ch <- sig(sessionIf+".Lock", otherSession)
	b.ch <- sig(sessionIf+".Unlock", mySession) // not locked yet: dropped
	b.ch <- sig(sessionIf+".Lock", mySession)
	// The LockedHint change that follows Session.Lock is the same event.
	b.ch <- sig(propsIf+".PropertiesChanged", mySession, sessionIf, map[string]dbus.Variant{"LockedHint": dbus.MakeVariant(true)}, []string{})
	b.ch <- sig(sessionIf+".Unlock", mySession)
	b.ch <- sig(propsIf+".PropertiesChanged", mySession, sessionIf, map[string]dbus.Variant{"LockedHint": dbus.MakeVariant(false)}, []string{})
	b.ch <- sig(managerIf+".PrepareForSleep", loginPath, true)
	b.ch <- sig(managerIf+".PrepareForSleep", loginPath, false)
	b.ch <- sig(managerIf+".PrepareForShutdown", loginPath, true)
	for _, want := range []Event{Lock, Unlock, Sleep, Resume, Shutdown} {
		if got, ok := recv(t, out); !ok || got != want {
			t.Fatalf("got %v,%v want %v", got, ok, want)
		}
	}
	cancel()
	if _, ok := recv(t, out); ok {
		t.Fatal("channel not closed")
	}
	if !b.removed || !b.closed {
		t.Fatal("connection not released")
	}
}

// A session already locked when the watch starts says so first.
func TestWatchBusAlreadyLocked(t *testing.T) {
	b := newFakeBus()
	b.hint = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out, err := watchBus(ctx, open(b))
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := recv(t, out); !ok || got != Lock {
		t.Fatal(got, ok)
	}
	b.ch <- sig(sessionIf+".Lock", mySession) // already locked: dropped
	b.ch <- sig(sessionIf+".Unlock", mySession)
	if got, ok := recv(t, out); !ok || got != Unlock {
		t.Fatal(got, ok)
	}
	// A property that cannot be read, or is not a boolean, is not a lock.
	for _, mod := range []func(*fakeBus){
		func(b *fakeBus) { b.hint, b.hintErr = true, errors.New("denied") },
		func(b *fakeBus) { b.hintValue = "locked" },
	} {
		b = newFakeBus()
		mod(b)
		ctx2, cancel2 := context.WithCancel(context.Background())
		out, err := watchBus(ctx2, open(b))
		if err != nil {
			t.Fatal(err)
		}
		cancel2()
		if ev, ok := recv(t, out); ok {
			t.Fatalf("unexpected %v", ev)
		}
	}
}

func TestWatchBusEnds(t *testing.T) {
	b := newFakeBus()
	ctx, cancel := context.WithCancel(context.Background())
	out, _ := watchBus(ctx, open(b))
	cancel()
	if _, ok := recv(t, out); ok {
		t.Fatal("reported after cancel")
	}
	// The bus closing its signal channel ends the watch too.
	b2 := newFakeBus()
	out, _ = watchBus(context.Background(), open(b2))
	close(b2.ch)
	if _, ok := recv(t, out); ok {
		t.Fatal("reported on a closed bus")
	}
}

// A reader that has gone away does not leave the watcher blocked on a send.
func TestWatchBusStuckReaderIsReleasedByCancel(t *testing.T) {
	b := newFakeBus()
	ctx, cancel := context.WithCancel(context.Background())
	out, _ := watchBus(ctx, open(b))
	// 16 fill the output, one is held by the blocked send, 13 wait in the
	// bus's own buffer of 16: the test never blocks on its own sends.
	for i := 0; i < 30; i++ {
		b.ch <- sig(managerIf+".PrepareForSleep", loginPath, true)
	}
	// Let the watcher fill the output buffer and block on the next send.
	time.Sleep(50 * time.Millisecond)
	cancel()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-out:
			if !ok {
				if !b.closed {
					t.Fatal("connection not released")
				}
				return
			}
		case <-deadline:
			t.Fatal("watcher still blocked after cancel")
		}
	}
}

func TestWatchBusErrors(t *testing.T) {
	boom := errors.New("no bus")
	noPanic(t, "watchBus", func() {
		if _, err := watchBus(context.Background(), func() (busConn, error) { return nil, boom }); !errors.Is(err, boom) {
			t.Error(err)
		}
	})
	b := newFakeBus()
	b.matchErr = boom
	if _, err := watchBus(context.Background(), open(b)); !errors.Is(err, boom) || !b.removed || !b.closed {
		t.Fatal(err, b)
	}
	// logind not on the bus, or no session: refused, connection closed.
	b = newFakeBus()
	b.ownerErr = boom
	if _, err := watchBus(context.Background(), open(b)); !errors.Is(err, boom) || !b.closed {
		t.Fatal(err, b)
	}
	b = newFakeBus()
	b.byPIDErr = boom
	t.Setenv("XDG_SESSION_ID", "")
	if _, err := watchBus(context.Background(), open(b)); !errors.Is(err, boom) || !b.closed {
		t.Fatal(err, b)
	}
}

func TestLocked(t *testing.T) {
	boom := errors.New("x")
	b := newFakeBus()
	b.hint = true
	if got, err := locked(open(b)); err != nil || !got || !b.closed {
		t.Fatal(got, err, b.closed)
	}
	b = newFakeBus()
	if got, err := locked(open(b)); err != nil || got {
		t.Fatal(got, err)
	}
	b = newFakeBus()
	b.hintErr = boom
	if _, err := locked(open(b)); !errors.Is(err, boom) || !b.closed {
		t.Fatal(err)
	}
	b = newFakeBus()
	b.hintValue = 3
	if _, err := locked(open(b)); err == nil {
		t.Fatal("a non-boolean LockedHint was accepted")
	}
	b = newFakeBus()
	b.ownerErr = boom
	if _, err := locked(open(b)); !errors.Is(err, boom) || !b.closed {
		t.Fatal(err)
	}
	noPanic(t, "locked", func() {
		if _, err := locked(func() (busConn, error) { return nil, boom }); !errors.Is(err, boom) {
			t.Error(err)
		}
	})
}

func TestOwnSession(t *testing.T) {
	boom := errors.New("no such process")
	savedPID, savedEnv := selfPID, getenv
	t.Cleanup(func() { selfPID, getenv = savedPID, savedEnv })
	selfPID = func() int { return 4242 }
	getenv = func(k string) string {
		if k == "XDG_SESSION_ID" {
			return "c2"
		}
		return ""
	}

	b := newFakeBus()
	if p, err := ownSession(b); err != nil || p != mySession || b.pidAsked != 4242 {
		t.Fatal(p, err, b.pidAsked)
	}
	// logind knows no session for the pid: the environment names it.
	b = newFakeBus()
	b.byPIDErr, b.byID = boom, otherSession
	if p, err := ownSession(b); err != nil || p != otherSession || b.idAsked != "c2" {
		t.Fatal(p, err, b.idAsked)
	}
	b.byIDErr = boom
	if _, err := ownSession(b); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	getenv = func(string) string { return "" }
	if _, err := ownSession(b); !errors.Is(err, boom) {
		t.Fatal(err)
	}
}

func TestAsBus(t *testing.T) {
	boom := errors.New("x")
	if c, err := asBus(nil, boom); c != nil || !errors.Is(err, boom) {
		t.Fatal(c, err)
	}
	if c, err := asBus(&dbus.Conn{}, nil); c == nil || err != nil {
		t.Fatal(c, err)
	}
}

func FuzzDecode(f *testing.F) {
	f.Add(managerIf+".PrepareForSleep", string(loginPath), true, uint8(0), "x")
	f.Add(sessionIf+".Lock", string(mySession), false, uint8(1), "")
	f.Add(propsIf+".PropertiesChanged", string(mySession), true, uint8(2), sessionIf)
	f.Add(propsIf+".PropertiesChanged", string(mySession), false, uint8(3), sessionIf)
	from := source{sender: logindOwner, session: mySession}
	f.Fuzz(func(t *testing.T, name, path string, b bool, shape uint8, s string) {
		var body []any
		switch shape % 6 {
		case 0:
			body = []any{b}
		case 1:
			body = nil
		case 2:
			body = []any{s, map[string]dbus.Variant{"LockedHint": dbus.MakeVariant(b)}, []string{}}
		case 3:
			body = []any{s, map[string]dbus.Variant{"LockedHint": dbus.MakeVariant(s)}}
		case 4:
			body = []any{s, s}
		default:
			body = []any{b, b, s}
		}
		sg := &dbus.Signal{Sender: logindOwner, Path: dbus.ObjectPath(path), Name: name, Body: body}
		ev, ok := decode(sg, from)
		if ok != (ev >= Lock && ev <= Shutdown) {
			t.Fatalf("ok=%v ev=%v", ok, ev)
		}
		sg.Sender = s + "x" // never logind's name: nothing may decode
		if sg.Sender != from.sender {
			if _, ok := decode(sg, from); ok {
				t.Fatal("a foreign sender was believed")
			}
		}
	})
}

// TestMain turns a hung suite into a failure within a minute.
func TestMain(m *testing.M) {
	time.AfterFunc(time.Minute, func() { panic("logind: the test suite hung") })
	os.Exit(m.Run())
}

// noPanic reports a panic as an assertion failure, so that a guard removed from
// the code is caught by what it protects, not by luck.
func noPanic(t *testing.T, what string, f func()) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("%s panicked: %v", what, r)
		}
	}()
	f()
}

func safeDecode(t *testing.T, s *dbus.Signal, from source) (ev Event, ok bool) {
	t.Helper()
	noPanic(t, "decode", func() { ev, ok = decode(s, from) })
	return ev, ok
}
