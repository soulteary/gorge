package projection

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestSourceScanUsesJobScopedReceiptBeforeAdvancingCursor(t *testing.T) {
	for _, tc := range []struct {
		name     string
		conflict bool
	}{{"previously accepted", false}, {"conflicting receipt", true}} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := rebuildTestStore(t)
			target := Target{"es", "blue"}
			claimFixture(t, mock, target, 1)
			page := scanPage(t)
			page.Items, page.NextID, page.Complete = page.Items[:1], "1", false
			item := page.Items[0]
			event, err := Decode(item.Event)
			if err != nil {
				t.Fatal(err)
			}
			original := event.EventID
			event.EventID = sourceEventID(rebuildNamespace, sourceTestJob, sourceTestClass, item.SourceID, event.Revision)
			if original == event.EventID {
				t.Fatal("materialization shared the original event identity")
			}
			raw := jsonForInbox(t, event)
			f := inboxFixture{event: event, raw: raw, envelope: inboxDigest(raw), targets: []Target{target}}
			savedHash := f.envelope
			if tc.conflict {
				savedHash = "mismatched event hash"
			}
			f.expectInbox(mock, savedHash, jsonForInbox(t, f.receipt("accepted", f.targets)))
			if tc.conflict {
				mock.ExpectRollback()
				expectSourceRetry(mock)
			} else {
				mock.ExpectCommit()
				mock.ExpectBegin()
				mock.ExpectQuery("SELECT jobID FROM search_projection_source_job").WithArgs(rebuildNamespace, sourceTestJob).
					WillReturnRows(sqlmock.NewRows([]string{"jobID"}).AddRow(sourceTestJob))
				mock.ExpectExec("UPDATE search_projection_source_shard SET cursorID=").
					WithArgs("1", "scanning", 1, 0, 0, rebuildNamespace, sourceTestJob, sourceTestClass, rebuildOwner, 8).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectQuery("SELECT COUNT.*FROM search_projection_source_shard").WithArgs(rebuildNamespace, sourceTestJob).
					WillReturnRows(sqlmock.NewRows([]string{"pending"}).AddRow(1))
				mock.ExpectCommit()
			}
			provider := &scanFixture{page: page}
			err = store.StepSourceShard(t.Context(), rebuildNamespace, sourceTestJob, sourceTestClass, rebuildOwner, provider)
			if (tc.conflict && !errors.Is(err, ErrEventConflict)) || (!tc.conflict && err != nil) || provider.calls != 1 {
				t.Fatalf("scan returned %v after %d calls", err, provider.calls)
			}
		})
	}
}
