package projection

import (
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestProjectionAcceptRejectsEnvelopeOrTargetsBeforeOpeningTransaction(t *testing.T) {
	for _, test := range []struct {
		name    string
		targets []Target
		corrupt bool
		want    string
	}{
		{"no target", nil, false, "at least one delivery target"},
		{"invalid target", []Target{{"bad target", "blue"}}, false, "invalid"},
		{"invalid envelope", []Target{{"es", "blue"}}, true, "positive canonical"},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, _ := rebuildTestStore(t)
			f := newInboxFixture(t)
			if test.corrupt {
				f.event.Revision = "-1"
			}
			result, err := store.Accept(t.Context(), f.event, test.targets)
			if result != nil || err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Accept = %+v, %v; want %q", result, err, test.want)
			}
		})
	}
}

func TestProjectionAcceptDoesNotReturnReceiptWhenTransactionFails(t *testing.T) {
	failure := errors.New("projection transaction failed")
	for _, test := range []struct {
		name   string
		expect func(*testing.T, sqlmock.Sqlmock, inboxFixture)
	}{
		{"inbox insert", func(_ *testing.T, mock sqlmock.Sqlmock, f inboxFixture) {
			mock.ExpectBegin()
			mock.ExpectExec("INSERT INTO search_projection_inbox").
				WithArgs(f.event.Namespace, f.event.EventID, f.envelope, f.raw).WillReturnError(failure)
		}},
		{"head insert", func(_ *testing.T, mock sqlmock.Sqlmock, f inboxFixture) {
			f.expectInbox(mock, f.envelope, "")
			mock.ExpectExec("INSERT INTO search_projection_head").WithArgs(f.event.Namespace, f.event.PHID).WillReturnError(failure)
		}},
		{"head update", func(_ *testing.T, mock sqlmock.Sqlmock, f inboxFixture) {
			f.expectInbox(mock, f.envelope, "")
			f.expectRevision(mock, 41, f.content)
			f.expectUpdateHead(mock, failure)
		}},
		{"receipt write", func(t *testing.T, mock sqlmock.Sqlmock, f inboxFixture) {
			f.expectInbox(mock, f.envelope, "")
			f.expectRevision(mock, 41, f.content)
			f.expectUpdateHead(mock, nil)
			for _, target := range f.targets {
				f.expectQueue(mock, target).WillReturnResult(sqlmock.NewResult(0, 1))
			}
			want := f.receipt("accepted", f.targets)
			mock.ExpectExec("UPDATE search_projection_inbox SET response=").
				WithArgs(jsonForInbox(t, want), f.event.Namespace, f.event.EventID).
				WillReturnError(failure)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, mock := rebuildTestStore(t)
			f := newInboxFixture(t)
			test.expect(t, mock, f)
			mock.ExpectRollback()
			got, err := store.Accept(t.Context(), f.event, f.targets)
			if got != nil || !errors.Is(err, failure) {
				t.Fatalf("Accept = %+v, %v; want no receipt and the transaction error", got, err)
			}
		})
	}
}

func TestProjectionAcceptDoesNotReplayAnUnreadableReceipt(t *testing.T) {
	store, mock := rebuildTestStore(t)
	f := newInboxFixture(t)
	f.expectInbox(mock, f.envelope, "{")
	mock.ExpectRollback()
	if got, err := store.Accept(t.Context(), f.event, f.targets); got != nil || err == nil {
		t.Fatalf("Accept = %+v, %v; want rejected corrupt receipt", got, err)
	}
}
