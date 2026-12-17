package models

type SystemUsageResponse struct {
	PendingMacVMs int64 `json:"pending_mac_vms"`
	// MaxVmsPerHost is the hard VM count limit configured on this host (0 = none).
	// MaxVmsPerHostMode selects the counted set: "any" (TotalVms) or "running"
	// (RunningVms). TotalVms counts every VM registered on the host, RunningVms the
	// ones occupying a hypervisor slot, PendingVms the creates/starts in flight.
	MaxVmsPerHost     int64  `json:"max_vms_per_host,omitempty"`
	MaxVmsPerHostMode string `json:"max_vms_per_host_mode,omitempty"`
	TotalVms          int64  `json:"total_vms,omitempty"`
	RunningVms        int64  `json:"running_vms,omitempty"`
	PendingVms        int64  `json:"pending_vms,omitempty"`
	// PendingCpu and PendingMemory are what the creates in flight on this host have
	// been admitted for and have not put on the hypervisor yet. They are additive: a
	// host without the CPU/memory admission gate publishes nothing, and the
	// orchestrator combines them with its own reservations by max(), never by summing.
	PendingCpu               int64               `json:"pending_cpu,omitempty"`
	PendingMemory            float64             `json:"pending_memory,omitempty"`
	MacVMInventoryComplete   *bool               `json:"mac_vm_inventory_complete,omitempty"`
	CpuType                  string              `json:"cpu_type,omitempty"`
	CpuBrand                 string              `json:"cpu_brand,omitempty"`
	DevOpsVersion            string              `json:"devops_version,omitempty"`
	OsName                   string              `json:"os_name,omitempty"`
	OsVersion                string              `json:"os_version,omitempty"`
	ParallelsDesktopVersion  string              `json:"parallels_desktop_version,omitempty"`
	ParallelsDesktopLicensed bool                `json:"parallels_desktop_licensed,omitempty"`
	ExternalIpAddress        string              `json:"external_ip_address,omitempty"`
	IsReverseProxyEnabled    bool                `json:"is_reverse_proxy_enabled"`
	IsLogStreamingEnabled    bool                `json:"is_log_streaming_enabled"`
	ReverseProxy             *SystemReverseProxy `json:"reverse_proxy,omitempty"`
	SystemReserved           *SystemUsageItem    `json:"system_reserved,omitempty"`
	Total                    *SystemUsageItem    `json:"total,omitempty"`
	TotalAvailable           *SystemUsageItem    `json:"total_available,omitempty"`
	TotalInUse               *SystemUsageItem    `json:"total_in_use,omitempty"`
	TotalReserved            *SystemUsageItem    `json:"total_reserved,omitempty"`
	CacheConfig              *CatalogCacheConfig `json:"cache_config,omitempty"`
	EnabledModules           []string            `json:"enabled_modules,omitempty"`
	// SqlDatabaseType is the live SQL engine ("sqlite" | "postgres");
	// empty means the legacy JSON store is in use (no sql_database module).
	SqlDatabaseType string `json:"sql_database_type,omitempty"`
	// OrchestratorNodeID is this replica's identity — what reservations and
	// jobs.owner_node are stamped with. Orchestrator nodes only.
	OrchestratorNodeID string `json:"orchestrator_node_id,omitempty"`
	// MachineID is the stable identifier of this machine that its identity is
	// derived from: the hardware UUID where the platform publishes one, the
	// hostname where it does not. It is also the key an operator must use to
	// give *this* replica an identity of its own through the settings service
	// (scope "node:<machine_id>"), which is why it is reported next to the
	// identity rather than left to be guessed. Neither is a secret. Telemetry
	// does not send this value; it only sends a hash derived from it.
	MachineID string `json:"machine_id,omitempty"`
}

type SystemUsageItem struct {
	TotalVms         int64    `json:"total_vms,omitempty"`
	PhysicalCpuCount int64    `json:"physical_cpu_count,omitempty"`
	LogicalCpuCount  int64    `json:"logical_cpu_count"`
	MemorySize       float64  `json:"memory_size"`
	DiskSize         float64  `json:"disk_count"`
	PrlHomeSize      int64    `json:"prl_home_size,omitempty"`
	PrlHomeFreeSize  int64    `json:"prl_home_free_size,omitempty"`
	PrlHomeTotalSize int64    `json:"prl_home_total_size,omitempty"`
	MacVMsRunning    []string `json:"mac_vms_running,omitempty"`
}

type SystemHardwareInfo struct {
	CpuType          string              `json:"cpu_type,omitempty"`
	CpuBrand         string              `json:"cpu_brand,omitempty"`
	PhysicalCpuCount int                 `json:"physical_cpu_count,omitempty"`
	LogicalCpuCount  int                 `json:"logical_cpu_count,omitempty"`
	MemorySize       float64             `json:"memory_size,omitempty"`
	DiskSize         float64             `json:"disk_size,omitempty"`
	FreeDiskSize     float64             `json:"free_disk_size,omitempty"`
	CacheConfig      *CatalogCacheConfig `json:"cache_config,omitempty"`
	EnabledModules   []string            `json:"enabled_modules,omitempty"`
}

type SystemReverseProxy struct {
	Enabled bool               `json:"enabled,omitempty"`
	Host    string             `json:"host,omitempty"`
	Port    string             `json:"port,omitempty"`
	Hosts   []ReverseProxyHost `json:"hosts,omitempty"`
}

type DiskSpaceAvailableRequest struct {
	UserName   string `json:"username,omitempty"`
	FolderPath string `json:"folder_path,omitempty"`
}

type DiskSpaceAvailable struct {
	CacheFolder   int64  `json:"cache_folder_size,omitempty"`
	ParallelsHome int64  `json:"parallels_home_size,omitempty"`
	Given         int64  `json:"given_path_size,omitempty"`
	PrlHomePath   string `json:"prl_home_path,omitempty"`
}
