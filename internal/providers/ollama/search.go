package ollama

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"

	"tide-node/internal/providers"
)

// SearchModels queries ollama.com/search for matching models and falls back to curated 2026 entries if offline.
func (p *Provider) SearchModels(ctx context.Context, query string) ([]providers.ModelSearchResult, error) {
	q := strings.TrimSpace(query)
	searchURL := "https://ollama.com/search"
	if q != "" {
		searchURL += "?q=" + url.QueryEscape(q)
	}

	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, searchURL, nil)
	if err != nil {
		return fallbackSearch(q), err
	}
	req.Header.Set("User-Agent", "TideNode/1.0 (+https://ollama.com)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml")

	resp, err := p.client.Do(req)
	if err != nil {
		return fallbackSearch(q), fmt.Errorf("在线搜索不可达（已显示内置精选索引）: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fallbackSearch(q), fmt.Errorf("ollama.com 返回 HTTP %d（已显示内置精选索引）", resp.StatusCode)
	}

	results, parseErr := ParseOllamaSearchHTML(resp.Body)
	if parseErr != nil || len(results) == 0 {
		fb := fallbackSearch(q)
		if len(fb) > 0 {
			return fb, nil
		}
		return results, parseErr
	}
	if len(results) > 20 {
		results = results[:20]
	}
	return results, nil
}

