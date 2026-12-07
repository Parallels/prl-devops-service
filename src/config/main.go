package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/common"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/helpers"

	"gopkg.in/yaml.v3"

	log "github.com/cjlapao/common-go-logger"
	"github.com/cjlapao/common-go/helper"
	"github.com/cjlapao/common-go/security"
)

var globalConfig *Config

// overrideResolver supplies database-backed configuration overrides that
// take precedence over config file, CLI flags and environment variables —
// the central settings service (see src/settings) registers it once at boot,
// after the SQL connection is up. A nil resolver keeps GetKey behavior
// byte-identical to the pre-settings posture (boot phase, legacy JSON mode).
// The settings package owns the thread-safety of the lookup it registers.
var overrideResolver func(key string) (string, bool)

// SetOverrideResolver installs (or with nil, removes) the database override
// hook consulted by GetKey with top priority. It returns the previous
// resolver so tests can restore the prior state.
func SetOverrideResolver(fn func(key string) (string, bool)) func(key string) (string, bool) {
	previous := overrideResolver
	overrideResolver = fn
	return previous
}

var (
	extensions = []string{
		".local.yaml",
		".local.yml",
		".local.json",
		".yaml",
		".yml",
		".json",
	}
)

func findConfigFile(folder, baseName string) string {
	for _, ext := range extensions {
		candidate := filepath.Join(folder, baseName+ext)
		if _, err := os.Stat(candidate); !os.IsNotExist(err) {
			return candidate
		}
	}
	return ""
}

func resolveConfigFile(configFileName, execPath string) string {
	if configFileName != "" {
		if _, err := os.Stat(configFileName); !os.IsNotExist(err) {
			return configFileName
		}
		return ""
	}

	searchLocations := []string{
		filepath.Dir(execPath),
		filepath.Join(filepath.Dir(execPath), "prldevops_config"),
		constants.ServiceDefaultDirectory,
	}
	baseNames := []string{"prldevops_config", "config"}
	for _, location := range searchLocations {
		for _, baseName := range baseNames {
			if fileName := findConfigFile(location, baseName); fileName != "" {
				return fileName
			}
		}
	}
	return ""
}

type Config struct {
	ctx                 basecontext.ApiContext
	mode                string
	command             string
	includeOwnResources bool
	// fileFormat/filename/isLoaded describe the last successful Load and are
	// guarded by loadMu (only the reload path writes them, at a 5 s cadence
	// or on explicit trigger).
	fileFormat string
	filename   string
	isLoaded   bool
	// config is the live snapshot: readers (GetKey and friends) hit the
	// atomic pointer lock-free, writers parse+validate a fresh ConfigFile
	// and publish it in one swap (task 05: live config reload without a
	// half-applied state).
	config atomic.Pointer[ConfigFile]
	// loadMu serialises writers: Load, Refresh, SetKey, reload, Save.
	loadMu sync.Mutex
}

// current returns the live snapshot; never nil once New has run.
func (c *Config) current() *ConfigFile {
	if snapshot := c.config.Load(); snapshot != nil {
		return snapshot
	}

	return &ConfigFile{}
}

// copyOf returns an independently mutable copy (the Environment map is the
// only reference field readers touch; the copy-on-write discipline keeps the
// published snapshot immutable for lock-free readers).
func (f *ConfigFile) copy() *ConfigFile {
	clone := *f
	if f.Environment != nil {
		clone.Environment = make(map[string]string, len(f.Environment)+1)
		for k, v := range f.Environment {
			clone.Environment[k] = v
		}
	}

	return &clone
}

func New(ctx basecontext.ApiContext) *Config {
	globalConfig = &Config{
		mode:       "api",
		ctx:        ctx,
		fileFormat: "yaml",
		filename:   "prldevops_config",
	}
	globalConfig.config.Store(&ConfigFile{})

	helpers.SetSettingResolver(globalConfig.GetKey)
	helpers.SetLocalSettingResolver(globalConfig.GetLocalKey)
	globalConfig.LogLevel(false)
	return globalConfig
}

func Get() *Config {
	if globalConfig == nil {
		ctx := basecontext.NewBaseContext()
		return New(ctx)
	}

	return globalConfig
}

