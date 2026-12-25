package reclaim_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/reclaim"
)

var _ = Describe("parsing", func() {
	DescribeTable("ParseSize",
		func(in string, want int64, ok bool) {
			got, err := reclaim.ParseSize(in)
			if !ok {
				Expect(err).To(HaveOccurred())
				return
			}
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(Equal(want))
		},
		Entry("empty is no cap", "", int64(0), true),
		Entry("decimal", "200GB", 200*gb, true),
		Entry("binary", "1GiB", int64(1<<30), true),
		Entry("lower case", "1.5tb", 1500*gb, true),
		Entry("bytes", "4096", int64(4096), true),
		Entry("percent is not an amount", "10%", int64(0), false),
		Entry("words", "lots", int64(0), false),
		Entry("negative", "-5GB", int64(0), false),
	)

	DescribeTable("ParseMinFree",
		func(in string, want reclaim.MinFree, ok bool) {
			got, err := reclaim.ParseMinFree(in)
			if !ok {
				Expect(err).To(HaveOccurred())
				return
			}
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(Equal(want))
		},
		Entry("empty", "", reclaim.MinFree{}, true),
		Entry("zero", "0", reclaim.MinFree{}, true),
		Entry("zero percent", "0%", reclaim.MinFree{}, true),
		Entry("percent", "10%", reclaim.MinFree{Percent: 10}, true),
		Entry("fractional percent", "7.5%", reclaim.MinFree{Percent: 7.5}, true),
		Entry("bytes", "50GB", reclaim.MinFree{Bytes: 50 * gb}, true),
		Entry("auto", "auto", reclaim.MinFree{Auto: true}, true),
		Entry("auto in capitals", " AUTO ", reclaim.MinFree{Auto: true}, true),
		Entry("over 100 percent", "101%", reclaim.MinFree{}, false),
		Entry("negative percent", "-1%", reclaim.MinFree{}, false),
		Entry("words", "plenty", reclaim.MinFree{}, false),
	)

	DescribeTable("ParseTTL",
		func(in string, want time.Duration, ok bool) {
			got, err := reclaim.ParseTTL(in)
			if !ok {
				Expect(err).To(HaveOccurred())
				return
			}
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(Equal(want))
		},
		Entry("empty", "", time.Duration(0), true),
		Entry("zero", "0", time.Duration(0), true),
		Entry("days", "7d", 7*24*time.Hour, true),
		Entry("fractional days", "0.5d", 12*time.Hour, true),
		Entry("hours", "6h", 6*time.Hour, true),
		Entry("go duration", "1h30m", 90*time.Minute, true),
		Entry("negative", "-1h", time.Duration(0), false),
		Entry("negative days", "-1d", time.Duration(0), false),
		Entry("huge days", "9999999999d", time.Duration(0), false),
		Entry("words", "soon", time.Duration(0), false),
	)

	It("accepts only the lru policy", func() {
		p, err := reclaim.ParsePolicy(" LRU ")
		Expect(err).NotTo(HaveOccurred())
		Expect(p).To(Equal(reclaim.PolicyLRU))
		p, err = reclaim.ParsePolicy("")
		Expect(err).NotTo(HaveOccurred())
		Expect(p).To(Equal(reclaim.PolicyLRU))
		_, err = reclaim.ParsePolicy("fifo")
		Expect(err).To(MatchError(ContainSubstring("only \"lru\"")))
	})

	It("parses category names", func() {
		c, err := reclaim.ParseCategory("Models")
		Expect(err).NotTo(HaveOccurred())
		Expect(c).To(Equal(reclaim.CategoryModels))
		_, err = reclaim.ParseCategory("cache")
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("Settings", func() {
	It("has defaults per category", func() {
		m := reclaim.Settings{Enabled: true}.Effective(reclaim.CategoryModels)
		Expect(m).To(Equal(reclaim.Settings{Enabled: true, MinFree: "auto", Policy: "lru"}))
		o := reclaim.Settings{Enabled: true}.Effective(reclaim.CategoryOutputs)
		Expect(o).To(Equal(reclaim.Settings{Enabled: true, TTL: "7d", Policy: "lru"}))
		s := reclaim.Settings{Enabled: true}.Effective(reclaim.CategoryStaging)
		Expect(s).To(Equal(reclaim.Settings{Enabled: true, TTL: "6h", Policy: "lru"}))
	})

	It("makes the auto floor the low watermark of the disk prompt cache", func() {
		auto := reclaim.MinFree{Auto: true}
		Expect(auto.IsSet()).To(BeTrue())
		// 15% of the disk, between 10 GiB and 50 GiB.
		Expect(auto.Required(40 * gb)).To(Equal(int64(10) << 30))
		Expect(auto.Required(200 << 30)).To(Equal(int64(30) << 30))
		Expect(auto.Required(4 << 40)).To(Equal(int64(50) << 30))
	})

	It("resolves defaults to limits", func() {
		p, l, err := reclaim.Settings{Enabled: true, MaxSize: "200GB"}.Resolve(reclaim.CategoryModels)
		Expect(err).NotTo(HaveOccurred())
		Expect(p).To(Equal(reclaim.PolicyLRU))
		Expect(l).To(Equal(reclaim.Limits{MaxSize: 200 * gb, MinFree: reclaim.MinFree{Auto: true}}))

		_, l, err = reclaim.Settings{Enabled: true}.Resolve(reclaim.CategoryOutputs)
		Expect(err).NotTo(HaveOccurred())
		Expect(l).To(Equal(reclaim.Limits{TTL: 7 * 24 * time.Hour}))
	})

	It("lets zero switch a default off", func() {
		_, l, err := reclaim.Settings{MinFree: "0", MaxSize: "1GB"}.Resolve(reclaim.CategoryModels)
		Expect(err).NotTo(HaveOccurred())
		Expect(l).To(Equal(reclaim.Limits{MaxSize: gb}))
		_, l, err = reclaim.Settings{TTL: "0"}.Resolve(reclaim.CategoryOutputs)
		Expect(err).NotTo(HaveOccurred())
		Expect(l.IsSet()).To(BeFalse())
	})

	It("names the category and the field of a bad value", func() {
		for field, s := range map[string]reclaim.Settings{
			"models max_size": {MaxSize: "a lot"},
			"models min_free": {MinFree: "150%"},
			"models ttl":      {TTL: "never"},
			"models policy":   {Policy: "fifo"},
		} {
			err := s.Validate(reclaim.CategoryModels)
			Expect(err).To(MatchError(ContainSubstring(field)))
			_, _, err = s.Resolve(reclaim.CategoryModels)
			Expect(err).To(HaveOccurred())
		}
	})

	It("holds every time to live to a floor of one hour", func() {
		for _, ttl := range []string{"1ns", "59m", "30s", "1ms", "0.0000000001d"} {
			err := reclaim.Settings{TTL: ttl}.Validate(reclaim.CategoryOutputs)
			Expect(err).To(MatchError(And(ContainSubstring("outputs ttl"), ContainSubstring("at least 1h0m0s"))), ttl)
			_, _, err = reclaim.Settings{TTL: ttl}.Resolve(reclaim.CategoryOutputs)
			Expect(err).To(HaveOccurred(), ttl)
		}
		for _, ttl := range []string{"1h", "90m", "7d", "0", ""} {
			Expect(reclaim.Settings{TTL: ttl}.Validate(reclaim.CategoryOutputs)).To(Succeed(), ttl)
		}
	})

	It("checks the interval", func() {
		Expect(reclaim.ValidateInterval(10 * time.Second)).To(Succeed())
		Expect(reclaim.ValidateInterval(time.Second)).To(MatchError(ContainSubstring("at least")))
	})
})
