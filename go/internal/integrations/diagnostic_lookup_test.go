package integrations

import (
	"database/sql"
	"net/http"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
)

func TestIntegrationStatusLookupsRejectMissingIdentityAndUnknownRecords(t *testing.T) {
	store, mock := mockIntegrationStore(t)
	app := fiber.New()
	New(Config{Token: "local-contract"}, store).Register(app)
	for _, path := range []string{"/effect", "/inbound"} {
		body := integrationResponse(t, app, http.MethodGet, path, "", http.StatusBadRequest)
		if !strings.Contains(body, "identity required") {
			t.Fatalf("%s without an identity returned %s", path, body)
		}
	}
	mock.ExpectQuery("SELECT state,due,attempts,digest FROM gorge_integration_inbox").WithArgs("absent").WillReturnError(sql.ErrNoRows)
	body := integrationResponse(t, app, http.MethodGet, "/inbound?id=absent", "", http.StatusNotFound)
	if !strings.Contains(body, "ERR_NOT_FOUND") {
		t.Fatalf("missing inbound record returned %s", body)
	}
}

func TestIntegrationStatusLookupsReturnPersistedMetadata(t *testing.T) {
	store, mock := mockIntegrationStore(t)
	app := fiber.New()
	New(Config{Token: "local-contract"}, store).Register(app)
	mock.ExpectQuery("SELECT state,due,attempts,digest FROM gorge_integration_inbox").WithArgs("ledger-inbound").
		WillReturnRows(sqlmock.NewRows([]string{"state", "due", "attempts", "digest"}).AddRow("retry", 200, 3, "inbox-digest"))
	body := integrationResponse(t, app, http.MethodGet, "/inbound?id=ledger-inbound", "", http.StatusOK)
	if !strings.Contains(body, `"state":"retry"`) || !strings.Contains(body, `"attempts":3`) || !strings.Contains(body, `"digest":"inbox-digest"`) {
		t.Fatalf("inbox metadata = %s", body)
	}
}
