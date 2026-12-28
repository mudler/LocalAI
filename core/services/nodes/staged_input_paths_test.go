package nodes

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// tempDir is a spec-owned directory with its links resolved, so that its paths
// compare equal to the ones the staging client sends.
func tempDir() string {
	dir, err := filepath.EvalSymlinks(GinkgoT().TempDir())
	Expect(err).NotTo(HaveOccurred())
	return dir
}

// tempInput is the path of a request input that the staging client accepts on
// every platform. It must be below os.TempDir(), which is not /tmp on macOS,
// and have its links resolved, because the client sends the resolved path
// (/var/folders is a link to /private/var/folders there). The file does not
// need to exist: the fake stagers never open it.
func tempInput(name string) string {
	dir, err := filepath.EvalSymlinks(os.TempDir())
	Expect(err).NotTo(HaveOccurred())
	return filepath.Join(dir, name)
}
