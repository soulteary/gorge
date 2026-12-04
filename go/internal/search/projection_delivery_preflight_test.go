package search

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/search/engine"
	"github.com/soulteary/gorge/go/internal/search/projection"
)

func TestProjectionDeliveryRefusesIncompleteBackendConfiguration(t *testing.T) {
	target := projection.Target{BackendID: "es", GenerationID: "g1"}
	for _, test := range []struct {
		name, want string
		edit       func(*ProjectionConfig)
	}{
		{"invalid namespace", "namespace", func(c *ProjectionConfig) { c.Namespace = "wrong/ns" }},
		{"invalid target set", "duplicate", func(c *ProjectionConfig) { c.Targets = append(c.Targets, c.Targets[0]) }},
		{"invalid protocol", "invalid projection protocol", func(c *ProjectionConfig) { c.Deliveries[0].Backend.Protocol = "ftp" }},
		{"legacy mode", "projection backend mode is required", func(c *ProjectionConfig) { c.Deliveries[0].Backend.Options = nil }},
		{"no control pool", "projection control database required", func(*ProjectionConfig) {}},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := projectionDeliveryFixture(target, "http://unused.example")
			test.edit(cfg)
			workers, err := PrepareProjectionDelivery(t.Context(), cfg, nil, nil)
			if len(workers) != 0 || err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("delivery preparation = %v, %v; want %q", workers, err, test.want)
			}
		})
	}
}

func TestProjectionDeliveryDoesNotBindUnreachablePhysicalIndex(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(backend.Close)
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	target := projection.Target{BackendID: "es", GenerationID: "g1"}
	cfg := projectionDeliveryFixture(target, backend.URL)
	workers, err := PrepareProjectionDelivery(t.Context(), cfg, nil, db)
	if len(workers) != 0 || err == nil || !strings.Contains(err.Error(), "requires an existing physical index") {
		t.Fatalf("unavailable shadow index returned %v, %v", workers, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func projectionDeliveryFixture(target projection.Target, endpoint string) *ProjectionConfig {
	backend := engine.BackendDef{
		Type: "elasticsearch", Hosts: []string{endpoint}, Index: "shadow",
		Version: 8, Options: map[string]string{"projection": "true"},
	}
	return &ProjectionConfig{
		Namespace: "default", Targets: []projection.Target{target},
		Deliveries: []ProjectionBackend{{Target: target, Backend: backend}},
	}
}