func (c *Config) Load() bool {
	c.loadMu.Lock()
	defer c.loadMu.Unlock()

	if c.isLoaded {
		return true
	}

	execPath, err := os.Executable()
	if err != nil {
		c.ctx.LogErrorf("Error getting executable path: %s", err.Error())
		c.isLoaded = false
		return false
	}

	fileName := resolveConfigFile(
		helper.GetFlagValue(constants.CONFIG_FILE_FLAG, ""),
		execPath,
	)

	if fileName == "" {
		c.ctx.LogInfof("No configuration file found")
		c.isLoaded = false
		return false
	}

	c.ctx.LogInfof("Loading configuration from %s", fileName)
	content, err := helper.ReadFromFile(fileName)
	if err != nil {
		c.ctx.LogErrorf("Error reading configuration file: %s", err.Error())
		c.isLoaded = false
		return false
	}

	if content == nil {
		c.ctx.LogErrorf("Error reading configuration file: content is nil")
		c.isLoaded = false
		return false
	}

	var file ConfigFile
	if strings.HasSuffix(fileName, ".json") {
		err = json.Unmarshal(content, &file)
		if err != nil {
			c.ctx.LogErrorf("Error reading configuration file: %s", err.Error())
			c.isLoaded = false
			return false
		}
		c.fileFormat = "json"
	} else {
		err = yaml.Unmarshal(content, &file)
		if err != nil {
			c.ctx.LogErrorf("Error reading configuration file: %s", err.Error())
			c.isLoaded = false
			return false
		}
		c.fileFormat = "yaml"
	}

	if file.Environment == nil {
		file.Environment = make(map[string]string)
	}

	c.config.Store(&file)
	c.LogLevel(false)
	c.filename = fileName
	c.isLoaded = true
	return true
}

func (c *Config) Save() bool {
	c.loadMu.Lock()
	fileFormat := c.fileFormat
	filename := strings.TrimSuffix(c.filename, filepath.Ext(c.filename))
	content := *c.current()
	c.loadMu.Unlock()

	var out []byte
	var err error

	switch fileFormat {
	case "json":
		out, err = json.Marshal(content)
		if err != nil {
			c.ctx.LogErrorf("Error saving configuration file: %s", err.Error())
			return false
		}
	case "yaml":
		out, err = yaml.Marshal(content)
		if err != nil {
			c.ctx.LogErrorf("Error saving configuration file: %s", err.Error())
			return false
		}
	}

	err = helper.WriteToFile(string(out), fmt.Sprintf("%s.%s", filename, fileFormat))
	if err != nil {
		c.ctx.LogErrorf("Error saving configuration file: %s", err.Error())
		return false
	}

	return true
}

func (c *Config) Refresh() bool {
	c.loadMu.Lock()
	c.isLoaded = false
	c.loadMu.Unlock()

	return c.Load()
}

func (c *Config) CleanReverseProxyDataFromConfig() error {
	c.loadMu.Lock()
	defer c.loadMu.Unlock()

	updated := c.current().copy()
	updated.ReverseProxy = nil
	c.config.Store(updated)
	return nil
}

func (c *Config) LogLevel(silent bool) string {
	logLevel := c.GetKey(constants.LOG_LEVEL_ENV_VAR)
	switch strings.ToLower(logLevel) {
	case "debug":
		logLevel = "DEBUG"
		common.Logger.LogLevel = log.Debug
	case "info":
		logLevel = "INFO"
		common.Logger.LogLevel = log.Info
	case "warn":
		logLevel = "WARN"
		common.Logger.LogLevel = log.Warning
	case "error":
		logLevel = "ERROR"
		common.Logger.LogLevel = log.Error
	default:
		common.Logger.LogLevel = log.Info
		if logLevel != "" && !silent {
			common.Logger.Warn("Invalid log level %s, defaulting to INFO", logLevel)
		}
	}
	if logLevel != "" && !silent {
		common.Logger.Info("Log Level set to %v", common.Logger.LogLevel)
	}
	return logLevel
}

func (c *Config) EncryptionPrivateKey() string {
	securityKey := c.GetKey(constants.ENCRYPTION_SECURITY_KEY_ENV_VAR)
	if securityKey == "" {
		return ""
	}

	decoded, err := security.DecodeBase64String(securityKey)
	if err != nil {
		common.Logger.Error("Error decoding TLS Private Key: %v", err.Error())
		return ""
	}
	securityKey = decoded
	return securityKey
}

