package mailer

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

	"github.com/soulteary/gorge/go/internal/contracts"
	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

func newNativeDeliveryApp(delivery *DeliveryService) *fiber.App {
	app := httpx.New(httpx.Config{}).App()
	RegisterRoutes(app, &Deps{Token: "fixture", Delivery: delivery})
	return app
}

func nativeDeliveryResponse(t *testing.T, app *fiber.App, route, body string, status int) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/mailer/"+route, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Service-Token", "fixture")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != status {
		t.Fatalf("%s returned %d %s, want %d: %v", route, resp.StatusCode, raw, status, err)
	}
	return string(raw)
}

func TestNativeDeliveryRoutesRejectIncompleteSnapshots(t *testing.T) {
	app := newNativeDeliveryApp(&DeliveryService{})
	for _, tc := range []struct{ route, body, want string }{
		{"deliver", "{", "invalid delivery request"},
		{"deliver", "{}", "invalid delivery snapshot"},
		{"prepare", "{}", "invalid prepared snapshot"},
		{"execute", `{"deliveryID":"fixture"}`, "invalid execution request"},
		{"cancel", "{}", "invalid delivery identity"},
	} {
		body := nativeDeliveryResponse(t, app, tc.route, tc.body, http.StatusBadRequest)
		if !strings.Contains(body, tc.want) {
			t.Errorf("%s: returned %s, want %q", tc.route, body, tc.want)
		}
	}
}

func TestNativeDeliveryExecuteReusesStoredSnapshotAndReportsUnavailableStore(t *testing.T) {
	service, mock, adapter := mailDeliveryStore(t)
	app := newNativeDeliveryApp(service)
	request := newDeliveryRequest()
	input, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	load := func() *sqlmock.ExpectedQuery {
		return mock.ExpectQuery("SELECT payload FROM gorge_mail_delivery").WithArgs(request.DeliveryID)
	}
	body := `{"deliveryID":"` + request.DeliveryID + `","allowSend":true}`
	load().WillReturnError(sql.ErrNoRows)
	nativeDeliveryResponse(t, app, "execute", body, http.StatusServiceUnavailable)
	load().WillReturnRows(sqlmock.NewRows([]string{"payload"}).AddRow("{"))
	nativeDeliveryResponse(t, app, "execute", body, http.StatusServiceUnavailable)
	load().WillReturnRows(sqlmock.NewRows([]string{"payload"}).AddRow(input))
	prior := contracts.MailDeliveryResult{DeliveryID: request.DeliveryID, State: "accepted", Revision: 2, Attempt: 1}
	expectDeliveryLock(t, mock, request, prior, 0, false)
	mock.ExpectCommit()
	response := nativeDeliveryResponse(t, app, "execute", body, http.StatusOK)
	if !strings.Contains(response, `"state":"accepted"`) || adapter.calls.Load() != 0 {
		t.Fatalf("stored accepted delivery = %s, provider calls = %d", response, adapter.calls.Load())
	}
}

func TestNativeDeliveryPrepareAndCancelExposeConflictAndStoreErrors(t *testing.T) {
	service, mock, _ := mailDeliveryStore(t)
	app := newNativeDeliveryApp(service)
	request := newDeliveryRequest()
	input, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	prior := contracts.MailDeliveryResult{DeliveryID: request.DeliveryID, State: "prepared", Revision: 1}
	for _, route := range []string{"deliver", "prepare"} {
		expectDeliveryLock(t, mock, request, prior, 0, true)
		mock.ExpectRollback()
		nativeDeliveryResponse(t, app, route, string(input), http.StatusConflict)
		mock.ExpectBegin().WillReturnError(errors.New("test DB outage"))
		nativeDeliveryResponse(t, app, route, string(input), http.StatusServiceUnavailable)
	}
	cancel := `{"deliveryID":"` + request.DeliveryID + `"}`
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT state,revision,attempt,result FROM gorge_mail_delivery").WithArgs(request.DeliveryID).
		WillReturnRows(sqlmock.NewRows([]string{"state", "revision", "attempt", "result"}).AddRow("accepted", 3, 1, "{}"))
	mock.ExpectRollback()
	nativeDeliveryResponse(t, app, "cancel", cancel, http.StatusConflict)
	mock.ExpectBegin().WillReturnError(errors.New("test DB outage"))
	nativeDeliveryResponse(t, app, "cancel", cancel, http.StatusServiceUnavailable)
}
