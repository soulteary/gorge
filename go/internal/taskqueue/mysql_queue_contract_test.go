package taskqueue

import (
	"database/sql/driver"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/contracts"
)

func queueSQLFixture(t *testing.T) (*MySQLStore, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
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
	return &MySQLStore{db: db, leaseDuration: 60, retryWait: 30}, mock
}

func TestMySQLQueueEnqueueUsesSharedCounter(t *testing.T) {
	store, db := queueSQLFixture(t)
	delay := time.Now().Add(time.Minute).Unix()
	prio := 500
	req := &contracts.EnqueueRequest{TaskClass: "Indexer", Data: `{"object":7}`, Priority: &prio, DelayUntil: &delay, ObjectPHID: "PHID-TEST-7"}
	db.ExpectBegin()
	db.ExpectExec("INSERT INTO worker_taskdata").WithArgs(req.Data).WillReturnResult(sqlmock.NewResult(9, 1))
	db.ExpectExec("INSERT INTO lisk_counter.*LAST_INSERT_ID").WithArgs("worker_activetask").WillReturnResult(sqlmock.NewResult(17, 1))
	db.ExpectExec("INSERT INTO worker_activetask").
		WithArgs(17, req.TaskClass, delay, 9, prio, req.ObjectPHID, nil, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	db.ExpectCommit()
	got, err := store.Enqueue(t.Context(), req)
	if err != nil || got == nil {
		t.Fatalf("enqueue = %+v, %v", got, err)
	}
	if got.ID != 17 || got.Priority != prio || got.DataID != 9 || got.ObjectPHID != req.ObjectPHID || got.LeaseExpires == nil || *got.LeaseExpires != delay {
		t.Fatalf("enqueue lost the allocated identifiers or schedule: %+v", got)
	}
}

func TestMySQLQueueEnqueueRollsBackCounterFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(sqlmock.Sqlmock, error)
	}{
		{"counter write", func(db sqlmock.Sqlmock, failure error) {
			db.ExpectExec("INSERT INTO lisk_counter").WillReturnError(failure)
		}},
		{"counter result", func(db sqlmock.Sqlmock, failure error) {
			db.ExpectExec("INSERT INTO lisk_counter").WillReturnResult(sqlmock.NewErrorResult(failure))
		}},
		{"insert active row", func(db sqlmock.Sqlmock, failure error) {
			db.ExpectExec("INSERT INTO lisk_counter").WillReturnResult(sqlmock.NewResult(17, 1))
			db.ExpectExec("INSERT INTO worker_activetask").
				WithArgs(17, "Indexer", nil, 9, contracts.PriorityDefault, nil, nil, sqlmock.AnyArg(), sqlmock.AnyArg()).
				WillReturnError(failure)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, db := queueSQLFixture(t)
			failure := errors.New("worker transaction failed")
			db.ExpectBegin()
			db.ExpectExec("INSERT INTO worker_taskdata").WillReturnResult(sqlmock.NewResult(9, 1))
			tc.set(db, failure)
			db.ExpectRollback()
			got, err := store.Enqueue(t.Context(), &contracts.EnqueueRequest{TaskClass: "Indexer", Data: "{}"})
			if got != nil || !errors.Is(err, failure) {
				t.Fatalf("enqueue = %+v, %v; want the storage error retained", got, err)
			}
		})
	}
}

func TestMySQLQueueLeaseReturnsOnlyThisCallsAcquisitions(t *testing.T) {
	store, db := queueSQLFixture(t)
	db.ExpectBegin()
	db.ExpectQuery("FROM worker_activetask WHERE leaseOwner IS NULL AND leaseExpires IS NULL AND taskClass IN").
		WithArgs("Indexer", 2).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(21))
	db.ExpectExec("UPDATE worker_activetask SET leaseOwner.*WHERE leaseOwner IS NULL AND leaseExpires IS NULL").
		WithArgs("node", sqlmock.AnyArg(), 21).WillReturnResult(sqlmock.NewResult(0, 1))
	db.ExpectQuery("FROM worker_activetask WHERE leaseExpires < .* AND taskClass IN").
		WithArgs(sqlmock.AnyArg(), "Indexer", 1).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(22))
	db.ExpectExec("UPDATE worker_activetask SET leaseOwner.*WHERE leaseExpires <").
		WithArgs("node", sqlmock.AnyArg(), sqlmock.AnyArg(), 22).WillReturnResult(sqlmock.NewResult(0, 1))
	columns := []string{"id", "taskClass", "leaseOwner", "leaseExpires", "failureCount", "dataID", "failureTime", "priority", "objectPHID", "containerPHID", "dateCreated", "dateModified", "data"}
	db.ExpectQuery("WHERE t.id IN .* AND t.leaseOwner = .* AND t.leaseExpires >").
		WithArgs(21, 22, "node", sqlmock.AnyArg(), 2).WillReturnRows(sqlmock.NewRows(columns).
		AddRow(21, "Indexer", "node", 65, 0, 7, nil, 200, "PHID-OBJECT-21", "PHID-CONTAINER-8", 10, 11, "{}").
		AddRow(22, "Indexer", "node", 65, 3, 8, 29, 400, nil, nil, 10, 35, `{"retry":true}`))
	db.ExpectCommit()
	got, err := store.Lease(t.Context(), 2, "node", []string{"Indexer"})
	if err != nil || len(got) != 2 {
		t.Fatalf("lease = %+v, %v; want two acquired tasks", got, err)
	}
	if got[0].ID != 21 || got[0].ObjectPHID != "PHID-OBJECT-21" || got[0].ContainerPHID != "PHID-CONTAINER-8" || got[0].LeaseOwner != "node" {
		t.Fatalf("new task = %+v", got[0])
	}
	if got[1].ID != 22 || got[1].FailureTime == nil || *got[1].FailureTime != 29 || got[1].Data != `{"retry":true}` || got[1].LeaseExpires == nil || *got[1].LeaseExpires != 65 {
		t.Fatalf("retried task = %+v", got[1])
	}
}

