// SPDX-License-Identifier: MIT
// Generate disposable developer fixtures. No private key leaves the process.
package main

import (
	"context"
	"fmt"
	"github.com/mudler/LocalAI/pkg/addons/bundle"
	"github.com/mudler/LocalAI/tests/addons/fixtures/bundles"
	"github.com/mudler/LocalAI/tests/addons/fixtures/signing"
	"os"
	"path/filepath"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: publisher NEW_OUTPUT_DIRECTORY (run from repository root)")
		os.Exit(2)
	}
	if err := generate(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func generate(dir string) error {
	manifest, err := os.ReadFile("tests/addons/fixtures/packages/manifest.json")
	if err != nil {
		return err
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		return err
	}
	a, err := signing.New()
	if err != nil {
		return err
	}
	if err = bundles.WriteTrust(filepath.Join(dir, "trusted_root.json"), a); err != nil {
		return err
	}
	return bundles.WritePublisherPair(context.Background(), filepath.Join(dir, "repository.zip"), filepath.Join(dir, "digest-only.zip"), "registry.example/team/sample", bundles.Bundle{Authority: a, Signer: "builder@example.invalid", Issuer: "https://issuer.invalid", AddonID: "sample", Version: "1.2.3", Library: bundle.Library{ID: "fixture", URL: "https://registry.example/index.yaml"}, Files: map[string][]byte{"manifest.json": manifest, "bin/sample": []byte("#!/bin/sh\nexit 0\n")}})
}
