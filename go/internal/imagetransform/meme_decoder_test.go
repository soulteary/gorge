package imagetransform

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMemeDecoderReceivesRenderedOverlayAndVerifiesResult(t *testing.T) {
	dir := t.TempDir()
	const codec = `#!/bin/sh
for arg do last=$arg; done
case "$last" in
  info:) printf '%s\n' 'PNG 160 100 1';;
  png:-)
    test -s "$MAGICK_TEMPORARY_PATH/overlay.png" || exit 3
    cat "$MAGICK_TEMPORARY_PATH/overlay.png" > "$MAGICK_CONFIGURE_PATH/observed-overlay.png"
    cat "$MAGICK_CONFIGURE_PATH/fixture-output.png";;
  *) exit 2;;
esac
`
	binary := writeDecoderFixture(t, dir, "meme-decoder", []byte(codec), 0700)
	service := &Service{Binary: binary, PolicyDir: dir, Timeout: 10 * time.Second, slots: make(chan struct{}, 1)}
	input := codecFixture(t, "png", 160, 100, 1)
	writeDecoderFixture(t, dir, "fixture-output.png", input, 0600)
	if _, err := service.Meme(t.Context(), input, "Above", "Below", "legacy-static"); err == nil || !strings.Contains(err.Error(), "font unavailable") {
		t.Fatalf("missing font returned %v", err)
	}
	if err := service.SetMemeFont(nil); err != nil {
		t.Fatal(err)
	}
	result, err := service.Meme(t.Context(), input, "Above", "Below", "legacy-static")
	if err != nil || result.Info.Width != 160 || result.Info.Height != 100 || result.Info.Frames != 1 || result.Digest != fmt.Sprintf("%x", sha256.Sum256(input)) {
		t.Fatalf("render returned %+v, %v", result.Info, err)
	}
	if overlay, err := os.Stat(filepath.Join(dir, "observed-overlay.png")); err != nil || overlay.Size() == 0 {
		t.Fatalf("decoder did not receive an overlay: %v", err)
	}
	writeDecoderFixture(t, dir, "fixture-output.png", codecFixture(t, "png", 120, 100, 1), 0600)
	if _, err := service.Meme(t.Context(), input, "Above", "Below", "legacy-static"); err == nil || !strings.Contains(err.Error(), "invalid meme decoder output") {
		t.Fatalf("unexpected dimensions returned %v", err)
	}
}

func TestMemeRejectsBadPolicyBeforeInvokingDecoder(t *testing.T) {
	service := &Service{slots: make(chan struct{}, 1), Timeout: time.Second}
	if err := service.SetMemeFont(nil); err != nil {
		t.Fatal(err)
	}
	_, err := service.Meme(t.Context(), nil, "Fixture", "", "invalid")
	var failure *Failure
	if !errors.As(err, &failure) || failure.Code != "ERR_BAD_REQUEST" {
		t.Fatalf("malformed animation returned %v", err)
	}
}
