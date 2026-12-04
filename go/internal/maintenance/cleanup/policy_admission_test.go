package cleanup

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestPolicyExportPreservesDistinctCollectorPolicies(t *testing.T) {
	want := Export{
		Version: 1, GuardEnabled: true,
		Policies: []Policy{policy("cache.general"), policy("cache.general.ttl"), policy("daemon.lock-log")},
	}
	body, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(bytes.NewReader(body))
	if err != nil || got == nil || !reflect.DeepEqual(*got, want) {
		t.Fatalf("Decode = %+v, %v; want %+v", got, err, want)
	}
}

func TestPolicyExportRejectsIncompleteOrConflictingPolicies(t *testing.T) {
	valid := policy("cache.general")
	invalid := valid
	invalid.Revision = ""
	for _, test := range []struct {
		name     string
		policies []Policy
		want     string
	}{
		{"empty export", nil, "invalid collector count"},
		{"duplicate collector", []Policy{valid, valid}, "duplicate collector"},
		{"missing revision", []Policy{invalid}, "invalid revision"},
	} {
		t.Run(test.name, func(t *testing.T) {
			body, err := json.Marshal(Export{Version: 1, GuardEnabled: true, Policies: test.policies})
			if err != nil {
				t.Fatal(err)
			}
			got, err := Decode(bytes.NewReader(body))
			if got != nil || err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Decode = %+v, %v; want %q and no policy", got, err, test.want)
			}
		})
	}
}
