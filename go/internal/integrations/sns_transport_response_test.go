package integrations

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSNSProviderDecodesPublishResponse(t *testing.T) {
	for _, tc := range []struct {
		name, xml, body, wantError string
	}{
		{"message id", "<PublishResponse><PublishResult><MessageId>fixture-123</MessageId></PublishResult></PublishResponse>", `{"messageID":"fixture-123"}`, ""},
		{"missing id", "<PublishResponse><PublishResult/></PublishResponse>", "", "invalid SNS response"},
		{"malformed XML", "<PublishResponse>", "", "invalid SNS response"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				checkSNSPublishRequest(t, r)
				_, _ = io.WriteString(w, tc.xml)
			}))
			defer endpoint.Close()
			target := Target{Type: "sns", URL: endpoint.URL, User: "fixture-key", Secret: "fixture-secret", Region: "us-east-1"}
			body, code, err := Send(t.Context(), endpoint.Client(), target, Request{To: "+15550100000", Text: "test message"})
			if code != http.StatusOK || string(body) != tc.body {
				t.Fatalf("provider response = %d %q %v", code, body, err)
			}
			if tc.wantError == "" && err != nil || tc.wantError != "" && (err == nil || err.Error() != tc.wantError) {
				t.Fatalf("provider error = %v, want %q", err, tc.wantError)
			}
		})
	}
}

func checkSNSPublishRequest(t *testing.T, r *http.Request) {
	t.Helper()
	if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		t.Errorf("provider request = %s, %v", r.Method, r.Header)
	}
	if authorization := r.Header.Get("Authorization"); !strings.Contains(authorization, "Credential=fixture-key/") || !strings.Contains(authorization, "/us-east-1/sns/aws4_request") {
		t.Errorf("SNS request lacks correctly scoped signature: %q", authorization)
	}
	if err := r.ParseForm(); err != nil {
		t.Error(err)
		return
	}
	if r.PostForm.Get("Action") != "Publish" || r.PostForm.Get("PhoneNumber") != "+15550100000" || r.PostForm.Get("Message") != "test message" {
		t.Errorf("provider form = %v", r.PostForm)
	}
}
