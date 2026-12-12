package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"tide-node/configs"
)

// Config represents the persistent user configuration stored in config.yaml.
type Config struct {
	Node      NodeConfig      `yaml:"node"`
	Gateway   GatewayConfig   `yaml:"gateway"`
	Schedule  ScheduleConfig  `yaml:"schedule"`
	Providers ProvidersConfig `yaml:"providers"`
}

type NodeConfig struct {
	DataDir         string `yaml:"data_dir"`
	AutoStart       bool   `yaml:"auto_start"`
	MirrorPreset    string `yaml:"mirror_preset"` // "default" | "cn"
	Theme           string `yaml:"theme"`         // "system" | "light" | "dark"
	WizardCompleted bool   `yaml:"wizard_completed"`
}

type GatewayConfig struct {
	ListenAddr        string   `yaml:"listen_addr"`
	AllowedCIDRs      []string `yaml:"allowed_cidrs"`
	BearerToken       string   `yaml:"bearer_token"`
	ImmichPathKey     string   `yaml:"immich_path_key"`
	GPUMaxConcurrency int      `yaml:"gpu_max_concurrency"`
	GPUQueueTimeoutMs int      `yaml:"gpu_queue_timeout_ms"`
}

type ScheduleConfig struct {
	AvoidProcesses    []string `yaml:"avoid_processes"`
	ResumeIdleSeconds int      `yaml:"resume_idle_seconds"`
	IdleWebhookURL    string   `yaml:"idle_webhook_url"`
}

type ProvidersConfig struct {
	Ollama   OllamaConfig   `yaml:"ollama"`
	LAMQ     LAMQConfig     `yaml:"lamq"`
	ImmichML ImmichMLConfig `yaml:"immich_ml"`
	Decision DecisionConfig `yaml:"decision"`
	Vision   VisionConfig   `yaml:"vision"`
	Whisper  WhisperConfig  `yaml:"whisper"`
}

type LAMQConfig struct {
	Enabled       bool     `yaml:"enabled"`
	InternalPort  int      `yaml:"internal_port"`
	Device        string   `yaml:"device,omitempty"`         // "cuda" | "cpu"
	RouterMode    string   `yaml:"router_mode,omitempty"`    // "stock" | "balanced" | "fast"
	Model         string   `yaml:"model,omitempty"`          // Active HF repo id, e.g. "shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB"
	ExposedModels []string `yaml:"exposed_models,omitempty"` // Explicitly enabled models exposed on /v1/*
}

type OllamaConfig struct {
	Enabled       bool     `yaml:"enabled"`
	KeepAlive     string   `yaml:"keep_alive"`
	InternalPort  int      `yaml:"internal_port"`
	BinaryPath    string   `yaml:"binary_path,omitempty"`
	ExposedModels []string `yaml:"exposed_models,omitempty"` // Explicitly enabled models exposed on /v1/*
}

type ImmichMLConfig struct {
	Enabled         bool   `yaml:"enabled"`
	ModelTTLSeconds int    `yaml:"model_ttl_seconds"`
	InternalPort    int    `yaml:"internal_port"`
	Extra           string `yaml:"extra,omitempty"`      // "cuda" | "directml" | "cpu"
	Version         string `yaml:"version,omitempty"`    // Release tag e.g. "v2.2.3" or "main"
	SourceDir       string `yaml:"source_dir,omitempty"` // Optional override for native immich machine-learning dir
}

type DecisionConfig struct {
	Enabled      bool     `yaml:"enabled"`
	Device       string   `yaml:"device"`           // "cpu"
	Mode         string   `yaml:"mode"`             // "auto" | "ollama" | "builtin" | "external"
	Model        string   `yaml:"model"`            // Default decision model when request omits "model"
	Models       []string `yaml:"models,omitempty"` // All Ollama models assigned to System One (/v1/systemone)
	ForceCPU     bool     `yaml:"force_cpu"`
	InternalPort int      `yaml:"internal_port"`
	BinaryPath   string   `yaml:"binary_path,omitempty"`
}

func decisionModelMatch(a, b string) bool {
	na := strings.ToLower(strings.TrimSpace(a))
	nb := strings.ToLower(strings.TrimSpace(b))
	if na == "" || nb == "" {
		return false
	}
	if na == nb {
		return true
	}
	return strings.TrimSuffix(na, ":latest") == strings.TrimSuffix(nb, ":latest")
}

