package telemetry

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestStorageClass(t *testing.T) {
	assert.Equal(t, "default", StorageClass(""))
	assert.Equal(t, "external_volume", StorageClass("/Volumes/Samsung T7/VMs"))
	assert.Equal(t, "user_home", StorageClass("/Users/alice/Parallels"))
	assert.Equal(t, "internal", StorageClass("/System/Volumes/Data/Users/alice"))
	assert.Equal(t, "other", StorageClass("/srv/vms"))
}

func TestBuildVmOperationProperties_Sanitizes(t *testing.T) {
	props := buildVmOperationProperties(VmOperation{
		Operation: "pull", Source: "catalog_storage", GuestOS: "Alice's Windows",
		Architecture: "arm64", VmType: "pvm", Provider: "my-private-bucket",
		SizeBytes: 20 * 1024 * 1024 * 1024, PackedBytes: 9 * 1024 * 1024 * 1024,
		CacheEnabled: true, CacheHit: true, Path: "/Volumes/Secret Drive/acme-vm",
		Err: errors.New("failed for vm acme"),
	})
	assert.Equal(t, "other", props["guest_os"])
	assert.Equal(t, "other", props["storage_provider"])
	assert.Equal(t, "external_volume", props["storage_class"])
	assert.Equal(t, 32, props["image_size_gb"])
	assert.Equal(t, 16, props["packed_size_gb"])
	assert.Equal(t, true, props["cache_hit"])

	for _, v := range props {
		if str, ok := v.(string); ok {
			assert.NotContains(t, str, "acme")
			assert.NotContains(t, str, "Secret")
			assert.NotContains(t, str, "Alice")
		}
	}
}

func TestBuildVmOperationProperties_Failure(t *testing.T) {
	props := buildVmOperationProperties(VmOperation{Operation: "clone", Source: "local_vm", GuestOS: "ubuntu", Err: errors.New("no space left on device")})
	assert.Equal(t, "disk_or_filesystem", props["error_kind"])
	assert.Equal(t, "ubuntu", props["guest_os"])
	assert.NotContains(t, props, "storage_provider")
	assert.NotContains(t, props, "cache_hit")
}
