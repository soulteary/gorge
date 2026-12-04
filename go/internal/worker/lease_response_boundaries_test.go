package worker

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type queueFixtureTransport func(*http.Request) (*http.Response, error)

func (f queueFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLeaseDoesNotReturnTasksFromMalformedQueueReply(t *testing.T) {
	for _, test := range []struct {
		name, body, want string
		status           int
	}{
		{"not JSON", "unexpected gateway response", "unmarshal (status 502)", http.StatusBadGateway},
		{"wrong task shape", `{"data":{"id":17}}`, "unmarshal data", http.StatusOK},
		{"null task", `{"data":[null]}`, "contains a null task", http.StatusOK},
		{"excess tasks", `{"data":[{"id":17},{"id":18}]}`, "exceeds requested capacity", http.StatusOK},
		{"no envelope error", `{}`, "queue returned HTTP 503", http.StatusServiceUnavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := NewClient("https://queue.example", "fixture")
			client.httpClient.Transport = queueFixtureTransport(func(req *http.Request) (*http.Response, error) {
				if req.Header.Get("X-Lease-Owner") != client.LeaseOwner() || req.URL.Path != "/api/queue/lease" || req.Method != http.MethodPost {
					t.Error("request omitted lease identity or used an unexpected route")
				}
				return &http.Response{StatusCode: test.status, Body: io.NopCloser(strings.NewReader(test.body))}, nil
			})
			tasks, err := client.Lease(t.Context(), 1, []string{"FixtureWorker"})
			if tasks != nil || err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("lease = %+v, %v; want %q and no tasks", tasks, err, test.want)
			}
		})
	}
}

func TestActiveTaskRequiresMatchingIdentityAndLeaseExpiry(t *testing.T) {
	for _, test := range []struct {
		name, response string
		status         int
		want           error
	}{
		{"wrong task", `{"data":{"id":18,"leaseExpires":1800000000}}`, http.StatusOK, nil},
		{"no lease expiry", `{"data":{"id":17}}`, http.StatusOK, nil},
		{"missing task", `{"error":{"code":"ERR_NOT_FOUND","message":"task no longer active"}}`, http.StatusNotFound, ErrTaskNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := NewClient("https://queue.example", "fixture")
			client.httpClient.Transport = queueFixtureTransport(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: test.status, Body: io.NopCloser(strings.NewReader(test.response))}, nil
			})
			task, err := client.ActiveTask(t.Context(), 17)
			if task != nil || err == nil {
				t.Fatalf("active task = %+v, %v; want rejected response", task, err)
			}
			if test.want != nil && !errors.Is(err, test.want) {
				t.Fatalf("active task = %v, want %v", err, test.want)
			}
		})
	}
}
