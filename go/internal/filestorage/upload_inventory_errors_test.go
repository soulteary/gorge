package filestorage

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

func TestUploadInventoryCountsMalformedManifestsWithoutInventingSessions(t *testing.T) {
	root := t.TempDir()
	u, err := NewUploads(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ id, contents string }{
		{strings.Repeat("a", 32), "{"},
		{strings.Repeat("b", 32), `{"state":"unexpected"}`},
		{strings.Repeat("c", 32), `{"state":"complete"}`},
	} {
		dir := filepath.Join(root, tc.id)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(tc.contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	usage, err := u.Usage(t.Context())
	if err != nil || usage.InvalidManifests != 2 || usage.Sessions["complete"] != 1 || len(usage.Sessions) != 1 {
		t.Fatalf("inventory = %+v, %v", usage, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := u.UsagePage(ctx, "", 100); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled walk returned %v", err)
	}
}

func TestUploadInventoryHTTPValidatesPageAndCursor(t *testing.T) {
	u, err := NewUploads(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Create(t.Context(), strings.Repeat("e", 32), 3); err != nil {
		t.Fatal(err)
	}
	app := httpx.New(httpx.Config{}).App()
	registerUploadRoutes(app, u, "fixture")
	for _, tc := range []struct {
		path, body string
		status     int
	}{
		{"/usage?limit=bad", "ERR_USAGE_PAGE", http.StatusBadRequest},
		{"/usage?limit=0", "ERR_USAGE_PAGE", http.StatusBadRequest},
		{"/usage?cursor=short", "ERR_UPLOAD_USAGE", http.StatusServiceUnavailable},
		{"/usage?limit=1", `"truncated":true`, http.StatusOK},
		{"/" + strings.Repeat("f", 32), "upload not found", http.StatusNotFound},
		{"/" + strings.Repeat("e", 32) + "/data?start=0&end=bad", "invalid end", http.StatusBadRequest},
		{"/" + strings.Repeat("e", 32) + "/data?start=bad&end=3", "invalid start", http.StatusBadRequest},
	} {
		result := uploadInventoryResponse(t, app, tc.path, tc.status)
		if !strings.Contains(result, tc.body) {
			t.Errorf("%s returned %s, want %q", tc.path, result, tc.body)
		}
	}
}

func uploadInventoryResponse(t *testing.T, app *fiber.App, path string, status int) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/file/uploads"+path, nil)
	req.Header.Set("X-Service-Token", "fixture")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != status {
		t.Fatalf("%s returned %d %s, want %d: %v", path, resp.StatusCode, body, status, err)
	}
	return string(body)
}
