package integrations

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
)

func TestIntegrationEffectReportsDurableStateWithoutResubmission(t *testing.T) {
	const payload = `{"id":"sms-1","target":"sms","method":"POST","to":"+15550100000","text":"fixture message"}`
	const secret = "fixture-side-effect-key"
	target := Target{Type: "twilio", URL: "https://fixture.example.test", User: "fixture-user", Secret: secret}
	request := Request{ID: "sms-1", Target: "sms", Method: "POST", To: "+15550100000", Text: "fixture message"}
	hash, err := request.Hash(target)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, stored, state, want string
		status                    int
	}{
		{"identity conflict", "different", "prepared", "ERR_IDENTITY_CONFLICT", http.StatusConflict},
		{"ambiguous outcome", hash, "submitting", "ERR_OUTCOME_UNKNOWN", http.StatusConflict},
		{"database unavailable", "", "", "ERR_STORE", http.StatusServiceUnavailable},
		{"replay committed receipt", hash, "accepted", "fixture-receipt", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := mockIntegrationStore(t)
			expectDurableEffectState(mock, hash, tc.stored, tc.state)
			service := New(Config{Token: "local-contract", Targets: map[string]Target{"sms": target}}, store)
			service.HTTP.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
				t.Error("stored state caused a remote resubmission")
				return nil, errors.New("unexpected provider call")
			})
			app := fiber.New()
			service.Register(app)
			response := integrationResponse(t, app, http.MethodPost, "/effect", payload, tc.status)
			if !strings.Contains(response, tc.want) || strings.Contains(response, secret) || strings.Contains(response, "internal fixture failure") {
				t.Fatalf("effect response = %q, want %s without private diagnostics", response, tc.want)
			}
		})
	}
}

func expectDurableEffectState(mock sqlmock.Sqlmock, incoming, stored, state string) {
	if state == "" {
		mock.ExpectBegin().WillReturnError(errors.New("internal fixture failure"))
		return
	}
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO gorge_integration_effect").WithArgs("sms-1", incoming, "twilio", sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT digest,state,result,httpStatus").WithArgs("sms-1").
		WillReturnRows(sqlmock.NewRows([]string{"digest", "state", "result", "status"}).AddRow(stored, state, []byte(`{"sid":"fixture-receipt"}`), http.StatusCreated))
	mock.ExpectRollback()
}