// EffectiveModels returns the deduplicated list of all models configured for System One,
// with the default model (Model) placed first when set.
func (d DecisionConfig) EffectiveModels() []string {
	out := make([]string, 0, len(d.Models)+1)
	appendUnique := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		for _, cur := range out {
			if decisionModelMatch(cur, name) {
				return
			}
		}
		out = append(out, name)
	}
	appendUnique(d.Model)
	for _, m := range d.Models {
		appendUnique(m)
	}
	return out
}

// DefaultModel returns the primary decision model used when a /v1/systemone request omits "model".
func (d DecisionConfig) DefaultModel() string {
	if def := strings.TrimSpace(d.Model); def != "" {
		return def
	}
	list := d.EffectiveModels()
	if len(list) > 0 {
		return list[0]
	}
	return ""
}

// HasModel reports whether name is included in System One's configured decision models.
func (d DecisionConfig) HasModel(name string) bool {
	for _, m := range d.EffectiveModels() {
		if decisionModelMatch(m, name) {
			return true
		}
	}
	return false
}

// ResolveModel resolves an incoming request's model field against configured decision models,
// returning the canonical configured name if matched, the default model if empty, or the
// caller's explicit model name otherwise.
func (d DecisionConfig) ResolveModel(requested string) string {
	req := strings.TrimSpace(requested)
	if req == "" {
		return d.DefaultModel()
	}
	for _, m := range d.EffectiveModels() {
		if decisionModelMatch(m, req) {
			return m
		}
	}
	return req
}

type VisionConfig struct {
	Enabled         bool   `yaml:"enabled"`
	InternalPort    int    `yaml:"internal_port"`
	Extra           string `yaml:"extra,omitempty"`        // "cuda" | "directml" | "cpu"
	TaggerModel     string `yaml:"tagger_model,omitempty"` // "SmilingWolf/wd-swinv2-tagger-v3" | "SmilingWolf/wd-eva02-large-tagger-v3"
	ModelTTLSeconds int    `yaml:"model_ttl_seconds"`
}

type WhisperConfig struct {
	Enabled         bool   `yaml:"enabled"`
	InternalPort    int    `yaml:"internal_port"`
	Extra           string `yaml:"extra,omitempty"` // "cuda" | "cpu"
	Model           string `yaml:"model,omitempty"` // "large-v3-turbo" | "medium" | "small" | "tiny"
	ModelTTLSeconds int    `yaml:"model_ttl_seconds"`
}

// Catalog defines externalized engine URLs, mirrors, and recommended models.
type Catalog struct {
	Ollama   OllamaCatalog   `yaml:"ollama"`
	LAMQ     LAMQCatalog     `yaml:"lamq"`
	ImmichML ImmichMLCatalog `yaml:"immich_ml"`
	Decision DecisionCatalog `yaml:"decision"`
	Vision   VisionCatalog   `yaml:"vision"`
	Whisper  WhisperCatalog  `yaml:"whisper"`
}

type LAMQCatalog struct {
	SourceZipURL      map[string]string  `yaml:"source_zip_url"`
	PythonVersion     string             `yaml:"python_version"`
	DefaultDevice     string             `yaml:"default_device"`
	DefaultRouterMode string             `yaml:"default_router_mode"`
	DefaultModel      string             `yaml:"default_model"`
	RecommendedModels []RecommendedModel `yaml:"recommended_models"`
}

type OllamaCatalog struct {
	PortableURL           map[string]string  `yaml:"portable_url"`
	MLXPortableURL        map[string]string  `yaml:"mlx_portable_url"`
	RecommendedModels12GB []RecommendedModel `yaml:"recommended_models_12gb"`
}

type RecommendedModel struct {
	ID     string `yaml:"id"`
	Label  string `yaml:"label"`
	VRAMMB int    `yaml:"vram_mb"`
}

type ImmichMLCatalog struct {
	UVURL         map[string]string `yaml:"uv_url"`
	SourceZipURL  map[string]string `yaml:"source_zip_url"`
	PythonVersion string            `yaml:"python_version"`
	DefaultExtra  string            `yaml:"default_extra"`
	PyPIMirrorCN  string            `yaml:"pypi_mirror_cn"`
	HFMirrorCN    string            `yaml:"hf_mirror_cn"`
}

type DecisionCatalog struct {
	Engine       string            `yaml:"engine"`
	DefaultModel string            `yaml:"default_model"`
	Device       string            `yaml:"device"`
	BinaryURL    map[string]string `yaml:"binary_url"`
}

