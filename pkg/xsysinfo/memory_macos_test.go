package xsysinfo

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("macOSAvailableMemory", func() {
	const (
		pageSize = uint64(16384)
		total    = uint64(16) << 30 // 1048576 pages
	)
	bytes := func(pages uint64) uint64 { return pages * pageSize }

	It("counts the file cache, less a reserve of one eighth of the RAM", func() {
		// Counters of a 16 GiB Apple Silicon host after a large file read:
		// almost no free page, but most of the RAM is file cache.
		pages := macOSPageCounts{Free: 3932, FileBacked: 674365}

		Expect(macOSAvailableMemory(total, pageSize, pages)).To(Equal(bytes(3932 + 674365 - 131072)))
	})

	It("counts none of a file cache that is smaller than the reserve", func() {
		pages := macOSPageCounts{Free: 497000, Purgeable: 100, FileBacked: 100000}

		Expect(macOSAvailableMemory(total, pageSize, pages)).To(Equal(bytes(497000 + 100)))
	})

	It("counts purgeable pages", func() {
		pages := macOSPageCounts{Free: 1000, Purgeable: 2920}

		Expect(macOSAvailableMemory(total, pageSize, pages)).To(Equal(bytes(3920)))
	})

	It("never reports more than the total", func() {
		pages := macOSPageCounts{Free: 1048576, Purgeable: 1048576}

		Expect(macOSAvailableMemory(total, pageSize, pages)).To(Equal(total))
	})
})

var _ = Describe("sysctlCounter", func() {
	// The width of a page counter differs from one sysctl to the next.
	It("reads a 32-bit counter", func() {
		v, ok := sysctlCounter([]byte{0x01, 0x02, 0x00, 0x00})

		Expect(ok).To(BeTrue())
		Expect(v).To(Equal(uint64(0x0201)))
	})

	It("reads a 64-bit counter", func() {
		v, ok := sysctlCounter([]byte{0x01, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00})

		Expect(ok).To(BeTrue())
		Expect(v).To(Equal(uint64(1)<<32 + 1))
	})

	It("rejects any other width", func() {
		_, ok := sysctlCounter([]byte{0x01, 0x02})

		Expect(ok).To(BeFalse())
	})
})
