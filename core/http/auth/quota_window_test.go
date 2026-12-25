//go:build auth

package auth_test

import (
	"math"
	"time"

	"github.com/mudler/LocalAI/core/http/auth"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
)

var _ = Describe("Quota window validation", func() {
	maxSeconds := int64(time.Duration(math.MaxInt64) / time.Second)

	Describe("ParseWindowDuration", func() {
		DescribeTable("accepts the existing aliases and whole-second fractions",
			func(input string, want int64) {
				got, err := auth.ParseWindowDuration(input)
				Expect(err).NotTo(HaveOccurred(), input)
				Expect(got).To(Equal(want), input)
			},
			Entry("1m alias", "1m", int64(60)),
			Entry("5m alias", "5m", int64(300)),
			Entry("1h alias", "1h", int64(3600)),
			Entry("6h alias", "6h", int64(21600)),
			Entry("1d alias", "1d", int64(86400)),
			Entry("7d alias", "7d", int64(604800)),
			Entry("30d alias", "30d", int64(2592000)),
			Entry("one second", "1s", int64(1)),
			Entry("whole second milliseconds", "1000ms", int64(1)),
			Entry("custom minutes", "90m", int64(5400)),
			Entry("fractional seconds round down", "1.5s", int64(1)),
			Entry("maximum representable duration", time.Duration(math.MaxInt64).String(), maxSeconds),
		)

		It("rejects zero, negative and sub-second windows", func() {
			for _, input := range []string{"0s", "-1h", "500ms", "-500ms"} {
				_, err := auth.ParseWindowDuration(input)
				Expect(err).To(HaveOccurred(), input)
				Expect(err.Error()).To(ContainSubstring("invalid window duration"), input)
			}
		})

		It("rejects durations beyond time.Duration", func() {
			for _, input := range []string{"2562047h47m16.854775808s", "3000000h"} {
				_, err := auth.ParseWindowDuration(input)
				Expect(err).To(HaveOccurred(), input)
				Expect(err.Error()).To(ContainSubstring("invalid window duration"), input)
			}
		})
	})

	Describe("CreateOrUpdateQuotaRule", func() {
		var (
			db   *gorm.DB
			user *auth.User
		)

		BeforeEach(func() {
			db = testDB()
			user = createTestUser(db, "quota-window@example.com", auth.RoleUser, auth.ProviderGitHub)
		})

		It("rejects zero, negative and out-of-range windows before writing", func() {
			for _, window := range []int64{0, -1, maxSeconds + 1} {
				_, err := auth.CreateOrUpdateQuotaRule(db, user.ID, "big-model", nil, nil, window)
				Expect(err).To(HaveOccurred(), "%d", window)
				Expect(err.Error()).To(ContainSubstring("quota window"), "%d", window)
			}
			var count int64
			Expect(db.Model(&auth.QuotaRule{}).Where("user_id = ?", user.ID).Count(&count).Error).To(Succeed())
			Expect(count).To(BeZero())
		})

		It("accepts the boundaries one second and the maximum representable window", func() {
			for _, window := range []int64{1, maxSeconds} {
				rule, err := auth.CreateOrUpdateQuotaRule(db, user.ID, "model-"+time.Duration(window).String(), nil, nil, window)
				Expect(err).NotTo(HaveOccurred(), "%d", window)
				Expect(rule.WindowSeconds).To(Equal(window))
			}
		})
	})
})
