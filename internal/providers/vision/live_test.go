//go:build livevision

package vision

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"testing"
	"time"

	"tide-node/internal/config"
	"tide-node/internal/providers"
)

func makeTestJPEG(w, h int, c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90})
	return buf.Bytes()
}

func TestLiveVisionCUDA(t *testing.T) {
	cfgPath := os.Getenv("TIDE_CONFIG")
	if cfgPath == "" {
		cfgPath = "config.yaml"
	}
	cfg, _, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	cat, err := config.LoadCatalog()
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}

	p := New(func() *config.Config { return cfg }, cat, func(line string) {
		t.Logf("[vision] %s", line)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()

	if !p.CheckEnv(ctx).Installed {
		ch := make(chan providers.Progress, 64)
		go func() {
			for prog := range ch {
				t.Logf("[install %.0f%%] %s", prog.Percent, prog.Message)
			}
		}()
		err := p.Install(ctx, ch)
		close(ch)
		if err != nil {
			t.Fatalf("Install failed: %v", err)
		}
	}

	if err := p.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer func() {
		_ = p.UnloadVRAM(context.Background())
	}()

	// Check health & CUDA provider
	resp, err := http.Get(p.baseURL() + "/v1/vision/health")
	if err != nil {
		t.Fatalf("health GET failed: %v", err)
	}
	hBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	t.Logf("Health (%d): %s", resp.StatusCode, string(hBody))

	// Run 2 batched analyze requests (1st = cold download+load, 2nd = warm GPU benchmark)
	img1 := makeTestJPEG(512, 512, color.RGBA{R: 135, G: 206, B: 235, A: 255})
	img2 := makeTestJPEG(512, 512, color.RGBA{R: 250, G: 200, B: 180, A: 255})

	callBatch := func(label string, customLabels string) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		_ = mw.WriteField("tasks", "tags,anime_faces,objects")
		if customLabels != "" {
			_ = mw.WriteField("labels", customLabels)
		}
		for i, raw := range [][]byte{img1, img2} {
			fw, _ := mw.CreateFormFile("images", fmt.Sprintf("sample_%d.jpg", i+1))
			_, _ = fw.Write(raw)
		}
		_ = mw.Close()

		t0 := time.Now()
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL()+"/v1/vision/analyze", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		r, err := (&http.Client{Timeout: 8 * time.Minute}).Do(req)
		if err != nil {
			t.Fatalf("%s request failed: %v", label, err)
		}
		rawResp, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		dur := time.Since(t0)
		if r.StatusCode != 200 {
			t.Fatalf("%s HTTP %d: %s", label, r.StatusCode, string(rawResp))
		}
		var parsed map[string]any
		if err := json.Unmarshal(rawResp, &parsed); err != nil {
			t.Fatalf("%s invalid json: %v", label, err)
		}
		t.Logf("%s OK in %v (server elapsed_ms=%v, count=%v): %.400s",
			label, dur.Round(time.Millisecond), parsed["elapsed_ms"], parsed["count"], string(rawResp))
	}

	callBatch("COLD_BATCH_2_IMAGES", "")
	callBatch("WARM_BATCH_2_IMAGES", "")
	callBatch("WARM_CUSTOM_LABELS", "blue sky,cat,anime figurine,food,sunset")

	models, err := p.ListModels(ctx)
	if err != nil {
		t.Fatalf("ListModels failed: %v", err)
	}
	for _, m := range models {
		t.Logf("Cached model: %s (%d MB)", m.Name, m.SizeBytes/(1024*1024))
	}
}
