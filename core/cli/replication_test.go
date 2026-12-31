// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/mudler/LocalAI/core/services/replication"
	"github.com/mudler/LocalAI/pkg/fsperm"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Replication commands", func() {
	var dir, token string
	var root ReplicaRoot
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		root = ReplicaRoot{Root: filepath.Join(dir, "store")}
		token = filepath.Join(dir, "token")
		Expect((&ReplicaInit{TokenFile: token}).Run()).To(Succeed())
	})
	It("creates private token files once and refuses unauthenticated plaintext listeners", func() {
		Expect(fsperm.Check(token)).To(Succeed())
		first, err := replication.ReadToken(token)
		Expect(err).NotTo(HaveOccurred())
		Expect(first).To(HaveLen(64))
		Expect((&ReplicaInit{TokenFile: token}).Run()).To(HaveOccurred())
		Expect(replication.ReadToken(token)).To(Equal(first))
		for _, tc := range []ReplicaServe{
			{Listen: "bad-address"},
			{Listen: "0.0.0.0:9097"},
			{Listen: ":9097"},
			{Listen: "127.0.0.1:9097", TLSCert: "cert"},
			{Listen: "127.0.0.1:9097", TLSKey: "key"},
		} {
			Expect(tc.Run()).To(HaveOccurred())
		}
		Expect(filepath.Join(dir, "store")).NotTo(BeADirectory())
		Expect(os.WriteFile(token, []byte(strings.Repeat("x", 600)), 0600)).To(Succeed())
		_, err = replication.ReadToken(token)
		Expect(err).To(HaveOccurred())
	})
	It("honours the receiver lock and refuses to infer a missing or duplicated point", func() {
		_, release, err := root.open(1)
		Expect(err).NotTo(HaveOccurred())
		second, releaseSecond, otherErr := root.open(1)
		if releaseSecond != nil {
			releaseSecond()
		}
		release()
		Expect(otherErr).To(HaveOccurred())
		Expect(second).To(BeNil())
		for _, points := range [][]string{{"test="}, {"test", "test"}, {"=invalid"}} {
			cmd := ReplicaRestore{ReplicaRoot: root, Into: filepath.Join(dir, "bad"), Point: points}
			Expect(cmd.Run()).To(HaveOccurred())
			Expect(cmd.Into).NotTo(BeADirectory())
		}
	})
	It("publishes a one-time backup, validates settings and restores a pinned earlier version", func() {
		data, configuration, policy := filepath.Join(dir, "data"), filepath.Join(dir, "config"), filepath.Join(dir, "policy.json")
		Expect(os.Mkdir(data, 0700)).To(Succeed())
		Expect(os.Mkdir(configuration, 0700)).To(Succeed())
		config := filepath.Join(configuration, "runtime_settings.json")
		write := func(name, s string) { GinkgoHelper(); Expect(os.WriteFile(name, []byte(s), 0600)).To(Succeed()) }
		write(config, `{"threads":2}`)
		key, err := replication.ReadToken(token)
		Expect(err).NotTo(HaveOccurred())
		store, release, err := root.open(1)
		Expect(err).NotTo(HaveOccurred())
		release = sync.OnceFunc(release)
		server := httptest.NewServer(store.Handler(key))
		DeferCleanup(func() { server.Close(); release() })
		cmd := ReplicaSnapshot{URL: server.URL, TokenFile: token, DataPath: data, Configuration: configuration, Policies: policy}
		for _, bad := range []string{`{"core.state":{"mode":"full","interval_seconds":60,"retentoin_days":30}}`, `{} {}`, `null`} {
			write(policy, bad)
			Expect(cmd.Run()).To(HaveOccurred())
		}
		write(policy, `{}`)
		Expect(cmd.Run()).To(Succeed())
		current, err := store.Current(context.Background())
		Expect(err).NotTo(HaveOccurred())
		previous := current.Points["core.configuration"]
		Expect(previous).NotTo(BeEmpty())
		write(config, `{"threads":"invalid"}`)
		Expect(cmd.Run()).To(HaveOccurred())
		Expect(store.Current(context.Background())).To(Equal(current))
		write(config, `{"threads":4}`)
		Expect(cmd.Run()).To(Succeed())
		server.Close()
		release()
		Expect((&ReplicaList{ReplicaRoot: root, Current: true}).Run()).To(Succeed())
		Expect((&ReplicaList{ReplicaRoot: root, Dataset: "core.configuration"}).Run()).To(Succeed())
		point := ReplicaPoint{ReplicaRoot: root, Dataset: "core.configuration", ID: previous}
		Expect((&ReplicaPin{ReplicaPoint: point}).Run()).To(Succeed())
		Expect((&ReplicaVerify{ReplicaPoint: point}).Run()).To(Succeed())
		Expect((&ReplicaPrune{ReplicaRoot: root, MinimumDays: 1}).Run()).To(Succeed())
		restore := ReplicaRestore{ReplicaRoot: root, Into: filepath.Join(dir, "restore"), Point: []string{"core.configuration=" + previous}}
		Expect(restore.Run()).To(Succeed())
		Expect(os.ReadFile(filepath.Join(restore.Into, "configuration/runtime_settings.json"))).To(Equal([]byte(`{"threads":2}`)))
		Expect((&ReplicaPin{ReplicaPoint: point, Release: true}).Run()).To(Succeed())
	})
})
