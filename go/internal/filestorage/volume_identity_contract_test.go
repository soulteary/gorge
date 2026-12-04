package filestorage

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestVolumeIdentityIsSharedAcrossConcurrentStartup(t *testing.T) {
	root := t.TempDir()
	type result struct {
		id  string
		err error
	}
	const instances = 6
	results := make(chan result, instances)
	var workers sync.WaitGroup
	for range instances {
		workers.Go(func() {
			id, err := volumeIdentity(root)
			results <- result{id, err}
		})
	}
	workers.Wait()
	close(results)
	var expected string
	for got := range results {
		if got.err != nil || len(got.id) != 32 {
			t.Fatalf("volume identity = %q, %v", got.id, got.err)
		}
		if expected == "" {
			expected = got.id
		}
		if got.id != expected {
			t.Fatalf("workers opened distinct volume identities: %q and %q", expected, got.id)
		}
	}
	if saved, err := os.ReadFile(filepath.Join(root, ".gorge-volume-id")); err != nil || string(saved) != expected {
		t.Fatalf("saved volume identity = %q, %v", saved, err)
	}
}

func TestVolumeIdentityRejectsMalformedRecordWithoutReplacingIt(t *testing.T) {
	for _, payload := range []string{"short", strings.Repeat("z", 32)} {
		t.Run(payload, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, ".gorge-volume-id")
			if err := os.WriteFile(path, []byte(payload), 0600); err != nil {
				t.Fatal(err)
			}
			if id, err := volumeIdentity(root); id != "" || err == nil || !strings.Contains(err.Error(), "invalid volume identity") {
				t.Fatalf("malformed identity = %q, %v", id, err)
			}
			if saved, err := os.ReadFile(path); err != nil || string(saved) != payload {
				t.Fatalf("malformed identity was replaced: %q, %v", saved, err)
			}
		})
	}
}
