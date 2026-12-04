package integrations

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestIntegrationPurgeClearsOnlyOldAcknowledgedPayloads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, mock := mockIntegrationStore(t)
		disabled, err := store.Purge(t.Context(), 0)
		if disabled != 0 || err != nil {
			t.Fatalf("disabled retention updated %d and returned %v", disabled, err)
		}
		query := "UPDATE gorge_integration_inbox SET payload='' WHERE state='done' AND due<\\? AND OCTET_LENGTH\\(payload\\)>0 ORDER BY due LIMIT 500"
		cutoff := time.Now().Add(-7 * 24 * time.Hour).Unix()
		mock.ExpectExec(query).WithArgs(cutoff).WillReturnResult(sqlmock.NewResult(0, 500))
		if updated, err := store.Purge(t.Context(), 7); updated != 500 || err != nil {
			t.Fatalf("retention updated %d and returned %v", updated, err)
		}
		cause := errors.New("retention write unavailable")
		mock.ExpectExec(query).WithArgs(cutoff).WillReturnError(cause)
		if updated, err := store.Purge(t.Context(), 7); updated != 0 || !errors.Is(err, cause) {
			t.Fatalf("failed retention updated %d and returned %v", updated, err)
		}
	})
}
