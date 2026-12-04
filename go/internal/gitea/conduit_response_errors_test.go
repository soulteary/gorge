package gitea

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type conduitFixtureTransport func(*http.Request) (*http.Response, error)

func (f conduitFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestConduitSinkDoesNotPostUntilSearchSucceeded(t *testing.T) {
	for _, test := range []struct {
		name, body, want string
		status           int
	}{
		{"non-JSON response", "fixture private response", "invalid envelope", 503},
		{"API rejection", `{"result":null,"error_code":"ERR","error_info":"fixture private response"}`, "conduit rejected transaction.search", 200},
		{"non-success status", `{"error_code":null}`, "conduit returned HTTP 502", 502},
		{"invalid result", `{"result":[],"error_code":null}`, "decode conduit result", 200},
	} {
		t.Run(test.name, func(t *testing.T) {
			var requests int
			client := &http.Client{Transport: conduitFixtureTransport(func(req *http.Request) (*http.Response, error) {
				requests++
				if req.URL.Path != "/api/transaction.search" {
					t.Error("received a mutation before confirming search state")
				}
				return &http.Response{StatusCode: test.status, Body: io.NopCloser(strings.NewReader(test.body))}, nil
			})}
			sink := NewConduitSink("https://conduit.example", "fixture-api", "", client)
			posted, err := sink.Append(t.Context(), "T17", Event{DeliveryID: "fixture-delivery"})
			if posted || requests != 1 || err == nil || !strings.Contains(err.Error(), test.want) || strings.Contains(err.Error(), "private response") {
				t.Fatalf("append = %t, %v, requests = %d; want one failed search", posted, err, requests)
			}
		})
	}
}

func TestConduitSinkPreservesTransportFailure(t *testing.T) {
	failure := errors.New("transport unavailable")
	client := &http.Client{Transport: conduitFixtureTransport(func(*http.Request) (*http.Response, error) {
		return nil, failure
	})}
	sink := NewConduitSink("https://conduit.example", "fixture-api", "", client)
	if posted, err := sink.Append(t.Context(), "T17", Event{DeliveryID: "fixture-delivery"}); posted || !errors.Is(err, failure) {
		t.Fatalf("append = %t, %v; want original transport error", posted, err)
	}
}
