package lamq

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"tide-node/internal/config"
	"tide-node/internal/providers"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func mockResp(code int, body string) *http.Response {
	return &http.Response{
		StatusCode:    code,
		Header:        make(http.Header),
		ContentLength: int64(len(body)),
		Body:          io.NopCloser(strings.NewReader(body)),
	}
}

func TestNormalizeAndResolveHFTargets(t *testing.T) {
	cases := []struct {
		raw          string
		prefer       string
		wantProvider string
		wantID       string
	}{
		{
			raw:          "https://huggingface.co/shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB",
			prefer:       "ollama",
			wantProvider: "lamq",
			wantID:       "shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB",
		},
		{
			raw:          "https://hf-mirror.com/shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB/tree/main",
			prefer:       "ollama",
			wantProvider: "lamq",
			wantID:       "shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB",
		},
		{
			raw:          "https://huggingface.co/unsloth/Qwen3.5-9B-GGUF",
			prefer:       "lamq",
			wantProvider: "ollama",
			wantID:       "hf.co/unsloth/Qwen3.5-9B-GGUF",
		},
		{
			raw:          "hf.co/unsloth/Qwen3.5-9B-GGUF:Q4_K_M",
			prefer:       "lamq",
			wantProvider: "ollama",
			wantID:       "hf.co/unsloth/Qwen3.5-9B-GGUF:Q4_K_M",
		},
		{
			raw:          "qwen3.5:9b",
			prefer:       "lamq",
			wantProvider: "ollama",
			wantID:       "qwen3.5:9b",
		},
		{
			raw:          "org/custom-packed-model",
			prefer:       "lamq",
			wantProvider: "lamq",
			wantID:       "org/custom-packed-model",
		},
	}

	for _, tc := range cases {
		gotProv, gotID := ResolveModelPullTarget(tc.raw, tc.prefer)
		if gotProv != tc.wantProvider || gotID != tc.wantID {
			t.Errorf("ResolveModelPullTarget(%q, %q) = (%q, %q), want (%q, %q)",
				tc.raw, tc.prefer, gotProv, gotID, tc.wantProvider, tc.wantID)
		}
	}
}

