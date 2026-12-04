package integrations

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/platform/conduitclient"
)

const factFixtureClass = "OpenTasks"

func serveFactPage(t *testing.T, page FactPage) *conduitclient.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var params map[string]any
		if r.URL.Path != "/api/integration.fact" || json.Unmarshal([]byte(r.FormValue("params")), &params) != nil {
			http.Error(w, "unexpected request", 400)
			return
		}
		var result any
		switch params["phase"] {
		case "catalog":
			result = []string{factFixtureClass}
		case "scan":
			if params["className"] != factFixtureClass || params["position"] != "10:1" {
				t.Errorf("scan request = %#v", params)
				http.Error(w, "unexpected cursor", 400)
				return
			}
			result = page
		default:
			http.Error(w, "unexpected phase", 400)
			return
		}
		if err := json.NewEncoder(w).Encode(map[string]any{"result": result}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	return conduitclient.NewBounded(server.URL, "fixture-token", 1024*1024)
}

func expectFactCursor(mock sqlmock.Sqlmock) {
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO fact_cursor").WithArgs(factFixtureClass).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT position FROM fact_cursor.*FOR UPDATE").WithArgs(factFixtureClass).
		WillReturnRows(sqlmock.NewRows([]string{"position"}).AddRow("10:1"))
}

func TestFactProjectionCommitsDatapointsAndCursorTogether(t *testing.T) {
	writeFailure := errors.New("datapoint write failed")
	for _, tc := range []struct {
		name    string
		wantErr error
	}{{"committed page", nil}, {"failed page", writeFailure}} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := mockIntegrationStore(t)
			project := "PHID-PROJ-example"
			const task = "PHID-TASK-example"
			point := Fact{Key: "open", Object: task, Dimension: &project, Value: "-9", Epoch: 100}
			source := serveFactPage(t, FactPage{Next: "10:2", Objects: []FactObject{{PHID: task, Facts: []Fact{point}}}})
			expectFactCursor(mock)
			mock.ExpectExec("INSERT INTO fact_objectdimension").WithArgs(task).WillReturnResult(sqlmock.NewResult(21, 1))
			mock.ExpectExec("DELETE FROM fact_intdatapoint").WithArgs(21).WillReturnResult(sqlmock.NewResult(0, 2))
			mock.ExpectExec("INSERT INTO fact_keydimension").WithArgs("open").WillReturnResult(sqlmock.NewResult(2, 1))
			mock.ExpectExec("INSERT INTO fact_objectdimension").WithArgs(project).WillReturnResult(sqlmock.NewResult(31, 1))
			row := mock.ExpectExec("INSERT INTO fact_intdatapoint").WithArgs(2, 21, 31, "-9", 100)
			if tc.wantErr != nil {
				row.WillReturnError(tc.wantErr)
				mock.ExpectRollback()
			} else {
				row.WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec("UPDATE fact_cursor SET position=").WithArgs("10:2", factFixtureClass).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			}
			if err := ProjectFacts(t.Context(), store.DB, source); !errors.Is(err, tc.wantErr) {
				t.Fatalf("projected page returned %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestFactProjectionLeavesCursorWhenSourceIsExhaustedOrStale(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		objects    []FactObject
	}{
		{name: "exhausted source"}, {name: "stale source", want: "did not advance", objects: []FactObject{{PHID: "PHID-TASK-example"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := mockIntegrationStore(t)
			source := serveFactPage(t, FactPage{Next: "10:1", Objects: tc.objects})
			expectFactCursor(mock)
			mock.ExpectRollback()
			err := ProjectFacts(t.Context(), store.DB, source)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("source returned %v, want %q", err, tc.want)
			}
		})
	}
}
