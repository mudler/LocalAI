// SPDX-License-Identifier: MIT

package sqlitedb

import (
	"database/sql"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
)

type adapterRecord struct {
	ID        int64
	Name      string `gorm:"size:64;not null"`
	WrittenAt time.Time
}

var _ = Describe("SQLite adapter", func() {
	var db *gorm.DB
	var raw *sql.DB
	written := time.Date(2025, 4, 3, 13, 22, 6, 123456789, time.FixedZone("test", 5*3600))

	BeforeEach(func() {
		var err error
		db, err = Open(filepath.Join(GinkgoT().TempDir(), "test.db")+"?_busy_timeout=200", &gorm.Config{})
		Expect(err).NotTo(HaveOccurred())
		raw, err = db.DB()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(raw.Close)
		Expect(db.AutoMigrate(&adapterRecord{})).To(Succeed())
		Expect(db.Create(&adapterRecord{ID: 1, Name: "saved", WrittenAt: written}).Error).To(Succeed())
	})

	It("reserves the write lock at BEGIN while allowing WAL snapshot reads", func(ctx SpecContext) {
		writer, err := raw.BeginTx(ctx, nil)
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = writer.Rollback() }()

		other, err := raw.BeginTx(ctx, nil)
		if err == nil {
			_ = other.Rollback()
		}
		Expect(isBusy(err)).To(BeTrue(), "second writer at BEGIN got %v", err)
		_, err = writer.ExecContext(ctx, "UPDATE adapter_records SET name = 'pending'")
		Expect(err).NotTo(HaveOccurred())

		reader, err := raw.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = reader.Rollback() }()
		var name string
		Expect(reader.QueryRowContext(ctx, "SELECT name FROM adapter_records").Scan(&name)).To(Succeed())
		Expect(name).To(Equal("saved"))
	})

	It("preserves existing triggers and timestamps when migrating a populated table again", func() {
		Expect(db.Exec(`CREATE TRIGGER protect_record BEFORE DELETE ON adapter_records
			BEGIN SELECT RAISE(ABORT, 'protected'); END`).Error).To(Succeed())
		Expect(db.AutoMigrate(&adapterRecord{})).To(Succeed())
		var count int
		Expect(raw.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='trigger' AND name='protect_record'").Scan(&count)).To(Succeed())
		Expect(count).To(Equal(1))
		var got adapterRecord
		Expect(db.First(&got, 1).Error).To(Succeed())
		Expect(got.WrittenAt).To(BeTemporally("==", written))
	})
})
