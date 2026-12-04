package imagetransform

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

func imageRouteResponse(t *testing.T, app *fiber.App, method, path string, input []byte, extra http.Header, status int) (http.Header, []byte) {
	t.Helper()
	req := httptest.NewRequest(method, "/api/image"+path, bytes.NewReader(input))
	req.Header.Set("X-Service-Token", "fixture")
	for key, value := range extra {
		req.Header[key] = value
	}
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 45 * time.Second, FailOnTimeout: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			t.Error(err)
		}
	}()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != status {
		t.Fatalf("%s %s returned %d, want %d: %s", method, path, resp.StatusCode, status, body)
	}
	return resp.Header, body
}

func routeDecoderFixture(t *testing.T) (*Service, []byte) {
	t.Helper()
	dir := t.TempDir()
	const decoder = `#!/bin/sh
for arg do
  case "$arg" in */source) source=1;; esac
  last=$arg
done
case "$last" in
  info:)
    if [ "${source:-}" = 1 ]; then cat "$MAGICK_CONFIGURE_PATH/source-info";
    else cat "$MAGICK_CONFIGURE_PATH/result-info"; fi;;
  png:-) cat "$MAGICK_CONFIGURE_PATH/result.png";;
  *) exit 2;;
esac
`
	binary := writeDecoderFixture(t, dir, "decoder", []byte(decoder), 0700)
	writeDecoderFixture(t, dir, "source-info", []byte("PNG 100 100 1\n"), 0600)
	writeDecoderFixture(t, dir, "result-info", []byte("PNG 100 100 1\n"), 0600)
	input := codecFixture(t, "png", 100, 100, 1)
	writeDecoderFixture(t, dir, "result.png", input, 0600)
	service := &Service{Binary: binary, PolicyDir: dir, Timeout: 15 * time.Second, slots: make(chan struct{}, 1), BackendRevision: "fixture-decoder"}
	if err := service.SetMemeFont(nil); err != nil {
		t.Fatal(err)
	}
	return service, input
}

func TestImageRoutesReportProbeAndBinaryResponseMetadata(t *testing.T) {
	service, input := routeDecoderFixture(t)
	app := fiber.New()
	RegisterRoutes(app, service, "fixture")
	_, body := imageRouteResponse(t, app, http.MethodPost, "/probe", input, nil, http.StatusOK)
	if !bytes.Contains(body, []byte(`"width":100`)) || !bytes.Contains(body, []byte(`"mimeType":"image/png"`)) {
		t.Fatalf("probe metadata: %s", body)
	}
	const pngType = "image/png"
	wantETag := fmt.Sprintf("\"%x\"", sha256.Sum256(input))
	for _, tc := range []struct {
		path, revision string
		extra          http.Header
	}{
		{"/transform?revision=" + Revision + "&recipe=thumbgrid", Revision, nil},
		{"/meme?revision=" + MemeRevision, MemeRevision, http.Header{"X-Gorge-Meme-Above": {base64.StdEncoding.EncodeToString([]byte("Fixture"))}}},
	} {
		headers, result := imageRouteResponse(t, app, http.MethodPost, tc.path, input, tc.extra, http.StatusOK)
		if headers.Get("ETag") != wantETag || headers.Get("Content-Type") != pngType || !bytes.Equal(input, result) {
			t.Fatalf("%s returned unexpected bytes or digest: %v", tc.path, headers)
		}
		if headers.Get("X-Gorge-Recipe-Revision") != tc.revision || headers.Get("X-Gorge-Image-Width") != "100" || headers.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s returned unexpected cache or recipe metadata: %v", tc.path, headers)
		}
	}
	imageRouteResponse(t, app, http.MethodPost, "/transform?revision="+Revision+"&recipe=thumbgrid", input, nil, http.StatusOK)
	_, stats := imageRouteResponse(t, app, http.MethodGet, "/stats", nil, nil, http.StatusOK)
	if !bytes.Contains(stats, []byte(`"computations":2`)) || !bytes.Contains(stats, []byte(`"cacheHits":1`)) {
		t.Fatalf("cache statistics: %s", stats)
	}
}

func TestImageRoutesReturnValidationAndBusyErrors(t *testing.T) {
	service := &Service{slots: make(chan struct{}, 1)}
	app := fiber.New(fiber.Config{ReadBufferSize: 16 << 10})
	RegisterRoutes(app, service, "fixture")
	jsonType := http.Header{"Content-Type": {"application/json"}}
	for _, tc := range []struct {
		path, input string
		headers     http.Header
		status      int
		code        string
	}{
		{"/compose", "{", jsonType, http.StatusBadRequest, "ERR_BAD_REQUEST"},
		{"/compose", "{}", jsonType, http.StatusBadRequest, "ERR_BAD_REQUEST"},
		{"/meme?revision=old", "", nil, http.StatusBadRequest, "ERR_BAD_REQUEST"},
		{"/meme?revision=" + MemeRevision, "", http.Header{"X-Gorge-Meme-Below": {"%%%"}}, http.StatusBadRequest, "ERR_BAD_REQUEST"},
		{"/meme?revision=" + MemeRevision, "", http.Header{"X-Gorge-Meme-Above": {strings.Repeat("A", 8196)}}, http.StatusBadRequest, "ERR_BAD_REQUEST"},
		{"/meme?revision=" + MemeRevision, "", nil, http.StatusServiceUnavailable, "ERR_IMAGE_UNAVAILABLE"},
		{"/transform?revision=" + Revision + "&recipe=unknown", "", nil, http.StatusBadRequest, "ERR_BAD_REQUEST"},
		{"/probe", "<svg/>", nil, http.StatusUnsupportedMediaType, "ERR_UNSUPPORTED_IMAGE"},
	} {
		_, response := imageRouteResponse(t, app, http.MethodPost, tc.path, []byte(tc.input), tc.headers, tc.status)
		if !bytes.Contains(response, []byte(tc.code)) {
			t.Fatalf("%s error = %s, want %s", tc.path, response, tc.code)
		}
	}
	valid := codecFixture(t, "png", 16, 16, 1)
	service.slots <- struct{}{}
	headers, _ := imageRouteResponse(t, app, http.MethodPost, "/probe", valid, nil, http.StatusTooManyRequests)
	<-service.slots
	if headers.Get("Retry-After") != "1" {
		t.Fatalf("busy response headers = %v", headers)
	}
}

func TestImageComposeReturnsPNGWithDimensions(t *testing.T) {
	service := &Service{slots: make(chan struct{}, 1)}
	app := fiber.New()
	RegisterRoutes(app, service, "fixture")
	req := ComposeRequest{Recipe: "favicon", Revision: ComposeRevision, Width: 16, Height: 16, Background: "#ffffff", Layers: [][]byte{codecFixture(t, "png", 16, 16, 1)}}
	input, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	headers, body := imageRouteResponse(t, app, http.MethodPost, "/compose", input, http.Header{"Content-Type": {"application/json"}}, http.StatusOK)
	if headers.Get("Content-Type") != "image/png" || headers.Get("X-Gorge-Recipe-Revision") != ComposeRevision || headers.Get("X-Gorge-Image-Height") != "16" || len(body) == 0 {
		t.Fatalf("invalid compose response: %v, %d bytes", headers, len(body))
	}
}
