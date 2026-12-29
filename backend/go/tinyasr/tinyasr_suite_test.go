package main

import (
	"os"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestTinyASR(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "tinyasr backend suite")
}

var _ = BeforeSuite(func() {
	if lib := os.Getenv("TINYASR_LIBRARY"); lib != "" {
		Expect(loadLibrary(lib)).To(Succeed())
	}
})
