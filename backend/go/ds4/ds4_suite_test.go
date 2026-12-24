//go:build !windows

package main

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestDS4(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "ds4 backend test suite")
}
