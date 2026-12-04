package integrations

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
)

func TestProviderHTTPRoutesValidateOperationsBeforeConnecting(t *testing.T) {
	service := New(Config{Token: "local-contract", Targets: map[string]Target{
		"github": {Type: "github", URL: "https://api.github.com"},
		"twilio": {Type: "twilio", URL: "https://api.twilio.com/2010-04-01"},
	}}, Store{})
	service.HTTP.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("an invalid operation reached the provider")
		return nil, errors.New("unexpected provider call")
	})
	app := fiber.New()
	service.Register(app)
	for _, tc := range []struct {
		route, body, code string
		status            int
	}{
		{"/auth", "{", "ERR_BAD_REQUEST", http.StatusBadRequest},
		{"/auth", `{"target":"missing"}`, "ERR_DISABLED", http.StatusUnprocessableEntity},
		{"/auth", `{"target":"github","operation":"token"}`, "ERR_BAD_REQUEST", http.StatusBadRequest},
		{"/read", "{", "ERR_BAD_REQUEST", http.StatusBadRequest},
		{"/read", `{"target":"twilio","method":"GET"}`, "ERR_DISABLED", http.StatusUnprocessableEntity},
		{"/read", `{"target":"github","method":"GET","path":"user"}`, "ERR_BAD_REQUEST", http.StatusBadRequest},
		{"/effect", "{", "ERR_BAD_REQUEST", http.StatusBadRequest},
		{"/effect", `{"target":"missing"}`, "ERR_DISABLED", http.StatusUnprocessableEntity},
		{"/effect", `{"target":"github","method":"GET"}`, "use the fresh read endpoint", http.StatusBadRequest},
		{"/effect", `{"id":"invalid-sms","target":"twilio","method":"POST","text":"message"}`, "invalid operation", http.StatusBadRequest},
		{"/resolve", "{}", "invalid reconciliation", http.StatusBadRequest},
	} {
		body := integrationResponse(t, app, http.MethodPost, tc.route, tc.body, tc.status)
		if !strings.Contains(body, tc.code) {
			t.Errorf("%s returned %s, want %q", tc.route, body, tc.code)
		}
	}
}

func TestProviderHTTPRoutesReportSuccessAndUnavailableOutcomes(t *testing.T) {
	service := New(Config{Token: "local-contract", Targets: map[string]Target{
		"github": {Type: "github", URL: "https://api.github.com"},
	}}, Store{})
	service.HTTP.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/login/oauth/access_token":
			if err := req.ParseForm(); err != nil {
				return nil, err
			}
			if req.Form.Get("code") == "expired" {
				return nil, errors.New("private authentication diagnostic")
			}
			return providerFixtureResponse(`{"access_token":"fixture-token"}`), nil
		case "/user":
			return providerFixtureResponse(`{"login":"fixture-user"}`), nil
		case "/users":
			return nil, errors.New("private read diagnostic")
		default:
			return nil, errors.New("unrecognized provider route")
		}
	})
	app := fiber.New()
	service.Register(app)
	for _, tc := range []struct {
		route, body, contains string
		status                int
	}{
		{"/auth", `{"target":"github","operation":"token","params":{"client_id":"app","client_secret":"fixture","code":"valid"}}`, "fixture-token", http.StatusOK},
		{"/auth", `{"target":"github","operation":"token","params":{"client_id":"app","client_secret":"fixture","code":"expired"}}`, "authentication result unavailable", http.StatusBadGateway},
		{"/read", `{"target":"github","method":"GET","principal":"fixture","path":"user","secret":"fixture"}`, "fixture-user", http.StatusOK},
		{"/read", `{"target":"github","method":"GET","principal":"fixture","path":"users","secret":"fixture"}`, "read unavailable", http.StatusBadGateway},
	} {
		body := integrationResponse(t, app, http.MethodPost, tc.route, tc.body, tc.status)
		if !strings.Contains(body, tc.contains) || strings.Contains(body, "private") {
			t.Errorf("%s returned unexpected response: %s", tc.route, body)
		}
	}
}

func providerFixtureResponse(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}
}

func TestIntegrationCapacityRequiresAllThreeLedgerTables(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"complete", ""}, {"missing ledger", "capacity schema incomplete"}, {"scan error", "converting driver.Value"}, {"interrupted rows", "read interrupted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := mockIntegrationStore(t)
			rows := sqlmock.NewRows([]string{"TABLE_NAME", "DATA_LENGTH", "INDEX_LENGTH"}).AddRow("gorge_integration_effect", 120, 250)
			switch tc.name {
			case "complete":
				rows.AddRow("gorge_integration_inbox", 10, 20).AddRow("gorge_integration_resolution", 4, 5)
			case "scan error":
				rows.AddRow("gorge_integration_inbox", "invalid", 20)
			case "interrupted rows":
				rows.RowError(0, errors.New("read interrupted"))
			}
			mock.ExpectQuery("SELECT TABLE_NAME,COALESCE").WillReturnRows(rows).RowsWillBeClosed()
			capacity, err := store.Capacity(context.Background())
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("capacity returned %v, want %q", err, tc.want)
				}
				return
			}
			if err != nil || len(capacity) != 3 || capacity[0].ApproximateIndexBytes != 250 {
				t.Fatalf("unexpected allocated capacity: %+v, %v", capacity, err)
			}
		})
	}
}
