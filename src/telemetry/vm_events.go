package telemetry

import (
	"strings"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/constants"
)

// VM operation telemetry: what kinds of VMs are created, cloned and pulled from
// a catalog, and where their images come from. One event per finished
// operation.
//
// Privacy: no VM names or ids, catalog ids, versions, paths or hosts. Every
// label is checked against a closed list or pattern and reported as "other"
// otherwise. Sizes are bucketed. The destination path is reduced to a class
// (see StorageClass) and discarded.

// VM operations.
const (
	VmOpCreate = "create" // built from a packer template
	VmOpClone  = "clone"
	VmOpPull   = "pull" // pulled from a catalog (downloaded or served from cache)
)

// Where the image came from.
const (
	VmSourceTemplate       = "template"
	VmSourceLocalVm        = "local_vm"
	VmSourceCatalogStorage = "catalog_storage"
	VmSourceCatalogManager = "catalog_manager"
)

var vmOperations = setOf(VmOpCreate, VmOpClone, VmOpPull)

var vmSources = setOf(VmSourceTemplate, VmSourceLocalVm, VmSourceCatalogStorage, VmSourceCatalogManager)

// Catalog storage provider types, as named by the providers.
var storageProviderTypes = setOf(constants.LocalStorageProviderType, "minio", "artifactory", "aws-s3", "azure-storage-account", "s3-compatible")

var vmTypes = setOf("pvm", "macvm")

// VmOperation describes one finished VM operation. Raw values are fine here:
// TrackVmOperation sanitizes everything before sending.
type VmOperation struct {
	Operation    string
	Source       string
	GuestOS      string // Parallels OS id, for example win-11
	Architecture string
	VmType       string // pvm, macvm
	Provider     string // catalog storage provider type
	SizeBytes    int64  // image size on disk
	PackedBytes  int64  // compressed size transferred
	CacheEnabled bool
	CacheHit     bool
	Path         string // destination folder; only its class is sent
	DurationMs   int64
	Success      bool
	Err          error
}

func orOther(allowed map[string]bool, v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if allowed[v] {
		return v
	}
	return "other"
}

// StorageClass reduces a folder path to where it lives, so we can tell the
// default location from external or network volumes without sending the path.
func StorageClass(path string) string {
	switch {
	case path == "":
		return "default"
	case strings.HasPrefix(path, "/System/Volumes/Data"):
		return "internal"
	case strings.HasPrefix(path, "/Volumes/"), strings.HasPrefix(path, "/media/"),
		strings.HasPrefix(path, "/run/media/"), strings.HasPrefix(path, "/mnt/"):
		return "external_volume"
	case strings.HasPrefix(path, "/Users/"), strings.HasPrefix(path, "/home/"), strings.HasPrefix(path, "~"):
		return "user_home"
	default:
		return "other"
	}
}

func bucketSizeGB(bytes int64) int {
	if bytes <= 0 {
		return 0
	}
	return bucketPow2GB(float64(bytes) / (1024 * 1024 * 1024))
}

func buildVmOperationProperties(op VmOperation) map[string]interface{} {
	guest := strings.ToLower(strings.TrimSpace(op.GuestOS))
	if !guestOsPattern.MatchString(guest) {
		guest = "other"
	}

	props := map[string]interface{}{
		"operation":     orOther(vmOperations, op.Operation),
		"source":        orOther(vmSources, op.Source),
		"guest_os":      guest,
		"vm_type":       orOther(vmTypes, op.VmType),
		"success":       op.Success,
		"duration_ms":   op.DurationMs,
		"storage_class": StorageClass(op.Path),
	}
	if arch := strings.ToLower(op.Architecture); arch != "" {
		props["architecture"] = orOther(setOf("arm64", "x86_64", "amd64"), arch)
	}
	if op.Provider != "" {
		props["storage_provider"] = orOther(storageProviderTypes, op.Provider)
		props["cache_enabled"] = op.CacheEnabled
		if op.CacheEnabled {
			props["cache_hit"] = op.CacheHit
		}
	}
	if gb := bucketSizeGB(op.SizeBytes); gb > 0 {
		props["image_size_gb"] = gb
	}
	if gb := bucketSizeGB(op.PackedBytes); gb > 0 {
		props["packed_size_gb"] = gb
	}
	if !op.Success && op.Err != nil {
		_, kind := ClassifyApiError(500, op.Err.Error())
		props["error_kind"] = kind
	}
	return props
}

// TrackVmOperation reports a finished VM operation. It never blocks the caller
// for longer than building the event and is a no-op when telemetry is off.
func TrackVmOperation(ctx basecontext.ApiContext, op VmOperation) {
	svc := Get()
	if !svc.EnableTelemetry {
		return
	}
	svc.TrackEvent(NewTelemetryItem(ctx, EventVmOperation, buildVmOperationProperties(op), nil))
}
