//go:build auth

package auth_test

import (
	"time"

	"github.com/mudler/LocalAI/core/http/auth"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
)

// What a quota rule counts after the router, alias and failover resolution.
var _ = Describe("Quota usage accounting", func() {
	var (
		db   *gorm.DB
		user *auth.User
		now  time.Time
	)

	BeforeEach(func() {
		db = testDB()
		user = createTestUser(db, "quota-usage@example.com", auth.RoleUser, auth.ProviderGitHub)
		now = time.Now()
	})

	record := func(userID, model, requested, served string, tokens int64, at time.Time) *auth.UsageRecord {
		r := &auth.UsageRecord{
			UserID:         userID,
			UserName:       "Test User",
			Model:          model,
			RequestedModel: requested,
			ServedModel:    served,
			TotalTokens:    tokens,
			CreatedAt:      at,
		}
		Expect(auth.RecordUsage(db, r)).To(Succeed())
		return r
	}

	setRule := func(userID, model string, maxRequests, maxTokens *int64) {
		_, err := auth.CreateOrUpdateQuotaRule(db, userID, model, maxRequests, maxTokens, 3600)
		Expect(err).ToNot(HaveOccurred())
	}

	statusFor := func(userID, model string) auth.QuotaStatus {
		GinkgoHelper()
		statuses, err := auth.GetQuotaStatuses(db, userID)
		Expect(err).ToNot(HaveOccurred())
		for _, status := range statuses {
			if status.Model == model {
				return status
			}
		}
		Fail("no quota status for model " + model)
		return auth.QuotaStatus{}
	}

	int64Ptr := func(v int64) *int64 { return &v }

	It("counts a routed request for the router model and enforces its request limit", func() {
		record(user.ID, "big-model", "smart-router", "big-model", 10, now)
		setRule(user.ID, "smart-router", int64Ptr(1), nil)

		status := statusFor(user.ID, "smart-router")
		Expect(status.CurrentRequests).To(Equal(int64(1)))
		Expect(status.CurrentTokens).To(Equal(int64(10)))

		exceeded, _, msg := auth.QuotaExceeded(db, user.ID, "smart-router")
		Expect(exceeded).To(BeTrue())
		Expect(msg).To(ContainSubstring("smart-router"))
	})

	It("counts routed tokens for the router model and reports both status fields", func() {
		record(user.ID, "big-model", "smart-router", "big-model", 120, now)
		setRule(user.ID, "smart-router", nil, int64Ptr(100))

		status := statusFor(user.ID, "smart-router")
		Expect(status.CurrentRequests).To(Equal(int64(1)))
		Expect(status.CurrentTokens).To(Equal(int64(120)))
		Expect(status.MaxTotalTokens).ToNot(BeNil())
		Expect(*status.MaxTotalTokens).To(Equal(int64(100)))

		exceeded, _, msg := auth.QuotaExceeded(db, user.ID, "smart-router")
		Expect(exceeded).To(BeTrue())
		Expect(msg).To(ContainSubstring("Token quota exceeded"))
	})

	It("counts a routed request for the candidate model once", func() {
		record(user.ID, "big-model", "smart-router", "big-model", 10, now)
		setRule(user.ID, "big-model", int64Ptr(1), nil)

		status := statusFor(user.ID, "big-model")
		Expect(status.CurrentRequests).To(Equal(int64(1)))
		exceeded, _, _ := auth.QuotaExceeded(db, user.ID, "big-model")
		Expect(exceeded).To(BeTrue())
	})

	It("does not count a direct request twice when model and requested_model match", func() {
		record(user.ID, "big-model", "big-model", "big-model", 10, now)
		setRule(user.ID, "big-model", int64Ptr(1), nil)

		status := statusFor(user.ID, "big-model")
		Expect(status.CurrentRequests).To(Equal(int64(1)))
		exceeded, _, _ := auth.QuotaExceeded(db, user.ID, "big-model")
		Expect(exceeded).To(BeTrue())
	})

	It("counts a routed request once against the global rule", func() {
		record(user.ID, "big-model", "smart-router", "big-model", 10, now)
		setRule(user.ID, "", int64Ptr(1), nil)

		status := statusFor(user.ID, "")
		Expect(status.CurrentRequests).To(Equal(int64(1)))
		exceeded, _, _ := auth.QuotaExceeded(db, user.ID, "smart-router")
		Expect(exceeded).To(BeTrue())
	})

	It("matches historical records with an empty or NULL requested_model", func() {
		record(user.ID, "smart-router", "", "smart-router", 10, now)
		nullRecord := record(user.ID, "smart-router", "", "smart-router", 10, now)
		Expect(db.Model(&auth.UsageRecord{}).Where("id = ?", nullRecord.ID).
			Update("requested_model", nil).Error).To(Succeed())

		// Another user's usage and usage outside the one-hour window must not count.
		other := createTestUser(db, "quota-other@example.com", auth.RoleUser, auth.ProviderGitHub)
		record(other.ID, "smart-router", "smart-router", "smart-router", 99, now)
		record(user.ID, "smart-router", "smart-router", "smart-router", 99, now.Add(-2*time.Hour))

		setRule(user.ID, "smart-router", int64Ptr(2), nil)
		status := statusFor(user.ID, "smart-router")
		Expect(status.CurrentRequests).To(Equal(int64(2)))
		Expect(status.CurrentTokens).To(Equal(int64(20)))
		exceeded, _, _ := auth.QuotaExceeded(db, user.ID, "smart-router")
		Expect(exceeded).To(BeTrue())
	})

	It("attributes aliases and failover chains to the requested name, not the target", func() {
		for _, tc := range []struct {
			name  string
			email string
		}{
			{name: "alias", email: "quota-alias@example.com"},
			{name: "chain", email: "quota-chain@example.com"},
		} {
			By("checking " + tc.name)
			owner := createTestUser(db, tc.email, auth.RoleUser, auth.ProviderGitHub)
			record(owner.ID, tc.name, tc.name, "target-model", 10, now)

			setRule(owner.ID, tc.name, int64Ptr(1), nil)
			Expect(statusFor(owner.ID, tc.name).CurrentRequests).To(Equal(int64(1)))
			exceeded, _, _ := auth.QuotaExceeded(db, owner.ID, tc.name)
			Expect(exceeded).To(BeTrue())

			setRule(owner.ID, "target-model", int64Ptr(1), nil)
			Expect(statusFor(owner.ID, "target-model").CurrentRequests).To(BeZero())
			exceeded, _, _ = auth.QuotaExceeded(db, owner.ID, "target-model")
			Expect(exceeded).To(BeFalse())
		}
	})
})
