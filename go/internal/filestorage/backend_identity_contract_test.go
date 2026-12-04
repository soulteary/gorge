package filestorage

import "testing"

func TestBackendIdentitiesDistinguishObservedLocalVolume(t *testing.T) {
	local := newLocalDiskLike(t)
	blob := blobLike(1024)
	router := NewRouter([]StorageEngine{local, blob})
	identities := router.BackendIdentities()
	localState, ok := identities[local.Identifier()].(map[string]any)
	if !ok || localState["state"] != "observed" || localState["volumeIdentity"] != local.volumeID || len(local.volumeID) != 32 {
		t.Fatalf("local volume identity = %+v", identities[local.Identifier()])
	}
	other, ok := identities[blob.Identifier()].(map[string]any)
	if !ok || other["state"] != "not_proven" || len(other) != 1 {
		t.Fatalf("remote identity should not claim observation: %+v", identities[blob.Identifier()])
	}
}
