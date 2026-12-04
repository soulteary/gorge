package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/maintenance/cleanup"
)

func TestCollectorCommandRejectsMalformedOwnershipChanges(t *testing.T) {
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"resume", "cache.general"}, "resume <collector> <php|gorge>"},
		{[]string{"resume", "cache.general", "paused"}, "resume owner must be php or gorge"},
		{[]string{"pause"}, "pause <collector>"},
		{[]string{"dry-run", "cache.general", "extra"}, "dry-run <collector>"},
	} {
		var output bytes.Buffer
		err := runCollectorCommand(t.Context(), nil, test.args, json.NewEncoder(&output))
		if err == nil || !strings.Contains(err.Error(), test.want) || output.Len() != 0 {
			t.Fatalf("%v = %q, %v; want %q", test.args, output.String(), err, test.want)
		}
	}
}

func TestCollectorDryRunReturnsOnlyBoundedSample(t *testing.T) {
	open, mock := maintenanceDatabaseFixture(t)
	p := maintenancePolicy("cache.general")
	expectCacheSchema(mock)
	expectCollectorDryRunPolicy(t, mock, p)
	expectCacheSchemaValue(mock, "SELECT UNIX_TIMESTAMP", 7_200)
	mock.ExpectQuery("SELECT id FROM `cache_general`.*ORDER BY.*LIMIT").
		WithArgs(3_600, p.BatchRows).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(4).AddRow(9)).RowsWillBeClosed()
	mock.ExpectClose()
	var output bytes.Buffer
	err := runMaintenance([]string{"dry-run", p.ID}, &output, open, nil)
	if err != nil || strings.TrimSpace(output.String()) != `{"boundedSample":true,"collector":"cache.general","sampleIDs":[4,9]}` {
		t.Fatalf("dry-run = %s, %v", output.String(), err)
	}
}

func TestCollectorResumePropagatesInvalidSchemaBeforeOwnershipChange(t *testing.T) {
	open, mock := maintenanceDatabaseFixture(t)
	unavailable := errors.New("schema unavailable")
	mock.ExpectQuery("SELECT @@global.read_only").WillReturnError(unavailable)
	mock.ExpectClose()
	var output bytes.Buffer
	err := runMaintenance([]string{"resume", "cache.general", "gorge"}, &output, open, nil)
	if !errors.Is(err, unavailable) || output.Len() != 0 {
		t.Fatalf("resume = %q, %v", output.String(), err)
	}
}

func expectCollectorDryRunPolicy(t *testing.T, mock sqlmock.Sqlmock, p cleanup.Policy) {
	t.Helper()
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	mock.ExpectQuery("SELECT collectorID.*FROM gorge_gc_control").
		WithArgs(p.ID).WillReturnRows(sqlmock.NewRows(strings.Fields(maintenanceStateColumns)).
		AddRow(p.ID, "paused", 2, 3, string(data), hex.EncodeToString(sum[:]), "", 0, 0, 0, 0, 0, "idle", 0, ""))
}
