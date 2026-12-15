// SPDX-License-Identifier: MIT
// Run the actual add-on stores separately from the host SQLite driver.
package main

import (
	"os"
	"path/filepath"
	"time"

	calendar "github.com/mudler/LocalAI/addons/calendar/testdata/portable"
	contacts "github.com/mudler/LocalAI/addons/contacts/testdata/portable"
	homeassistant "github.com/mudler/LocalAI/addons/home-assistant/testdata/portable"
	"github.com/mudler/LocalAI/addons/internal/journal"
	kubernetes "github.com/mudler/LocalAI/addons/kubernetes/testdata/portable"
	pikvm "github.com/mudler/LocalAI/addons/pikvm/testdata/portable"
	studio "github.com/mudler/LocalAI/addons/studio/testdata/portable"
	web "github.com/mudler/LocalAI/addons/web/testdata/portable"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/gomega"
)

func main() {
	RegisterFailHandler(func(message string, _ ...int) { panic(message) })
	write, root := os.Args[1] == "write", os.Args[2]
	for _, id := range []string{"github", "mail", "gmail", "gdrive", "jellyfin", "home-assistant", "kubernetes", "pikvm", "ssh"} {
		dir := filepath.Join(root, id)
		if write {
			Expect(os.MkdirAll(dir, 0700)).To(Succeed())
		}
		j := journal.Open(dir)
		at := time.Unix(123456, 0).UTC()
		if write {
			Expect(j.Begin(id, at)).To(Succeed())
			continue
		}
		got, ok := j.Started(id)
		Expect(ok).To(BeTrue(), id)
		Expect(got).To(Equal(at))
	}
	// Jobs have their own journal payload in addition to receipts.
	type job struct {
		JobID    string `json:"jobId"`
		Name     string `json:"name"`
		Revision uint64 `json:"revision"`
	}
	for _, id := range []string{"fine-tuning", "quantization"} {
		dir := filepath.Join(root, id)
		j := journal.OpenJobs[job](dir, journal.WithMaxReceipts(1024))
		want := job{JobID: "job-1", Name: id, Revision: 1}
		if write {
			Expect(os.MkdirAll(dir, 0700)).To(Succeed())
			receipt := contract.Receipt{OperationID: "start", State: contract.ReceiptCommitted, Revision: contract.Revision{Schema: 1, Data: 1}}
			Expect(j.CommitJob(receipt, "resource", &want)).To(Succeed())
			continue
		}
		got, ok := j.Job("resource")
		Expect(ok).To(BeTrue(), id)
		Expect(got).To(Equal(want))
	}
	calendar.Check(write, filepath.Join(root, "calendar"))
	contacts.Check(write, filepath.Join(root, "contacts"))
	studio.Check(write, filepath.Join(root, "studio"))
	web.Check(write, filepath.Join(root, "web"))
	pikvm.Check(write, filepath.Join(root, "pikvm"))
	kubernetes.Check(write, filepath.Join(root, "kubernetes"))
	homeassistant.Check(write, filepath.Join(root, "home-assistant"))
}
