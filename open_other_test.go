//go:build !linux

package logind

import (
	"context"
	"errors"
	"testing"
)

func TestUnsupported(t *testing.T) {
	if ch, err := Watch(context.Background()); !errors.Is(err, ErrUnsupported) || ch != nil {
		t.Fatal(ch, err)
	}
	if _, err := Locked(); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
}