// ParseOllamaSearchHTML parses ollama.com/search HTML cards using x/net/html.
func ParseOllamaSearchHTML(r io.Reader) ([]providers.ModelSearchResult, error) {
	doc, err := html.Parse(r)
	if err != nil {
		return nil, err
	}

	var results []providers.ModelSearchResult
	seen := make(map[string]struct{})

	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && (n.Data == "li" || n.Data == "div") && hasAttr(n, "x-test-model") {
			if item, ok := extractModelCard(n); ok {
				if _, dup := seen[item.Name]; !dup {
					seen[item.Name] = struct{}{}
					results = append(results, item)
				}
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	// Fallback DOM strategy: if ollama.com changes x-test-model attributes, still match /library/<slug> links.
	if len(results) == 0 {
		var walkLinks func(*html.Node)
		walkLinks = func(n *html.Node) {
			if n.Type == html.ElementNode && n.Data == "a" {
				if href := getAttr(n, "href"); strings.HasPrefix(href, "/library/") {
					slug := strings.TrimPrefix(href, "/library/")
					if idx := strings.IndexAny(slug, "?/#"); idx >= 0 {
						slug = slug[:idx]
					}
					slug = strings.TrimSpace(slug)
					if slug != "" && !strings.Contains(slug, "/") {
						if _, dup := seen[slug]; !dup {
							seen[slug] = struct{}{}
							item, _ := extractModelCard(n)
							if item.Name == "" {
								item.Name = slug
							}
							results = append(results, item)
						}
					}
					return
				}
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walkLinks(c)
			}
		}
		walkLinks(doc)
	}
	return results, nil
}

func extractModelCard(card *html.Node) (providers.ModelSearchResult, bool) {
	item := providers.ModelSearchResult{Source: "ollama.com"}

	var visit func(*html.Node)
	visit = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch {
			case n.Data == "a":
				if href := getAttr(n, "href"); strings.HasPrefix(href, "/library/") && item.Name == "" {
					slug := strings.TrimPrefix(href, "/library/")
					if idx := strings.IndexAny(slug, "?/#"); idx >= 0 {
						slug = slug[:idx]
					}
					item.Name = strings.TrimSpace(slug)
				}
			case hasAttr(n, "x-test-search-response-title"):
				if t := cleanText(n); t != "" {
					item.Name = t
				}
			case hasAttr(n, "x-test-size"):
				if sz := cleanText(n); sz != "" {
					item.Sizes = appendUnique(item.Sizes, sz)
				}
			case hasAttr(n, "x-test-capability"):
				if capStr := cleanText(n); capStr != "" {
					item.Capabilities = appendUnique(item.Capabilities, capStr)
				}
			case hasAttr(n, "x-test-pull-count"):
				if pulls := cleanText(n); pulls != "" {
					item.Pulls = pulls
				}
			case hasAttr(n, "x-test-updated"):
				if upd := cleanText(n); upd != "" {
					item.Updated = upd
				}
			case n.Data == "p" && item.Description == "":
				if desc := cleanText(n); len(desc) >= 6 {
					item.Description = desc
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(card)

	if item.Name == "" {
		return item, false
	}
	return item, true
}

func hasAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if a.Key == key {
			return true
		}
	}
	return false
}

func getAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func cleanText(n *html.Node) string {
	var b strings.Builder
	var rec func(*html.Node)
	rec = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			rec(c)
		}
	}
	rec(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

func appendUnique(slice []string, val string) []string {
	for _, s := range slice {
		if strings.EqualFold(s, val) {
			return slice
		}
	}
	return append(slice, val)
}

// Curated 2026 fallback index so search still feels instant & helpful even when offline.
var curatedIndex = []providers.ModelSearchResult{
	{
		Name:         "qwen4",
		Description:  "阿里最新一代 Qwen4 旗舰稀疏 MoE 模型，35B 总参仅 3B 激活，原生超长上下文。",
		Sizes:        []string{"35b-a3b"},
		Capabilities: []string{"thinking", "tools", "vision"},
		Pulls:        "最新旗舰",
		Source:       "catalog",
	},
	{
		Name:         "qwen3.5",
		Description:  "原生多模态统一架构，支持文本、图像与视频帧理解，9B/4B 为 12GB 显存甜点主力。",
		Sizes:        []string{"4b", "9b", "14b", "27b"},
		Capabilities: []string{"vision", "tools", "thinking"},
		Pulls:        "12GB 主力推荐",
		Source:       "catalog",
	},
	{
		Name:         "qwen3-embedding",
		Description:  "新一代高精多语种文本向量检索模型，极低显存占用，适合知识库与媒体语义索引。",
		Sizes:        []string{"0.6b", "4b", "8b"},
		Capabilities: []string{"embedding"},
		Pulls:        "向量推荐",
		Source:       "catalog",
	},
	{
		Name:         "deepseek-r1",
		Description:  "开源深度推理系列模型，擅长代码生成、复杂逻辑拆解与数学推理。",
		Sizes:        []string{"8b", "14b", "32b"},
		Capabilities: []string{"thinking"},
		Pulls:        "热门推理",
		Source:       "catalog",
	},
	{
		Name:         "gemma3",
		Description:  "Google 轻量多模态模型，12B 与 4B 版本在 12GB 显卡上吞吐表现极佳。",
		Sizes:        []string{"4b", "12b", "27b"},
		Capabilities: []string{"vision"},
		Pulls:        "热门多模态",
		Source:       "catalog",
	},
	{
		Name:         "bge-m3",
		Description:  "经典多语言稠密+稀疏向量嵌入模型，中文检索稳定可靠。",
		Sizes:        []string{"latest"},
		Capabilities: []string{"embedding"},
		Pulls:        "经典向量",
		Source:       "catalog",
	},
}

func fallbackSearch(query string) []providers.ModelSearchResult {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return append([]providers.ModelSearchResult(nil), curatedIndex...)
	}
	var out []providers.ModelSearchResult
	for _, item := range curatedIndex {
		hay := strings.ToLower(item.Name + " " + item.Description + " " + strings.Join(item.Sizes, " ") + " " + strings.Join(item.Capabilities, " "))
		if strings.Contains(hay, q) {
			out = append(out, item)
		}
	}
	return out
}

// VRAMFitLevel categorizes how comfortably a model size fits the host GPU VRAM.
type VRAMFitLevel string

const (
	VRAMFitLight   VRAMFitLevel = "light"   // < 55% VRAM
	VRAMFitSmooth  VRAMFitLevel = "smooth"  // fits fully in VRAM
	VRAMFitOffload VRAMFitLevel = "offload" // needs RAM hybrid offload or ultra-low quant
	VRAMFitTooBig  VRAMFitLevel = "toobig"  // exceeds practical 12GB+32GB comfort
	VRAMFitUnknown VRAMFitLevel = "unknown"
)

var paramRegex = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)([bm])`)

// EstimateVRAMFit estimates fit for a size tag (e.g. "9b", "35b-a3b", "0.6b") against host VRAM in MB.
func EstimateVRAMFit(sizeTag string, vramTotalMB uint64) (VRAMFitLevel, string) {
	if vramTotalMB == 0 {
		vramTotalMB = 12288 // Default reference: 12GB RTX 4070 Ti
	}
	m := paramRegex.FindStringSubmatch(sizeTag)
	if len(m) < 3 {
		return VRAMFitUnknown, "未知显存"
	}
	val, err := strconv.ParseFloat(m[1], 64)
	if err != nil || val <= 0 {
		return VRAMFitUnknown, "未知显存"
	}
	billions := val
	if strings.EqualFold(m[2], "m") {
		billions = val / 1000.0
	}
	// Approximate Q4_K_M footprint in MB (~640 MB/B + 700 MB runtime/KV).
	estMB := billions*640.0 + 700.0
	ratio := estMB / float64(vramTotalMB)
	switch {
	case ratio <= 0.45:
		return VRAMFitLight, "轻量极速"
	case ratio <= 0.92:
		return VRAMFitSmooth, "全显存流畅"
	case ratio <= 2.30:
		return VRAMFitOffload, "需内存卸载"
	default:
		return VRAMFitTooBig, "超出 12GB"
	}
}
