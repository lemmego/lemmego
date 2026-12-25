// Package fake makes plausible values — names, emails, words, numbers, times,
// UUIDs — for test data, deterministically.
//
// A Faker is seeded, and the same seed makes the same values in the same
// order on every machine, so a test that fails reproduces and a golden file
// written from faked data stays byte-identical:
//
//	f := fake.New(fake.SeedOf(t.Name()))
//	user := models.User{Name: f.Name(), Email: f.Unique().Email()}
//
// apptest gives every App a Faker seeded from the test's name (a.Faker()),
// and lemmego.org/factory hands it to each factory definition.
//
// Emails use the example.com, example.org and example.net domains, which are
// reserved for documentation and never deliver, so a test that sends real
// mail by mistake reaches nobody.
//
// A Faker is safe for concurrent use, but values drawn from several
// goroutines arrive in an order nobody chose: draw from one goroutine where
// the values matter.
package fake

import (
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"strconv"
	"strings"
	"sync"
	"time"

	"lemmego.org/clock"
)

// Faker makes values from a seeded source. The zero value is not usable;
// make one with New.
type Faker struct {
	mu        sync.Mutex
	seed      uint64
	rng       *rand.Rand
	seen      map[string]struct{} // what Unique has handed out, by kind
	sequences map[any]int         // Sequence's counters, by key
	clock     *clock.Clock        // what Past and Future count from; nil is the system clock
}

// New returns a Faker seeded with seed.
func New(seed uint64) *Faker {
	f := &Faker{}
	f.Seed(seed)
	return f
}

// SeedOf derives a seed from a name — a test's t.Name(), so every test draws
// its own values and a test draws the same ones on every run.
func SeedOf(name string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(name))
	return h.Sum64()
}

// Seed restarts the Faker from seed: the values it makes from here on are
// the ones a New(seed) would make, Unique forgets what it handed out, and
// every Sequence starts again at 1.
func (f *Faker) Seed(seed uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seed = seed
	f.rng = rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	f.seen = map[string]struct{}{}
	f.sequences = map[any]int{}
}

// SeedValue returns the seed the Faker was last seeded with, for a failure
// message that says how to reproduce it.
func (f *Faker) SeedValue() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seed
}

// Sequence returns 1 the first time it is asked for key, then 2, 3 and so
// on: a counter scoped to this Faker, which lemmego.org/factory's sequences
// use so that each test numbers its rows from 1.
func (f *Faker) Sequence(key any) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sequences[key]++
	return f.sequences[key]
}

// intN returns a value in [0, n).
func (f *Faker) intN(n int) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rng.IntN(n)
}

func (f *Faker) pick(items []string) string { return items[f.intN(len(items))] }

// Int returns an int in [min, max]. A max below min is min.
func (f *Faker) Int(min, max int) int {
	if max <= min {
		return min
	}
	return min + f.intN(max-min+1)
}

// Int64 returns an int64 in [min, max]. A max below min is min.
func (f *Faker) Int64(min, max int64) int64 {
	if max <= min {
		return min
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return min + f.rng.Int64N(max-min+1)
}

// Float64 returns a float64 in [min, max).
func (f *Faker) Float64(min, max float64) float64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return min + f.rng.Float64()*(max-min)
}

// Bool returns true or false, evenly.
func (f *Faker) Bool() bool { return f.intN(2) == 1 }

// Digits returns n decimal digits, the first of them not 0.
func (f *Faker) Digits(n int) string {
	if n <= 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(n)
	b.WriteByte(byte('1' + f.intN(9)))
	for i := 1; i < n; i++ {
		b.WriteByte(byte('0' + f.intN(10)))
	}
	return b.String()
}

// Pick returns one of items, or the zero value when there are none.
func (f *Faker) Pick[T any](items ...T) T {
	if len(items) == 0 {
		var zero T
		return zero
	}
	return items[f.intN(len(items))]
}

// FirstName returns a given name.
func (f *Faker) FirstName() string { return f.pick(firstNames) }

// LastName returns a family name.
func (f *Faker) LastName() string { return f.pick(lastNames) }

// Name returns a full name: a given name and a family name.
func (f *Faker) Name() string { return f.FirstName() + " " + f.LastName() }

// Username returns a lowercase handle, such as ada_lovelace or grace42.
func (f *Faker) Username() string {
	first, last := strings.ToLower(f.FirstName()), strings.ToLower(f.LastName())
	switch f.intN(3) {
	case 0:
		return first + "_" + last
	case 1:
		return first + strconv.Itoa(f.Int(1, 99))
	default:
		return first[:1] + last
	}
}

// Email returns an address at a domain reserved for examples, which never
// delivers.
func (f *Faker) Email() string {
	first, last := strings.ToLower(f.FirstName()), strings.ToLower(f.LastName())
	local := first + "." + last
	if f.intN(2) == 0 {
		local = first + strconv.Itoa(f.Int(1, 99))
	}
	return local + "@" + f.pick(domains)
}

// Phone returns a number in the 555-01xx range set aside for fiction, as
// +1 555-01xx-xxxx.
func (f *Faker) Phone() string {
	return fmt.Sprintf("+1 555-01%02d-%04d", f.intN(100), f.intN(10000))
}

// Company returns a company name.
func (f *Faker) Company() string {
	return capitalize(f.Word()) + " " + f.pick(companySuffixes)
}

// URL returns an https address at a domain reserved for examples.
func (f *Faker) URL() string { return "https://" + f.pick(domains) + "/" + f.Slug(2) }

// Word returns one lowercase word.
func (f *Faker) Word() string { return f.pick(words) }

