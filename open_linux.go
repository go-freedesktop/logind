//go:build linux

package logind

import "github.com/godbus/dbus/v5"

// openSystem dials a private connection: the watcher closes it, and the shared
// one dbus.SystemBus returns belongs to the whole process.
func openSystem() (busConn, error) { return asBus(dbus.ConnectSystemBus()) }
