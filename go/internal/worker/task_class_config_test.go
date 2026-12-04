package worker

import (
	"slices"
	"testing"
)

func TestWorkerTaskClassFilterParsesOnlyConfiguredNonblankClasses(t *testing.T) {
	t.Setenv("GORGE_WORKER_TASK_CLASS_FILTER", " Feed, , Mail , Search ")
	if got := LoadFromEnv().TaskClassFilter; !slices.Equal(got, []string{"Feed", "Mail", "Search"}) {
		t.Fatalf("configured class filter = %v", got)
	}
	t.Setenv("GORGE_WORKER_TASK_CLASS_FILTER", "")
	if got := LoadFromEnv().TaskClassFilter; got != nil {
		t.Fatalf("missing class filter = %v, want nil", got)
	}
}
