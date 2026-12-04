package projection

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestOutboxRelayAcknowledgesOnlyAcceptedEvents(t *testing.T) {
	control, controlMock := rebuildTestStore(t)
	source, outboxMock := rebuildTestStore(t)
	f := newInboxFixture(t)
	const mismatchedID = "search/different/42"
	const invalidID = "search/invalid/12"
	outboxMock.ExpectQuery("SELECT eventID,payload,attempts FROM search_gorgeoutbox").
		WillReturnRows(sqlmock.NewRows([]string{"eventID", "payload", "attempts"}).
			AddRow(mismatchedID, f.raw, 0).AddRow(f.event.EventID, f.raw, 2).AddRow(invalidID, "{", 25)).
		RowsWillBeClosed()
	receipt := f.receipt("accepted", f.targets)
	f.expectInbox(controlMock, f.envelope, jsonForInbox(t, receipt))
	controlMock.ExpectCommit()
	outboxMock.ExpectExec("UPDATE search_gorgeoutbox SET attempts=attempts\\+1").
		WithArgs(2, "projection acceptance failed", mismatchedID, 0).WillReturnResult(sqlmock.NewResult(0, 1))
	outboxMock.ExpectExec("UPDATE search_gorgeoutbox SET deliveredEpoch=").
		WithArgs(f.event.EventID).WillReturnResult(sqlmock.NewResult(0, 1))
	outboxMock.ExpectExec("UPDATE search_gorgeoutbox SET attempts=attempts\\+1").
		WithArgs(3600, "projection acceptance failed", invalidID, 25).WillReturnResult(sqlmock.NewResult(0, 1))
	relay := &Relay{Source: source.DB, Store: control, Namespace: f.event.Namespace, Targets: f.targets}
	if err := relay.Once(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestOutboxRelayKeepsEventPendingWithoutDurableReceipt(t *testing.T) {
	control, controlMock := rebuildTestStore(t)
	source, outboxMock := rebuildTestStore(t)
	f := newInboxFixture(t)
	acceptErr := errors.New("driver transaction failed")
	reportErr := errors.New("retry update failed")
	outboxMock.ExpectQuery("SELECT eventID,payload,attempts FROM search_gorgeoutbox").
		WillReturnRows(sqlmock.NewRows([]string{"eventID", "payload", "attempts"}).AddRow(f.event.EventID, f.raw, 2))
	controlMock.ExpectBegin().WillReturnError(acceptErr)
	outboxMock.ExpectExec("UPDATE search_gorgeoutbox SET attempts=attempts\\+1").
		WithArgs(8, "projection acceptance failed", f.event.EventID, 2).WillReturnError(reportErr)
	relay := &Relay{Source: source.DB, Store: control, Namespace: f.event.Namespace, Targets: f.targets}
	if err := relay.Once(t.Context()); !errors.Is(err, reportErr) {
		t.Fatalf("relay error = %v, want %v", err, reportErr)
	}
}

func TestOutboxRelayRejectsUnreadableBatchBeforeAcknowledgingRows(t *testing.T) {
	source, outboxMock := rebuildTestStore(t)
	f := newInboxFixture(t)
	readErr := errors.New("outbox read interrupted")
	outboxMock.ExpectQuery("SELECT eventID,payload,attempts FROM search_gorgeoutbox").
		WillReturnRows(sqlmock.NewRows([]string{"eventID", "payload", "attempts"}).
			AddRow(f.event.EventID, f.raw, 0).AddRow("search/next/43", f.raw, 0).RowError(1, readErr)).
		RowsWillBeClosed()
	relay := &Relay{Source: source.DB, Namespace: f.event.Namespace, Targets: f.targets}
	if err := relay.Once(t.Context()); !errors.Is(err, readErr) {
		t.Fatalf("relay error = %v, want %v", err, readErr)
	}
}
