// SPDX-License-Identifier: MIT

package contract

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Add-on replication declarations", func() {
	dataset := func() ReplicaDataset {
		return ReplicaDataset{ID: "books", Path: "books", Each: true, Attachments: &ReplicaAttachments{
			Database: "store.sqlite", Directory: "files", Table: "attachments", Filename: "stored", SHA256: "sha256",
		}}
	}
	It("requires a host that understands the declaration", func() {
		m, err := ParseManifest(fixture())
		Expect(err).NotTo(HaveOccurred())
		m.Data = &DataSettings{Replication: []ReplicaDataset{dataset()}}
		m.FeatureLevel = ReplicationFeatureLevel
		Expect(ValidateManifest(m, compatible())).To(Succeed())
		host := compatible()
		host.FeatureLevel = ReplicationFeatureLevel - 1
		Expect(ValidateManifest(m, host)).To(HaveOccurred())
		m.FeatureLevel = host.FeatureLevel
		Expect(ValidateManifest(m, compatible())).To(HaveOccurred())
	})
	It("rejects overlapping subtrees, cache folders, unsafe identifiers and untrusted paths", func() {
		for _, bad := range []ReplicaDataset{
			{ID: "books", Path: "other"}, {ID: "other", Path: "books/child"}, {ID: "other", Path: "tmp"},
			{ID: "other", Path: "cache/images"}, {ID: "other", Path: "../escape"}, {ID: "not clean", Path: "root"},
		} {
			s := &DataSettings{Cache: []string{"cache"}, Replication: []ReplicaDataset{dataset(), bad}}
			Expect(s.validate()).To(HaveOccurred())
		}
		for _, bad := range []string{"sqlite_master", "x;DELETE", "name]", "main.files", "a b"} {
			g := dataset()
			g.Attachments.Table = bad
			Expect((&DataSettings{Replication: []ReplicaDataset{g}}).validate()).To(HaveOccurred())
		}
		g := dataset()
		g.Attachments.Database = "files/db"
		Expect((&DataSettings{Replication: []ReplicaDataset{g}}).validate()).To(HaveOccurred())
	})
})