// Words returns n words.
func (f *Faker) Words(n int) []string {
	out := make([]string, max(n, 0))
	for i := range out {
		out[i] = f.Word()
	}
	return out
}

// Sentence returns n words (at least one), capitalised and ending with a
// full stop.
func (f *Faker) Sentence(n int) string {
	return capitalize(strings.Join(f.Words(max(n, 1)), " ")) + "."
}

// Paragraph returns three to five sentences of six to twelve words.
func (f *Faker) Paragraph() string {
	sentences := make([]string, f.Int(3, 5))
	for i := range sentences {
		sentences[i] = f.Sentence(f.Int(6, 12))
	}
	return strings.Join(sentences, " ")
}

// Slug returns n words (at least one) joined by hyphens, as in a URL.
func (f *Faker) Slug(n int) string { return strings.Join(f.Words(max(n, 1)), "-") }

// UUID returns a version 4 UUID drawn from the Faker's source, so it is as
// reproducible as everything else it makes.
func (f *Faker) UUID() string {
	f.mu.Lock()
	var b [16]byte
	for i := 0; i < 16; i += 8 {
		v := f.rng.Uint64()
		for j := 0; j < 8; j++ {
			b[i+j] = byte(v >> (8 * j))
		}
	}
	f.mu.Unlock()
	b[6] = b[6]&0x0f | 0x40 // version 4
	b[8] = b[8]&0x3f | 0x80 // RFC 4122 variant
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// Time returns an instant in [from, to), to the second, in UTC. It depends
// only on the seed, so a golden file written from it stays stable.
func (f *Faker) Time(from, to time.Time) time.Time {
	span := int64(to.Sub(from) / time.Second)
	if span <= 0 {
		return from.UTC().Truncate(time.Second)
	}
	return from.UTC().Truncate(time.Second).Add(time.Duration(f.Int64(0, span-1)) * time.Second)
}

// SetClock makes Past and Future count from c rather than the system clock.
// apptest's Faker counts from the App's clock, so a test that freezes it
// (a.FreezeTime) draws the same Past and Future on every run.
func (f *Faker) SetClock(c *clock.Clock) {
	f.mu.Lock()
	f.clock = c
	f.mu.Unlock()
}

func (f *Faker) now() time.Time {
	f.mu.Lock()
	c := f.clock
	f.mu.Unlock()
	return c.Now().UTC()
}

// Past returns an instant up to a year before now, to the second, in UTC.
// It moves with the clock — the system's, or the one SetClock gave it, which
// a test can freeze: for a value a golden file can hold, freeze the clock or
// use Time.
func (f *Faker) Past() time.Time {
	now := f.now()
	return f.Time(now.AddDate(-1, 0, 0), now)
}

// Future returns an instant up to a year after now, to the second, in UTC.
// It moves with the clock, as Past does.
func (f *Faker) Future() time.Time {
	now := f.now().Add(time.Second)
	return f.Time(now, now.AddDate(1, 0, 0))
}

// Unique returns a view of the Faker whose values are never repeated: each
// kind (emails, usernames, …) is handed out once per Faker, until Seed.
//
//	Email: f.Unique().Email()
//
// For a column with a unique index. A value already taken is drawn again,
// and after a few tries numbered, so it never fails.
func (f *Faker) Unique() *Unique { return &Unique{f: f} }

// Unique makes values its Faker has not handed out before; see
// Faker.Unique.
type Unique struct{ f *Faker }

// draw returns the first value next produces that kind has not handed out,
// numbering it with vary after a few tries.
func (u *Unique) draw(kind string, next func() string, vary func(string, int) string) string {
	value := next()
	for try := 0; ; try++ {
		if try >= 8 {
			value = vary(value, try-7)
		}
		key := kind + "\x00" + value
		u.f.mu.Lock()
		_, taken := u.f.seen[key]
		if !taken {
			u.f.seen[key] = struct{}{}
		}
		u.f.mu.Unlock()
		if !taken {
			return value
		}
		if try < 8 {
			value = next()
		}
	}
}

func suffix(value string, n int) string { return value + strconv.Itoa(n) }

// Email returns an address not handed out before.
func (u *Unique) Email() string {
	return u.draw("email", u.f.Email, func(email string, n int) string {
		local, domain, _ := strings.Cut(email, "@")
		return local + "." + strconv.Itoa(n) + "@" + domain
	})
}

// Username returns a handle not handed out before.
func (u *Unique) Username() string { return u.draw("username", u.f.Username, suffix) }

// Name returns a full name not handed out before.
func (u *Unique) Name() string {
	return u.draw("name", u.f.Name, func(name string, n int) string { return name + " " + roman(n+1) })
}

// Word returns a word not handed out before.
func (u *Unique) Word() string { return u.draw("word", u.f.Word, suffix) }

// Slug returns n words joined by hyphens, not handed out before.
func (u *Unique) Slug(n int) string {
	return u.draw("slug", func() string { return u.f.Slug(n) }, func(slug string, i int) string {
		return slug + "-" + strconv.Itoa(i)
	})
}

// Digits returns n digits not handed out before.
func (u *Unique) Digits(n int) string {
	return u.draw("digits"+strconv.Itoa(n), func() string { return u.f.Digits(n) }, suffix)
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// roman numbers a repeated name the way people are numbered: II, III, IV.
func roman(n int) string {
	if n < 1 || n > 39 {
		return strconv.Itoa(n)
	}
	var b strings.Builder
	for _, step := range []struct {
		value  int
		symbol string
	}{{10, "X"}, {9, "IX"}, {5, "V"}, {4, "IV"}, {1, "I"}} {
		for n >= step.value {
			b.WriteString(step.symbol)
			n -= step.value
		}
	}
	return b.String()
}
