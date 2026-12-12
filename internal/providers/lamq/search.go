package lamq

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"tide-node/internal/providers"
)

// NormalizeHFRepoID parses full HuggingFace URLs, hf-mirror URLs, hf.co references, or plain owner/repo strings.
// It returns canonical repoID ("owner/repo") and optional quant suffix (e.g. "Q4_K_M").
func NormalizeHFRepoID(raw string) (repoID string, quant string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ""
	}
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")

	for _, hostPrefix := range []string{
		"huggingface.co/",
		"www.huggingface.co/",
		"hf-mirror.com/",
		"www.hf-mirror.com/",
		"hf.co/",
	} {
		if len(s) >= len(hostPrefix) && strings.EqualFold(s[:len(hostPrefix)], hostPrefix) {
			s = s[len(hostPrefix):]
			break
		}
	}

	// Strip query or fragment
	if idx := strings.IndexAny(s, "?#"); idx >= 0 {
		s = s[:idx]
	}
	s = strings.Trim(s, "/")

	// Extract optional Ollama-style :quant suffix (e.g. owner/repo:Q4_K_M)
	if idx := strings.Index(s, ":"); idx >= 0 {
		quant = strings.TrimSpace(s[idx+1:])
		s = s[:idx]
	}

	parts := strings.Split(s, "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", quant
	}
	return parts[0] + "/" + parts[1], quant
}

// ResolveModelPullTarget determines which provider ("lamq" vs "ollama") and normalized model identifier
// should handle a user-entered tag, HuggingFace repo ID, or pasted HuggingFace URL.
func ResolveModelPullTarget(raw string, preferEngine string) (providerID string, normalizedID string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "ollama", ""
	}
	lower := strings.ToLower(trimmed)

	isHFURL := strings.Contains(lower, "huggingface.co/") ||
		strings.Contains(lower, "hf-mirror.com/") ||
		strings.HasPrefix(lower, "hf.co/")
	hasSlash := strings.Contains(trimmed, "/")

	if !isHFURL && !hasSlash {
		// Standard Ollama library tag (e.g. "qwen3.5:9b", "deepseek-r1:14b").
		return "ollama", trimmed
	}

	repoID, quant := NormalizeHFRepoID(trimmed)
	if repoID == "" {
		return "ollama", trimmed
	}

	repoLower := strings.ToLower(repoID)
	isGGUF := strings.Contains(repoLower, "gguf") || quant != ""
	isLAMQ := strings.Contains(repoLower, "lookatmyquant") || strings.Contains(repoLower, "-lamq") || strings.Contains(repoLower, "_lamq")

	if isLAMQ && !isGGUF {
		return "lamq", repoID
	}
	if isGGUF {
		if quant != "" {
			return "ollama", "hf.co/" + repoID + ":" + quant
		}
		return "ollama", "hf.co/" + repoID
	}
	if strings.EqualFold(preferEngine, "lamq") {
		return "lamq", repoID
	}
	return "ollama", "hf.co/" + repoID
}

// SearchModels queries HuggingFace Hub API (respecting CN hf-mirror.com with fallback to huggingface.co)
// and returns matching LookAtMyQuant & GGUF models, falling back to a curated index when offline.
func (p *Provider) SearchModels(ctx context.Context, query string) ([]providers.ModelSearchResult, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return fallbackHFSearch(""), nil
	}

	endpoints := p.hfBaseURLs()
	var lastErr error
	for _, base := range endpoints {
		searchURL := fmt.Sprintf("%s/api/models?search=%s&sort=downloads&direction=-1&limit=20", base, url.QueryEscape(q))
		reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, searchURL, nil)
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", "TideNode/1.0")
		req.Header.Set("Accept", "application/json")

		resp, err := p.client.Do(req)
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			cancel()
			lastErr = fmt.Errorf("%s 返回 HTTP %d", base, resp.StatusCode)
			continue
		}

		var rawModels []hfModelEntry
		decErr := json.NewDecoder(resp.Body).Decode(&rawModels)
		_ = resp.Body.Close()
		cancel()
		if decErr != nil {
			lastErr = decErr
			continue
		}

		results := convertHFSearchEntries(rawModels)
		if len(results) == 0 {
			fb := fallbackHFSearch(q)
			if len(fb) > 0 {
				return fb, nil
			}
		}
		return results, nil
	}

	return fallbackHFSearch(q), fmt.Errorf("HuggingFace 搜索不可达（已显示内置精选索引）: %w", lastErr)
}

type hfModelEntry struct {
	ID           string   `json:"id"`
	ModelID      string   `json:"modelId"`
	Downloads    int64    `json:"downloads"`
	Likes        int64    `json:"likes"`
	PipelineTag  string   `json:"pipeline_tag"`
	Tags         []string `json:"tags"`
	LastModified string   `json:"lastModified"`
}

