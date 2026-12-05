//go:build integration

package postgres

import (
	"testing"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
	"github.com/OneLiteFeatherNET/Strix/internal/store/storetest"
)

// TestStoreSatisfiesSharedContract runs the contract suite that the in-memory store also passes. Each
// subtest gets a fresh, migrated database on one PostgreSQL container.
func TestStoreSatisfiesSharedContract(t *testing.T) {
	dsn := startServer(t)
	storetest.RunContract(t, func(t *testing.T) store.Store {
		return New(newDatabase(t, dsn))
	})
}
