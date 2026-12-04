package handlers

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/soulteary/gorge/go/internal/worker"
)

func TestMailDeliveryCallDistinguishesConflictFromUnavailableReceipt(t *testing.T) {
	for _, tc := range []struct {
		name, path, body, want string
		status                 int
		cancelRace, permanent  bool
	}{
		{"cancel race", "/cancel", "{}", "cancellation", http.StatusConflict, true, false},
		{"identity collision", "/prepare", "{}", "immutable mail delivery collision", http.StatusConflict, false, true},
		{"service unavailable", "/execute", "{}", "HTTP 503", http.StatusServiceUnavailable, false, false},
		{"malformed receipt", "/execute", "{", "unexpected end", http.StatusOK, false, false},
		{"missing delivery ID", "/execute", `{"data":{"state":"accepted"}}`, "invalid mail delivery result", http.StatusOK, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodPost || req.URL.Path != tc.path || req.Header.Get("X-Service-Token") != "fixture" {
					t.Errorf("unexpected mail delivery request %s %s", req.Method, req.URL.Path)
				}
				w.WriteHeader(tc.status)
				if _, err := io.WriteString(w, tc.body); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			got, err := mailDeliveryCall(t.Context(), server.URL+tc.path, "fixture", mailRef{MailID: 17, DeliveryID: "mail/fixture"})
			verifyDeliveryCallError(t, err, tc.want, tc.cancelRace, tc.permanent)
			if got != nil {
				t.Fatalf("invalid receipt became a delivery result: %+v", got)
			}
		})
	}
}

func verifyDeliveryCallError(t *testing.T, err error, want string, cancelRace, permanent bool) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("delivery error = %v, want %q", err, want)
	}
	var terminal *worker.PermanentError
	if errors.Is(err, errMailCancellationRace) != cancelRace || errors.As(err, &terminal) != permanent {
		t.Fatalf("delivery error had incorrect terminal classification: %v", err)
	}
}

func TestMailDeliveryCallRejectsInvalidRequestBeforeConnecting(t *testing.T) {
	if _, err := mailDeliveryCall(t.Context(), "http://[", "fixture", mailRef{}); err == nil {
		t.Fatal("invalid endpoint accepted")
	}
	if _, err := mailDeliveryCall(t.Context(), "http://127.0.0.1:1", "fixture", make(chan int)); err == nil || !strings.Contains(err.Error(), "unsupported type") {
		t.Fatalf("invalid payload error = %v", err)
	}
}
