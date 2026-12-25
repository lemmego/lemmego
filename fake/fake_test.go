package fake_test

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"lemmego.org/fake"
)

// draw takes one of everything, in a fixed order.
func draw(f *fake.Faker) []string {
	from := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	return []string{
		f.Name(), f.Email(), f.Username(), f.Phone(), f.Company(), f.URL(), f.Word(),
		f.Sentence(4), f.Paragraph(), f.Slug(3), f.Digits(6), f.UUID(),
		f.Time(from, from.AddDate(1, 0, 0)).Format(time.RFC3339),
		strings.Repeat("x", f.Int(1, 9)), f.Pick("a", "b", "c"),
		f.Unique().Email(), f.Unique().Username(),
	}
}

// The same seed makes the same values on every run and every machine; a
// different seed makes different ones; Seed starts a Faker over.
func TestASeedMakesTheSameValues(t *testing.T) {
	a, b := draw(fake.New(42)), draw(fake.New(42))
	if strings.Join(a, "|") != strings.Join(b, "|") {
		t.Fatalf("one seed made two sequences:\n%v\n%v", a, b)
	}
	if c := draw(fake.New(43)); strings.Join(a, "|") == strings.Join(c, "|") {
		t.Fatal("two seeds made the same values")
	}
	f := fake.New(42)
	draw(f)
	f.Seed(42)
	if again := draw(f); strings.Join(a, "|") != strings.Join(again, "|") {
		t.Fatalf("Seed did not start the Faker over:\n%v\n%v", a, again)
	}
	if fake.SeedOf("TestX") != fake.SeedOf("TestX") || fake.SeedOf("TestX") == fake.SeedOf("TestY") {
		t.Fatal("SeedOf is not a stable hash of the name")
	}
	// The values themselves are pinned, so a change to the generator — which
	// moves every golden written from faked data — is a decision, not an
	// accident.
	if got := fake.New(1).Name(); got != pinnedName {
		t.Fatalf("fake.New(1).Name() = %q, was %q: changing the generator changes every value drawn", got, pinnedName)
	}
}

const pinnedName = "Malik Adams"

func TestValuesHaveTheirShape(t *testing.T) {
	f := fake.New(7)
	uuid := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	email := regexp.MustCompile(`^[a-z0-9.]+@example\.(com|org|net)$`)
	from := time.Date(2024, 5, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 500; i++ {
		if v := f.UUID(); !uuid.MatchString(v) {
			t.Fatalf("UUID %q", v)
		}
		if v := f.Email(); !email.MatchString(v) {
			t.Fatalf("Email %q is not at a reserved domain", v)
		}
		if v := f.Int(3, 5); v < 3 || v > 5 {
			t.Fatalf("Int(3, 5) = %d", v)
		}
		if v := f.Int64(-2, 2); v < -2 || v > 2 {
			t.Fatalf("Int64(-2, 2) = %d", v)
		}
		if v := f.Float64(1, 2); v < 1 || v >= 2 {
			t.Fatalf("Float64(1, 2) = %v", v)
		}
		if v := f.Digits(4); len(v) != 4 || v[0] == '0' {
			t.Fatalf("Digits(4) = %q", v)
		}
		if v := f.Time(from, from.Add(time.Hour)); v.Before(from) || !v.Before(from.Add(time.Hour)) || v.Location() != time.UTC {
			t.Fatalf("Time = %v", v)
		}
		if v := f.Sentence(3); len(strings.Fields(v)) != 3 || !strings.HasSuffix(v, ".") || v[0] < 'A' || v[0] > 'Z' {
			t.Fatalf("Sentence(3) = %q", v)
		}
	}
	now := time.Now().UTC()
	if p := f.Past(); !p.Before(now.Add(time.Second)) || p.Before(now.AddDate(-1, 0, -1)) {
		t.Fatalf("Past = %v", p)
	}
	if fu := f.Future(); !fu.After(now) || fu.After(now.AddDate(1, 0, 1)) {
		t.Fatalf("Future = %v", fu)
	}
	if f.Int(5, 1) != 5 || f.Digits(0) != "" || f.Pick[int]() != 0 || len(f.Words(-1)) != 0 {
		t.Fatal("degenerate arguments")
	}
}

// Unique never repeats a value of one kind, even past the point where the
// word lists run out, until Seed.
func TestUniqueNeverRepeats(t *testing.T) {
	f := fake.New(3)
	for name, next := range map[string]func() string{
		"email":    f.Unique().Email,
		"username": f.Unique().Username,
		"name":     f.Unique().Name,
		"word":     f.Unique().Word,
		"slug":     func() string { return f.Unique().Slug(1) },
		"digits":   func() string { return f.Unique().Digits(1) },
	} {
		seen := map[string]bool{}
		for i := 0; i < 400; i++ {
			v := next()
			if seen[v] {
				t.Fatalf("%s: %q handed out twice", name, v)
			}
			seen[v] = true
		}
	}
}

func TestSequenceCountsPerKeyAndRestartsOnSeed(t *testing.T) {
	f := fake.New(1)
	a, b := new(int), new(int)
	if f.Sequence(a) != 1 || f.Sequence(a) != 2 || f.Sequence(b) != 1 || f.Sequence(a) != 3 {
		t.Fatal("Sequence does not count per key from 1")
	}
	f.Seed(9)
	if f.Sequence(a) != 1 || f.SeedValue() != 9 {
		t.Fatal("Seed did not restart the sequences")
	}
}
