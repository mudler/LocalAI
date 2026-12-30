package pages

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The limits of an author-mode grant protect the author from the viewers: a
// call runs as the author, on the author's allowlist and quota, for anyone who
// may open the page. Each viewer has a rate per minute and a token budget per
// day (UTC) for each grant of each page.

// Errors of Meter.Admit.
var (
	ErrAIRateLimited = errors.New("pages: too many calls of this page; wait a moment")
	ErrAIBudget      = errors.New("pages: the daily budget that the author set for you on this page is spent")
	// ErrAIBusy means the viewer has MaxCallsAtOnce calls of the page running.
	ErrAIBusy = errors.New("pages: too many calls of this page at once; wait for one to end")
)

const (
	// MaxCallReserve is the most tokens one call takes from the day's budget
	// when it starts. A call gets the least of it and what is left of the
	// day, and may use no more.
	MaxCallReserve = 100_000
	// MaxCallsAtOnce bounds the author-mode calls that one viewer has running
	// on one page.
	MaxCallsAtOnce = 2
	// CharsPerToken is the estimate of the tokens of a text whose usage the
	// model did not report (an aborted call): about four characters a token.
	CharsPerToken = 4
)

// EstimateTokens is the estimate of the tokens of chars characters of text.
func EstimateTokens(chars int) int64 {
	if chars <= 0 {
		return 0
	}
	return int64((chars + CharsPerToken - 1) / CharsPerToken)
}

// UsageKey names one viewer's use of one grant of one page.
type UsageKey struct {
	PageID int64
	Kind   string
	ID     string
	Viewer string
}

func (k UsageKey) String() string {
	return strconv.FormatInt(k.PageID, 10) + "\x00" + k.Kind + "\x00" + k.ID + "\x00" + k.Viewer
}

// viewerKey names the calls of one viewer on one page, whatever the grant.
func (k UsageKey) viewerKey() string {
	return strconv.FormatInt(k.PageID, 10) + "\x00" + k.Viewer
}

// UsageStore keeps the tokens each viewer used of each grant, per day. It is
// the auth database in a cluster, so every frontend counts against the same
// budget. It holds counters only, never content.
type UsageStore interface {
	// Used returns the tokens of k on day (YYYY-MM-DD, UTC).
	Used(ctx context.Context, k UsageKey, day string) (int64, error)
	// Add adds tokens to k on day. A negative value gives tokens back.
	Add(ctx context.Context, k UsageKey, day string, tokens int64) error
}

// Meter admits and charges the calls of author-mode grants.
type Meter struct {
	usage   UsageStore
	now     func() time.Time
	mu      sync.Mutex
	rates   map[string]*rateBucket
	running map[string]int // viewerKey -> calls running on this frontend
}

type rateBucket struct {
	rate   int
	tokens float64
	at     time.Time
}

// NewMeter returns a meter that keeps the budgets in usage (nil: in memory).
// The rate limit and the calls at once are per frontend, like the other page
// limits: with several frontends a viewer gets the rate on each. Only the
// daily budget is kept in usage, and so shared.
func NewMeter(usage UsageStore) *Meter {
	if usage == nil {
		usage = NewMemoryUsage()
	}
	return &Meter{usage: usage, now: time.Now, rates: map[string]*rateBucket{}, running: map[string]int{}}
}

// WithNow sets the clock, for tests.
func (m *Meter) WithNow(now func() time.Time) *Meter { m.now = now; return m }

// EffectiveLimits returns lim with the defaults (DefaultRatePerMinute,
// DefaultDailyTokens) in place of a missing or non-positive value: a grant
// without limits is never unlimited.
func EffectiveLimits(lim *GrantLimits) GrantLimits {
	out := GrantLimits{RatePerMinute: DefaultRatePerMinute, DailyTokens: DefaultDailyTokens}
	if lim != nil {
		if lim.RatePerMinute > 0 {
			out.RatePerMinute = lim.RatePerMinute
		}
		if lim.DailyTokens > 0 {
			out.DailyTokens = lim.DailyTokens
		}
	}
	return out
}

