# logind

[![CI](https://github.com/go-freedesktop/logind/actions/workflows/ci.yml/badge.svg)](https://github.com/go-freedesktop/logind/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/go-freedesktop/logind.svg)](https://pkg.go.dev/github.com/go-freedesktop/logind)
[![License: BSD-3-Clause](https://img.shields.io/badge/License-BSD--3--Clause-blue.svg)](LICENSE)

Pure-Go (`CGO_ENABLED=0`) watcher for the session and power signals of
systemd-logind (`org.freedesktop.login1`), spoken over the system D-Bus through
[`github.com/godbus/dbus/v5`](https://github.com/godbus/dbus). It tells a
program that the user locked the screen, that the machine is going to sleep, or
that it is shutting down, so the program can close what must not stay open
(an unlocked vault, a mounted share, a decrypted session).

Extracted from the Linux session watcher of
[theca](https://github.com/go-theca/theca).

## API

```go
import "github.com/go-freedesktop/logind"

events, err := logind.Watch(ctx) // closed when ctx is done or the bus goes away
if err != nil {
	// logind unreachable, or this process belongs to no login session:
	// nothing is watched, do not believe you are protected.
}
for ev := range events {
	switch ev {
	case logind.Lock, logind.Sleep, logind.Shutdown:
		closeEverything()
	}
}

locked, err := logind.Locked() // the session's LockedHint, once
```

| Event      | logind says                                            |
|------------|--------------------------------------------------------|
| `Lock`     | `Session.Lock` signal, or `LockedHint` became true     |
| `Unlock`   | `Session.Unlock` signal, or `LockedHint` became false  |
| `Sleep`    | `Manager.PrepareForSleep(true)`                        |
| `Resume`   | `Manager.PrepareForSleep(false)`                       |
| `Shutdown` | `Manager.PrepareForShutdown(true)`                     |

Behaviour worth knowing:

- A session already locked when `Watch` starts yields `Lock` first. The
  `LockedHint` is read after the signal matches are installed, so a lock in
  between is not missed.
- `Session.Lock` and the `LockedHint` change that follows it are one `Lock`;
  likewise for `Unlock`. A `Lock` while already locked, or an `Unlock` while
  unlocked, is dropped.
- Only logind's signals are believed: the sender is checked against logind's
  unique bus name, the session signals against this process's own session
  (found by `GetSessionByPID`, else `XDG_SESSION_ID`), and the manager signals
  against `/org/freedesktop/login1`. Malformed bodies are ignored; the decoder
  is fuzzed (`FuzzDecode`).
- The watcher uses a private bus connection and closes it when it ends.
- `PrepareForShutdown(false)` (a cancelled shutdown) is ignored.
- Off Linux, `Watch` and `Locked` return `ErrUnsupported`.

Reference: [org.freedesktop.login1(5)](https://www.freedesktop.org/software/systemd/man/latest/org.freedesktop.login1.html)
(`Session`: `Lock`, `Unlock`, `LockedHint`; `Manager`: `PrepareForSleep`,
`PrepareForShutdown`).

## Testing

The unit tests drive the watcher through a fake bus (every branch, race
detector, fuzz target). They do not talk to a real logind: no test here
suspends a machine, locks a real session, or runs against a real
`systemd-logind`. The D-Bus wire exchange is godbus's.

## License

BSD 3-Clause, see [LICENSE](LICENSE).
