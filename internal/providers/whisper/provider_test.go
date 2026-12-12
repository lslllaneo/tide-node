package whisper

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"tide-node/internal/config"
)

func TestWhisperCheckEnvRoutesAndCacheManagement(t *testing.T) {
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
	if len(routes) != 1 || routes[0].Prefix != "/v1/audio/" || routes[0].StripPrefix != "" {
		t.Fatalf("unexpected routes: %+v", routes)
	}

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

	sp := p.sitePackagesDir()
	for _, pkg := range []string{"fastapi", "uvicorn", "faster_whisper", "ctranslate2", "av"} {
		_ = os.MkdirAll(filepath.Join(sp, pkg), 0o755)
	}
	_ = os.WriteFile(filepath.Join(sp, "sitecustomize.py"), []byte("# shim\n"), 0o644)

	rep2 := p.CheckEnv(context.Background())
	if !rep2.Ready || !rep2.Installed {
		t.Fatalf("expected Installed=true, got %+v", rep2)
	}

	// Cache list + safe deletion
	mDir := filepath.Join(tmp, "models", "whisper", "large-v3-turbo")
	_ = os.MkdirAll(mDir, 0o755)
	_ = os.WriteFile(filepath.Join(mDir, "model.bin"), make([]byte, 8192), 0o644)

	list, err := p.ListModels(context.Background())
	if err != nil || len(list) != 1 || list[0].Name != "large-v3-turbo" {
		t.Fatalf("unexpected cache list: %+v (err=%v)", list, err)
	}
	if err := p.DeleteModel(context.Background(), "../escape"); err == nil {
		t.Fatal("expected traversal delete rejected")
	}
	if err := p.DeleteModel(context.Background(), "large-v3-turbo"); err != nil {
		t.Fatalf("DeleteModel failed: %v", err)
	}
	list2, err := p.ListModels(context.Background())
	if err != nil || len(list2) != 0 {
		t.Fatalf("expected empty cache after delete, got %+v", list2)
	}
}
