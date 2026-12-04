package mailer

import (
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/soulteary/gorge/go/internal/contracts"
)

func TestMailgunSubmitsRawAttachmentsAndRequiresMessageID(t *testing.T) {
	for _, test := range []struct {
		name, response, wantID, wantError string
	}{
		{"acceptance", `{"id":"provider-17"}`, "provider-17", ""},
		{"invalid response", "{", "", "parse response"},
		{"missing receipt", `{"message":"queued"}`, "", "no message id"},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &http.Client{Transport: providerTransport(func(req *http.Request) (*http.Response, error) {
				checkMailgunRequest(t, req)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(test.response))}, nil
			})}
			msg := &contracts.EmailMessage{
				From:    contracts.Address{Address: "sender@example.test"},
				To:      []contracts.Address{{Address: "to@example.test"}},
				CC:      []contracts.Address{{Address: "cc@example.test"}},
				ReplyTo: &contracts.Address{Address: "reply@example.test"},
				Subject: "multipart", TextBody: "plain", HTMLBody: "<b>html</b>",
				Headers:     []contracts.Header{{Name: "X-Thread", Value: "case-17"}},
				Attachments: []contracts.Attachment{{Filename: "a.txt", Data: "SGVsbG8="}},
			}
			id, err := httpAdapterForTest(t, "mailgun", client).Send(t.Context(), msg)
			if id != test.wantID {
				t.Fatalf("message ID = %q, want %q", id, test.wantID)
			}
			if test.wantError == "" && err != nil || test.wantError != "" && (err == nil || !strings.Contains(err.Error(), test.wantError) || CanRetry(err)) {
				t.Fatalf("Send returned %v, want %q without promising a retry", err, test.wantError)
			}
		})
	}
}

func checkMailgunRequest(t *testing.T, req *http.Request) {
	t.Helper()
	user, password, auth := req.BasicAuth()
	if !auth || user != "api" || password != "test" || req.Method != http.MethodPost || req.URL.Path != "/v2/example.com/messages" {
		t.Error("provider request did not preserve expected method, path and authentication")
	}
	media, args, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
	if err != nil || media != "multipart/form-data" {
		t.Errorf("invalid content type: %s, %v", media, err)
		return
	}
	form, err := multipart.NewReader(req.Body, args["boundary"]).ReadForm(1 << 20)
	if err != nil {
		t.Error(err)
		return
	}
	defer func() { _ = form.RemoveAll() }()
	want := map[string][]string{
		"from": {"sender@example.test"}, "to": {"to@example.test"}, "cc": {"cc@example.test"},
		"h:Reply-To": {"reply@example.test"}, "subject": {"multipart"}, "text": {"plain"},
		"html": {"<b>html</b>"}, "h:X-Thread": {"case-17"},
	}
	if !reflect.DeepEqual(form.Value, want) {
		t.Errorf("multipart fields = %+v, want %+v", form.Value, want)
	}
	checkMailgunAttachment(t, form.File["attachment"])
}

func checkMailgunAttachment(t *testing.T, attachments []*multipart.FileHeader) {
	t.Helper()
	if len(attachments) != 1 || attachments[0].Filename != "a.txt" {
		t.Errorf("multipart attachments = %+v", attachments)
		return
	}
	file, err := attachments[0].Open()
	if err != nil {
		t.Error(err)
		return
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(file)
	if err != nil || string(raw) != "Hello" {
		t.Errorf("multipart attachment = %q, %v", raw, err)
	}
}
