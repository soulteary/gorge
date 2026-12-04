package projection

import (
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestSourceCatalogRejectsAmbiguousOrIncompleteInventory(t *testing.T) {
	for _, test := range []struct {
		name string
		edit func(*SourceCatalog)
		want string
	}{
		{"missing sources", func(c *SourceCatalog) { c.Sources = nil }, "invalid source catalog"},
		{"unordered sources", func(c *SourceCatalog) { c.Sources = append(c.Sources, SourceDescriptor{"ATestSource", "1"}) }, "invalid source descriptors"},
		{"ambiguous source", func(c *SourceCatalog) { c.UnsupportedClasses = []string{"TestSource"} }, "source listed as unsupported"},
		{"invalid unsupported class", func(c *SourceCatalog) { c.UnsupportedClasses = []string{"invalid class"} }, "invalid unsupported class list"},
	} {
		t.Run(test.name, func(t *testing.T) {
			catalog := scanCatalog()
			test.edit(catalog)
			if err := ValidateCatalog(catalog, rebuildNamespace); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("ValidateCatalog = %v, want %q", err, test.want)
			}
		})
	}
}

func TestSourceJobCreationDoesNotRebindExistingJob(t *testing.T) {
	store, mock := rebuildTestStore(t)
	requested := Target{"es", "blue"}
	catalog := scanCatalog()
	raw := encodeScanFixture(t, catalog)
	expectSourceJobInsert(mock, requested, raw)
	expectSourceJobRow(mock, Target{"es", "green"}, raw)
	mock.ExpectRollback()
	got, err := store.CreateSourceJob(t.Context(), rebuildNamespace, sourceTestJob, requested, catalog)
	if got != nil || !errors.Is(err, ErrRebuildConflict) {
		t.Fatalf("CreateSourceJob = %+v, %v; want generation conflict", got, err)
	}
}

func TestSourceJobCreationRollsBackWhenFrozenCatalogCannotBeApplied(t *testing.T) {
	for _, test := range []struct {
		name string
		raw  string
		want string
	}{
		{"corrupt catalog", "{", "unexpected end of JSON input"},
		{"incompatible catalog", `{"version":0}`, "invalid source catalog"},
		{"shard write failed", "", "cannot write shard"},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, mock := rebuildTestStore(t)
			requested := Target{"es", "blue"}
			catalog := scanCatalog()
			raw := encodeScanFixture(t, catalog)
			expectSourceJobInsert(mock, requested, raw)
			if test.raw != "" {
				expectSourceJobRow(mock, requested, test.raw)
			} else {
				expectSourceJobRow(mock, requested, raw)
				mock.ExpectExec("INSERT INTO search_projection_source_shard").
					WithArgs(rebuildNamespace, sourceTestJob, sourceTestClass, "2").WillReturnError(errors.New(test.want))
			}
			mock.ExpectRollback()
			got, err := store.CreateSourceJob(t.Context(), rebuildNamespace, sourceTestJob, requested, catalog)
			if got != nil || err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("CreateSourceJob = %+v, %v; want %q", got, err, test.want)
			}
		})
	}
}

func expectSourceJobInsert(mock sqlmock.Sqlmock, target Target, raw string) {
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT configHash FROM search_projection_target").
		WithArgs(rebuildNamespace, target.BackendID, target.GenerationID).
		WillReturnRows(sqlmock.NewRows([]string{"configHash"}).AddRow("bound"))
	mock.ExpectExec("INSERT INTO search_projection_source_job").
		WithArgs(rebuildNamespace, sourceTestJob, target.BackendID, target.GenerationID, raw).
		WillReturnResult(sqlmock.NewResult(0, 0))
}
