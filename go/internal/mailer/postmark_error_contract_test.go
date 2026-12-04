package mailer

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestPostmarkClassifiesAcceptanceBodyWithoutRetryingUnknownDelivery(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
		permanent        bool
	}{
		{"malformed", "{", "parse response", false},
		{"inactive recipient", `{"ErrorCode":406,"Message":"disabled"}`, "inactive recipient", true},
		{"unrecognized code", `{"ErrorCode":599,"Message":"unexpected"}`, "error 599", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: providerTransport(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})}
			id, err := httpAdapterForTest(t, "postmark", client).Send(t.Context(), testMessage())
			if id != "" || err == nil || !strings.Contains(err.Error(), tc.want) || IsPermanent(err) != tc.permanent || CanRetry(err) {
				t.Fatalf("provider result id=%q error=%v permanent=%t", id, err, IsPermanent(err))
			}
		})
	}
}
