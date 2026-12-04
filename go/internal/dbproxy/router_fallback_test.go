package dbproxy

import (
	"errors"
	"slices"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/soulteary/gorge/go/internal/dbapi"
)

func TestRouterFallsBackToReplicaAndRejectsWritesUntilRecovered(t *testing.T) {
	master := &dbapi.DatabaseRef{Host: "primary.example.test", Port: 3306, IsMaster: true}
	replica := &dbapi.DatabaseRef{Host: "replica.example.test", Port: 3306}
	router := NewRouter(dbapi.NewClusterConfigForRefs("phorge", "fixture", []*dbapi.DatabaseRef{master, replica}), "fixture")
	t.Cleanup(func() { _ = router.Close() })
	var attempts []string
	masterDown := true
	router.connect = func(dsn dbapi.DSN, readOnly bool, _ RetryPolicy) (*dbapi.Conn, error) {
		attempts = append(attempts, dsn.Host)
		if dsn.Host == master.Host && masterDown {
			return nil, errors.New("primary temporarily unavailable")
		}
		return newRoutingTestConn(t, dsn, readOnly), nil
	}
	reader, err := router.GetReader(t.Context(), "config")
	if err != nil || reader == nil || !reader.IsReadOnly() || reader.DSN().Host != replica.Host {
		t.Fatalf("replica read = %v, %v", reader, err)
	}
	if !router.IsReadOnly() || !slices.Equal(attempts, []string{master.Host, replica.Host}) {
		t.Fatalf("fallback attempts = %v, readOnly=%v", attempts, router.IsReadOnly())
	}
	if writer, err := router.GetWriter(t.Context(), "config"); writer != nil || !dbapi.IsReadonlyError(err) {
		t.Fatalf("degraded writer = %v, %v", writer, err)
	}
	masterDown = false
	router.SetReadOnly(false)
	assertMasterConnectionReused(t, router, master.Host)
}

func assertMasterConnectionReused(t *testing.T, router *Router, host string) {
	t.Helper()
	w, err := router.GetWriter(t.Context(), "config")
	if err != nil || w == nil || w.IsReadOnly() || w.DSN().Host != host {
		t.Fatalf("healthy writer = %v, %v", w, err)
	}
	r, err := router.GetReader(t.Context(), "config")
	if err != nil || r != w {
		t.Fatalf("healthy reader did not reuse the primary pool: %v", err)
	}
}

func newRoutingTestConn(t *testing.T, dsn dbapi.DSN, readOnly bool) *dbapi.Conn {
	t.Helper()
	db, _, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	return dbapi.NewConnFromDB(db, dsn, readOnly)
}

func TestRouterClassifiesMissingAndUnavailableClusterMembers(t *testing.T) {
	for _, tc := range []struct {
		name            string
		refs            []*dbapi.DatabaseRef
		expectsReadOnly bool
	}{
		{"no assigned hosts", nil, false},
		{"assigned primary fails", []*dbapi.DatabaseRef{{Host: "primary.example.test", Port: 3306, IsMaster: true}}, true},
		{"assigned replica fails", []*dbapi.DatabaseRef{{Host: "replica.example.test", Port: 3306}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := NewRouter(dbapi.NewClusterConfigForRefs("phorge", "", tc.refs), "")
			router.connect = func(dbapi.DSN, bool, RetryPolicy) (*dbapi.Conn, error) {
				return nil, errors.New("backend temporarily unavailable")
			}
			if c, err := router.GetWriter(t.Context(), "config"); c != nil || err == nil {
				t.Fatalf("misconfigured writer = %v, %v", c, err)
			}
			if c, err := router.GetReader(t.Context(), "config"); c != nil || err == nil {
				t.Fatalf("misconfigured reader = %v, %v", c, err)
			}
			if router.IsReadOnly() != tc.expectsReadOnly {
				t.Fatalf("read-only = %v, want %v", router.IsReadOnly(), tc.expectsReadOnly)
			}
		})
	}
}
