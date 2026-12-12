package ollama

import (
	"strings"
	"testing"
)

func TestParseOllamaSearchHTML(t *testing.T) {
	sample := `<!doctype html><html><body><ul>
		<li x-test-model>
			<a href="/library/qwen4">
				<h2><span x-test-search-response-title>qwen4</span></h2>
				<p>Next generation sparse MoE foundation model with 1M context.</p>
				<span x-test-capability>vision</span>
				<span x-test-capability>tools</span>
				<span x-test-size>35b-a3b</span>
				<span x-test-pull-count>1.8M</span>
				<span x-test-updated>2 days ago</span>
			</a>
		</li>
		<li x-test-model>
			<a href="/library/qwen3.5">
				<p>Unified multimodal model family.</p>
				<span x-test-size>4b</span>
				<span x-test-size>9b</span>
				<span x-test-pull-count>5.2M</span>
			</a>
		</li>
	</ul></body></html>`

	res, err := ParseOllamaSearchHTML(strings.NewReader(sample))
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(res) != 2 {
		t.Fatalf("expected 2 results, got %d", len(res))
	}
	if res[0].Name != "qwen4" || res[0].Pulls != "1.8M" || len(res[0].Sizes) != 1 || res[0].Sizes[0] != "35b-a3b" {
		t.Fatalf("unexpected first result: %+v", res[0])
	}
	if res[1].Name != "qwen3.5" || len(res[1].Sizes) != 2 {
		t.Fatalf("unexpected second result: %+v", res[1])
	}
}

func TestEstimateVRAMFit(t *testing.T) {
	lvl, _ := EstimateVRAMFit("0.6b", 12288)
	if lvl != VRAMFitLight {
		t.Fatalf("expected light for 0.6b, got %s", lvl)
	}
	lvl, _ = EstimateVRAMFit("9b", 12288)
	if lvl != VRAMFitSmooth {
		t.Fatalf("expected smooth for 9b, got %s", lvl)
	}
	lvl, _ = EstimateVRAMFit("35b-a3b", 12288)
	if lvl != VRAMFitOffload {
		t.Fatalf("expected offload for 35b-a3b, got %s", lvl)
	}
	lvl, _ = EstimateVRAMFit("72b", 12288)
	if lvl != VRAMFitTooBig {
		t.Fatalf("expected toobig for 72b, got %s", lvl)
	}
}
