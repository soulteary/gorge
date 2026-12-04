package filestorage

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestRouterRegistersConfiguredStorageBackendsTogether(t *testing.T) {
	bucket := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("building the storage router contacted the bucket: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer bucket.Close()
	config := &Config{
		MySQLHost: "127.0.0.1", MySQLPort: 1, MySQLUser: "fixture",
		Namespace: "fixture", MySQLBlobMaxSize: 1024,
		LocalDiskPath: t.TempDir(), S3Bucket: "fixture-bucket",
		S3AccessKey: "fixture", S3SecretKey: "fixture", S3Region: "us-east-1", S3Endpoint: bucket.URL,
		InstanceName: "fixture",
	}
	router, err := NewRouterFromConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := router.Close(); err != nil {
			t.Error(err)
		}
	})
	var identifiers []string
	for _, engine := range router.ListEngines() {
		identifiers = append(identifiers, engine.Identifier)
	}
	slices.Sort(identifiers)
	if !slices.Equal(identifiers, []string{identifierS3, identifierMySQLBlob, identifierLocalDisk}) {
		t.Fatalf("registered storage = %v", identifiers)
	}
}

func TestRouterReportsInvalidLocalBackendEvenWithConfiguredBlobStorage(t *testing.T) {
	cfg := &Config{
		MySQLHost: "127.0.0.1", MySQLPort: 1, MySQLUser: "fixture",
		Namespace: "fixture", MySQLBlobMaxSize: 1024,
		LocalDiskPath: "relative/path",
	}
	router, err := NewRouterFromConfig(cfg)
	if router != nil {
		_ = router.Close()
		t.Fatal("the router silently skipped its invalid backend")
	}
	if err == nil || !strings.Contains(err.Error(), "local disk backend") {
		t.Fatalf("router returned %v", err)
	}
}
