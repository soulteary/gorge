package imagetransform

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"math"
	"testing"
)

func TestComposeRejectsInvalidAndOverBudgetLayers(t *testing.T) {
	valid := codecFixture(t, "png", 16, 16, 1)
	oversize := composeHeaderFixture(valid, 4097, 4096)
	halfBudget := composeHeaderFixture(valid, 4096, 4096)
	broken := append(bytes.Clone(valid[:33]), 0, 0, 0, 1)
	for _, tc := range []struct {
		name, detail string
		layers       [][]byte
	}{
		{"no layers", "invalid compose layers", nil},
		{"empty base", "empty base layer", [][]byte{nil}},
		{"invalid format", "invalid compose image", [][]byte{[]byte("not a raster")}},
		{"truncated data", "invalid compose image", [][]byte{broken}},
		{"single pixel budget", "compose pixel budget exceeded", [][]byte{oversize}},
		{"byte budget", "compose input exceeds 8 MiB", [][]byte{make([]byte, (8<<20)+1)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := &Service{slots: make(chan struct{}, 1)}
			req := ComposeRequest{Revision: ComposeRevision, Recipe: "favicon", Width: 16, Height: 16, Background: "#ffffff", Layers: tc.layers}
			_, err := service.Compose(t.Context(), req)
			expectComposeFailure(t, service, err, tc.detail)
		})
	}
	// The exact header budget remains admissible to the raster decoder. Invalid
	// pixels must still be rejected after the size check.
	service := &Service{slots: make(chan struct{}, 1)}
	req := ComposeRequest{Revision: ComposeRevision, Recipe: "favicon", Width: 16, Height: 16, Background: "#ffffff", Layers: [][]byte{halfBudget[:33]}}
	_, err := service.Compose(t.Context(), req)
	expectComposeFailure(t, service, err, "invalid compose image")
}

func composeHeaderFixture(original []byte, width, height uint32) []byte {
	data := bytes.Clone(original)
	binary.BigEndian.PutUint32(data[16:20], width)
	binary.BigEndian.PutUint32(data[20:24], height)
	binary.BigEndian.PutUint32(data[29:33], crc32.ChecksumIEEE(data[12:29]))
	return data
}

func expectComposeFailure(t *testing.T, service *Service, err error, message string) {
	t.Helper()
	var failure *Failure
	if !errors.As(err, &failure) || failure.Error() != message {
		t.Fatalf("compose returned %v, want %q", err, message)
	}
	if len(service.slots) != 0 || service.computations.Load() != 0 {
		t.Fatalf("rejected composition retained a slot or recorded success")
	}
}

func TestComposeRejectsInvalidBorderAndReleasesSlotOnCancellation(t *testing.T) {
	service := &Service{slots: make(chan struct{}, 1)}
	valid := codecFixture(t, "png", 16, 16, 1)
	req := ComposeRequest{Revision: ComposeRevision, Recipe: "avatar", Background: "#ffffff", Layers: [][]byte{valid}}
	for _, border := range [][]float64{{0, 0, 0}, {0, 0, 0, 2}, {0, math.NaN(), 0, 1}} {
		req.Border = border
		_, err := service.Compose(t.Context(), req)
		expectComposeFailure(t, service, err, "invalid avatar border")
	}
	req.Border = []float64{0, 0, 0, 1}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := service.Compose(ctx, req); !errors.Is(err, context.Canceled) || len(service.slots) != 0 {
		t.Fatalf("cancelled composition = %v, slots=%d", err, len(service.slots))
	}
	result, err := service.Compose(t.Context(), req)
	if err != nil || result.Info.Width != 400 || result.Info.Height != 400 {
		t.Fatalf("composition did not recover: %+v, %v", result.Info, err)
	}
}
