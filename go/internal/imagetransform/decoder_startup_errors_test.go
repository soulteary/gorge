package imagetransform

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDecoderStartupValidatesLimitsAndPolicyBeforeExecution(t *testing.T) {
	dir := t.TempDir()
	for _, test := range []struct {
		name, policy, want string
		concurrency        int
		timeout            time.Duration
	}{
		{"zero concurrency", dir, "invalid image execution limits", 0, time.Second},
		{"excess concurrency", dir, "invalid image execution limits", 9, time.Second},
		{"negative timeout", dir, "invalid image execution limits", 1, -time.Second},
		{"excess timeout", dir, "invalid image execution limits", 1, 11 * time.Second},
		{"missing policy path", "", "image policy directory is required", 1, time.Second},
	} {
		t.Run(test.name, func(t *testing.T) {
			if service, err := New("unused-decoder", test.policy, test.concurrency, test.timeout); service != nil || err == nil || err.Error() != test.want {
				t.Fatalf("New = %v, %v; want %q", service, err, test.want)
			}
		})
	}
	if service, err := New("unused-decoder", dir, 1, time.Second); service != nil || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("New with no policy.xml = %v, %v; want missing policy error", service, err)
	}
}

func TestDecoderStartupRejectsUnexpectedCodecFormat(t *testing.T) {
	dir := t.TempDir()
	writeDecoderFixture(t, dir, "policy.xml", []byte("<policymap/>"), 0600)
	writeDecoderFixture(t, dir, "encoded.jpg", codecFixture(t, "jpeg", 1, 1, 1), 0600)
	script := `#!/bin/sh
if [ "$1" = '-version' ]; then printf 'fixture decoder\n'; exit 0; fi
for arg do last=$arg; done
case "$last" in
  info:) printf 'JPEG 1 1 1\n';;
  png:-) cat "$MAGICK_CONFIGURE_PATH/encoded.jpg";;
  *) exit 2;;
esac
`
	decoder := writeDecoderFixture(t, dir, "decoder", []byte(script), 0700)
	service, err := New(decoder, dir, 1, 5*time.Second)
	if service != nil || err == nil || !strings.Contains(err.Error(), "required image codec invalid: png") {
		t.Fatalf("misconfigured codec startup = %v, %v", service, err)
	}
}
