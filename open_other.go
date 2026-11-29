//go:build !linux

package logind

func openSystem() (busConn, error) { return nil, ErrUnsupported }