type VisionCatalog struct {
	DefaultExtra       string `yaml:"default_extra"`
	DefaultTaggerModel string `yaml:"default_tagger_model"`
	AnimeFaceRepo      string `yaml:"anime_face_repo"`
	AnimeFaceFile      string `yaml:"anime_face_file"`
	CCIPRepo           string `yaml:"ccip_repo"`
	CCIPFile           string `yaml:"ccip_file"`
	SigLIPRepo         string `yaml:"siglip_repo"`
}

type WhisperCatalog struct {
	DefaultExtra string `yaml:"default_extra"`
	DefaultModel string `yaml:"default_model"`
}

// GenerateToken generates a cryptographically random key with the given prefix.
func GenerateToken(prefix string, randomBytes int) string {
	b := make([]byte, randomBytes)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failure is practically impossible on modern OSes; panic is safer than weak keys.
		panic(fmt.Errorf("crypto/rand failed: %w", err))
	}
	return prefix + hex.EncodeToString(b)
}

// DefaultConfig returns a secure, ready-to-use default configuration.
func DefaultConfig() *Config {
	dataDir := defaultDataDir()
	return &Config{
		Node: NodeConfig{
			DataDir:         dataDir,
			AutoStart:       false,
			MirrorPreset:    "cn",
			Theme:           "system",
			WizardCompleted: false,
		},
		Gateway: GatewayConfig{
			ListenAddr: "0.0.0.0:9000",
			AllowedCIDRs: []string{
				"127.0.0.1/32",
				"::1/128",
				"192.168.0.0/16",
				"10.0.0.0/8",
				"172.16.0.0/12",
			},
			BearerToken:       GenerateToken("ain_live_", 18),
			ImmichPathKey:     GenerateToken("imk_", 16),
			GPUMaxConcurrency: 1,
			GPUQueueTimeoutMs: 3000,
		},
		Schedule: ScheduleConfig{
			AvoidProcesses:    []string{},
			ResumeIdleSeconds: 180,
			IdleWebhookURL:    "",
		},
		Providers: ProvidersConfig{
			Ollama: OllamaConfig{
				Enabled:      true,
				KeepAlive:    "5m",
				InternalPort: 11434,
			},
			LAMQ: LAMQConfig{
				Enabled:      false,
				InternalPort: 3007,
				Device:       "cuda",
				RouterMode:   "stock",
				Model:        "shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB",
			},
			ImmichML: ImmichMLConfig{
				Enabled:         false,
				ModelTTLSeconds: 180,
				InternalPort:    3003,
				Extra:           "cuda",
				Version:         "main",
			},
			Decision: DecisionConfig{
				Enabled:      true,
				Device:       "cpu",
				Mode:         "auto",
				Model:        "",
				ForceCPU:     true,
				InternalPort: 3004,
			},
			Vision: VisionConfig{
				Enabled:         false,
				InternalPort:    3005,
				Extra:           "cuda",
				TaggerModel:     "SmilingWolf/wd-swinv2-tagger-v3",
				ModelTTLSeconds: 180,
			},
			Whisper: WhisperConfig{
				Enabled:         false,
				InternalPort:    3006,
				Extra:           "cuda",
				Model:           "large-v3-turbo",
				ModelTTLSeconds: 180,
			},
		},
	}
}