func convertHFSearchEntries(entries []hfModelEntry) []providers.ModelSearchResult {
	out := make([]providers.ModelSearchResult, 0, len(entries))
	for _, e := range entries {
		id := strings.TrimSpace(e.ID)
		if id == "" {
			id = strings.TrimSpace(e.ModelID)
		}
		if id == "" || !strings.Contains(id, "/") {
			continue
		}
		lowerID := strings.ToLower(id)
		hasGGUF := strings.Contains(lowerID, "gguf")
		hasLAMQ := strings.Contains(lowerID, "lookatmyquant")
		hasMLX := strings.Contains(lowerID, "mlx")
		for _, t := range e.Tags {
			lt := strings.ToLower(t)
			if lt == "gguf" {
				hasGGUF = true
			}
			if lt == "lookatmyquant" || lt == "lamq" {
				hasLAMQ = true
			}
			if lt == "mlx" {
				hasMLX = true
			}
		}

		var caps []string
		desc := "HuggingFace 开源模型仓库"
		source := "huggingface"
		if hasLAMQ && !hasGGUF {
			caps = append(caps, "LookAtMyQuant", "CUDA")
			desc = "LookAtMyQuant 极限量化模型，支持由内置 LookAtMyQuant 引擎直接下载并运行"
			source = "hf:lamq"
		} else if hasGGUF {
			caps = append(caps, "GGUF", "Ollama")
			desc = "标准 GGUF 量化模型，可通过 Ollama 直接拉取（hf.co/" + id + "）"
			source = "hf:gguf"
		} else {
			if hasMLX {
				caps = append(caps, "MLX")
			}
			if e.PipelineTag != "" {
				caps = append(caps, e.PipelineTag)
			}
			desc = "非 GGUF / 非 LookAtMyQuant 仓库（如为 LookAtMyQuant 衍生包仍可尝试拉取）"
			source = "hf:other"
		}

		pulls := formatDownloadCount(e.Downloads)
		updated := ""
		if len(e.LastModified) >= 10 {
			updated = e.LastModified[:10]
		}
		out = append(out, providers.ModelSearchResult{
			Name:         id,
			Description:  desc,
			Capabilities: caps,
			Pulls:        pulls,
			Updated:      updated,
			Source:       source,
		})
	}
	return out
}

func formatDownloadCount(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM 下载", float64(n)/1_000_000.0)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK 下载", float64(n)/1_000.0)
	case n > 0:
		return fmt.Sprintf("%d 下载", n)
	default:
		return ""
	}
}

var curatedHFIndex = []providers.ModelSearchResult{
	{
		Name:         "shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB",
		Description:  "Qwen4-35B-A3B 冷热分层极限量化版：仅需 3.5GB 显存/内存 + 10.6GB 闪存流式推理，内置 stock/fast 双路由模式。",
		Capabilities: []string{"LookAtMyQuant", "CUDA", "MoE 35B"},
		Pulls:        "精选推荐",
		Source:       "hf:lamq",
	},
	{
		Name:         "shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-14.0GB",
		Description:  "Qwen4-35B-A3B 高精度 CUDA 打包版（14.0GB），适合高显存或混合卸载场景。",
		Capabilities: []string{"LookAtMyQuant", "CUDA", "MoE 35B"},
		Pulls:        "高精度版",
		Source:       "hf:lamq",
	},
	{
		Name:         "shinmegamiboson/Inkling-2-Mini-LookAtMyQuant-5.4GB",
		Description:  "Inkling-2-Mini 轻量极限量化模型（约 5.4GB），12GB 显存全显存极速推理。",
		Capabilities: []string{"LookAtMyQuant", "CUDA", "轻量极速"},
		Pulls:        "12GB 甜点",
		Source:       "hf:lamq",
	},
	{
		Name:         "unsloth/Qwen3.5-9B-GGUF",
		Description:  "Unsloth 动态量化 Qwen3.5 9B GGUF，可直接通过 Ollama 拉取并在 12GB 显存流畅运行。",
		Sizes:        []string{"Q4_K_M", "Q6_K"},
		Capabilities: []string{"GGUF", "Ollama"},
		Pulls:        "热门 GGUF",
		Source:       "hf:gguf",
	},
	{
		Name:         "bartowski/gemma-3-12b-it-GGUF",
		Description:  "Google Gemma 3 12B Instruct GGUF 量化版，可直接通过 Ollama 拉取。",
		Sizes:        []string{"Q4_K_M", "IQ4_XS"},
		Capabilities: []string{"GGUF", "Ollama"},
		Pulls:        "热门 GGUF",
		Source:       "hf:gguf",
	},
}

func fallbackHFSearch(query string) []providers.ModelSearchResult {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return append([]providers.ModelSearchResult(nil), curatedHFIndex...)
	}
	var out []providers.ModelSearchResult
	for _, item := range curatedHFIndex {
		hay := strings.ToLower(item.Name + " " + item.Description + " " + strings.Join(item.Capabilities, " "))
		if strings.Contains(hay, q) {
			out = append(out, item)
		}
	}
	return out
}