func (m *Meter) day() string { return m.now().UTC().Format(time.DateOnly) }

// Call is one admitted call. It holds Reserved tokens of the day's budget
// until Settle.
type Call struct {
	m        *Meter
	key      UsageKey
	day      string
	Reserved int64
	once     sync.Once
}

// Admit checks one call of k against lim: at most MaxCallsAtOnce running for
// the viewer on the page, one call of the rate, and a reservation of the
// least of MaxCallReserve and what is left of the day's budget. The
// reservation is added to the budget before the call runs, so calls that run
// at once never spend more than the budget together. The caller must Settle
// the call.
func (m *Meter) Admit(ctx context.Context, k UsageKey, lim GrantLimits) (*Call, error) {
	if !m.enter(k.viewerKey()) {
		return nil, ErrAIBusy
	}
	c, err := m.admit(ctx, k, lim)
	if err != nil {
		m.leave(k.viewerKey())
		return nil, err
	}
	return c, nil
}

func (m *Meter) admit(ctx context.Context, k UsageKey, lim GrantLimits) (*Call, error) {
	day := m.day()
	if used, err := m.usage.Used(ctx, k, day); err != nil {
		return nil, err
	} else if used >= int64(lim.DailyTokens) {
		return nil, ErrAIBudget
	}
	if !m.takeRate(k.String(), lim.RatePerMinute) {
		return nil, ErrAIRateLimited
	}
	// Reserve first, then look: two frontends that reserve at once both see
	// each other's reservation, so neither goes over the budget.
	want := min(int64(MaxCallReserve), int64(lim.DailyTokens))
	if err := m.usage.Add(ctx, k, day, want); err != nil {
		return nil, err
	}
	total, err := m.usage.Used(ctx, k, day)
	if err != nil {
		_ = m.usage.Add(context.WithoutCancel(ctx), k, day, -want)
		return nil, err
	}
	left := int64(lim.DailyTokens) - (total - want)
	if left <= 0 {
		_ = m.usage.Add(context.WithoutCancel(ctx), k, day, -want)
		return nil, ErrAIBudget
	}
	got := min(want, left)
	if got < want {
		if err := m.usage.Add(ctx, k, day, got-want); err != nil {
			return nil, err
		}
	}
	return &Call{m: m, key: k, day: day, Reserved: got}, nil
}

// Settle charges the tokens the call used, gives back the rest of its
// reservation and ends the call. Only the first Settle counts.
func (c *Call) Settle(ctx context.Context, used int64) error {
	var err error
	c.once.Do(func() {
		defer c.m.leave(c.key.viewerKey())
		if d := max(used, 0) - c.Reserved; d != 0 {
			err = c.m.usage.Add(ctx, c.key, c.day, d)
		}
	})
	return err
}

func (m *Meter) enter(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running[key] >= MaxCallsAtOnce {
		return false
	}
	m.running[key]++
	return true
}

func (m *Meter) leave(key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running[key] <= 1 {
		delete(m.running, key)
		return
	}
	m.running[key]--
}

