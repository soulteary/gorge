package dbapi

import (
	"slices"
	"testing"
)

func TestClusterConfigFromReferencesPreservesRolesAndOrder(t *testing.T) {
	replica := &DatabaseRef{IsMaster: false}
	first := &DatabaseRef{IsMaster: true}
	second := &DatabaseRef{IsMaster: true}
	refs := []*DatabaseRef{replica, first, second}
	cluster := NewClusterConfigForRefs("fixture-namespace", "fixture-password", refs)
	if cluster.Namespace != "fixture-namespace" || cluster.MySQLPass != "fixture-password" || !slices.Equal(cluster.Refs, refs) {
		t.Fatalf("cluster lost namespace, password, or original references: namespace=%q", cluster.Namespace)
	}
	if !slices.Equal(cluster.masters, []*DatabaseRef{first, second}) || !slices.Equal(cluster.replicas, []*DatabaseRef{replica}) {
		t.Fatalf("incorrect role partition: %v / %v", cluster.masters, cluster.replicas)
	}
}
