package controllers

import (
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/serviceprovider/parallelsdesktop"
	"github.com/Parallels/prl-devops-service/telemetry"
)

// trackCloneTelemetry reports a finished clone as an anonymous VM operation.
// Only the guest OS of the source and the class of the destination are used;
// ids, names and the path itself are dropped (see telemetry.VmOperation).
func trackCloneTelemetry(ctx basecontext.ApiContext, svc *parallelsdesktop.ParallelsService, sourceID, destinationPath string, start time.Time, err error) {
	defer func() { _ = recover() }()
	if !telemetry.Get().EnableTelemetry {
		return
	}

	op := telemetry.VmOperation{
		Operation:  telemetry.VmOpClone,
		Source:     telemetry.VmSourceLocalVm,
		Path:       destinationPath,
		DurationMs: time.Since(start).Milliseconds(),
		Success:    err == nil,
		Err:        err,
	}
	if src, lookupErr := svc.GetVm(ctx, sourceID); lookupErr == nil && src != nil {
		op.GuestOS = src.OS
	}
	telemetry.TrackVmOperation(ctx, op)
}

// trackTemplateCreateTelemetry reports a VM built from a packer template.
func trackTemplateCreateTelemetry(ctx basecontext.ApiContext, vm *models.ParallelsVM, start time.Time, err error) {
	defer func() { _ = recover() }()
	if !telemetry.Get().EnableTelemetry {
		return
	}

	op := telemetry.VmOperation{
		Operation:  telemetry.VmOpCreate,
		Source:     telemetry.VmSourceTemplate,
		DurationMs: time.Since(start).Milliseconds(),
		Success:    err == nil,
		Err:        err,
	}
	if vm != nil {
		op.GuestOS = vm.OS
	}
	telemetry.TrackVmOperation(ctx, op)
}
