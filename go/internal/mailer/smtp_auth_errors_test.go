package mailer

import (
	"context"
	"errors"
	"net/textproto"
	"testing"
	"time"
)

func TestSMTPAuthenticationRejectionNeverSendsEnvelope(t *testing.T) {
	steps := []smtpFixtureStep{
		{"EHLO", "250-fixture\r\n250 AUTH PLAIN"},
		{"AUTH PLAIN ", "535 authentication rejected"},
		{"*", "501 authentication canceled"},
		{"QUIT", "221 goodbye"},
	}
	adapter, outcome := startSMTPPhaseFixture(t, steps)
	adapter.user, adapter.password = "fixture-user", "fixture-password"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	id, err := adapter.Send(ctx, testMessage())
	var retry *SafeRetryError
	var response *textproto.Error
	if id != "" || !errors.As(err, &retry) || !retry.Backend || !errors.As(err, &response) || response.Code != 535 {
		t.Fatalf("SMTP authentication = %q, %v; want retryable backend authentication error", id, err)
	}
	if err := <-outcome; err != nil {
		t.Fatal(err)
	}
}

func TestSMTPCancelledBeforeDialIsSafeToRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	adapter := &smtpAdapter{host: "127.0.0.1", port: 1}
	id, err := adapter.Send(ctx, testMessage())
	if id != "" || !CanRetry(err) || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled SMTP submission = %q, %v", id, err)
	}
}
