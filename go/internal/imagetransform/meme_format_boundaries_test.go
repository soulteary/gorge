package imagetransform

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMemeUsesFormatSpecificDecoderArguments(t *testing.T) {
	for _, tc := range []struct {
		format, policy, flag string
		frames               int
	}{
		{"gif", "legacy-preserve", "-coalesce", 2},
		{"jpeg", "legacy-static", "-quality", 1},
	} {
		t.Run(tc.format, func(t *testing.T) {
			dir := t.TempDir()
			const decoder = `#!/bin/sh
for arg do last=$arg; done
case "$last" in
  info:) cat "$MAGICK_CONFIGURE_PATH/info";;
  *:-)
    printf '%s\n' "$@" > "$MAGICK_CONFIGURE_PATH/encoding-arguments"
    cat "$MAGICK_CONFIGURE_PATH/output";;
  *) exit 2;;
esac
`
			binary := writeDecoderFixture(t, dir, "codec", []byte(decoder), 0700)
			file := codecFixture(t, tc.format, 160, 100, tc.frames)
			metadata := "IMAGE 160 100 1\n"
			if tc.frames > 1 {
				metadata = "IMAGE 160 100 2\n"
			}
			writeDecoderFixture(t, dir, "info", []byte(metadata), 0600)
			writeDecoderFixture(t, dir, "output", file, 0600)
			service := &Service{Binary: binary, PolicyDir: dir, Timeout: 5 * time.Second, slots: make(chan struct{}, 1)}
			if err := service.SetMemeFont(nil); err != nil {
				t.Fatal(err)
			}
			result, err := service.Meme(t.Context(), file, "Fixture", "", tc.policy)
			if err != nil || result.Info.MimeType != "image/"+tc.format || result.Info.Frames != tc.frames {
				t.Fatalf("format result = %+v, %v", result.Info, err)
			}
			args, err := os.ReadFile(filepath.Join(dir, "encoding-arguments"))
			if err != nil || !strings.Contains("\n"+string(args), "\n"+tc.flag+"\n") || !strings.HasSuffix(string(args), tc.format+":-\n") {
				t.Fatalf("decoder arguments = %q, %v", args, err)
			}
		})
	}
}
