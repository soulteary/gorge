package mailer

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/soulteary/gorge/go/internal/contracts"
)

func TestPostmarkSendsOptionalHeadersAndReplyToWithHTML(t *testing.T) {
	message := testMessage()
	message.CC = []contracts.Address{{Address: "copy@example.test"}}
	message.ReplyTo = &contracts.Address{Address: "reply@example.test"}
	message.HTMLBody = "<p>fixture content</p>"
	message.Headers = append(message.Headers, contracts.Header{Name: "X-Trace-Id", Value: "fixture"})
	client := &http.Client{Transport: providerTransport(func(req *http.Request) (*http.Response, error) {
		var payload struct {
			Cc, ReplyTo, HtmlBody string
			Headers               []contracts.Header
		}
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload.Cc != "copy@example.test" || payload.ReplyTo != "reply@example.test" || payload.HtmlBody != message.HTMLBody {
			t.Fatalf("missing optional fields: %+v", payload)
		}
		if len(payload.Headers) == 0 || payload.Headers[len(payload.Headers)-1].Name != "X-Trace-Id" || payload.Headers[len(payload.Headers)-1].Value != "fixture" {
			t.Fatalf("serialized headers = %+v", payload.Headers)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ErrorCode":0,"MessageID":"fixture-id"}`))}, nil
	})}
	if id, err := httpAdapterForTest(t, "postmark", client).Send(t.Context(), message); err != nil || id != "fixture-id" {
		t.Fatalf("Postmark returned %q, %v", id, err)
	}
}
