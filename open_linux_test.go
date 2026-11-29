//go:build linux

package logind

import (
	"context"
	"path/filepath"
	"testing"
)

// With no system bus to reach, Watch and Locked fail and watch nothing.
func TestSystemBusUnreachable(t *testing.T) {
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", "unix:path="+filepath.Join(t.TempDir(), "none"))
	if ch, err := Watch(context.Background()); err == nil || ch != nil {
		t.Fatal(ch, err)
	}
	if _, err := Locked(); err == nil {
		t.Fatal("Locked succeeded with no bus")
	}
}