func TestLAMQCheckEnvRoutesPullListAndDelete(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Node.DataDir = tmp
	cat, err := config.LoadCatalog()
	if err != nil {
		t.Fatalf("LoadCatalog failed: %v", err)
	}

	// Mock HuggingFace API & file server via in-memory RoundTripper (no loopback TCP needed)
	const repo = "shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB"
	cfgJSON := `{"model_type":"qwen4_moe"}`
	coldBin := strings.Repeat("A", 4096)

	treeBytes, _ := json.Marshal([]map[string]any{
		{"type": "file", "path": "config.json", "size": len(cfgJSON)},
		{"type": "file", "path": "layer_00_cold.bin", "size": 100, "lfs": map[string]any{"size": len(coldBin)}},
		{"type": "file", "path": ".gitattributes", "size": 12},
	})
	searchBytes, _ := json.Marshal([]map[string]any{
		{
			"id":           repo,
			"downloads":    42500,
			"tags":         []string{"lookatmyquant", "safetensors"},
			"lastModified": "2026-12-10T12:00:00.000Z",
		},
		{
			"id":           "unsloth/Qwen4-35B-A3B-GGUF",
			"downloads":    150000,
			"tags":         []string{"gguf"},
			"lastModified": "2026-12-11T12:00:00.000Z",
		},
	})

	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/models/"+repo+"/tree/main"):
			return mockResp(http.StatusOK, string(treeBytes)), nil
		case r.URL.Path == "/"+repo+"/resolve/main/config.json":
			return mockResp(http.StatusOK, cfgJSON), nil
		case r.URL.Path == "/"+repo+"/resolve/main/layer_00_cold.bin":
			return mockResp(http.StatusOK, coldBin), nil
		case r.URL.Path == "/api/models":
			return mockResp(http.StatusOK, string(searchBytes)), nil
		default:
			return mockResp(http.StatusNotFound, "not found"), nil
		}
	})

	prevDefaultRT := http.DefaultClient.Transport
	http.DefaultClient.Transport = rt
	t.Cleanup(func() { http.DefaultClient.Transport = prevDefaultRT })

	p := New(func() *config.Config { return cfg }, cat, nil)
	p.client = &http.Client{Transport: rt}
	p.hfBaseOvr = []string{"https://mock.hf.local"}

	// 1. Fresh CheckEnv
	rep := p.CheckEnv(context.Background())
	if !rep.Ready || rep.Installed || !rep.CanAutoFix {
		t.Fatalf("unexpected fresh CheckEnv: %+v", rep)
	}

	// 2. Routes check (mounts on unified /v1/ OpenAI gateway)
	routes := p.Routes()
	if len(routes) != 1 || routes[0].Prefix != "/v1/" || routes[0].StripPrefix != "" || !routes[0].SupportSSE {
		t.Fatalf("unexpected routes: %+v", routes)
	}

	// 3. SearchModels via mock HF Hub
	results, err := p.SearchModels(context.Background(), "Qwen4")
	if err != nil {
		t.Fatalf("SearchModels failed: %v", err)
	}
	if len(results) != 2 || results[0].Source != "hf:lamq" || results[1].Source != "hf:gguf" {
		t.Fatalf("unexpected HF search results: %+v", results)
	}

	// 4. PullModel via pure-Go HF downloader
	prog := make(chan providers.Progress, 32)
	err = p.PullModel(context.Background(), "https://huggingface.co/"+repo, prog)
	close(prog)
	if err != nil {
		t.Fatalf("PullModel failed: %v", err)
	}

	// Verify files & .gitattributes skipped
	localDir := p.repoLocalDir(repo)
	if _, err := os.Stat(filepath.Join(localDir, "config.json")); err != nil {
		t.Fatalf("expected config.json downloaded: %v", err)
	}
	if _, err := os.Stat(filepath.Join(localDir, "layer_00_cold.bin")); err != nil {
		t.Fatalf("expected layer_00_cold.bin downloaded: %v", err)
	}
	if _, err := os.Stat(filepath.Join(localDir, ".gitattributes")); !os.IsNotExist(err) {
		t.Fatalf("expected .gitattributes skipped")
	}

	// 5. ListModels
	list, err := p.ListModels(context.Background())
	if err != nil || len(list) != 1 || list[0].Name != repo || list[0].SizeBytes < int64(len(coldBin)) {
		t.Fatalf("unexpected ListModels: %+v (err=%v)", list, err)
	}

	// 6. Traversal delete rejected & real delete succeeds
	if err := p.DeleteModel(context.Background(), "../escape"); err == nil {
		t.Fatal("expected invalid model delete rejected")
	}
	if err := p.DeleteModel(context.Background(), repo); err != nil {
		t.Fatalf("DeleteModel failed: %v", err)
	}
	list2, err := p.ListModels(context.Background())
	if err != nil || len(list2) != 0 {
		t.Fatalf("expected empty models after delete, got %+v", list2)
	}

	// 7. Incomplete repo directory (only config.json or leftover .part file) must NOT show up in ListModels.
	incompleteDir := p.repoLocalDir("org/half-downloaded-model")
	_ = os.MkdirAll(incompleteDir, 0o755)
	_ = os.WriteFile(filepath.Join(incompleteDir, "config.json"), []byte(`{}`), 0o644)
	_ = os.WriteFile(filepath.Join(incompleteDir, "layer_00.bin.part"), []byte("partial"), 0o644)
	if listInc, err := p.ListModels(context.Background()); err != nil || len(listInc) != 0 {
		t.Fatalf("expected incomplete repo excluded from ListModels, got %+v (err=%v)", listInc, err)
	}

	// 8. Partial install (runner + src + venv python only, e.g. aborted mid-install) must report Installed=false & CanAutoFix=true.
	_ = p.ensureRunnerScript()
	_ = os.MkdirAll(p.sourceDir(), 0o755)
	_ = os.WriteFile(filepath.Join(p.sourceDir(), "pyproject.toml"), []byte("[project]\nname='lookatmyquant'\n"), 0o644)
	_ = os.MkdirAll(filepath.Dir(p.venvPythonPath()), 0o755)
	_ = os.WriteFile(p.venvPythonPath(), []byte("stub"), 0o644)
	repPartial := p.CheckEnv(context.Background())
	if !repPartial.Ready || repPartial.Installed || !repPartial.CanAutoFix {
		t.Fatalf("expected partial install to report Installed=false & CanAutoFix=true, got %+v", repPartial)
	}

	// 9. CPU-only torch or missing triton in CUDA mode must report Installed=false & CanAutoFix=true.
	_ = os.WriteFile(p.venvLamqExePath(), []byte("stub"), 0o644)
	for _, pkg := range []string{"torch", "torch-2.14.0.dist-info", "transformers", "safetensors", "tokenizers", "huggingface_hub", "numpy", "PIL"} {
		_ = os.MkdirAll(filepath.Join(p.sitePackagesDir(), pkg), 0o755)
	}
	_ = os.WriteFile(p.versionFilePath(), []byte("main"), 0o644)
	repCPU := p.CheckEnv(context.Background())
	if !repCPU.Ready || repCPU.Installed || !repCPU.CanAutoFix {
		t.Fatalf("expected CPU-only torch / missing triton in CUDA mode to require repair, got %+v", repCPU)
	}

	// 10. Complete CUDA install (lamq.exe + torch +cu + triton + core site-packages + version.txt) reports Installed=true.
	for _, pkg := range []string{"torch-2.14.0+cu126.dist-info", "triton"} {
		_ = os.MkdirAll(filepath.Join(p.sitePackagesDir(), pkg), 0o755)
	}
	rep2 := p.CheckEnv(context.Background())
	if !rep2.Ready || !rep2.Installed {
		t.Fatalf("expected Installed=true, got %+v", rep2)
	}
}

