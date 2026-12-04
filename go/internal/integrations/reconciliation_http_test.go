package integrations

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
)

func TestIntegrationHTTPReconcilesInboundReceiptBeforeCommit(t *testing.T) {
	for _, tc := range []struct {
		name, payload, response string
		status                  int
	}{
		{"verified", `{"subject":"fixture"}`, `{"result":{"state":"done"},"error_code":null,"error_info":null}`, http.StatusOK},
		{"not verified", `{"subject":"fixture"}`, `{"result":{"state":"unknown"},"error_code":null,"error_info":null}`, http.StatusConflict},
		{"Conduit rejected", `{"subject":"fixture"}`, `{"result":null,"error_code":"ERR-UNKNOWN","error_info":"no receipt"}`, http.StatusConflict},
		{"invalid stored payload", `{`, "", http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := mockIntegrationStore(t)
			r := Resolution{
				Domain: "inbound", ID: strings.Repeat("a", 64), Digest: strings.Repeat("b", 64),
				State: "done", Operator: "operator", Evidence: "confirmed fixture receipt",
			}
			conduit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				assertConduitReconciliation(t, req, r)
				if _, err := io.WriteString(w, tc.response); err != nil {
					t.Error(err)
				}
			}))
			defer conduit.Close()
			app := fiber.New()
			New(Config{Token: "local-contract", ConduitURI: conduit.URL, ConduitToken: "test-token"}, store).Register(app)
			expectInboxReconciliation(mock, r, tc.payload, tc.status == http.StatusOK)
			request, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			got := integrationResponse(t, app, http.MethodPost, "/resolve", string(request), tc.status)
			assertIntegrationResolutionResponse(t, got, tc.status)
		})
	}
}

func assertConduitReconciliation(t *testing.T, req *http.Request, expected Resolution) {
	t.Helper()
	if req.Method != http.MethodPost || req.URL.Path != "/api/integration.inbound" {
		t.Errorf("unexpected Conduit request %s %s", req.Method, req.URL.Path)
	}
	if err := req.ParseForm(); err != nil {
		t.Error(err)
		return
	}
	var params struct {
		EventID, Phase, Evidence string
	}
	if err := json.Unmarshal([]byte(req.Form.Get("params")), &params); err != nil {
		t.Error(err)
		return
	}
	if params.EventID != expected.ID || params.Phase != "reconcile" || params.Evidence != expected.Evidence {
		t.Errorf("reconciliation params = %#v", params)
	}
}

func expectInboxReconciliation(mock sqlmock.Sqlmock, r Resolution, payload string, committed bool) {
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT digest,state,payload FROM gorge_integration_inbox.*FOR UPDATE").
		WithArgs(r.ID).WillReturnRows(sqlmock.NewRows([]string{"digest", "state", "payload"}).AddRow(r.Digest, "unknown", []byte(payload)))
	mock.ExpectExec("INSERT INTO gorge_integration_resolution").
		WithArgs(r.Domain, r.ID, r.Digest, r.State, r.Operator, r.Evidence, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
	if committed {
		mock.ExpectExec("UPDATE gorge_integration_inbox SET state='done'").
			WithArgs(sqlmock.AnyArg(), r.ID).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
	} else {
		mock.ExpectRollback()
	}
}

func assertIntegrationResolutionResponse(t *testing.T, got string, status int) {
	t.Helper()
	want := "ERR_RECONCILIATION"
	if status == http.StatusOK {
		want = `"state":"done"`
	}
	if !strings.Contains(got, want) {
		t.Fatalf("resolution response %s lacks %q", got, want)
	}
}

func TestIntegrationHTTPRejectsMalformedResolutionAndUnavailableDiagnostics(t *testing.T) {
	store, mock := mockIntegrationStore(t)
	app := fiber.New()
	New(Config{Token: "local-contract"}, store).Register(app)
	for _, invalid := range []string{"{", `{"domain":"inbound","id":"incomplete"}`} {
		integrationResponse(t, app, http.MethodPost, "/resolve", invalid, http.StatusBadRequest)
	}
	internal := errors.New("internal driver details")
	mock.ExpectQuery("SELECT kind,state,COUNT.*gorge_integration_effect").WillReturnError(internal)
	usage := integrationResponse(t, app, http.MethodGet, "/usage", "", http.StatusServiceUnavailable)
	if strings.Contains(usage, internal.Error()) {
		t.Fatalf("usage leaked an internal error: %s", usage)
	}
}
