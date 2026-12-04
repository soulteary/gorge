package integrations

import (
	"database/sql"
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

func integrationResponse(t *testing.T, app *fiber.App, method, path, body string, wantStatus int) string {
	t.Helper()
	req := httptest.NewRequest(method, "/api/integrations"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Service-Token", "local-contract")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != wantStatus {
		t.Fatalf("%s %s = %d with %s, want %d", method, path, resp.StatusCode, raw, wantStatus)
	}
	return string(raw)
}

func TestIntegrationInboxHTTPReportsAcceptanceConflictAndReadback(t *testing.T) {
	store, mock := mockIntegrationStore(t)
	app := fiber.New()
	New(Config{Token: "local-contract", Inbound: []string{"postmark"}}, store).Register(app)
	const body = `{"provider":"postmark","postmark":{"To":"to@example.test","From":"from@example.test","MessageID":"postmark-id","TextBody":"fixture"}}`
	var request Intake
	if err := json.Unmarshal([]byte(body), &request); err != nil {
		t.Fatal(err)
	}
	m, err := Normalize(request)
	if err != nil {
		t.Fatal(err)
	}
	hash, raw, err := digest(m)
	if err != nil {
		t.Fatal(err)
	}
	id, _, err := digest([]string{"postmark", "postmark-id", "to@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, stored, wantCode string
		status                 int
	}{
		{"accepted", hash, `"state":"accepted"`, 200}, {"conflict", "another-digest", `ERR_IDENTITY_CONFLICT`, 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock.ExpectBegin()
			mock.ExpectExec("INSERT INTO gorge_integration_inbox").WithArgs(id, hash, "postmark", raw, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery("SELECT digest FROM gorge_integration_inbox.*FOR UPDATE").WithArgs(id).
				WillReturnRows(sqlmock.NewRows([]string{"digest"}).AddRow(tc.stored))
			if tc.status == 200 {
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			result := integrationResponse(t, app, http.MethodPost, "/inbound", body, tc.status)
			if !strings.Contains(result, tc.wantCode) {
				t.Fatalf("HTTP result %s lacks %q", result, tc.wantCode)
			}
		})
	}
	mock.ExpectQuery("SELECT state,due,attempts,digest FROM gorge_integration_inbox").WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"state", "due", "attempts", "digest"}).AddRow("pending", 123, 2, hash))
	status := integrationResponse(t, app, http.MethodGet, "/inbound?id="+id, "", 200)
	if !strings.Contains(status, `"attempts":2`) || !strings.Contains(status, hash) {
		t.Fatalf("inbound state = %s", status)
	}
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{http.MethodGet, "/inbound", "", 400},
		{http.MethodPost, "/inbound", "{", 400},
		{http.MethodPost, "/inbound", `{"provider":"mailgun"}`, 422},
		{http.MethodPost, "/inbound", `{"provider":"postmark","postmark":{}}`, 400},
	} {
		integrationResponse(t, app, tc.method, tc.path, tc.body, tc.status)
	}
}

func TestIntegrationStatusHTTPReturnsBoundedDiagnostics(t *testing.T) {
	store, mock := mockIntegrationStore(t)
	app := fiber.New()
	New(Config{Token: "local-contract", Inbound: []string{"postmark"}, InboxRetentionDays: 31, Targets: map[string]Target{"mail": {Type: "sns"}}}, store).Register(app)
	capabilities := integrationResponse(t, app, http.MethodGet, "/capabilities", "", 200)
	if !strings.Contains(capabilities, `"inboxRetentionDays":31`) || !strings.Contains(capabilities, `"mail":"sns"`) {
		t.Fatalf("capabilities = %s", capabilities)
	}
	mock.ExpectQuery("SELECT COUNT.*gorge_integration_effect").WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	mock.ExpectQuery("SELECT COALESCE.*gorge_integration_inbox").WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"unknown", "pending", "due"}).AddRow(1, 3, 1))
	health := integrationResponse(t, app, http.MethodGet, "/health", "", 200)
	if !strings.Contains(health, `"unknownEffects":2`) || !strings.Contains(health, `"pendingInbound":3`) {
		t.Fatalf("health = %s", health)
	}
	mock.ExpectQuery("SELECT COUNT.*gorge_integration_effect").WillReturnError(errors.New("driver unavailable"))
	if body := integrationResponse(t, app, http.MethodGet, "/health", "", 503); strings.Contains(body, "driver unavailable") {
		t.Fatalf("health exposed driver error: %s", body)
	}
	mock.ExpectQuery("SELECT kind,state,COUNT.*gorge_integration_effect").
		WillReturnRows(sqlmock.NewRows([]string{"kind", "state", "count"}).AddRow("sns", "accepted", 5)).RowsWillBeClosed()
	mock.ExpectQuery("SELECT provider,state,COUNT.*gorge_integration_inbox").
		WillReturnRows(sqlmock.NewRows([]string{"provider", "state", "count"}).AddRow("postmark", "pending", 3)).RowsWillBeClosed()
	usage := integrationResponse(t, app, http.MethodGet, "/usage", "", 200)
	if !strings.Contains(usage, `"kind":"inbound:postmark"`) || !strings.Contains(usage, `"count":5`) {
		t.Fatalf("usage = %s", usage)
	}
	mock.ExpectQuery("SELECT state,result,httpStatus,digest,updated FROM gorge_integration_effect").WithArgs("fixture-id").
		WillReturnRows(sqlmock.NewRows([]string{"state", "result", "httpStatus", "digest", "updated"}).AddRow("accepted", []byte(`{"messageID":"remote"}`), 202, "stable-digest", 50))
	if effect := integrationResponse(t, app, http.MethodGet, "/effect?id=fixture-id", "", 200); !strings.Contains(effect, `"messageID":"remote"`) {
		t.Fatalf("effect status = %s", effect)
	}
	mock.ExpectQuery("SELECT state,result,httpStatus,digest,updated FROM gorge_integration_effect").WithArgs("missing").WillReturnError(sql.ErrNoRows)
	integrationResponse(t, app, http.MethodGet, "/effect?id=missing", "", 404)
}
