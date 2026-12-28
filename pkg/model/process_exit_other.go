//go:build !linux

package model

// exitProbe learns which signal ended a process. Only Linux tells it after the
// process manager waited for the process.
type exitProbe struct{}

func newExitProbe(int) *exitProbe { return nil }

func (*exitProbe) signal() string { return "" }
