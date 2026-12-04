package projection

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/contracts"
)

const inboxRevision = int64(42)

func jsonForInbox(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

type inboxFixture struct {
	event    *contracts.SearchProjection
	raw      string
	envelope string
	content  string
	targets  []Target
}

func newInboxFixture(t *testing.T) inboxFixture {
	t.Helper()
	event := goldenEvent(t)
	raw := jsonForInbox(t, event)
	content := *event
	content.EventID = ""
	return inboxFixture{
		event: event, raw: raw, envelope: inboxDigest(raw), content: inboxDigest(jsonForInbox(t, content)),
		targets: []Target{{"es", "blue"}, {"es", "green"}},
	}
}

func inboxDigest(raw string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(raw))) }

func (f inboxFixture) expectInbox(mock sqlmock.Sqlmock, stored, response string) {
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO search_projection_inbox").
		WithArgs(f.event.Namespace, f.event.EventID, f.envelope, f.raw).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT envelopeHash,response FROM search_projection_inbox.*FOR UPDATE").
		WithArgs(f.event.Namespace, f.event.EventID).
		WillReturnRows(sqlmock.NewRows([]string{"envelopeHash", "response"}).AddRow(stored, response))
}

func (f inboxFixture) expectRevision(mock sqlmock.Sqlmock, head int64, stored string) {
	mock.ExpectExec("INSERT INTO search_projection_head").WithArgs(f.event.Namespace, f.event.PHID).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT revision FROM search_projection_head.*FOR UPDATE").
		WithArgs(f.event.Namespace, f.event.PHID).
		WillReturnRows(sqlmock.NewRows([]string{"revision"}).AddRow(head))
	mock.ExpectExec("INSERT INTO search_projection_revision").
		WithArgs(f.event.Namespace, f.event.PHID, inboxRevision, f.content).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT contentHash FROM search_projection_revision").
		WithArgs(f.event.Namespace, f.event.PHID, inboxRevision).
		WillReturnRows(sqlmock.NewRows([]string{"contentHash"}).AddRow(stored))
}

func (f inboxFixture) expectUpdateHead(mock sqlmock.Sqlmock, outcome error) {
	update := mock.ExpectExec("UPDATE search_projection_head SET revision=").
		WithArgs(inboxRevision, f.raw, f.event.Namespace, f.event.PHID)
	if outcome != nil {
		update.WillReturnError(outcome)
		return
	}
	update.WillReturnResult(sqlmock.NewResult(0, 1))
}

func (f inboxFixture) expectQueue(mock sqlmock.Sqlmock, target Target) *sqlmock.ExpectedExec {
	return mock.ExpectExec("INSERT INTO search_projection_delivery").WithArgs(
		f.event.Namespace, target.BackendID, target.GenerationID, f.event.PHID, inboxRevision, f.event.EventID,
	)
}

func (f inboxFixture) receipt(status string, targets []Target) Receipt {
	return Receipt{EventID: f.event.EventID, PHID: f.event.PHID, Revision: f.event.Revision, Status: status, Targets: targets}
}

func TestAcceptProjectionStoresReceiptAndQueuesEachTargetAtomically(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		head         int64
		queues       bool
	}{
		{"new head", "accepted", 41, true},
		{"old revision", "superseded", 43, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := rebuildTestStore(t)
			f := newInboxFixture(t)
			f.expectInbox(mock, f.envelope, "")
			f.expectRevision(mock, tc.head, f.content)
			var targets []Target
			if tc.queues {
				targets = f.targets
				f.expectUpdateHead(mock, nil)
				for _, target := range f.targets {
					f.expectQueue(mock, target).WillReturnResult(sqlmock.NewResult(0, 1))
				}
			}
			want := f.receipt(tc.status, targets)
			mock.ExpectExec("UPDATE search_projection_inbox SET response=").
				WithArgs(jsonForInbox(t, want), f.event.Namespace, f.event.EventID).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
			got, err := store.Accept(t.Context(), f.event, f.targets)
			if err != nil || !reflect.DeepEqual(got, &want) {
				t.Fatalf("Accept returned %+v, %v, want %+v", got, err, want)
			}
		})
	}
}

func TestAcceptProjectionReplayReturnsOriginalReceipt(t *testing.T) {
	store, mock := rebuildTestStore(t)
	f := newInboxFixture(t)
	want := f.receipt("accepted", f.targets[:1])
	f.expectInbox(mock, f.envelope, jsonForInbox(t, want))
	mock.ExpectCommit()
	got, err := store.Accept(t.Context(), f.event, f.targets)
	if err != nil || !reflect.DeepEqual(got, &want) {
		t.Fatalf("replay returned %+v, %v, want original %+v", got, err, want)
	}
}

func TestAcceptProjectionRollsBackConflictsAndPartialDelivery(t *testing.T) {
	queueFailure := errors.New("delivery insert failed")
	for _, tc := range []struct {
		name string
		want error
	}{
		{"conflicting event", ErrEventConflict},
		{"conflicting revision", ErrRevisionConflict},
		{"second queue fails", queueFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := rebuildTestStore(t)
			f := newInboxFixture(t)
			conflict := strings.Repeat("0", 64)
			switch tc.want {
			case ErrEventConflict:
				f.expectInbox(mock, conflict, "")
			case ErrRevisionConflict:
				f.expectInbox(mock, f.envelope, "")
				f.expectRevision(mock, 41, conflict)
			default:
				f.expectInbox(mock, f.envelope, "")
				f.expectRevision(mock, 41, f.content)
				f.expectUpdateHead(mock, nil)
				f.expectQueue(mock, f.targets[0]).WillReturnResult(sqlmock.NewResult(0, 1))
				f.expectQueue(mock, f.targets[1]).WillReturnError(queueFailure)
			}
			mock.ExpectRollback()
			got, err := store.Accept(t.Context(), f.event, f.targets)
			if !errors.Is(err, tc.want) || got != nil {
				t.Fatalf("Accept returned %+v, %v, want %v", got, err, tc.want)
			}
		})
	}
}
