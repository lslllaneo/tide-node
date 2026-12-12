package vision

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"tide-node/internal/config"
)

func TestVisionCheckEnvRoutesAndCacheManagement(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Node.DataDir = tmp
	cat, err := config.LoadCatalog()
	if err != nil {
		t.Fatalf("LoadCatalog failed: %v", err)
	}

	p := New(func() *config.Config { return cfg }, cat, nil)

	rep := p.CheckEnv(context.Background())
	if !rep.Ready || rep.Installed || !rep.CanAutoFix {
		t.Fatalf("unexpected fresh CheckEnv: %+v", rep)
	}

	routes := p.Routes()
	if len(routes) != 1 || routes[0].Prefix != "/v1/vision/" || routes[0].StripPrefix != "" {
		t.Fatalf("unexpected routes: %+v", routes)
	}

	// Simulate partial install (script + venv python only) -> Installed=false & CanAutoFix=true
	if err := p.ensureServerScript(); err != nil {
		t.Fatalf("ensureServerScript failed: %v", err)
	}
	venvPy := p.venvPythonPath()
	_ = os.MkdirAll(filepath.Dir(venvPy), 0o755)
	_ = os.WriteFile(venvPy, []byte("stub"), 0o644)

	repPartial := p.CheckEnv(context.Background())
	if !repPartial.Ready || repPartial.Installed || !repPartial.CanAutoFix {
		t.Fatalf("expected partial install Installed=false & CanAutoFix=true, got %+v", repPartial)
	}

	// Complete required site-packages + shim -> Installed=true
	sp := p.sitePackagesDir()
	for _, pkg := range []string{"fastapi", "uvicorn", "onnxruntime", "PIL", "numpy", "huggingface_hub", "tokenizers"} {
		_ = os.MkdirAll(filepath.Join(sp, pkg), 0o755)
	}
	_ = os.WriteFile(filepath.Join(sp, "sitecustomize.py"), []byte("# shim\n"), 0o644)

	rep2 := p.CheckEnv(context.Background())
	if !rep2.Ready || !rep2.Installed {
		t.Fatalf("expected Installed=true, got %+v", rep2)
	}

	// Cache list + safe deletion
	taggerDir := filepath.Join(tmp, "models", "vision", "tagger", "wd-swinv2-tagger-v3")
	ccipDir := filepath.Join(tmp, "models", "vision", "ccip", "ccip-caformer-24-randaug-pruned")
	_ = os.MkdirAll(taggerDir, 0o755)
	_ = os.MkdirAll(ccipDir, 0o755)
	_ = os.WriteFile(filepath.Join(taggerDir, "model.onnx"), make([]byte, 4096), 0o644)
	_ = os.WriteFile(filepath.Join(ccipDir, "model_feat.onnx"), make([]byte, 2048), 0o644)

	list, err := p.ListModels(context.Background())
	if err != nil || len(list) != 2 {
		t.Fatalf("expected 2 cached models, got %d (err=%v)", len(list), err)
	}
	if err := p.DeleteModel(context.Background(), "../escape"); err == nil {
		t.Fatal("expected traversal deletion to fail")
	}
	if err := p.DeleteModel(context.Background(), "tagger/wd-swinv2-tagger-v3"); err != nil {
		t.Fatalf("DeleteModel failed: %v", err)
	}
	list2, err := p.ListModels(context.Background())
	if err != nil || len(list2) != 1 || list2[0].Name != "ccip/ccip-caformer-24-randaug-pruned" {
		t.Fatalf("unexpected remaining cache: %+v (err=%v)", list2, err)
	}
}
