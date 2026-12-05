// SPDX-License-Identifier: MIT
package catalog

import (
	"testing"
	"time"
)

func TestPolicyHoldFencesWriter(t *testing.T) {
	s := &Sources{}
	stamp := s.PolicyStamp()
	release, ok := s.HoldPolicy(stamp)
	if !ok {
		t.Fatal("current stamp rejected")
	}
	started, done := make(chan struct{}), make(chan struct{})
	go func() { close(started); s.SetOfficial(false); close(done) }()
	<-started
	select {
	case <-done:
		t.Fatal("write crossed publication guard")
	case <-time.After(25 * time.Millisecond):
	}
	release()
	<-done
	if unlock, ok := s.HoldPolicy(stamp); ok {
		unlock()
		t.Fatal("old policy still eligible")
	}
}
