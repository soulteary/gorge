package search

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/search/engine"
	"github.com/soulteary/gorge/go/internal/search/projection"
)

func TestProjectionStartupChecksConfiguredSchema(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	target := projection.Target{BackendID: "es", GenerationID: "g1"}
	cfg := &ProjectionConfig{
		Namespace: "default", ControlDSN: "fixture", Targets: []projection.Target{target},
		Rebuild: true, SourceScan: &SourceScanConfig{}, Deliveries: []ProjectionBackend{{Target: target}},
	}
	for _, table := range []string{
		"inbox", "revision", "head", "delivery", "source_job", "source_shard", "rebuild", "rebuild_check",
	} {
		mock.ExpectQuery("FROM search_projection_" + table + " LIMIT 0").
			WillReturnRows(sqlmock.NewRows([]string{"namespace"})).RowsWillBeClosed()
	}
	mock.ExpectClose()
	ingress, gotDB, err := openProjection(t.Context(), cfg, testToken, func(driver, dsn string) (*sql.DB, error) {
		if driver != "mysql" || dsn != "fixture" {
			t.Fatalf("connection arguments = %q, %q", driver, dsn)
		}
		return db, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotDB != db || ingress.Namespace != cfg.Namespace || ingress.Rebuilder == nil || ingress.Inspector == nil {
		t.Fatalf("unexpected ingress: %#v", ingress)
	}
	cfg.Targets[0].GenerationID = "changed"
	if len(ingress.Targets) != 1 || ingress.Targets[0] != target {
		t.Fatalf("configured targets were not snapshotted: %#v", ingress.Targets)
	}
	if err := gotDB.Close(); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestProjectionStartupClosesDatabaseOnSchemaFailure(t *testing.T) {
	for _, tc := range []struct {
		name      string
		configure func(*ProjectionConfig)
		queryErr  bool
		want      string
	}{
		{"source scan without rebuild", func(c *ProjectionConfig) { c.SourceScan = &SourceScanConfig{} }, false, "requires opt-in rebuild"},
		{"rebuild without delivery", func(c *ProjectionConfig) { c.Rebuild = true }, false, "requires bound delivery"},
		{"schema unavailable", func(*ProjectionConfig) {}, true, "database or schema unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			cfg := &ProjectionConfig{ControlDSN: "fixture", Namespace: "default", Targets: []projection.Target{{BackendID: "es", GenerationID: "g1"}}}
			tc.configure(cfg)
			if tc.queryErr {
				mock.ExpectQuery("FROM search_projection_inbox LIMIT 0").WillReturnError(errors.New("missing schema"))
			}
			mock.ExpectClose()
			ingress, gotDB, err := openProjection(t.Context(), cfg, testToken, func(string, string) (*sql.DB, error) { return db, nil })
			if ingress != nil || gotDB != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("open = (%v, %v, %v), want %q", ingress, gotDB, err, tc.want)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestProjectionStartupRejectsInvalidConfigBeforeProbes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mutate   func(*ProjectionConfig)
		wantOpen bool
	}{
		{"invalid namespace", func(c *ProjectionConfig) { c.Namespace = "bad/name" }, false},
		{"no targets", func(c *ProjectionConfig) { c.Targets = nil }, false},
		{"invalid DSN", func(*ProjectionConfig) {}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opened := false
			cfg := &ProjectionConfig{ControlDSN: "fixture", Namespace: "default", Targets: []projection.Target{{BackendID: "es", GenerationID: "g1"}}}
			tc.mutate(cfg)
			_, _, err := openProjection(t.Context(), cfg, testToken, func(string, string) (*sql.DB, error) {
				opened = true
				return nil, errors.New("invalid DSN")
			})
			if err == nil || opened != tc.wantOpen {
				t.Fatalf("error = %v, opened = %v, want opened = %v", err, opened, tc.wantOpen)
			}
		})
	}
}

func shadowIndexFixture(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body string
		switch req.URL.Path {
		case "/":
			body = `{"version":{"number":"8.12.0"}}`
		case "/shadow/_settings":
			body = `{"shadow":{"settings":{"index":{"uuid":"physical-123"}}}}`
		case "/shadow/_mapping":
			body = `{"shadow":{"mappings":{"properties":{"_gorge":{"properties":{"namespace":{"type":"keyword"},"generation":{"type":"keyword"},"hash":{"type":"keyword"},"deleted":{"type":"boolean"}}}}}}}`
		default:
			t.Errorf("unexpected projection endpoint %s", req.URL.Path)
			http.NotFound(w, req)
			return
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func TestProjectionDeliveryBindsPhysicalGeneration(t *testing.T) {
	target := projection.Target{BackendID: "es", GenerationID: "g1"}
	backend := engine.BackendDef{
		Type: "elasticsearch", Hosts: []string{shadowIndexFixture(t)}, Index: "shadow",
		Version: 8, Options: map[string]string{"projection": "true"},
	}
	cfg := &ProjectionConfig{Namespace: "default", Targets: []projection.Target{target}, Deliveries: []ProjectionBackend{{Target: target, Backend: backend}}}
	raw, err := json.Marshal(struct {
		Backend engine.BackendDef
		UUID    string
	}{Backend: backend, UUID: "physical-123"})
	if err != nil {
		t.Fatal(err)
	}
	hashBytes := sha256.Sum256(raw)
	hash := hex.EncodeToString(hashBytes[:])

	for _, tc := range []struct {
		name, storedUUID string
	}{
		{"first start", "physical-123"}, {"index recreated", "other-physical-index"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			mock.ExpectBegin()
			mock.ExpectExec("INSERT INTO search_projection_target").
				WithArgs("default", "es", "g1", hash, "physical-123").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery("SELECT configHash,indexUUID FROM search_projection_target").
				WithArgs("default", "es", "g1").WillReturnRows(sqlmock.NewRows([]string{"configHash", "indexUUID"}).AddRow(hash, tc.storedUUID))
			accepted := tc.storedUUID == "physical-123"
			if accepted {
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			workers, err := PrepareProjectionDelivery(t.Context(), cfg, nil, db)
			if accepted {
				checkBoundWorker(t, workers, target, err)
			} else if len(workers) != 0 || err == nil || !strings.Contains(err.Error(), "configuration changed") {
				t.Fatalf("changed UUID returned workers %v and error %v", workers, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func checkBoundWorker(t *testing.T, workers []*projection.Worker, target projection.Target, err error) {
	t.Helper()
	if err != nil || len(workers) != 1 {
		t.Fatalf("workers = %v, error = %v", workers, err)
	}
	worker := workers[0]
	if worker.Target != target || worker.Namespace != "default" || worker.Writer == nil || !strings.HasPrefix(worker.Owner, "search-") {
		t.Fatalf("unexpected worker: %#v", worker)
	}
}
