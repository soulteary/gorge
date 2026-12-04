package dbapi

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/contracts"
)

func TestReplicaSchemaDiagnosesMissingAndSurplusDatabasesForItsOwnPartition(t *testing.T) {
	master := &DatabaseRef{Host: "master", Port: 3306, IsMaster: true, IsDefaultPartition: true}
	explicit := &DatabaseRef{Host: "explicit", Port: 3306, IsMaster: true, ApplicationMap: map[string]bool{"isolated": true}}
	replica := &DatabaseRef{Host: "replica", Port: 3306, IsDefaultPartition: true}
	otherReplica := &DatabaseRef{Host: "other", Port: 3306, ApplicationMap: map[string]bool{"isolated": true}}
	svc := NewDiffService(&ClusterConfig{
		Namespace: "fixture", Refs: []*DatabaseRef{master, explicit, replica, otherReplica},
		masters: []*DatabaseRef{master, explicit}, replicas: []*DatabaseRef{replica, otherReplica},
	}, "fixture-token")
	actual := partitionSchemaFixture(replica, "fixture_surplus", "fixture_isolated", "outside_namespace")
	authoritative := partitionSchemaFixture(master, "fixture_missing")
	trees := map[string]*contracts.SchemaNode{
		master.RefKey(): authoritative, explicit.RefKey(): partitionSchemaFixture(explicit, "fixture_isolated"),
		replica.RefKey(): actual,
	}
	svc.annotateSchemaAgainstMasters(replica, actual, trees)
	var issues []contracts.SchemaIssue
	flattenIssues(actual, &issues)
	if len(issues) != 2 {
		t.Fatalf("replica diagnoses = %+v, want exactly missing and surplus", issues)
	}
	byDatabase := make(map[string]contracts.SchemaIssue, len(issues))
	for _, issue := range issues {
		byDatabase[issue.Database] = issue
	}
	if missing := byDatabase["fixture_missing"]; missing.Key != "missing" || missing.RefKey != replica.RefKey() || missing.Status != "fail" {
		t.Fatalf("missing database diagnosis = %+v", missing)
	}
	if surplus := byDatabase["fixture_surplus"]; surplus.Key != "surplus" || surplus.RefKey != replica.RefKey() || surplus.Status != "fail" {
		t.Fatalf("surplus database diagnosis = %+v", surplus)
	}
}

func partitionSchemaFixture(ref *DatabaseRef, databases ...string) *contracts.SchemaNode {
	node := &contracts.SchemaNode{RefKey: ref.RefKey(), Status: "ok"}
	for _, name := range databases {
		node.Children = append(node.Children, &contracts.SchemaNode{RefKey: ref.RefKey(), Database: name, Status: "ok"})
	}
	return node
}

func TestReplicaHealthClassifiesUnknownAndDelayedReplication(t *testing.T) {
	for _, tc := range []struct {
		name string
		lag  []byte
		want string
	}{
		{"unparseable lag", []byte("unknown"), string(ReplicationNotReplicating)},
		{"lag above threshold", []byte("31"), string(ReplicationSlow)},
		{"lag at threshold", []byte("30"), string(ReplicationOkay)},
		{"missing lag", nil, string(ReplicationNotReplicating)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
			if err != nil {
				t.Fatal(err)
			}
			mock.ExpectPing()
			mock.ExpectQuery("SHOW REPLICA STATUS").WillReturnRows(sqlmock.NewRows([]string{"Seconds_Behind_Source"}).AddRow(tc.lag))
			mock.ExpectClose()
			ref := &DatabaseRef{Host: "replica", Port: 3306}
			service := NewHealthService(&ClusterConfig{Refs: []*DatabaseRef{ref}})
			service.SetConnFactory(func(dsn DSN, readOnly bool) (*Conn, error) {
				return NewConnFromDB(db, dsn, readOnly), nil
			})
			got, err := service.QueryOne(t.Context(), ref.RefKey(), "")
			if err != nil || got.ReplicaStatus != tc.want || got.ConnectionStatus != string(StatusOkay) {
				t.Fatalf("replica health = %+v, %v; want %s", got, err, tc.want)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestNewConnectionConfiguresLazyReadOnlyPool(t *testing.T) {
	dsn := DSN{Host: "127.0.0.1", Port: 1, Database: "fixture", ConnTimeoutSec: 1}
	conn, err := NewConn(dsn, true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if !conn.readOnly || conn.dsn != dsn || conn.db.Stats().OpenConnections != 0 || conn.db.Stats().MaxOpenConnections != maxOpenConns {
		t.Fatalf("lazy pool state: %+v", conn.db.Stats())
	}
}
