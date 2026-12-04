package dbproxy

import (
	"errors"
	"net"
	"syscall"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/soulteary/gorge/go/internal/dbapi"
)

func TestConnectRetriesPingAndClosesFailedPool(t *testing.T) {
	bad := retryPingPool(t, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED})
	good := retryPingPool(t, nil)
	dsn := dbapi.DSN{Host: "fixture.example.test", Port: 3306}
	var calls int
	c, err := connectWithRetry(dsn, true, DefaultRetryPolicy(), func(candidate dbapi.DSN, readOnly bool) (*dbapi.Conn, error) {
		calls++
		if candidate != dsn || !readOnly {
			t.Fatalf("attempt changed connection configuration: %+v, readOnly=%v", candidate, readOnly)
		}
		if calls == 1 {
			return bad, nil
		}
		return good, nil
	})
	if err != nil || c != good || calls != 2 {
		t.Fatalf("connect returned %v, %v after %d calls", c, err, calls)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
}

func retryPingPool(t *testing.T, pingErr error) *dbapi.Conn {
	t.Helper()
	db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectPing().WillReturnError(pingErr)
	mock.ExpectClose()
	t.Cleanup(func() {
		_ = db.Close()
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	return dbapi.NewConnFromDB(db, dbapi.DSN{}, true)
}

func TestConnectRetryBudgetAndPermanentErrors(t *testing.T) {
	transient := &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	permanent := errors.New("invalid data source options")
	for _, tc := range []struct {
		name     string
		policy   RetryPolicy
		failure  error
		attempts int
	}{
		{"default retry budget", DefaultRetryPolicy(), transient, 3},
		{"zero still makes one attempt", RetryPolicy{}, transient, 1},
		{"permanent open error", DefaultRetryPolicy(), permanent, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			conn, err := connectWithRetry(dbapi.DSN{}, false, tc.policy, func(dbapi.DSN, bool) (*dbapi.Conn, error) {
				calls++
				return nil, tc.failure
			})
			if conn != nil || !errors.Is(err, tc.failure) || calls != tc.attempts {
				t.Fatalf("connect returned %v, %v after %d attempts, want %d", conn, err, calls, tc.attempts)
			}
		})
	}
}
