package projection

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestOutboxRelayRunStopsWithContext(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	stop()
	relay := &Relay{}
	relay.Run(ctx)
}

func TestOutboxRelayRejectsInvalidTargetsBeforeQuerying(t *testing.T) {
	relay := &Relay{Namespace: "production"}
	if err := relay.Once(t.Context()); err == nil {
		t.Fatal("expected a validation error for missing targets")
	}
}

func TestOutboxRelayReturnsSourceQueryFailure(t *testing.T) {
	source, mock := rebuildTestStore(t)
	f := newInboxFixture(t)
	cause := errors.New("outbox source unavailable")
	mock.ExpectQuery("SELECT eventID,payload,attempts FROM search_gorgeoutbox").WillReturnError(cause)
	relay := &Relay{Source: source.DB, Namespace: f.event.Namespace, Targets: f.targets}
	if err := relay.Once(t.Context()); !errors.Is(err, cause) {
		t.Fatalf("relay error = %v, want %v", err, cause)
	}
}

func TestOutboxRelayRejectsUnscannableAttempts(t *testing.T) {
	source, mock := rebuildTestStore(t)
	f := newInboxFixture(t)
	mock.ExpectQuery("SELECT eventID,payload,attempts FROM search_gorgeoutbox").
		WillReturnRows(sqlmock.NewRows([]string{"eventID", "payload", "attempts"}).
			AddRow(f.event.EventID, f.raw, "invalid")).
		RowsWillBeClosed()
	relay := &Relay{Source: source.DB, Namespace: f.event.Namespace, Targets: f.targets}
	if err := relay.Once(t.Context()); err == nil {
		t.Fatal("expected a scan error before acknowledgment")
	}
}
