package fields

import (
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Op is the operator of a condition.
type Op string

// Operators, grouped by the type they apply to. Exists and NotExists apply
// to every type.
const (
	Exists    Op = "exists"
	NotExists Op = "not_exists"

	Is         Op = "is" // text
	IsNot      Op = "is_not"
	Contains   Op = "contains"
	StartsWith Op = "starts_with"
	Matches    Op = "matches" // an RE2 pattern

	Eq Op = "eq" // number
	Ne Op = "ne"
	Gt Op = "gt"
	Ge Op = "ge"
	Lt Op = "lt"
	Le Op = "le"

	IsYes Op = "is_yes" // yes/no
	IsNo  Op = "is_no"

	Before     Op = "before" // time
	After      Op = "after"
	WithinLast Op = "within_last" // Value is a span: a Go duration or a number of days ("3d")
	WithinNext Op = "within_next"

	Empty Op = "empty" // list
	Count Op = "count" // the number of items, compared with Condition.Cmp
)

// MaxPattern is the longest RE2 pattern a condition accepts, in bytes.
const MaxPattern = 512

// Condition is one test of "Only when…" or of a path of a Paths step.
//
// A missing path or a null value makes every operator false except
// NotExists. IsNot is true only for a value that is there and differs.
type Condition struct {
	Path string `json:"path"`
	// Type is the declared type of the field. Empty: the type comes from the
	// JSON value (a path that no declaration names).
	Type Type `json:"type,omitempty"`
	// Items is the type of the items of a list; empty: from each item.
	Items Type   `json:"items,omitempty"`
	Op    Op     `json:"op"`
	Value string `json:"value,omitempty"`
	// IgnoreCase applies to the text operators.
	IgnoreCase bool `json:"ignore_case,omitempty"`
	// Every makes an item operator on a list hold only when every item
	// matches (and the list is not empty). The default is any item.
	Every bool `json:"every,omitempty"`
	// Cmp is the number operator that Count uses.
	Cmp Op `json:"cmp,omitempty"`
}

var (
	textOps   = []Op{Is, IsNot, Contains, StartsWith, Matches}
	numberOps = []Op{Eq, Ne, Gt, Ge, Lt, Le}
	yesNoOps  = []Op{IsYes, IsNo}
	timeOps   = []Op{Before, After, WithinLast, WithinNext}
	listOps   = []Op{Empty, Count}
)

func opIn(op Op, set []Op) bool {
	for _, o := range set {
		if o == op {
			return true
		}
	}
	return false
}

// scalarOps are the operators that test one value of type t; "" means any
// scalar type.
func scalarOps(t Type) []Op {
	switch t {
	case Text:
		return textOps
	case Number:
		return numberOps
	case YesNo:
		return yesNoOps
	case Time:
		return timeOps
	case "":
		return append(append(append(append([]Op{}, textOps...), numberOps...), yesNoOps...), timeOps...)
	}
	return nil
}

// Compiled is a checked condition, ready to test values.
type Compiled struct {
	c    Condition
	re   *regexp.Regexp
	num  *big.Rat
	at   time.Time
	span time.Duration
	want string
}

// Compile checks a condition: the operator fits the type, a pattern is valid
// RE2 of at most MaxPattern bytes, and a number, time or span parses. It is
// meant to run when an automation is saved.
func Compile(c Condition) (*Compiled, error) {
	if c.Path == "" {
		return nil, errors.New("a condition needs a path")
	}
	if c.Type != "" && !c.Type.Valid() {
		return nil, fmt.Errorf("unknown type %q", c.Type)
	}
	if c.Items != "" && (!c.Items.Valid() || c.Items == List) {
		return nil, fmt.Errorf("unknown item type %q", c.Items)
	}
	if !allowed(c) {
		return nil, fmt.Errorf("operator %q does not apply to %s", c.Op, typeName(c.Type))
	}
	k := &Compiled{c: c, want: c.Value}
	if c.IgnoreCase {
		k.want = strings.ToLower(c.Value)
	}
	op := c.Op
	if op == Count {
		if !opIn(c.Cmp, numberOps) {
			return nil, fmt.Errorf("count needs a number operator, not %q", c.Cmp)
		}
		op = c.Cmp
	}
	switch {
	case op == Matches:
		if len(c.Value) > MaxPattern {
			return nil, fmt.Errorf("the pattern is longer than %d bytes", MaxPattern)
		}
		expr := c.Value
		if c.IgnoreCase {
			expr = "(?i)" + expr
		}
		re, err := regexp.Compile(expr)
		if err != nil {
			return nil, fmt.Errorf("the pattern is not valid: %w", err)
		}
		k.re = re
	case opIn(op, numberOps):
		n, ok := parseNumber(c.Value)
		if !ok {
			return nil, fmt.Errorf("%q is not a number", c.Value)
		}
		k.num = n
	case op == Before || op == After:
		t, ok := parseTime(c.Value)
		if !ok {
			return nil, fmt.Errorf("%q is not a time (RFC 3339 or a date)", c.Value)
		}
		k.at = t
	case op == WithinLast || op == WithinNext:
		d, ok := parseSpan(c.Value)
		if !ok {
			return nil, fmt.Errorf("%q is not a span such as 2h or 3d", c.Value)
		}
		k.span = d
	}
	return k, nil
}

func typeName(t Type) string {
	if t == "" {
		return "a value"
	}
	return string(t)
}

func allowed(c Condition) bool {
	if c.Op == Exists || c.Op == NotExists {
		return true
	}
	switch c.Type {
	case Record:
		return false
	case List:
		return opIn(c.Op, listOps) || opIn(c.Op, scalarOps(c.Items))
	case "":
		return opIn(c.Op, listOps) || opIn(c.Op, scalarOps(""))
	}
	return opIn(c.Op, scalarOps(c.Type))
}

// Holds tests the condition on the value at its path in doc. now is the time
// that WithinLast and WithinNext count from.
func (k *Compiled) Holds(doc any, now time.Time) bool {
	v, kind, partial, found := lookup(doc, k.c.Path)
	if !found || v == nil {
		return k.c.Op == NotExists
	}
	switch k.c.Op {
	case Exists:
		return true
	case NotExists:
		return false
	}
	t := k.c.Type
	if t == "" {
		t = kind
	}
	if t == List {
		list, ok := v.([]any)
		if !ok {
			return false
		}
		switch k.c.Op {
		case Empty:
			return len(list) == 0
		case Count:
			return compare(big.NewRat(int64(len(list)), 1), k.c.Cmp, k.num)
		}
		if len(list) == 0 {
			return false
		}
		if k.c.Every && partial {
			// An item without the field is not an item that matches: the
			// condition fails closed.
			return false
		}
		for _, item := range list {
			hit := k.scalar(item, now)
			if hit && !k.c.Every {
				return true
			}
			if !hit && k.c.Every {
				return false
			}
		}
		return k.c.Every
	}
	if t == Record || k.c.Op == Empty || k.c.Op == Count {
		return false
	}
	return k.scalar(v, now)
}

// scalar tests one value that is not a list. The operator says how to read
// it: a text that parses as a number compares as one, and "true" or "false"
// count as yes/no.
func (k *Compiled) scalar(v any, now time.Time) bool {
	if v == nil {
		return false
	}
	op := k.c.Op
	switch {
	case opIn(op, textOps):
		s, ok := ScalarText(v)
		if !ok {
			return false
		}
		if op == Matches {
			return k.re.MatchString(s) // (?i) in the pattern handles the case
		}
		if k.c.IgnoreCase {
			s = strings.ToLower(s)
		}
		switch op {
		case Is:
			return s == k.want
		case IsNot:
			return s != k.want
		case Contains:
			return strings.Contains(s, k.want)
		case StartsWith:
			return strings.HasPrefix(s, k.want)
		}
	case opIn(op, numberOps):
		n, ok := numberOf(v)
		return ok && compare(n, op, k.num)
	case opIn(op, yesNoOps):
		b, ok := yesNoOf(v)
		return ok && b == (op == IsYes)
	case opIn(op, timeOps):
		at, ok := timeOf(v)
		if !ok {
			return false
		}
		switch op {
		case Before:
			return at.Before(k.at)
		case After:
			return at.After(k.at)
		case WithinLast:
			return !at.After(now) && !at.Before(now.Add(-k.span))
		case WithinNext:
			return !at.Before(now) && !at.After(now.Add(k.span))
		}
	}
	return false
}

func compare(a *big.Rat, op Op, b *big.Rat) bool {
	c := a.Cmp(b)
	switch op {
	case Eq:
		return c == 0
	case Ne:
		return c != 0
	case Gt:
		return c > 0
	case Ge:
		return c >= 0
	case Lt:
		return c < 0
	case Le:
		return c <= 0
	}
	return false
}

// parseNumber reads a decimal number with big.Rat, so a large id compares
// exactly. A fraction such as "1/2" or a hex number, which big.Rat would
// take, is refused.
//
// The text often comes from outside (a mail, a webhook), and big.Rat expands
// an exponent in full: "1e999999" costs tens of milliseconds, and a list
// holds thousands of them. A text longer than MaxNumberText, or with an
// exponent past MaxNumberExp, is no number.
func parseNumber(s string) (*big.Rat, bool) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > MaxNumberText || strings.Trim(s, "0123456789+-.eE") != "" {
		return nil, false // a fraction, a base prefix or a binary exponent too
	}
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		exp, err := strconv.Atoi(strings.TrimPrefix(s[i+1:], "+"))
		if err != nil || exp > MaxNumberExp || exp < -MaxNumberExp {
			return nil, false
		}
	}
	r, ok := new(big.Rat).SetString(s)
	return r, ok
}

