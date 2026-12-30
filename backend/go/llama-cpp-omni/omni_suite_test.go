//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// TestMain runs the test binary as the fake llama-omni-server when the
// backend starts it as its child (fake_server_test.go).
func TestMain(m *testing.M) {
	if os.Getenv("OMNI_FAKE_SERVER") != "" {
		runFakeServer()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestLlamaCppOmni(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "llama-cpp-omni backend test suite")
}

var _ = BeforeSuite(func() {
	exe, err := filepath.Abs(os.Args[0])
	Expect(err).ToNot(HaveOccurred())
	serverProgram = exe
	Expect(os.Setenv("OMNI_FAKE_SERVER", "1")).To(Succeed())
})