func defaultDataDir() string {
	// Prefer D:\TideNodeData if D:\ exists to avoid filling up C:\.
	if info, err := os.Stat(`D:\`); err == nil && info.IsDir() {
		return `D:\TideNodeData`
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".", "TideNodeData")
	}
	return filepath.Join(home, "TideNodeData")
}

// DefaultConfigPath returns %APPDATA%\TideNode\config.yaml when running in Installed mode
// (%LOCALAPPDATA%\Programs\TideNode without portable.flag), or <exeDir>\config.yaml in Portable mode.
func DefaultConfigPath() string {
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		// Explicit portable marker always forces portable config next to exe.
		if _, err := os.Stat(filepath.Join(dir, "portable.flag")); err == nil {
			return filepath.Join(dir, "config.yaml")
		}
		// Installed mode under %LOCALAPPDATA%\Programs\TideNode uses %APPDATA%\TideNode\config.yaml.
		if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
			installDir := filepath.Join(localApp, "Programs", "TideNode")
			if strings.EqualFold(filepath.Clean(dir), filepath.Clean(installDir)) {
				if cfgDir, err := os.UserConfigDir(); err == nil {
					return filepath.Join(cfgDir, "TideNode", "config.yaml")
				}
			}
		}
		// Avoid writing config inside go-build temp dirs during `go run`.
		if !strings.Contains(strings.ToLower(dir), "go-build") && !strings.Contains(strings.ToLower(dir), `\temp\`) {
			return filepath.Join(dir, "config.yaml")
		}
	}
	if cfgDir, err := os.UserConfigDir(); err == nil {
		return filepath.Join(cfgDir, "TideNode", "config.yaml")
	}
	return "config.yaml"
}

// Load reads config.yaml from path; if it does not exist, attempts to restore from
// <defaultDataDir>/config.backup.yaml (e.g. when migrating from Portable to MSI Installed mode),
// otherwise creates and persists DefaultConfig().
func Load(path string) (*Config, bool, error) {
	if path == "" {
		path = DefaultConfigPath()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			cfg := DefaultConfig()
			restored := false
			backupPath := filepath.Join(defaultDataDir(), "config.backup.yaml")
			if bData, bErr := os.ReadFile(backupPath); bErr == nil && len(bData) > 0 {
				if yaml.Unmarshal(bData, cfg) == nil {
					cfg.Normalize()
					restored = true
				}
			}
			if saveErr := Save(path, cfg); saveErr != nil {
				return cfg, !restored, fmt.Errorf("create default config: %w", saveErr)
			}
			return cfg, !restored, nil
		}
		return nil, false, fmt.Errorf("read config %s: %w", path, err)
	}

	cfg := DefaultConfig()
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, false, fmt.Errorf("parse config %s: %w", path, err)
	}
	cfg.Normalize()
	return cfg, false, nil
}

// Normalize fills in missing fields or safe defaults after unmarshaling.
func (c *Config) Normalize() {
	if strings.TrimSpace(c.Node.DataDir) == "" {
		c.Node.DataDir = defaultDataDir()
	}
	if c.Node.MirrorPreset != "default" && c.Node.MirrorPreset != "cn" {
		c.Node.MirrorPreset = "cn"
	}
	if c.Node.Theme != "system" && c.Node.Theme != "light" && c.Node.Theme != "dark" {
		c.Node.Theme = "system"
	}
	if strings.TrimSpace(c.Gateway.ListenAddr) == "" {
		c.Gateway.ListenAddr = "0.0.0.0:9000"
	}
	if len(c.Gateway.AllowedCIDRs) == 0 {
		c.Gateway.AllowedCIDRs = []string{"127.0.0.1/32", "::1/128", "192.168.0.0/16", "10.0.0.0/8"}
	}
	if strings.TrimSpace(c.Gateway.BearerToken) == "" {
		c.Gateway.BearerToken = GenerateToken("ain_live_", 18)
	}
	if strings.TrimSpace(c.Gateway.ImmichPathKey) == "" {
		c.Gateway.ImmichPathKey = GenerateToken("imk_", 16)
	}
	if c.Gateway.GPUMaxConcurrency <= 0 {
		c.Gateway.GPUMaxConcurrency = 1
	}
	if c.Gateway.GPUQueueTimeoutMs <= 0 {
		c.Gateway.GPUQueueTimeoutMs = 3000
	}
	if c.Schedule.ResumeIdleSeconds <= 0 {
		c.Schedule.ResumeIdleSeconds = 180
	}
	if c.Providers.Ollama.InternalPort <= 0 {
		c.Providers.Ollama.InternalPort = 11434
	}
	if strings.TrimSpace(c.Providers.Ollama.KeepAlive) == "" {
		c.Providers.Ollama.KeepAlive = "5m"
	}
	if c.Providers.LAMQ.InternalPort <= 0 {
		c.Providers.LAMQ.InternalPort = 3007
	}
	if strings.TrimSpace(c.Providers.LAMQ.Device) == "" {
		c.Providers.LAMQ.Device = "cuda"
	}
	if strings.TrimSpace(c.Providers.LAMQ.RouterMode) == "" {
		c.Providers.LAMQ.RouterMode = "stock"
	}
	if strings.TrimSpace(c.Providers.LAMQ.Model) == "" {
		c.Providers.LAMQ.Model = "shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB"
	}
	if c.Providers.ImmichML.InternalPort <= 0 {
		c.Providers.ImmichML.InternalPort = 3003
	}
	if c.Providers.ImmichML.ModelTTLSeconds <= 0 {
		c.Providers.ImmichML.ModelTTLSeconds = 180
	}
	if strings.TrimSpace(c.Providers.ImmichML.Extra) == "" {
		c.Providers.ImmichML.Extra = "cuda"
	}
	if strings.TrimSpace(c.Providers.ImmichML.Version) == "" {
		c.Providers.ImmichML.Version = "main"
	}
	if c.Providers.Decision.InternalPort <= 0 {
		c.Providers.Decision.InternalPort = 3004
	}
	if strings.TrimSpace(c.Providers.Decision.Device) == "" {
		c.Providers.Decision.Device = "cpu"
	}
	if strings.TrimSpace(c.Providers.Decision.Mode) == "" {
		c.Providers.Decision.Mode = "auto"
	}
	if c.Providers.Vision.InternalPort <= 0 {
		c.Providers.Vision.InternalPort = 3005
	}
	if strings.TrimSpace(c.Providers.Vision.Extra) == "" {
		c.Providers.Vision.Extra = "cuda"
	}
	if strings.TrimSpace(c.Providers.Vision.TaggerModel) == "" {
		c.Providers.Vision.TaggerModel = "SmilingWolf/wd-swinv2-tagger-v3"
	}
	if c.Providers.Vision.ModelTTLSeconds <= 0 {
		c.Providers.Vision.ModelTTLSeconds = 180
	}
	if c.Providers.Whisper.InternalPort <= 0 {
		c.Providers.Whisper.InternalPort = 3006
	}
	if strings.TrimSpace(c.Providers.Whisper.Extra) == "" {
		c.Providers.Whisper.Extra = "cuda"
	}
	if strings.TrimSpace(c.Providers.Whisper.Model) == "" {
		c.Providers.Whisper.Model = "large-v3-turbo"
	}
	if c.Providers.Whisper.ModelTTLSeconds <= 0 {
		c.Providers.Whisper.ModelTTLSeconds = 180
	}
}

// ListenPort returns the numeric port string extracted from Gateway.ListenAddr (default "9000").
func (c *Config) ListenPort() string {
	addr := strings.TrimSpace(c.Gateway.ListenAddr)
	if idx := strings.LastIndex(addr, ":"); idx >= 0 && idx+1 < len(addr) {
		return addr[idx+1:]
	}
	return "9000"
}

// Save atomically writes Config to path in YAML format.
func Save(path string, cfg *Config) error {
	if path == "" {
		path = DefaultConfigPath()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}

	// Best-effort mirror to <data_dir>/config.backup.yaml so upgrading between Portable & MSI Installed mode
	// or reinstalling the client preserves all models, tokens, and settings automatically.
	if cfg != nil && strings.TrimSpace(cfg.Node.DataDir) != "" {
		if info, err := os.Stat(cfg.Node.DataDir); err == nil && info.IsDir() {
			backupPath := filepath.Join(cfg.Node.DataDir, "config.backup.yaml")
			if !strings.EqualFold(filepath.Clean(backupPath), filepath.Clean(path)) {
				bTmp := backupPath + ".tmp"
				if os.WriteFile(bTmp, data, 0o600) == nil {
					_ = os.Rename(bTmp, backupPath)
				}
			}
		}
	}
	return nil
}

// Clone returns a deep copy of Config so callers can mutate safely.
func (c *Config) Clone() *Config {
	cp := *c
	cp.Gateway.AllowedCIDRs = append([]string(nil), c.Gateway.AllowedCIDRs...)
	cp.Schedule.AvoidProcesses = append([]string(nil), c.Schedule.AvoidProcesses...)
	cp.Providers.Ollama.ExposedModels = append([]string(nil), c.Providers.Ollama.ExposedModels...)
	cp.Providers.LAMQ.ExposedModels = append([]string(nil), c.Providers.LAMQ.ExposedModels...)
	return &cp
}

// LoadCatalog loads the embedded catalog.yaml and merges an optional external override file.
func LoadCatalog(overridePaths ...string) (*Catalog, error) {
	cat := &Catalog{}
	if err := yaml.Unmarshal(configs.DefaultCatalogYAML, cat); err != nil {
		return nil, fmt.Errorf("parse embedded catalog: %w", err)
	}
	for _, p := range overridePaths {
		if p == "" {
			continue
		}
		if data, err := os.ReadFile(p); err == nil {
			_ = yaml.Unmarshal(data, cat)
		}
	}
	return cat, nil
}
