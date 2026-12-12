//go:build livewhisper

package whisper

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"os"
	"testing"
	"time"

	"tide-node/internal/config"
	"tide-node/internal/providers"
)

// makeTestWAV generates a valid 2-second 16kHz 16-bit mono PCM WAV file.
func makeTestWAV(seconds float64) []byte {
	const sampleRate = 16000
	numSamples := int(seconds * sampleRate)
	dataSize := numSamples * 2
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+dataSize))
	buf.WriteString("WAVEfmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(dataSize))
	for i := 0; i < numSamples; i++ {
		sample := int16(800 * math.Sin(2*math.Pi*440*float64(i)/sampleRate))
		_ = binary.Write(&buf, binary.LittleEndian, sample)
	}
	return buf.Bytes()
}

func TestLiveWhisperCUDA(t *testing.T) {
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

	// Test with small model first if default isn't cached? No — test the real default large-v3-turbo (or small for fast CI)!
	// Let's use tiny/small? Actually large-v3-turbo is ~1.5GB on HF CN mirror (~10-20s download) and proves real 4070 Ti performance!
	p := New(func() *config.Config { return cfg }, cat, func(line string) {
		t.Logf("[whisper] %s", line)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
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

	resp, err := http.Get(p.baseURL() + "/v1/audio/health")
	if err != nil {
		t.Fatalf("health GET failed: %v", err)
	}
	hBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	t.Logf("Health (%d): %s", resp.StatusCode, string(hBody))

	wav := makeTestWAV(2.0)
	callTranscribe := func(label, fmtMode string) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		_ = mw.WriteField("model", "whisper-1")
		_ = mw.WriteField("response_format", fmtMode)
		_ = mw.WriteField("vad_filter", "false")
		fw, _ := mw.CreateFormFile("file", "tone_2s.wav")
		_, _ = fw.Write(wav)
		_ = mw.Close()

		t0 := time.Now()
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL()+"/v1/audio/transcriptions", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		r, err := (&http.Client{Timeout: 8 * time.Minute}).Do(req)
		if err != nil {
			t.Fatalf("%s request failed: %v", label, err)
		}
		raw, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		dur := time.Since(t0)
		if r.StatusCode != 200 {
			t.Fatalf("%s HTTP %d: %s", label, r.StatusCode, string(raw))
		}
		if fmtMode == "verbose_json" {
			var parsed map[string]any
			if err := json.Unmarshal(raw, &parsed); err != nil {
				t.Fatalf("%s invalid json: %v", label, err)
			}
		}
		t.Logf("%s (%s) OK in %v: %.300s", label, fmtMode, dur.Round(time.Millisecond), string(raw))
	}

	callTranscribe("COLD_LARGE_V3_TURBO", "verbose_json")
	callTranscribe("WARM_VERBOSE_JSON", "verbose_json")
	callTranscribe("WARM_SRT", "srt")

	models, err := p.ListModels(ctx)
	if err != nil {
		t.Fatalf("ListModels failed: %v", err)
	}
	for _, m := range models {
		t.Logf("Cached model: %s (%d MB)", m.Name, m.SizeBytes/(1024*1024))
	}
}
