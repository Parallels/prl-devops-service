package catalog

import (
	"fmt"
	"time"

	"github.com/Parallels/prl-devops-service/catalog/models"
	"github.com/Parallels/prl-devops-service/serviceprovider"
	"github.com/Parallels/prl-devops-service/telemetry"
)

// trackPullTelemetry reports a finished pull as an anonymous VM operation:
// which kind of image (guest OS, size class), from which kind of storage and
// whether the local cache served it. Names, ids, versions, hosts and paths are
// never sent; see telemetry.VmOperation.
func (s *CatalogManifestService) trackPullTelemetry(
	r *models.PullCatalogManifestRequest,
	response *models.PullCatalogManifestResponse,
	manifest *models.VirtualMachineCatalogManifest,
	connection *models.CatalogManifestProvider,
	start time.Time,
	cacheEnabled, cacheHit bool,
) {
	defer func() { _ = recover() }()
	if !telemetry.Get().EnableTelemetry || r == nil || response == nil {
		return
	}

	success := !response.HasErrors()
	op := telemetry.VmOperation{
		Operation:    telemetry.VmOpPull,
		Source:       telemetry.VmSourceCatalogStorage,
		CacheEnabled: cacheEnabled,
		CacheHit:     cacheHit,
		Path:         r.Path,
		DurationMs:   time.Since(start).Milliseconds(),
		Success:      success,
	}
	if connection != nil {
		op.Provider = connection.Type
		if connection.IsRemote() {
			op.Source = telemetry.VmSourceCatalogManager
		}
	}
	if manifest != nil {
		op.Architecture = manifest.Architecture
		op.VmType = manifest.Type
		op.SizeBytes = manifest.Size
		op.PackedBytes = manifest.CompressedSize
		// For a remote catalog the manifest carries the real storage provider.
		if manifest.Provider != nil && manifest.Provider.Type != "" {
			op.Provider = manifest.Provider.Type
		}
	}
	if !success {
		op.Err = response.Errors[0]
	}

	// The guest OS is only known once the machine is registered.
	if success {
		if provider := serviceprovider.Get(); provider != nil && provider.ParallelsDesktopService != nil {
			if vms, err := provider.ParallelsDesktopService.GetVms(s.ctx, fmt.Sprintf("name=%s", r.MachineName)); err == nil && len(vms) > 0 {
				op.GuestOS = vms[0].OS
			}
		}
	}

	telemetry.TrackVmOperation(s.ctx, op)
}
