package filestorage

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUploadSweepResumesInterruptedCleanupWithinLimit(t *testing.T) {
	u, err := NewUploads(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const expired = "11111111111111111111111111111111"
	const interrupted = "22222222222222222222222222222222"
	const complete = "33333333333333333333333333333333"
	for _, id := range []string{expired, interrupted, complete} {
		createUploadWithChunk(t, u, id)
	}
	completed, err := u.Complete(t.Context(), complete)
	if err != nil {
		t.Fatal(err)
	}
	completed.Expires = time.Now().Add(-time.Hour).Unix()
	if err := u.save(completed); err != nil {
		t.Fatal(err)
	}
	partial, err := u.load(expired)
	if err != nil {
		t.Fatal(err)
	}
	partial.Expires = completed.Expires
	if err := u.save(partial); err != nil {
		t.Fatal(err)
	}
	interruptUploadCleanup(t, u, interrupted)
	if err := u.SweepExpired(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	assertUploadCleanupState(t, u, expired, true)
	assertUploadCleanupState(t, u, interrupted, false)
	if err := u.SweepExpired(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	assertUploadCleanupState(t, u, interrupted, true)
	if got, err := u.Verify(t.Context(), complete); err != nil || got.Digest != completed.Digest {
		t.Fatalf("sweep changed completed upload: %+v, %v", got, err)
	}
}

func createUploadWithChunk(t *testing.T, u *Uploads, id string) {
	t.Helper()
	if _, err := u.Create(t.Context(), id, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Put(t.Context(), id, 0, []byte("abc")); err != nil {
		t.Fatal(err)
	}
}

func interruptUploadCleanup(t *testing.T, u *Uploads, id string) {
	t.Helper()
	blocked := filepath.Join(u.root, id, "incomplete")
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocked, "nested"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := u.Cancel(t.Context(), id); err == nil {
		t.Fatal("cleanup accepted a nonempty upload directory entry")
	}
	if err := os.RemoveAll(blocked); err != nil {
		t.Fatal(err)
	}
}

func assertUploadCleanupState(t *testing.T, u *Uploads, id string, cleaned bool) {
	t.Helper()
	state, err := u.load(id)
	if err != nil || state.State != "cancelled" || state.Cleaned != cleaned {
		t.Fatalf("cleanup state = %+v, %v, want cleaned %t", state, err, cleaned)
	}
	if _, err := u.Create(t.Context(), id, state.Size); !errors.Is(err, ErrUploadExpired) {
		t.Fatalf("cancelled upload was reusable: %v", err)
	}
}

func TestUploadReadAndVerifyRejectMissingOrInconsistentData(t *testing.T) {
	u, err := NewUploads(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const id = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	createUploadWithChunk(t, u, id)
	if _, _, err := u.Read(t.Context(), id, 0, -1); !errors.Is(err, ErrUploadConflict) {
		t.Fatalf("read unfinished upload = %v", err)
	}
	if _, err := u.Verify(t.Context(), id); !errors.Is(err, ErrUploadConflict) {
		t.Fatalf("verify unfinished upload = %v", err)
	}
	done, err := u.Complete(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	assertUploadSuffix(t, u, id)
	done.Digest = strings.Repeat("0", 64)
	if err := u.save(done); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Verify(t.Context(), id); err == nil || !strings.Contains(err.Error(), "upload file integrity mismatch") {
		t.Fatalf("verify incorrect digest = %v", err)
	}
	if err := os.Remove(filepath.Join(u.root, id, "0")); err != nil {
		t.Fatal(err)
	}
	if r, _, err := u.Read(t.Context(), id, 0, -1); r != nil || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read missing chunk = %v", err)
	}
}

func assertUploadSuffix(t *testing.T, u *Uploads, id string) {
	t.Helper()
	reader, n, err := u.Read(t.Context(), id, 1, -1)
	if err != nil {
		t.Fatal(err)
	}
	data, readErr := io.ReadAll(reader)
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if n != 2 || string(data) != "bc" || readErr != nil {
		t.Fatalf("read suffix = %q, %d, %v", data, n, readErr)
	}
}