// MaxNumberText and MaxNumberExp bound the numbers a condition reads.
const (
	MaxNumberText = 400
	MaxNumberExp  = 400
)

func numberOf(v any) (*big.Rat, bool) {
	if _, isBool := v.(bool); isBool {
		return nil, false
	}
	s, ok := ScalarText(v)
	if !ok {
		return nil, false
	}
	return parseNumber(s)
}

func yesNoOf(v any) (bool, bool) {
	switch x := v.(type) {
	case bool:
		return x, true
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "true":
			return true, true
		case "false":
			return false, true
		}
	}
	return false, false
}

// parseTime reads RFC 3339, or a date alone as midnight UTC.
func parseTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), true
	}
	if t, err := time.Parse(time.DateOnly, s); err == nil {
		return t, true
	}
	return time.Time{}, false
}

func timeOf(v any) (time.Time, bool) {
	s, ok := v.(string)
	if !ok {
		return time.Time{}, false
	}
	return parseTime(s)
}

// parseSpan reads a positive Go duration ("90m", "2h") or a number of days
// ("3d").
func parseSpan(s string) (time.Duration, bool) {
	s = strings.TrimSpace(s)
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n <= 0 || n > 3650 {
			return 0, false
		}
		return time.Duration(n) * 24 * time.Hour, true
	}
	d, err := time.ParseDuration(s)
	return d, err == nil && d > 0
}

