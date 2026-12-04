package webhook

import (
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func newWebhookDatabase(t *testing.T) (*MySQLStore, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	if err != nil {
		t.Fatal(err)
	}
	store := &MySQLStore{db: db}
	t.Cleanup(func() {
		mock.ExpectClose()
		if err := store.Close(); err != nil {
			t.Error(err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	return store, mock
}

func TestMySQLWebhookStoreFetchesAndFencesClaimTransitions(t *testing.T) {
	store, mock := newWebhookDatabase(t)
	const version = int64(200)
	q := ClaimQuery{Limit: 5, LeaseCutoff: 175, FailCutoff: 100}
	columns := strings.Split(strings.Join(strings.Fields(requestColumns), ""), ",")
	mock.ExpectQuery(regexp.QuoteMeta(strings.Join(strings.Fields(fetchClaimableStmt), " "))).
		WithArgs(StatusQueued, q.LeaseCutoff, ResultFail, q.FailCutoff, q.Limit).
		WillReturnRows(sqlmock.NewRows(columns).AddRow(7, "PHID-WHRQ-one", "PHID-WEBH-one", "PHID-TASK-one", StatusQueued, `{"test":true}`, ResultFail, 95, 180, version)).RowsWillBeClosed()
	got, err := store.FetchClaimable(t.Context(), q)
	if err != nil || len(got) != 1 || got[0].ID != 7 || got[0].DateModified != version || got[0].LastRequestEpoch != 95 {
		t.Fatalf("candidates = %+v, %v", got, err)
	}
	for _, affected := range []int64{1, 0} {
		mock.ExpectExec("UPDATE herald_webhookrequest.*dateModified = GREATEST").WithArgs(7, StatusQueued, version).
			WillReturnResult(sqlmock.NewResult(0, affected))
		if claimed, err := store.Claim(t.Context(), 7, version); err != nil || claimed != (affected == 1) {
			t.Fatalf("claim with %d changes = %t, %v", affected, claimed, err)
		}
	}
	broken := errors.New("results unavailable")
	mock.ExpectExec("UPDATE herald_webhookrequest.*dateModified = GREATEST").WithArgs(7, StatusQueued, version).
		WillReturnResult(sqlmock.NewErrorResult(broken))
	if claimed, err := store.Claim(t.Context(), 7, version); claimed || !errors.Is(err, broken) {
		t.Fatalf("broken claim = %t, %v", claimed, err)
	}
}

func TestMySQLWebhookStorePreservesResultPropertiesAndMissingHooks(t *testing.T) {
	store, mock := newWebhookDatabase(t)
	const hook = "PHID-WEBH-one"
	columns := []string{"id", "phid", "name", "uri", "status", "key"}
	mock.ExpectQuery("SELECT id, phid, name, webhookURI, status, hmacKey").WithArgs(hook).
		WillReturnRows(sqlmock.NewRows(columns).AddRow(2, hook, "fixture", "https://example.test/hook", "active", "test-key"))
	if got, err := store.GetWebhook(t.Context(), hook); err != nil || got.PHID != hook || got.Disabled() {
		t.Fatalf("hook = %+v, %v", got, err)
	}
	mock.ExpectQuery("SELECT id, phid, name, webhookURI, status, hmacKey").WithArgs("missing").WillReturnError(sql.ErrNoRows)
	if got, err := store.GetWebhook(t.Context(), "missing"); got != nil || err != nil {
		t.Fatalf("missing hook = %+v, %v", got, err)
	}
	mock.ExpectQuery("SELECT COUNT.*FROM herald_webhookrequest.*webhookPHID").WithArgs(hook, ResultFail, 140).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))
	if count, err := store.CountRecentFailures(t.Context(), hook, 140); count != 3 || err != nil {
		t.Fatalf("recent failures = %d, %v", count, err)
	}
	props := &RequestProperties{TransactionPHIDs: []string{"PHID-XACT-example"}, TriggerPHIDs: []string{"PHID-TRIG-example"}, Secure: true}
	result := delivered(props, "204", 300)
	expected, err := json.Marshal(props)
	if err != nil {
		t.Fatal(err)
	}
	update := "UPDATE herald_webhookrequest.*SET status ="
	mock.ExpectExec(update).WithArgs(StatusSent, ResultOkay, 300, string(expected), sqlmock.AnyArg(), 13).WillReturnResult(sqlmock.NewResult(0, 1))
	if err = store.UpdateResult(t.Context(), 13, result); err != nil {
		t.Fatal(err)
	}
	writeErr := errors.New("fixture write unavailable")
	mock.ExpectExec(update).WithArgs(StatusSent, ResultOkay, 300, string(expected), sqlmock.AnyArg(), 13).WillReturnError(writeErr)
	if err = store.UpdateResult(t.Context(), 13, result); !errors.Is(err, writeErr) {
		t.Fatalf("write error = %v", err)
	}
}

func TestMySQLWebhookReadinessAndIndependentStatusCounts(t *testing.T) {
	store, mock := newWebhookDatabase(t)
	mock.ExpectPing()
	if err := store.Ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	pingErr := errors.New("database offline")
	mock.ExpectPing().WillReturnError(pingErr)
	if err := store.Ready(t.Context()); !errors.Is(err, pingErr) {
		t.Fatalf("readiness = %v", err)
	}
	for i, status := range []string{StatusQueued, StatusSent, StatusFailed} {
		mock.ExpectQuery("SELECT COUNT.*FROM herald_webhookrequest WHERE status =").WithArgs(status).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(i + 1))
	}
	mock.ExpectQuery("SELECT COUNT.*FROM herald_webhook WHERE status <>").WithArgs(HookStatusDisabled).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(4))
	stats, err := store.Stats(t.Context())
	if err != nil || stats.QueuedCount != 1 || stats.SentCount != 2 || stats.FailedCount != 3 || stats.ActiveWebhooks != 4 {
		t.Fatalf("stats = %+v, %v", stats, err)
	}
	mock.ExpectQuery("SELECT COUNT.*FROM herald_webhook$").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(7))
	if count, err := store.CountHooks(t.Context()); count != 7 || err != nil {
		t.Fatalf("count every hook = %d, %v", count, err)
	}
}