func TestMySQLQueueEmptyLeaseUsesDefaultLimit(t *testing.T) {
	store, db := queueSQLFixture(t)
	db.ExpectBegin()
	db.ExpectQuery("WHERE leaseOwner IS NULL AND leaseExpires IS NULL").WithArgs(1).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	db.ExpectQuery("WHERE leaseExpires <").WithArgs(sqlmock.AnyArg(), 1).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	db.ExpectCommit()
	if got, err := store.Lease(t.Context(), 0, "node", nil); err != nil || len(got) != 0 {
		t.Fatalf("empty lease = %+v, %v", got, err)
	}
}

type queueRecentEpoch struct{}

func (queueRecentEpoch) Match(value driver.Value) bool {
	epoch, ok := value.(int64)
	return ok && epoch >= time.Now().Unix()-10 && epoch <= time.Now().Unix()+10
}

func TestMySQLQueuePreservesArchiveTransition(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result int
		run    func(*MySQLStore, *testing.T) (*contracts.ArchivedTask, error)
		dur    int64
	}{
		{"complete", contracts.ResultSuccess, func(s *MySQLStore, t *testing.T) (*contracts.ArchivedTask, error) {
			return s.Complete(t.Context(), 7, 12)
		}, 12},
		{"cancel", contracts.ResultCancelled, func(s *MySQLStore, t *testing.T) (*contracts.ArchivedTask, error) {
			return s.Cancel(t.Context(), 7)
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, db := queueSQLFixture(t)
			db.ExpectBegin()
			rows := sqlmock.NewRows([]string{"id", "taskClass", "leaseOwner", "leaseExpires", "failureCount", "dataID", "failureTime", "priority", "objectPHID", "containerPHID", "dateCreated", "dateModified"}).
				AddRow(7, "Parent", "node", 99, 1, 9, 47, 2500, "PHID-TEST-7", "PHID-GROUP-8", 10, 14)
			db.ExpectQuery("FROM worker_activetask WHERE id =").WithArgs(7).WillReturnRows(rows)
			db.ExpectExec("INSERT INTO worker_archivetask").
				WithArgs(7, "Parent", "node", 99, 1, 9, 2500, "PHID-TEST-7", "PHID-GROUP-8", tc.result, tc.dur, 10, queueRecentEpoch{}, queueRecentEpoch{}).
				WillReturnResult(sqlmock.NewResult(0, 1))
			db.ExpectExec("DELETE FROM worker_activetask WHERE id =").WithArgs(7).WillReturnResult(sqlmock.NewResult(0, 1))
			db.ExpectCommit()
			got, err := tc.run(store, t)
			if err != nil || got == nil {
				t.Fatalf("archive = %+v, %v", got, err)
			}
			if got.ID != 7 || got.Result != tc.result || got.Duration != tc.dur || got.ArchivedEpoch == nil || got.FailureTime == nil || *got.FailureTime != 47 {
				t.Fatalf("archive fields = %+v", got)
			}
		})
	}
}

func TestMySQLQueueReadModels(t *testing.T) {
	store, db := queueSQLFixture(t)
	db.ExpectPing()
	if err := store.Ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	db.ExpectQuery("COUNT.*FROM worker_activetask$").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(4))
	db.ExpectQuery("COUNT.*FROM worker_activetask WHERE leaseOwner IS NOT NULL").
		WithArgs(queueRecentEpoch{}).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	db.ExpectQuery("COUNT.*FROM worker_archivetask$").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))
	db.ExpectQuery("COUNT.*FROM worker_activetask WHERE failureCount > 0").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	if got, err := store.Stats(t.Context()); err != nil || !reflect.DeepEqual(got, &contracts.QueueStats{ActiveCount: 4, LeasedCount: 2, ArchivedCount: 3, FailedCount: 1}) {
		t.Fatalf("queue stats = %+v, %v", got, err)
	}
	db.ExpectQuery("WHERE t.id =").WithArgs(9).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	if got, err := store.GetTask(t.Context(), 9); err != nil || got != nil {
		t.Fatalf("absent task = %+v, %v", got, err)
	}

	db.ExpectQuery("FROM worker_activetask t ORDER BY t.priority ASC, t.id ASC LIMIT").
		WithArgs(100, 6).WillReturnRows(sqlmock.NewRows([]string{"id", "taskClass", "leaseOwner", "leaseExpires", "failureCount", "dataID", "failureTime", "priority", "objectPHID", "containerPHID", "dateCreated", "dateModified"}).
		AddRow(3, "Indexer", nil, nil, 0, 8, nil, 10, nil, nil, 10, 12))
	if got, err := store.ListActive(t.Context(), 0, 6); err != nil || len(got) != 1 || got[0].ID != 3 || got[0].LeaseExpires != nil || got[0].Data != "" {
		t.Fatalf("active page = %+v, %v", got, err)
	}
}
