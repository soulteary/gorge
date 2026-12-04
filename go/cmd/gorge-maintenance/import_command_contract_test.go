package main

import (
	"bytes"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/maintenance/cleanup"
)

func TestMaintenanceImportValidatesAllSchemasBeforeWriting(t *testing.T) {
	open, mock := maintenanceDatabaseFixture(t)
	first := maintenancePolicy("cache.general")
	second := maintenancePolicy("cache.markup")
	filename := writeMaintenanceExport(t, first, second)
	expectCacheSchema(mock)
	unavailable := errors.New("another collector schema unavailable")
	mock.ExpectQuery("SELECT @@global.read_only").WillReturnError(unavailable)
	mock.ExpectClose()
	var output bytes.Buffer
	err := runMaintenance([]string{"import", filename}, &output, open, nil)
	if !errors.Is(err, unavailable) || output.Len() != 0 {
		t.Fatalf("import returned %v and output %q", err, output.String())
	}
}

func TestMaintenanceImportReportsOnlyCommittedCollectorUpdates(t *testing.T) {
	for _, tc := range []struct {
		name     string
		writeErr error
	}{
		{"committed", nil},
		{"write rejected", errors.New("policy write unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			open, mock := maintenanceDatabaseFixture(t)
			p := maintenancePolicy("cache.general")
			filename := writeMaintenanceExport(t, p)
			expectCacheSchema(mock)
			expectMaintenanceImport(mock, p, tc.writeErr)
			mock.ExpectClose()
			var output bytes.Buffer
			err := runMaintenance([]string{"import", filename}, &output, open, nil)
			if !errors.Is(err, tc.writeErr) {
				t.Fatalf("import returned %v, want %v", err, tc.writeErr)
			}
			if tc.writeErr == nil && strings.TrimSpace(output.String()) != `{"imported":"cache.general"}` {
				t.Fatalf("committed import output = %q", output.String())
			}
			if tc.writeErr != nil && output.Len() != 0 {
				t.Fatalf("rejected import output = %q", output.String())
			}
		})
	}
}

func maintenancePolicy(id string) cleanup.Policy {
	return cleanup.Policy{
		ID: id, Mode: "retention_seconds", RetentionSeconds: 3600, IntervalSeconds: 60,
		BatchRows: 10, BatchTimeoutMS: 300, RunSeconds: 2, RunRows: 20, Revision: "fixture-v1",
	}
}

func writeMaintenanceExport(t *testing.T, policies ...cleanup.Policy) string {
	t.Helper()
	export := cleanup.Export{Version: 1, GuardEnabled: true, Policies: policies}
	body, err := json.Marshal(export)
	if err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(filename, body, 0600); err != nil {
		t.Fatal(err)
	}
	return filename
}

func expectCacheSchema(mock sqlmock.Sqlmock) {
	expectCacheSchemaValue(mock, "SELECT @@global.read_only", 0)
	expectCacheSchemaValue(mock, "SELECT ENGINE FROM information_schema.TABLES", "InnoDB", "gorge_gc_control")
	expectCacheSchemaValue(mock, "SELECT ENGINE FROM information_schema.TABLES", "InnoDB", "cache_general")
	expectCacheSchemaValue(mock, "COLUMN_NAME='collectorID'", 1, "gorge_gc_control")
	expectCacheSchemaValue(mock, "COLUMN_NAME='id'", 1, "cache_general")
	expectCacheSchemaValue(mock, "COLUMN_NAME='IS_VISIBLE'", 0)
	expectCacheSchemaValue(mock, "SUB_PART IS NULL", 1, "cache_general", "cacheCreated")
	expectCacheSchemaValue(mock, "SELECT DATA_TYPE", "bigint", "cache_general", "cacheCreated")
	mock.ExpectQuery("EXPLAIN DELETE FROM `cache_general`").WithArgs(sqlmock.AnyArg(), 100).
		WillReturnRows(sqlmock.NewRows([]string{"key", "type"}).AddRow("cache_created", "range")).RowsWillBeClosed()
}

func expectCacheSchemaValue(mock sqlmock.Sqlmock, query string, value any, args ...driver.Value) {
	mock.ExpectQuery(query).WithArgs(args...).WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(value))
}

func expectMaintenanceImport(mock sqlmock.Sqlmock, p cleanup.Policy, writeErr error) {
	mock.ExpectBegin()
	mock.ExpectExec("INSERT IGNORE INTO gorge_gc_control").WithArgs(p.ID, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectMaintenanceStatus(mock, p.ID)
	update := mock.ExpectExec("UPDATE gorge_gc_control SET policyJSON").WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), p.ID)
	if writeErr != nil {
		update.WillReturnError(writeErr)
		mock.ExpectRollback()
		return
	}
	update.WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
}
