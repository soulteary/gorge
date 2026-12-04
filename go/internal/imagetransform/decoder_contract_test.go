package imagetransform

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeDecoderFixture(t *testing.T, root, name string, data []byte, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func codecFixture(t *testing.T, format string, width, height, frames int) []byte {
	t.Helper()
	var buf bytes.Buffer
	var err error
	bounds := image.Rect(0, 0, width, height)
	switch format {
	case "png":
		err = png.Encode(&buf, image.NewNRGBA(bounds))
	case "jpeg":
		err = jpeg.Encode(&buf, image.NewNRGBA(bounds), nil)
	case "gif":
		sequence := &gif.GIF{}
		for i := 0; i < frames; i++ {
			sequence.Image = append(sequence.Image, image.NewPaletted(bounds, color.Palette{color.Black, color.White}))
			sequence.Delay = append(sequence.Delay, 5)
		}
		err = gif.EncodeAll(&buf, sequence)
	}
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDecoderStartsOnlyWhenEveryRequiredCodecWorks(t *testing.T) {
	dir := t.TempDir()
	writeDecoderFixture(t, dir, "policy.xml", []byte("<policymap/>"), 0600)
	for _, format := range []string{"png", "jpeg", "gif"} {
		writeDecoderFixture(t, dir, format, codecFixture(t, format, 1, 1, 1), 0600)
	}
	webp, err := os.ReadFile("testdata/source.webp")
	if err != nil {
		t.Fatal(err)
	}
	writeDecoderFixture(t, dir, "webp", webp, 0600)
	const decoder = `#!/bin/sh
if [ "$1" = '-version' ]; then printf '%s\n' 'fixture decoder 1'; exit 0; fi
for arg do last=$arg; done
case "$last" in
  info:) printf '%s\n' 'IMAGE 1 1 1';;
  *:-) cat "$MAGICK_CONFIGURE_PATH/${last%:-}";;
  *) exit 2;;
esac
`
	binary := writeDecoderFixture(t, dir, "decoder", []byte(decoder), 0700)
	service, err := New(binary, dir, 1, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256([]byte("<policymap/>fixture decoder 1\n"))
	if service.BackendRevision != fmt.Sprintf("imagemagick-%x", want[:8]) || service.MemeFont == nil {
		t.Fatalf("decoder revision = %s", service.BackendRevision)
	}
	if err = service.Ready(); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(dir, "webp")); err != nil {
		t.Fatal(err)
	}
	if service, err = New(binary, dir, 1, 10*time.Second); service != nil || err == nil || !strings.Contains(err.Error(), "required image codec unavailable: webp") {
		t.Fatalf("startup with missing codec = %v, %v", service, err)
	}
}

func TestDecoderProbeClassifiesMetadataAndProcessFailures(t *testing.T) {
	data := codecFixture(t, "png", 64, 40, 1)
	for _, tc := range []struct {
		name, metadata, diagnostic, code string
		frames                           int
	}{
		{name: "static", metadata: "PNG 3 2 1", frames: 1},
		{name: "animated", metadata: "PNG 64 40 2", frames: 2},
		{name: "malformed metadata", metadata: "PNG 3 2", code: "ERR_INVALID_IMAGE"},
		{name: "invalid dimensions", metadata: "PNG x 2 1", code: "ERR_INVALID_IMAGE"},
		{name: "too many frames", metadata: "PNG 64 40 101", code: "ERR_TOO_LARGE"},
		{name: "decoder timeout", diagnostic: "time limit reached", code: "ERR_IMAGE_TIMEOUT"},
		{name: "decoder capacity", diagnostic: "cache resources exhausted", code: "ERR_TOO_LARGE"},
		{name: "decoder rejected", diagnostic: "bad image", code: "ERR_INVALID_IMAGE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			const reply = `#!/bin/sh
if [ -f "$MAGICK_CONFIGURE_PATH/diagnostic" ]; then
  cat "$MAGICK_CONFIGURE_PATH/diagnostic" >&2
  exit 1
fi
cat "$MAGICK_CONFIGURE_PATH/metadata"
`
			if tc.diagnostic == "" {
				writeDecoderFixture(t, dir, "metadata", []byte(tc.metadata+"\n"), 0600)
			} else {
				writeDecoderFixture(t, dir, "diagnostic", []byte(tc.diagnostic+"\n"), 0600)
			}
			binary := writeDecoderFixture(t, dir, "decoder", []byte(reply), 0700)
			s := &Service{Binary: binary, PolicyDir: dir, Timeout: 10 * time.Second, slots: make(chan struct{}, 1)}
			info, err := s.Probe(t.Context(), data)
			if tc.code != "" {
				var failure *Failure
				if !errors.As(err, &failure) || failure.Code != tc.code {
					t.Fatalf("probe error = %v, want %s", err, tc.code)
				}
				return
			}
			if err != nil || info.Width != 64 || info.Height != 40 || info.Frames != tc.frames || info.MimeType != "image/png" {
				t.Fatalf("probe = %+v, %v", info, err)
			}
		})
	}
}

func TestTransformChecksDecoderOutputAndGIFFramePolicy(t *testing.T) {
	for _, tc := range []struct {
		format, animation string
		frames            int
	}{
		{"png", "legacy-static", 1}, {"jpeg", "legacy-static", 1}, {"gif", "legacy-static", 1}, {"gif", "legacy-preserve", 2},
	} {
		t.Run(tc.format+"/"+tc.animation, func(t *testing.T) {
			dir := t.TempDir()
			const decoder = `#!/bin/sh
for arg do
  case "$arg" in */source) source=1;; esac
  case "$arg" in -coalesce) coalesce=1;; esac
  last=$arg
done
case "$last" in
  info:)
    if [ "${source:-}" = 1 ]; then cat "$MAGICK_CONFIGURE_PATH/input-info";
    else cat "$MAGICK_CONFIGURE_PATH/output-info"; fi;;
  *:-)
    printf '%s' "${coalesce:-0}" > "$MAGICK_CONFIGURE_PATH/coalesced"
    cat "$MAGICK_CONFIGURE_PATH/image-output";;
  *) exit 2;;
