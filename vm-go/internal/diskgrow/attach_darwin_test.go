package diskgrow

import "testing"

// What hdiutil really answers for a guest disk: the containers are whole disks too.
func TestAttachedDiskIgnoresContainers(t *testing.T) {
	disk, store, err := attachedDisk([]byte(`{"system-entities":[
		{"content-hint":"EF57347C-0000-11AA-AA11-00306543ECAC","dev-entry":"/dev/disk9"},
		{"content-hint":"GUID_partition_scheme","dev-entry":"/dev/disk8"},
		{"content-hint":"Apple_APFS","dev-entry":"/dev/disk8s2"},
		{"content-hint":"EF57347C-0000-11AA-AA11-00306543ECAC","dev-entry":"/dev/disk10"}]}`))
	if err != nil || disk != "/dev/disk8" || !store {
		t.Fatalf("got %q %v %v", disk, store, err)
	}
}
