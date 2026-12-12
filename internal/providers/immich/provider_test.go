package immich

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"testing"

	"tide-node/internal/config"
	"tide-node/internal/runtime/process"
)

func TestNativeImmichCheckEnvAndSubdirExtract(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Node.DataDir = tmp
	cat, err := config.LoadCatalog()
	if err != nil {
		t.Fatalf("LoadCatalog failed: %v", err)
	}

	p := New(func() *config.Config { return cfg }, cat, nil)

	// Fresh data dir -> Ready=true, Installed=false, CanAutoFix=true (zero Docker/WSL2 required).
	rep := p.CheckEnv(context.Background())
	if !rep.Ready || rep.Installed || !rep.CanAutoFix {
		t.Fatalf("unexpected fresh env report: %+v", rep)
	}

	// Build a miniature fake immich zip containing both server/ and machine-learning/.
	zipPath := filepath.Join(tmp, "fake-immich.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w1, _ := zw.Create("immich-main/server/ignored.txt")
	_, _ = w1.Write([]byte("ignore me"))
	w2, _ := zw.Create("immich-main/machine-learning/pyproject.toml")
	_, _ = w2.Write([]byte("[project]\nname = \"immich-ml\"\n"))
	w3, _ := zw.Create("immich-main/machine-learning/immich_ml/__main__.py")
	_, _ = w3.Write([]byte("print('ok')\n"))
	_ = zw.Close()
	_ = f.Close()

	// Extract only machine-learning/ into provider sourceDir.
	srcDir := p.sourceDir()
	if err := process.ExtractZipSubdir(context.Background(), zipPath, "machine-learning", srcDir, nil); err != nil {
		t.Fatalf("ExtractZipSubdir failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(srcDir, "pyproject.toml")); err != nil {
		t.Fatalf("expected pyproject.toml extracted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(srcDir, "server", "ignored.txt")); err == nil {
		t.Fatal("server/ file should NOT have been extracted")
	}

	// Simulate partial install (only venv python.exe without deps/shims) -> must report Installed=false & CanAutoFix=true.
	venvPy := p.venvPythonPath()
	_ = os.MkdirAll(filepath.Dir(venvPy), 0o755)
	_ = os.WriteFile(venvPy, []byte("stub"), 0o644)

	repPartial := p.CheckEnv(context.Background())
	if !repPartial.Ready || repPartial.Installed || !repPartial.CanAutoFix {
		t.Fatalf("expected partial env report Installed=false & CanAutoFix=true, got %+v", repPartial)
	}

	// Complete deps + Windows shims -> CheckEnv must report Installed=true.
	sp := p.sitePackagesDir()
	_ = os.MkdirAll(filepath.Join(sp, "uvicorn"), 0o755)
	_ = os.MkdirAll(filepath.Join(sp, "onnxruntime"), 0o755)
	_ = os.WriteFile(filepath.Join(sp, "sitecustomize.py"), []byte("# shim\n"), 0o644)
	_ = os.WriteFile(filepath.Join(sp, "fcntl.py"), []byte("# shim\n"), 0o644)

	rep2 := p.CheckEnv(context.Background())
	if !rep2.Ready || !rep2.Installed {
		t.Fatalf("expected installed env report, got %+v", rep2)
	}

	// Verify Immich ML local cache listing & safe deletion.
	clipDir := filepath.Join(tmp, "models", "immich-ml", "clip", "ViT-B-32__openai")
	faceDir := filepath.Join(tmp, "models", "immich-ml", "facial-recognition", "buffalo_l")
	_ = os.MkdirAll(clipDir, 0o755)
	_ = os.MkdirAll(faceDir, 0o755)
	_ = os.WriteFile(filepath.Join(clipDir, "model.onnx"), make([]byte, 2048), 0o644)
	_ = os.WriteFile(filepath.Join(faceDir, "det.onnx"), make([]byte, 1024), 0o644)

	models, err := p.ListModels(context.Background())
	if err != nil || len(models) != 2 {
		t.Fatalf("expected 2 cached immich models, got %d (err=%v)", len(models), err)
	}
	if err := p.DeleteModel(context.Background(), "../escape"); err == nil {
		t.Fatal("expected traversal delete to be rejected")
	}
	if err := p.DeleteModel(context.Background(), "clip/ViT-B-32__openai"); err != nil {
		t.Fatalf("DeleteModel failed: %v", err)
	}
	models2, err := p.ListModels(context.Background())
	if err != nil || len(models2) != 1 || models2[0].Name != "facial-recognition/buffalo_l" {
		t.Fatalf("unexpected remaining models: %+v (err=%v)", models2, err)
	}
}
