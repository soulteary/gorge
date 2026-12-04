package elasticsearch

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/soulteary/gorge/go/internal/search/engine"
)

func TestIndexSanityRequiresLiveIndexSettingsAndMapping(t *testing.T) {
	cases := []struct {
		name, stats, failurePath, badJSONPath string
		sane                                  bool
		wantError                             string
	}{
		{name: "matching settings", stats: `{"indices":{"shadow":{}}}`, sane: true},
		{name: "index absent", stats: `{"indices":{}}`},
		{name: "mapping differs", stats: `{"indices":{"shadow":{}}}`},
		{name: "stats rejected", failurePath: "/shadow/_stats/", wantError: "status 403"},
		{name: "mapping rejected", stats: `{"indices":{"shadow":{}}}`, failurePath: "/shadow/_mapping/", wantError: "status 403"},
		{name: "settings rejected", stats: `{"indices":{"shadow":{}}}`, failurePath: "/shadow/_settings/", wantError: "status 403"},
		{name: "invalid mapping JSON", stats: `{"indices":{"shadow":{}}}`, badJSONPath: "/shadow/_mapping/", wantError: "invalid mapping"},
		{name: "invalid settings JSON", stats: `{"indices":{"shadow":{}}}`, badJSONPath: "/shadow/_settings/", wantError: "invalid settings"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			def := engine.BackendDef{Type: "elasticsearch", Version: 8, Index: "shadow", Roles: []string{"read"}}
			cfg := New(def).buildIndexConfig([]string{"TASK"})
			var mapping any = cfg["mappings"]
			if tc.name == "mapping differs" {
				mapping = map[string]any{"properties": map[string]any{"title": map[string]string{"type": "keyword"}}}
			}
			responses := map[string]any{
				"/shadow/_stats/":    json.RawMessage(tc.stats),
				"/shadow/_mapping/":  map[string]any{"shadow": map[string]any{"mappings": mapping}},
				"/shadow/_settings/": map[string]any{"shadow": map[string]any{"settings": cfg["settings"]}},
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeIndexSanityFixture(t, w, r, responses, tc.failurePath, tc.badJSONPath)
			}))
			defer server.Close()
			def.Hosts = []string{server.URL}
			sane, err := New(def).IndexIsSane([]string{"TASK"})
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) || sane {
					t.Fatalf("IndexIsSane = (%t, %v), want false and %q", sane, err, tc.wantError)
				}
			} else if err != nil || sane != tc.sane {
				t.Fatalf("IndexIsSane = (%t, %v), want (%t, nil)", sane, err, tc.sane)
			}
		})
	}
}

func writeIndexSanityFixture(t *testing.T, w http.ResponseWriter, r *http.Request, responses map[string]any, failurePath, badJSONPath string) {
	t.Helper()
	switch r.URL.Path {
	case failurePath:
		http.Error(w, "denied", http.StatusForbidden)
	case badJSONPath:
		if _, err := io.WriteString(w, "{broken"); err != nil {
			t.Error(err)
		}
	default:
		body, ok := responses[r.URL.Path]
		if !ok || r.Method != http.MethodGet {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if err := json.NewEncoder(w).Encode(body); err != nil {
			t.Error(err)
		}
	}
}
