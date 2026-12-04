package mailer

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

type smtpFixtureStep struct{ prefix, reply string }

func TestSMTPSubmissionClassifiesExplicitRejectionsByPhase(t *testing.T) {
	for _, tc := range []struct {
		name          string
		steps         []smtpFixtureStep
		permanent     bool
		rejectionCode int
	}{
		{"sender rejected", []smtpFixtureStep{{"EHLO", "250 test"}, {"MAIL", "550 sender invalid"}}, true, 550},
		{"recipient deferred", []smtpFixtureStep{{"EHLO", "250 test"}, {"MAIL", "250 ok"}, {"RCPT", "451 try later"}}, false, 451},
		{"data command rejected", []smtpFixtureStep{{"EHLO", "250 test"}, {"MAIL", "250 ok"}, {"RCPT", "250 ok"}, {"DATA", "554 content disabled"}}, true, 554},
		{"final data response rejected", []smtpFixtureStep{{"EHLO", "250 test"}, {"MAIL", "250 ok"}, {"RCPT", "250 ok"}, {"DATA", "354 send body"}, {".", "451 retry content"}}, false, 451},
	} {
		t.Run(tc.name, func(t *testing.T) {
			adapter, outcome := startSMTPPhaseFixture(t, tc.steps)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			id, err := adapter.Send(ctx, testMessage())
			var status *textproto.Error
			if id != "" || !errors.As(err, &status) || status.Code != tc.rejectionCode || IsPermanent(err) != tc.permanent || CanRetry(err) == tc.permanent {
				t.Fatalf("submission ID=%q err=%v want %d (permanent=%t)", id, err, tc.rejectionCode, tc.permanent)
			}
			if err := <-outcome; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSMTPStartTLSFailureStopsBeforeCredentialsAndEnvelope(t *testing.T) {
	adapter, outcome := startSMTPPhaseFixture(t, []smtpFixtureStep{{"EHLO", "250-test\r\n250 STARTTLS"}, {"STARTTLS", "454 try later"}})
	adapter.user, adapter.password = "fixture-user", "fixture-password"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	id, err := adapter.Send(ctx, testMessage())
	var retry *SafeRetryError
	if id != "" || !errors.As(err, &retry) || !retry.Backend {
		t.Fatalf("failed STARTTLS returned ID=%q err=%v", id, err)
	}
	if err := <-outcome; err != nil {
		t.Fatal(err)
	}
}

func startSMTPPhaseFixture(t *testing.T, steps []smtpFixtureStep) (*smtpAdapter, <-chan error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	outcome := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			outcome <- err
			return
		}
		defer func() { _ = conn.Close() }()
		outcome <- serveSMTPFixture(conn, steps)
	}()
	return &smtpAdapter{host: "127.0.0.1", port: ln.Addr().(*net.TCPAddr).Port}, outcome
}

func serveSMTPFixture(conn net.Conn, steps []smtpFixtureStep) error {
	if err := conn.SetDeadline(time.Now().Add(6 * time.Second)); err != nil {
		return err
	}
	if _, err := io.WriteString(conn, "220 fixture\r\n"); err != nil {
		return err
	}
	reader := textproto.NewReader(bufio.NewReader(conn))
	for _, step := range steps {
		if err := readSMTPFixtureCommand(reader, step.prefix); err != nil {
			return err
		}
		if _, err := io.WriteString(conn, step.reply+"\r\n"); err != nil {
			return err
		}
	}
	command, err := reader.ReadLine()
	if !errors.Is(err, io.EOF) {
		return fmt.Errorf("unexpected continuation after rejection: %q (%v)", command, err)
	}
	return nil
}

func readSMTPFixtureCommand(reader *textproto.Reader, prefix string) error {
	if prefix == "." {
		_, err := reader.ReadDotBytes()
		return err
	}
	command, err := reader.ReadLine()
	if err != nil {
		return err
	}
	if !strings.HasPrefix(command, prefix) {
		return fmt.Errorf("server received %q, want prefix %q", command, prefix)
	}
	return nil
}
