package providers

import (
	"context"
	"net/url"
)

type ResourceType string

const (
	ResourceGPU ResourceType = "gpu"
	ResourceCPU ResourceType = "cpu"
)

type AuthMode string

const (
	AuthBearerToken AuthMode = "bearer"   // Validate Authorization: Bearer <token>
	AuthPathKey     AuthMode = "path_key" // Validate and strip /{path_key} segment after StripPrefix
	AuthNone        AuthMode = "none"     // LAN CIDR whitelist only
)

type ProviderMeta struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Resource    ResourceType `json:"resource"`
	DefaultPort int          `json:"default_port"`
}

type EnvReport struct {
	Ready       bool   `json:"ready"`
	Installed   bool   `json:"installed"`
	Detail      string `json:"detail,omitempty"`
	MissingHint string `json:"missing_hint,omitempty"`
	CanAutoFix  bool   `json:"can_auto_fix"`
}

type Progress struct {
	ProviderID string  `json:"provider_id,omitempty"`
	Kind       string  `json:"kind,omitempty"`  // "engine" | "model"
	Stage      string  `json:"stage"`           // "downloading" | "extracting" | "pulling" | "starting" | "done" | "error"
	Percent    float64 `json:"percent"`         // 0.0 - 100.0
	Message    string  `json:"message"`
}

type HealthStatus struct {
	Online      bool   `json:"online"`
	VRAMUsedMB  uint64 `json:"vram_used_mb,omitempty"`
	ActiveModel string `json:"active_model,omitempty"`
	Version     string `json:"version,omitempty"`
	ManagedMode string `json:"managed_mode,omitempty"` // "managed" | "external" | "embedded"
	Error       string `json:"error,omitempty"`
}

type RouteSpec struct {
	ProviderID  string
	Prefix      string       // Public prefix, e.g. "/v1/", "/immich/", "/v1/systemone"
	StripPrefix string       // Prefix stripped before forwarding (e.g. "/immich")
	Upstream    *url.URL     // Loopback upstream, e.g. http://127.0.0.1:11434
	Auth        AuthMode     // Authentication strategy
	Resource    ResourceType // Determines whether GPU semaphore applies
	SupportSSE  bool         // Enable zero-buffer streaming flush
}

// ModelInfo describes a local model managed by a ModelManager provider.
type ModelInfo struct {
	Name       string `json:"name"`
	SizeBytes  int64  `json:"size_bytes"`
	LoadedVRAM bool   `json:"loaded_vram,omitempty"`
	VRAMUsedMB uint64 `json:"vram_used_mb,omitempty"`
}

// Provider is the unified plugin contract for all AI compute engines.
type Provider interface {
	Meta() ProviderMeta

	// Environment detection & zero-CLI automated installation.
	CheckEnv(ctx context.Context) EnvReport
	Install(ctx context.Context, progress chan<- Progress) error

	// Managed process or container lifecycle.
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
	Health(ctx context.Context) HealthStatus

	// VRAM release invoked on DND transition or manual clear.
	// CPU-only providers return nil.
	UnloadVRAM(ctx context.Context) error

	// Dynamic routes mounted by the unified gateway.
	Routes() []RouteSpec
}

// ModelManager is an optional capability interface for providers that manage downloadable models (e.g. Ollama).
type ModelManager interface {
	ListModels(ctx context.Context) ([]ModelInfo, error)
	PullModel(ctx context.Context, modelID string, progress chan<- Progress) error
	DeleteModel(ctx context.Context, modelID string) error
}

// OnDemandModelLoader is an optional capability for single-active-model engines (e.g. LookAtMyQuant)
// enabling transparent on-demand model loading/switching from the unified /v1/ gateway.
type OnDemandModelLoader interface {
	EnsureModelLoaded(ctx context.Context, modelID string) error
}

// ModelUnloader is an optional capability for evicting a single loaded model from VRAM/RAM.
type ModelUnloader interface {
	UnloadModel(ctx context.Context, modelID string) error
}

// ModelSearchResult represents an online or catalog model returned by model search.
type ModelSearchResult struct {
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Sizes        []string `json:"sizes"`        // e.g. ["4b", "9b", "35b-a3b"]
	Capabilities []string `json:"capabilities"` // e.g. ["vision", "tools", "thinking", "embedding"]
	Pulls        string   `json:"pulls"`        // e.g. "2.4M"
	Updated      string   `json:"updated"`      // e.g. "3 days ago"
	Source       string   `json:"source"`       // "ollama.com" | "catalog"
}

// ModelSearcher is an optional capability interface for searching remote model registries.
type ModelSearcher interface {
	SearchModels(ctx context.Context, query string) ([]ModelSearchResult, error)
}

// Configurable is an optional hook allowing Core to notify providers when config changes.
type Configurable interface {
	RefreshConfig()
}

// VersionedProvider is an optional capability for providers supporting version inspection, update check & upgrade.
type VersionedProvider interface {
	CurrentVersion(ctx context.Context) string
	LatestVersion(ctx context.Context) (string, error)
	Upgrade(ctx context.Context, targetVersion string, progress chan<- Progress) error
}

// Reinstaller is an optional capability for providers supporting dependency verification,
// repair, or clean reinstallation while preserving downloaded user models and caches.
type Reinstaller interface {
	Reinstall(ctx context.Context, progress chan<- Progress) error
}
