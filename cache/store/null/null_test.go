package null_test

import (
	"testing"
	"time"

	"lemmego.org/cache"
	"lemmego.org/cache/store/null"
	"lemmego.org/cache/storetest"
)

type frozenClock struct{}

func (frozenClock) Advance(time.Duration) {}

func TestConformance(t *testing.T) {
	storetest.Run(t, storetest.Capabilities{}, func(t *testing.T) (cache.Store, storetest.Clock) {
		return null.New("test:"), frozenClock{}
	})
}
