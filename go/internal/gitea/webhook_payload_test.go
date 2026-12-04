package gitea

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

func deliverTestWebhook(t *testing.T, delivery, event, body string) (int, []string) {
	t.Helper()
	sink := &recordingSink{}
	server := httpx.New(httpx.Config{})
	RegisterRoutes(server.App(), &Deps{Sink: sink, WebhookSecret: "secret", BaseURL: "https://git.example.com"})
	mac := hmac.New(sha256.New, []byte("secret"))
	_, _ = mac.Write([]byte(body))
	req := httptest.NewRequest(http.MethodPost, "/webhooks/gitea", strings.NewReader(body))
	req.Header.Set("X-Gitea-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	req.Header.Set("X-Gitea-Delivery", delivery)
	req.Header.Set("X-Gitea-Event", event)
	resp, err := server.App().Test(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, sink.tasks
}

func TestSignedWebhookRejectsInvalidDelivery(t *testing.T) {
	for _, tc := range []struct{ name, delivery, event, body string }{
		{"missing delivery", "", "issues", "{}"},
		{"missing event", "delivery-1", "", "{}"},
		{"malformed JSON", "delivery-1", "issues", "{"},
		{"unsupported event", "delivery-1", "ping", "{}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, tasks := deliverTestWebhook(t, tc.delivery, tc.event, tc.body)
			if status != http.StatusBadRequest || len(tasks) != 0 {
				t.Fatalf("delivery returned %d and tasks %v", status, tasks)
			}
		})
	}
}

func TestSignedPushLinksTasksFromAllCommits(t *testing.T) {
	const body = `{"commits":[{"message":"Fix T17","url":"https://git.example.com/o/r/commit/1"},{"message":"Handle T42 and T17","url":"https://git.example.com/o/r/commit/2"}]}`
	status, tasks := deliverTestWebhook(t, "delivery-push", "push", body)
	if status != http.StatusOK || !slices.Equal(tasks, []string{"T17", "T42"}) {
		t.Fatalf("delivery returned %d and tasks %v", status, tasks)
	}
}
