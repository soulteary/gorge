package imagetransform

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestImageTransformEvictsExpiredAndLeastRecentlyUsedResults(t *testing.T) {
	dir := t.TempDir()
	const decoder = `#!/bin/sh
for arg do last=$arg; done
case "$last" in
  info:)
    case "$*" in
      */source*) cat "$MAGICK_CONFIGURE_PATH/input-info";;
      *) cat "$MAGICK_CONFIGURE_PATH/output-info";;
    esac;;
  *:-) cat "$MAGICK_CONFIGURE_PATH/image-output";;
  *) exit 2;;
esac
`
	binary := writeDecoderFixture(t, dir, "decoder", []byte(decoder), 0700)
	input := codecFixture(t, "png", 64, 48, 1)
	output := codecFixture(t, "png", 400, 400, 1)
	writeDecoderFixture(t, dir, "input-info", []byte("IMAGE 64 48 1\n"), 0600)
	writeDecoderFixture(t, dir, "output-info", []byte("IMAGE 400 400 1\n"), 0600)
	writeDecoderFixture(t, dir, "image-output", output, 0600)
	s := &Service{Binary: binary, PolicyDir: dir, Timeout: time.Second, slots: make(chan struct{}, 1), BackendRevision: "fixture"}
	now := time.Now()
	s.cache.entries = map[string]cachedResult{}
	s.cache.flights = map[string]*flight{}
	for i := range 32 {
		key := fmt.Sprintf("prior-%02d", i)
		s.cache.entries[key] = cachedResult{result: Result{Data: []byte("x")}, last: now.Add(time.Duration(i-32) * time.Second), expires: now.Add(time.Minute)}
	}
	s.cache.entries["expired"] = cachedResult{result: Result{Data: []byte("xx")}, last: now, expires: now.Add(-time.Second)}
	s.cache.bytes = 34
	got, err := s.Transform(t.Context(), input, "profile", "legacy-static")
	if err != nil || got.Digest != fmt.Sprintf("%x", sha256.Sum256(output)) {
		t.Fatalf("cache miss computation = %+v, %v", got.Info, err)
	}
	if len(s.cache.entries) != 32 || s.cache.bytes != 31+len(output) {
		t.Fatalf("cache now has %d entries and %d bytes", len(s.cache.entries), s.cache.bytes)
	}
	for _, missing := range []string{"expired", "prior-00"} {
		if _, exists := s.cache.entries[missing]; exists {
			t.Fatalf("stale entry %q survived insertion", missing)
		}
	}
	if second, err := s.Transform(t.Context(), input, "profile", "legacy-static"); err != nil || second.Digest != got.Digest || s.computations.Load() != 1 || s.cacheHits.Load() != 1 {
		t.Fatalf("second transform = %+v, %v; computations=%d hits=%d", second.Info, err, s.computations.Load(), s.cacheHits.Load())
	}
}

func TestImageTransformWaiterReturnsSharedDecoderFailure(t *testing.T) {
	source := []byte("test source")
	key := fmt.Sprintf("%x/profile/legacy-static/%s/fixture", sha256.Sum256(source), Revision)
	failure := errors.New("fixture decoder failed")
	f := &flight{done: make(chan struct{}), err: failure}
	close(f.done)
	s := &Service{BackendRevision: "fixture", cache: resultCache{
		entries: map[string]cachedResult{},
		flights: map[string]*flight{key: f},
	}}
	result, err := s.Transform(t.Context(), source, "profile", "legacy-static")
	if !errors.Is(err, failure) || len(result.Data) != 0 || s.sharedWaits.Load() != 1 || s.computations.Load() != 0 {
		t.Fatalf("waiter = %+v, %v, shared=%d computed=%d", result.Info, err, s.sharedWaits.Load(), s.computations.Load())
	}
}
