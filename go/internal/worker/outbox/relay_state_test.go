package outbox

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func outboxTestDB(t *testing.T) (*Relay, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		mock.ExpectClose()
		if err := db.Close(); err != nil {
			t.Error(err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	return &Relay{DB: db, Queue: &testQueue{}}, mock
}

func TestRelayRunStopsAfterCancellation(t *testing.T) {
	relay, _ := outboxTestDB(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	relay.Run(ctx)
}

func TestRelayValidatesOutboxTableBeforeQuerying(t *testing.T) {
	relay := &Relay{Table: "unsupported"}
	if err := relay.Once(t.Context()); err == nil || !strings.Contains(err.Error(), "unsupported outbox repository") {
		t.Fatalf("unsupported repository error = %v", err)
	}
}

func TestRelayStopsOnUnscannableSourceRow(t *testing.T) {
	relay, mock := outboxTestDB(t)
	mock.ExpectQuery("SELECT eventID, payload, attempts FROM feed_gorgeoutbox").
		WillReturnRows(sqlmock.NewRows([]string{"eventID", "payload", "attempts"}).AddRow("source-id", "{}", "unknown")).
		RowsWillBeClosed()
	if err := relay.Once(t.Context()); err == nil {
		t.Fatal("expected a scan error")
	}
	if relay.Queue.(*testQueue).calls != 0 {
		t.Fatal("an unscannable row reached the queue")
	}
}

func TestRelayAcknowledgesMailOutboxDelivery(t *testing.T) {
	relay, mock := outboxTestDB(t)
	relay.Table = "metamta_gorgeoutbox"
	mock.ExpectQuery("SELECT eventID, payload, attempts FROM metamta_gorgeoutbox").
		WillReturnRows(sqlmock.NewRows([]string{"eventID", "payload", "attempts"}).AddRow("mail-one", `{"eventID":"mail-one"}`, 0)).
		RowsWillBeClosed()
	mock.ExpectExec("UPDATE metamta_gorgeoutbox SET deliveredEpoch").
		WithArgs(sqlmock.AnyArg(), int64(42), "mail-one").WillReturnResult(sqlmock.NewResult(0, 1))
	if err := relay.Once(t.Context()); err != nil {
		t.Fatal(err)
	}
	if relay.Queue.(*testQueue).calls != 1 {
		t.Fatal("mail event did not reach the queue")
	}
}

func TestRelayBoundsRecordedFailureDetails(t *testing.T) {
	relay, mock := outboxTestDB(t)
	message := strings.Repeat("x", 1200)
	relay.Queue = &testQueue{err: errors.New(message)}
	mock.ExpectQuery("SELECT eventID, payload, attempts FROM feed_gorgeoutbox").
		WillReturnRows(sqlmock.NewRows([]string{"eventID", "payload", "attempts"}).AddRow("one", `{"eventID":"one"}`, 12))
	mock.ExpectExec("UPDATE feed_gorgeoutbox SET attempts").
		WithArgs(sqlmock.AnyArg(), message[:1024], "one").WillReturnResult(sqlmock.NewResult(0, 1))
	if err := relay.Once(t.Context()); err != nil {
		t.Fatal(err)
	}
}