esac
`
			binary := writeDecoderFixture(t, dir, "decoder", []byte(decoder), 0700)
			inputFrames := 1
			if tc.format == "gif" {
				inputFrames = 2
			}
			input := codecFixture(t, tc.format, 64, 48, inputFrames)
			output := codecFixture(t, tc.format, 400, 400, tc.frames)
			writeDecoderFixture(t, dir, "input-info", []byte(fmt.Sprintf("IMAGE 64 48 %d\n", inputFrames)), 0600)
			writeDecoderFixture(t, dir, "output-info", []byte(fmt.Sprintf("IMAGE 400 400 %d\n", tc.frames)), 0600)
			writeDecoderFixture(t, dir, "image-output", output, 0600)
			s := &Service{Binary: binary, PolicyDir: dir, Timeout: 10 * time.Second, slots: make(chan struct{}, 1)}
			result, err := s.compute(t.Context(), input, "profile", tc.animation)
			if err != nil || result.Info.Width != 400 || result.Info.Height != 400 || result.Info.Frames != tc.frames || result.Digest != fmt.Sprintf("%x", sha256.Sum256(output)) {
				t.Fatalf("transform metadata = %+v, digest = %q, error = %v", result.Info, result.Digest, err)
			}
			mode, err := os.ReadFile(filepath.Join(dir, "coalesced"))
			if err != nil || (string(mode) == "1") != (tc.frames > 1) {
				t.Fatalf("coalesce = %q, %v", mode, err)
			}
			writeDecoderFixture(t, dir, "image-output", input, 0600)
			if _, err := s.compute(t.Context(), input, "profile", tc.animation); err == nil || !strings.Contains(err.Error(), "unexpected output dimensions") {
				t.Fatalf("unexpected dimensions returned %v", err)
			}
		})
	}
}