func TestWindowsPreadShimOffsetAndEOF(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-only os.pread shim test")
	}
	pyBin, err := exec.LookPath("python")
	if err != nil {
		t.Skip("python not available in PATH")
	}

	tmp := t.TempDir()
	sitePath := filepath.Join(tmp, "sitecustomize_test.py")
	runnerPath := filepath.Join(tmp, "runner_test.py")
	dataPath := filepath.Join(tmp, "sample.bin")
	if err := os.WriteFile(sitePath, []byte(winSiteCustomizePy), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(runnerPath, embeddedRunnerPy, 0o644); err != nil {
		t.Fatal(err)
	}

	payload := make([]byte, 8192)
	for i := range payload {
		payload[i] = byte((i*31 + 17) & 0xFF)
	}
	if err := os.WriteFile(dataPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	verifyScript := `import importlib.util, os, sys
from concurrent.futures import ThreadPoolExecutor

site_path, runner_path, data_path = sys.argv[1:4]
expected = open(data_path, "rb").read()

def verify_pread(label):
    fd = os.open(data_path, os.O_RDONLY)
    try:
        # Non-zero offsets must return exact slices, not offset 0.
        for off, size in ((0, 32), (17, 64), (4096, 128), (8180, 32), (8192, 16), (9000, 16)):
            got = os.pread(fd, size, off)
            want = expected[off:off + size]
            assert got == want, f"{label} mismatch at off={off}, size={size}: got {len(got)}B"
        def check(off):
            got = os.pread(fd, 37, off)
            assert got == expected[off:off + 37], f"{label} concurrent mismatch at {off}"
        with ThreadPoolExecutor(max_workers=8) as ex:
            list(ex.map(check, range(0, len(expected) - 40, 19)))
    finally:
        os.close(fd)

# 1. Verify winSiteCustomizePy
if hasattr(os, "pread"):
    delattr(os, "pread")
spec = importlib.util.spec_from_file_location("sc_mod", site_path)
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
verify_pread("sitecustomize")

# 2. Verify runner.py polyfill
delattr(os, "pread")
spec2 = importlib.util.spec_from_file_location("runner_mod", runner_path)
mod2 = importlib.util.module_from_spec(spec2)
spec2.loader.exec_module(mod2)
mod2._install_win_pread_polyfill()
verify_pread("runner")
`
	cmd := exec.Command(pyBin, "-c", verifyScript, sitePath, runnerPath, dataPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Windows os.pread verification failed: %v\n%s", err, string(out))
	}
}
