package elasticsearch

import (
	"reflect"
	"testing"

	"github.com/soulteary/gorge/go/internal/contracts"
	"github.com/soulteary/gorge/go/internal/search/engine"
	"github.com/soulteary/gorge/go/internal/search/esquery"
)

func TestDocumentRetainsAuxiliaryAndRepeatedRelationshipValues(t *testing.T) {
	backend := newBackend(engine.BackendDef{Hosts: []string{"es:9200"}, Version: 7})
	doc := &contracts.Document{
		Type: "TASK", Title: "Review",
		Fields: []contracts.DocumentField{
			{Name: esquery.FieldBody, Corpus: "comment", Aux: "auxiliary"},
			{Name: esquery.FieldBody, Corpus: "reply"},
		},
		Relationships: []contracts.DocumentRelation{
			{Name: esquery.RelAuthor, RelatedPHID: "PHID-USER-first"},
			{Name: esquery.RelAuthor, RelatedPHID: "PHID-USER-second"},
		},
	}
	spec := backend.buildDocSpec(doc)
	if want := []any{"comment", "auxiliary", "reply"}; !reflect.DeepEqual(spec[esquery.FieldBody], want) {
		t.Fatalf("body field = %v, want %v", spec[esquery.FieldBody], want)
	}
	if want := []any{"PHID-USER-first", "PHID-USER-second"}; !reflect.DeepEqual(spec[esquery.RelAuthor], want) {
		t.Fatalf("author relationship = %v, want %v", spec[esquery.RelAuthor], want)
	}
}
