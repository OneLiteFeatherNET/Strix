package api_test

import (
	"testing"

	"github.com/OneLiteFeatherNET/Strix/internal/api"
	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/store/storetest"
)

func TestNewRequiresStoreAndStatistics(t *testing.T) {
	cases := map[string]api.Options{
		"without a store":    {Stats: echoStats(clock.NewFake(testNow)), Clock: clock.NewFake(testNow)},
		"without statistics": {Store: storetest.NewMemory(), Clock: clock.NewFake(testNow)},
	}
	for name, opts := range cases {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Error("New did not panic")
				}
			}()
			api.New(opts)
		})
	}
}