// Set is a list of compiled conditions.
type Set []*Compiled

// CompileAll compiles every condition and names the first that fails by
// its position.
func CompileAll(cs []Condition) (Set, error) {
	out := make(Set, 0, len(cs))
	for i, c := range cs {
		k, err := Compile(c)
		if err != nil {
			return nil, fmt.Errorf("condition %d (%s): %w", i+1, c.Path, err)
		}
		out = append(out, k)
	}
	return out, nil
}

// All tells whether every condition holds; an empty set holds.
func (s Set) All(doc any, now time.Time) bool {
	for _, k := range s {
		if !k.Holds(doc, now) {
			return false
		}
	}
	return true
}

// Any tells whether at least one condition holds; an empty set does not.
func (s Set) Any(doc any, now time.Time) bool {
	for _, k := range s {
		if k.Holds(doc, now) {
			return true
		}
	}
	return false
}

// InputsOf gives the inputs that conditions read: one for the first segment
// of each path. An input read by its fields takes any value: a record, or a
// list whose items are read by their fields (Lookup spreads into a list).
// One compared whole has the condition's type, or text when the condition
// declares none: its value is then read as its JSON kind says, whatever the
// input claims. An input read both whole and by its fields takes any value.
func InputsOf(conds []Condition) []Field {
	var in []Field
	seen := map[string]int{}
	guessed := map[string]bool{}
	for _, cond := range conds {
		head, _, nested := strings.Cut(cond.Path, ".")
		if head == "" {
			continue
		}
		t, guess := cond.Type, false
		switch {
		case nested:
			t = Any
		case t == "":
			t, guess = Text, true
		}
		i, ok := seen[head]
		if !ok {
			seen[head], guessed[head] = len(in), guess
			in = append(in, Field{Path: head, Type: t})
			continue
		}
		switch {
		case in[i].Type == t || guess:
		case guessed[head]:
			in[i].Type, guessed[head] = t, false
		default:
			in[i].Type = Any
		}
	}
	return in
}
