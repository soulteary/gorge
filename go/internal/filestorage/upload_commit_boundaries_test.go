package filestorage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestUploadCancellationBeforeCreateRemainsDurable(t *testing.T) {
	local, err := NewUploads(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const id = "4234567890abcdef4234567890abcdef"
	if err := local.Cancel(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewUploads(local.root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := reopened.Status(t.Context(), id)
	if !errors.Is(err, ErrUploadExpired) || got == nil || got.State != "cancelled" || !got.Cleaned {
		t.Fatalf("reopened cancellation = %+v, %v", got, err)
	}
	if got, err := reopened.Create(t.Context(), id, 1); got != nil || !errors.Is(err, ErrUploadConflict) {
		t.Fatalf("cancelled ID was reusable: %+v, %v", got, err)
	}
}

func TestUploadChunkWriteFailureDoesNotCommitProgress(t *testing.T) {
	local, err := NewUploads(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const id = "5234567890abcdef5234567890abcdef"
	if _, err := local.Create(t.Context(), id, 3); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(local.root, id, "0")
	if err := os.Mkdir(destination, 0700); err != nil {
		t.Fatal(err)
	}
	if got, err := local.Put(t.Context(), id, 0, []byte("abc")); got != nil || err == nil {
		t.Fatalf("write over existing directory = %+v, %v", got, err)
	}
	assertUploadHasNoUncommittedChunk(t, local, id)
	if err := os.Remove(destination); err != nil {
		t.Fatal(err)
	}
	if _, err := local.Put(t.Context(), id, 0, []byte("abc")); err != nil {
		t.Fatal(err)
	}
	completed, err := local.Complete(t.Context(), id)
	if err != nil || completed.State != "complete" {
		t.Fatalf("complete after retry = %+v, %v", completed, err)
	}
	if repeated, err := local.Complete(t.Context(), id); err != nil || repeated.Digest != completed.Digest {
		t.Fatalf("repeated completion changed the digest: %+v, %v", repeated, err)
	}
}

func assertUploadHasNoUncommittedChunk(t *testing.T, local *Uploads, id string) {
	t.Helper()
	status, err := local.Status(t.Context(), id)
	if err != nil || len(status.Chunks) != 1 || status.Chunks[0].Complete || status.Chunks[0].Digest != "" {
		t.Fatalf("failed write changed upload progress: %+v, %v", status, err)
	}
	pending, err := filepath.Glob(filepath.Join(local.root, id, ".pending-*"))
	if err != nil || len(pending) != 0 {
		t.Fatalf("failed write left temporary files: %v, %v", pending, err)
	}
}

func TestUploadInventoryHonorsCancellationAndUnavailableRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "inventory")
	local, err := NewUploads(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := local.UsagePage(ctx, "", 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled inventory = %v", err)
	}
	if err := os.Rename(root, root+".offline"); err != nil {
		t.Fatal(err)
	}
	if _, err := local.UsagePage(t.Context(), "", 10); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unavailable inventory = %v", err)
	}
}
