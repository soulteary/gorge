package filestorage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUploadInventoryReportsInvalidManifestWithoutReadingOversizedContent(t *testing.T) {
	u, err := NewUploads(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeInventoryManifest(t, u.root, strings.Repeat("a", 32), "{")
	writeInventoryManifest(t, u.root, strings.Repeat("b", 32), `{"state":"unknown"}`)
	large := writeInventoryManifest(t, u.root, strings.Repeat("c", 32), `{"state":"complete"}`)
	if err := os.Truncate(large, (8<<20)+1); err != nil {
		t.Fatal(err)
	}
	writeInventoryManifest(t, u.root, strings.Repeat("d", 32), `{"state":"uploading"}`)

	summary, err := u.Usage(t.Context())
	if err != nil || summary.InvalidManifests != 3 || summary.Sessions["uploading"] != 1 || summary.Sessions["complete"] != 0 {
		t.Fatalf("upload inventory = %+v, %v; want one valid upload and three invalid manifests", summary, err)
	}
}

func writeInventoryManifest(t *testing.T, root, id, body string) string {
	t.Helper()
	dir := filepath.Join(root, id)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestUploadInventoryRejectsInvalidPaginationAndCancelledWalk(t *testing.T) {
	u, err := NewUploads(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		cursor, want string
		size         int
	}{
		{"", "invalid page size", 0},
		{"", "invalid page size", 10001},
		{"abbreviated", "invalid cursor", 1},
	} {
		summary, err := u.UsagePage(t.Context(), test.cursor, test.size)
		if err == nil || err.Error() != test.want || summary.Entries != 0 {
			t.Fatalf("pagination = %+v, %v; want %q", summary, err, test.want)
		}
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if summary, err := u.Usage(ctx); !errors.Is(err, context.Canceled) || summary.Entries != 0 || summary.NextCursor != "" {
		t.Fatalf("cancelled inventory = %+v, %v", summary, err)
	}
}
