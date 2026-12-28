package instancejoin_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/mudler/LocalAI/core/services/instancejoin"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("The share link", func() {
	link := func() instancejoin.Link {
		return instancejoin.Link{
			URL:      "http://host-a.example:8080",
			Token:    "ljt_0123456789abcdef.secret",
			Expires:  time.Unix(time.Now().Add(10*time.Minute).Unix(), 0),
			Instance: uuid.NewString(),
			Name:     "machine a",
		}
	}

	It("reads back what it writes", func() {
		l := link()
		got, err := instancejoin.ParseLink(l.String())
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal(l))
		Expect(l.String()).To(HavePrefix("localai://join?"))
	})

	It("drops a trailing slash of the address", func() {
		l := link()
		l.URL += "/"
		got, err := instancejoin.ParseLink(l.String())
		Expect(err).ToNot(HaveOccurred())
		Expect(got.URL).To(Equal("http://host-a.example:8080"))
	})

	It("refuses what is not a share link", func() {
		good := link()
		for name, raw := range map[string]string{
			"a pairing link":  "localai://pair?v=1&k=worker",
			"an http URL":     "http://host-a.example:8080",
			"another version": strings.Replace(good.String(), "v=1", "v=2", 1),
			"no token":        strings.Replace(good.String(), "t=ljt_", "t=xyz_", 1),
			"a bad address":   strings.Replace(good.String(), "u=http", "u=ftp", 1),
			"no instance":     strings.Replace(good.String(), "i=", "i=x", 1),
			"too long":        good.String() + "&z=" + strings.Repeat("a", 3000),
		} {
			_, err := instancejoin.ParseLink(raw)
			Expect(errors.Is(err, instancejoin.ErrBadLink)).To(BeTrue(), "%s: %v", name, err)
		}
	})

	It("tells an expired link", func() {
		l := link()
		Expect(l.Expired(time.Now())).To(BeFalse())
		Expect(l.Expired(l.Expires)).To(BeTrue())
	})

	It("tells an address that only this machine reaches", func() {
		Expect(instancejoin.IsLoopbackURL("http://localhost:8080")).To(BeTrue())
		Expect(instancejoin.IsLoopbackURL("http://127.0.0.1:8080")).To(BeTrue())
		Expect(instancejoin.IsLoopbackURL("http://[::1]:8080")).To(BeTrue())
		Expect(instancejoin.IsLoopbackURL("http://192.0.2.10:8080")).To(BeFalse())
	})
})

var _ = Describe("The identity of an instance", func() {
	It("is made once and stays across restarts", func() {
		dir := GinkgoT().TempDir()
		a, err := instancejoin.Identity(dir)
		Expect(err).ToNot(HaveOccurred())
		b, err := instancejoin.Identity(dir)
		Expect(err).ToNot(HaveOccurred())
		Expect(b).To(Equal(a))
		_, err = uuid.Parse(a)
		Expect(err).ToNot(HaveOccurred())
	})

	It("refuses a file that holds no ID and needs a data path", func() {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "instance-id.txt"), []byte("nope"), 0o644)).To(Succeed())
		_, err := instancejoin.Identity(dir)
		Expect(err).To(HaveOccurred())
		_, err = instancejoin.Identity("")
		Expect(err).To(HaveOccurred())
	})
})