func (c *Config) RootPassword() string {
	password := c.GetKey(constants.ROOT_PASSWORD_ENV_VAR)
	if password == "" {
		return ""
	}
	return password
}

func (c *Config) Source() string {
	source := c.GetKey(constants.SOURCE_ENV_VAR)
	if source == "" {
		source = c.Mode()
	}

	return source
}

func (c *Config) SetRunningCommand(command string) {
	c.command = command
}

func (c *Config) GetRunningCommand() string {
	return c.command
}

// OrchestratorVmRefetchInterval returns how often the orchestrator live-fetches VM
// data from its hosts (bypassing host caches). Defaults to 5 minutes.
func (c *Config) OrchestratorVmRefetchInterval() time.Duration {
	intervalEnvValue := c.GetKey(constants.ORCHESTRATOR_VM_REFETCH_INTERVAL_SECONDS_ENV_VAR)
	if intervalEnvValue == "" {
		return time.Duration(constants.DEFAULT_ORCHESTRATOR_VM_REFETCH_INTERVAL_SECONDS) * time.Second
	}
	return time.Duration(c.GetIntKey(constants.ORCHESTRATOR_VM_REFETCH_INTERVAL_SECONDS_ENV_VAR)) * time.Second
}

func (c *Config) GetKey(key string) string {
	value := ""
	for k, v := range c.current().Environment {
		if strings.EqualFold(k, key) {
			value = v
			break
		}
	}

	if flagValue := helper.GetFlagValue(key, ""); flagValue != "" {
		value = flagValue
	}

	if envValue, exists := os.LookupEnv(key); exists {
		value = envValue
	}

	// Database-backed overrides win over everything above (central settings
	// service). Found-semantics matter: a present-but-empty override is a
	// deliberate clear of the environment value, hence the found check.
	if overrideResolver != nil {
		if override, found := overrideResolver(key); found {
			return override
		}
	}

	return value
}

// GetLocalKey resolves a machine-local setting: config file, then CLI flag,
// then environment. It deliberately skips the database-backed override layer
// GetKey applies, for knobs that must never be shared across replicas (for
// example the node identity) or that are needed before the database is open.
func (c *Config) GetLocalKey(key string) string {
	value, _ := c.ConfigFileValue(key)
	if envValue, exists := os.LookupEnv(key); exists {
		value = envValue
	}
	return value
}

// ConfigFileValue reports whether a key is set in the loaded config file
// (case-insensitive), exposing the lowest GetKey layer for source display
// by the settings service. CLI flags are folded into the same layer.
func (c *Config) ConfigFileValue(key string) (string, bool) {
	for k, v := range c.current().Environment {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}
	if flagValue := helper.GetFlagValue(key, ""); flagValue != "" {
		return flagValue, true
	}
	return "", false
}

func (c *Config) GetIntKey(key string) int {
	value := c.GetKey(key)
	if value == "" {
		return 0
	}

	intVal, err := strconv.Atoi(value)
	if err != nil {
		return 0
	}

	return intVal
}

func (c *Config) GetBoolKey(key string) bool {
	value := c.GetKey(key)
	if value == "" {
		return false
	}

	boolVal, err := strconv.ParseBool(value)
	if err != nil {
		return false
	}

	return boolVal
}

func (c *Config) SetKey(key string, value string) {
	c.loadMu.Lock()
	defer c.loadMu.Unlock()

	updated := c.current().copy()
	if updated.Environment == nil {
		updated.Environment = make(map[string]string)
	}
	updated.Environment[strings.ToLower(key)] = value
	c.config.Store(updated)
}

func (c *Config) SetIntKey(key string, value int) {
	c.SetKey(key, strconv.Itoa(value))
}

func (c *Config) SetBoolKey(key string, value bool) {
	c.SetKey(key, strconv.FormatBool(value))
}

func (c *Config) GetConfig() *ConfigFile {
	return c.current()
}

func (c *Config) GetFilename() string {
	c.loadMu.Lock()
	defer c.loadMu.Unlock()
	return c.filename
}

func (c *Config) GetConfigContent() ([]byte, error) {
	c.loadMu.Lock()
	fileFormat := c.fileFormat
	c.loadMu.Unlock()

	content := *c.current()

	switch fileFormat {
	case "json":
		return json.Marshal(content)
	case "yaml":
		return yaml.Marshal(content)
	default:
		return yaml.Marshal(content)
	}
}