// takeRate is a token bucket of rate calls per minute, with a burst of rate.
// A bucket whose rate changed (the author changed the limit) starts full.
func (m *Meter) takeRate(key string, rate int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	b, ok := m.rates[key]
	if !ok || b.rate != rate {
		if len(m.rates) >= maxBuckets {
			m.pruneRates(now)
		}
		b = &rateBucket{rate: rate, tokens: float64(rate), at: now}
		m.rates[key] = b
	}
	m.refill(b, now)
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func (m *Meter) refill(b *rateBucket, now time.Time) {
	if gained := now.Sub(b.at).Minutes() * float64(b.rate); gained > 0 {
		b.tokens = min(float64(b.rate), b.tokens+gained)
		b.at = now
	}
}

func (m *Meter) pruneRates(now time.Time) {
	for k, b := range m.rates {
		m.refill(b, now)
		if b.tokens >= float64(b.rate) {
			delete(m.rates, k)
		}
	}
}

// ---------- memory ----------

type memoryUsage struct {
	mu   sync.Mutex
	days map[string]map[string]int64 // day -> key -> tokens
}

// NewMemoryUsage returns a UsageStore in memory, for a server without an auth
// database (where no viewer is signed in, so no author-mode call runs) and for
// tests.
func NewMemoryUsage() UsageStore { return &memoryUsage{days: map[string]map[string]int64{}} }

func (u *memoryUsage) Used(_ context.Context, k UsageKey, day string) (int64, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.days[day][k.String()], nil
}

func (u *memoryUsage) Add(_ context.Context, k UsageKey, day string, tokens int64) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	// Only today matters: earlier days are dropped as a new one starts.
	for d := range u.days {
		if d < day {
			delete(u.days, d)
		}
	}
	if u.days[day] == nil {
		u.days[day] = map[string]int64{}
	}
	u.days[day][k.String()] += tokens
	return nil
}

// ---------- GORM ----------

type usageRow struct {
	ID     int64  `gorm:"primaryKey;autoIncrement"`
	PageID int64  `gorm:"uniqueIndex:idx_page_ai_usage,priority:1;not null"`
	Kind   string `gorm:"uniqueIndex:idx_page_ai_usage,priority:2;size:16;not null"`
	Ref    string `gorm:"uniqueIndex:idx_page_ai_usage,priority:3;size:256;not null"`
	Viewer string `gorm:"uniqueIndex:idx_page_ai_usage,priority:4;size:255;not null"`
	Day    string `gorm:"uniqueIndex:idx_page_ai_usage,priority:5;size:10;not null;index"`
	Tokens int64  `gorm:"not null;default:0"`
}

func (usageRow) TableName() string { return "studio_page_ai_usage" }

type gormUsage struct{ db *gorm.DB }

// usageKeepDays is how long the counters of past days are kept.
const usageKeepDays = 7

// NewGORMUsage returns a UsageStore on db and creates its table.
func NewGORMUsage(db *gorm.DB) (UsageStore, error) {
	if db == nil {
		return nil, errors.New("pages: nil *gorm.DB")
	}
	if err := db.AutoMigrate(&usageRow{}); err != nil {
		return nil, fmt.Errorf("pages: migrate page usage: %w", err)
	}
	return &gormUsage{db: db}, nil
}

func (g *gormUsage) Used(ctx context.Context, k UsageKey, day string) (int64, error) {
	var r usageRow
	err := g.db.WithContext(ctx).Where("page_id = ? AND kind = ? AND ref = ? AND viewer = ? AND day = ?", k.PageID, k.Kind, k.ID, k.Viewer, day).Take(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	return r.Tokens, err
}

func (g *gormUsage) Add(ctx context.Context, k UsageKey, day string, tokens int64) error {
	db := g.db.WithContext(ctx)
	row := usageRow{PageID: k.PageID, Kind: k.Kind, Ref: k.ID, Viewer: k.Viewer, Day: day, Tokens: tokens}
	// One statement, so two frontends that charge at once both count.
	err := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "page_id"}, {Name: "kind"}, {Name: "ref"}, {Name: "viewer"}, {Name: "day"}},
		DoUpdates: clause.Assignments(map[string]any{"tokens": gorm.Expr("studio_page_ai_usage.tokens + ?", tokens)}),
	}).Create(&row).Error
	if err != nil {
		return err
	}
	if t, perr := time.Parse(time.DateOnly, day); perr == nil {
		cut := t.AddDate(0, 0, -usageKeepDays).Format(time.DateOnly)
		_ = db.Where("day < ?", cut).Delete(&usageRow{}).Error
	}
	return nil
}
