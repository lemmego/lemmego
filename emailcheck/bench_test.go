package emailcheck

import (
	"context"
	"testing"
)

// BenchmarkBuildList is the one-off cost of the first disposable lookup in a
// process: splitting the embedded list into a set.
func BenchmarkBuildList(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		resetBuiltin()
		builtinDomains()
	}
}

// BenchmarkNew is what the provider spends at boot.
func BenchmarkNew(b *testing.B) {
	b.ReportAllocs()
	opts := Options{Allow: []string{"partner.test"}, Block: []string{"burner.test"}, CheckMXHosts: true}
	for b.Loop() {
		New(opts)
	}
}

func BenchmarkDisposableDomain(b *testing.B) {
	c := New(Options{Block: []string{"burner.test"}})
	builtinDomains()
	for _, bc := range []struct{ name, address string }{
		{"listed", "ada@mailinator.com"},
		{"not listed", "ada@gmail.com"},
		{"deep subdomain", "ada@a.b.c.mailinator.com"},
		{"upper case", "Ada@MAILINATOR.COM"},
		{"internationalised", "ada@dé.net"},
	} {
		b.Run(bc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				c.DisposableDomain(bc.address)
			}
		})
	}
}

// BenchmarkReceivesMailCached is a repeat check of a domain the cache holds.
func BenchmarkReceivesMailCached(b *testing.B) {
	c := New(Options{Resolver: world()})
	ctx := context.Background()
	c.ReceivesMail(ctx, "ada@gmail.com")
	b.ReportAllocs()
	for b.Loop() {
		c.ReceivesMail(ctx, "ada@gmail.com")
	}
}
