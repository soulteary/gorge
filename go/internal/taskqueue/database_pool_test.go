package taskqueue

import (
	"strings"
	"testing"
)

func TestOpenDBCreatesLazyPool(t *testing.T) {
	db, err := OpenDB("local:fixture@tcp(127.0.0.1:0)/test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	stats := db.Stats()
	if stats.MaxOpenConnections != maxOpenConns || stats.OpenConnections != 0 {
		t.Fatalf("new pool has limits or connections inconsistent with lazy startup: %+v", stats)
	}
}

func TestOpenDBRejectsMalformedConnectionConfig(t *testing.T) {
	db, err := OpenDB("missing-database-separator")
	if db != nil || err == nil || !strings.Contains(err.Error(), "open db") {
		t.Fatalf("database pool = %v, error = %v", db, err)
	}
}
