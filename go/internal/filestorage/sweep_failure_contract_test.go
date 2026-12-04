package filestorage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUploadSweepPreservesCorruptManifestAndCanRetryAfterRepair(t *testing.T) {
	store, err := NewUploads(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const id = "11111111111111111111111111111111"
	createUploadWithChunk(t, store, id)
	state, err := store.load(id)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.root, id, "manifest.json")
	const corrupt = "{"
	if err := os.WriteFile(path, []byte(corrupt), 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.SweepExpired(t.Context(), 1); err == nil || !strings.Contains(err.Error(), "unexpected end of JSON") {
		t.Fatalf("invalid manifest sweep = %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != corrupt {
		t.Fatalf("sweep changed an invalid manifest: %q, %v", got, err)
	}
	state.Expires = time.Now().Add(-time.Hour).Unix()
	if err := store.save(state); err != nil {
		t.Fatal(err)
	}
	if err := store.SweepExpired(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	assertUploadCleanupState(t, store, id, true)
}

func TestUploadSweepSkipsMissingManifestsAndHonorsCancellation(t *testing.T) {
	store, err := NewUploads(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const id = "11111111111111111111111111111111"
	root := filepath.Join(store.root, id)
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := store.SweepExpired(ctx, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled sweep returned %v", err)
	}
	if _, err := os.Stat(filepath.Join(store.root, id+".lock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled sweep acquired a session lock: %v", err)
	}
	if err := store.SweepExpired(t.Context(), 1); err != nil {
		t.Fatalf("missing manifest should preserve the uncommitted directory: %v", err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("uncommitted directory was removed: %v", err)
	}
}
