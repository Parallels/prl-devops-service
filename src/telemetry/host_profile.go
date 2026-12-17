package telemetry

import (
	"math"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/serviceprovider"
	"github.com/Parallels/prl-devops-service/serviceprovider/system"
)

// Host profile: coarse description of the machine and the service, sent with
// the heartbeat. Nothing here identifies a person or a network: no hostnames,
// IPs, user names, paths, VM names or ids. Sizes are bucketed so they describe a
// class of machine rather than fingerprint one.

var processStart = time.Now()

// vmListTimeout bounds how long the heartbeat waits for the VM list.
const vmListTimeout = 10 * time.Second

var guestOsPattern = regexp.MustCompile(`^[a-z0-9._-]{1,24}$`)

// HostProfileProperties collects the host profile. Each part is optional: a
// failure leaves its fields out rather than failing the heartbeat.
func HostProfileProperties(ctx basecontext.ApiContext) map[string]interface{} {
	props := map[string]interface{}{}

	sys := system.Get()
	if v, err := sys.GetOsVersion(ctx); err == nil && v != "" {
		props["os_version"] = strings.TrimSpace(v)
	}

	if hw, err := sys.GetHardwareInfo(ctx); err == nil && hw != nil {
		props["cpu_type"] = hw.CpuType
		props["cpu_brand"] = hw.CpuBrand
		props["cpu_physical_cores"] = hw.PhysicalCpuCount
		props["cpu_logical_cores"] = hw.LogicalCpuCount
		props["memory_gb"] = bucketPow2GB(hw.MemorySize / 1024)
		props["disk_total_gb"] = bucketPow2GB(hw.DiskSize / 1024)
		if hw.DiskSize > 0 {
			props["disk_free_pct"] = bucketPercent(hw.FreeDiskSize / hw.DiskSize * 100)
		}
	}

	if provider := serviceprovider.Get(); provider != nil && provider.ParallelsDesktopService != nil && provider.ParallelsDesktopService.Installed() {
		props["pd_version"] = provider.ParallelsDesktopService.Version()
		addVmCounts(ctx, provider, props)
	}

	// Service health
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	props["svc_goroutines"] = runtime.NumGoroutine()
	props["svc_heap_mb"] = int(mem.HeapAlloc / (1024 * 1024))
	props["svc_sys_mb"] = int(mem.Sys / (1024 * 1024))
	props["svc_uptime_hours"] = round1(time.Since(processStart).Hours())

	return props
}

// addVmCounts adds VM totals and guest OS counts, giving up after
// vmListTimeout so a slow prlctl cannot stall the heartbeat.
func addVmCounts(ctx basecontext.ApiContext, provider *serviceprovider.ServiceProvider, props map[string]interface{}) {
	type result struct {
		total, running int
		guests         map[string]int
		ok             bool
	}
	ch := make(chan result, 1)
	go func() {
		defer func() { _ = recover() }()
		vms, err := provider.ParallelsDesktopService.GetVms(ctx, "")
		if err != nil {
			ch <- result{}
			return
		}
		r := result{ok: true, guests: map[string]int{}}
		for _, vm := range vms {
			r.total++
			if strings.EqualFold(vm.State, "running") {
				r.running++
			}
			os := strings.ToLower(strings.TrimSpace(vm.OS))
			if !guestOsPattern.MatchString(os) {
				os = "other"
			}
			r.guests[os]++
		}
		ch <- r
	}()

	select {
	case r := <-ch:
		if r.ok {
			props["vm_total"] = r.total
			props["vm_running"] = r.running
			props["vm_guest_os"] = r.guests
		}
	case <-time.After(vmListTimeout):
	}
}

// bucketPow2GB rounds a size in GB up to the next power of two (8, 16, 32 ...).
func bucketPow2GB(gb float64) int {
	if gb <= 1 {
		return 1
	}
	return int(math.Pow(2, math.Ceil(math.Log2(gb-0.5))))
}

// bucketPercent rounds a percentage down to a multiple of 10.
func bucketPercent(p float64) int {
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return int(p/10) * 10
}
