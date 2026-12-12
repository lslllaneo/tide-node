"""Tide Node native Faster-Whisper worker (OpenAI-compatible /v1/audio/transcriptions).

Uses CTranslate2 + CUDA 12 / CPU with lazy model loading, clean per-model cache directories,
Silero VAD filtering, and background idle TTL VRAM eviction.
"""

from __future__ import annotations

import gc
import os
import tempfile
import threading
import time
from pathlib import Path
from typing import Any

import ctranslate2
from fastapi import FastAPI, File, Form, HTTPException, UploadFile
from fastapi.responses import JSONResponse, PlainTextResponse
from faster_whisper import WhisperModel, download_model

CACHE_DIR = Path(os.environ.get("WHISPER_CACHE_DIR", "./models/whisper")).resolve()
EXTRA = os.environ.get("WHISPER_EXTRA", "cuda").strip().lower()
DEFAULT_MODEL = os.environ.get("WHISPER_MODEL", "large-v3-turbo").strip() or "large-v3-turbo"
MODEL_TTL = max(30, int(os.environ.get("WHISPER_MODEL_TTL", "180")))


def _slug(model_id: str) -> str:
    return model_id.strip().replace("/", "__").replace(":", "_")


def _resolve_device() -> tuple[str, str]:
    if EXTRA == "cuda":
        try:
            if ctranslate2.get_cuda_device_count() > 0:
                return "cuda", "float16"
        except Exception:
            pass
    return "cpu", "int8"


def _fmt_srt_time(seconds: float) -> str:
    ms = max(0, int(round(seconds * 1000)))
    h, rem = divmod(ms, 3_600_000)
    m, rem = divmod(rem, 60_000)
    s, milli = divmod(rem, 1_000)
    return f"{h:02d}:{m:02d}:{s:02d},{milli:03d}"


def _fmt_vtt_time(seconds: float) -> str:
    return _fmt_srt_time(seconds).replace(",", ".")


class WhisperPool:
    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._models: dict[str, WhisperModel] = {}
        self._last_used: dict[str, float] = {}
        self.device, self.compute_type = _resolve_device()
        self._reaper = threading.Thread(target=self._reap_loop, daemon=True)
        self._reaper.start()

    def get(self, model_name: str) -> WhisperModel:
        key = model_name.strip() or DEFAULT_MODEL
        if key == "whisper-1":
            key = DEFAULT_MODEL
        with self._lock:
            self._last_used[key] = time.monotonic()
            if key in self._models:
                return self._models[key]

            # Keep only 1 Whisper model in VRAM at a time to protect 12GB VRAM budget.
            if self._models:
                self._models.clear()
                self._last_used.clear()
                gc.collect()

            target_dir = CACHE_DIR / _slug(key)
            target_dir.mkdir(parents=True, exist_ok=True)
            if not (target_dir / "model.bin").exists():
                download_model(key, output_dir=str(target_dir))

            model = WhisperModel(
                str(target_dir),
                device=self.device,
                compute_type=self.compute_type,
            )
            self._models[key] = model
            self._last_used[key] = time.monotonic()
            return model

    def loaded_names(self) -> list[str]:
        with self._lock:
            return sorted(self._models.keys())

    def unload_all(self) -> int:
        with self._lock:
            n = len(self._models)
            self._models.clear()
            self._last_used.clear()
        gc.collect()
        return n

    def _reap_loop(self) -> None:
        while True:
            time.sleep(15)
            now = time.monotonic()
            evicted = False
            with self._lock:
                expired = [k for k, ts in self._last_used.items() if now - ts >= MODEL_TTL]
                for k in expired:
                    self._models.pop(k, None)
                    self._last_used.pop(k, None)
                    evicted = True
            if evicted:
                gc.collect()


pool = WhisperPool()
app = FastAPI(title="Tide Node Whisper Worker", version="1.0.0")


@app.get("/ping", response_class=PlainTextResponse)
def ping() -> str:
    return "pong"


@app.get("/v1/audio/health")
def health() -> dict[str, Any]:
    return {
        "status": "ok",
        "device": pool.device,
        "compute_type": pool.compute_type,
        "default_model": DEFAULT_MODEL,
        "loaded_models": pool.loaded_names(),
        "ttl_seconds": MODEL_TTL,
    }


@app.post("/v1/audio/unload")
def unload() -> dict[str, Any]:
    return {"status": "ok", "unloaded": pool.unload_all()}


@app.post("/v1/audio/transcriptions")
async def transcriptions(
    file: UploadFile = File(...),
    model: str = Form(default=DEFAULT_MODEL),
    language: str | None = Form(default=None),
    prompt: str | None = Form(default=None),
    response_format: str = Form(default="json"),
    temperature: float = Form(default=0.0),
    vad_filter: bool = Form(default=True),
) -> Any:
    fmt = response_format.strip().lower()
    if fmt not in ("json", "verbose_json", "text", "srt", "vtt"):
        raise HTTPException(status_code=400, detail=f"unsupported response_format: {response_format}")

    suffix = Path(file.filename or "audio.wav").suffix or ".wav"
    tmp_path: str | None = None
    try:
        with tempfile.NamedTemporaryFile(delete=False, suffix=suffix) as tmp:
            tmp_path = tmp.name
            while True:
                chunk = await file.read(1024 * 1024)
                if not chunk:
                    break
                tmp.write(chunk)

        t0 = time.perf_counter()
        wm = pool.get(model)
        lang_arg = language.strip() if language and language.strip() else None
        prompt_arg = prompt.strip() if prompt and prompt.strip() else None

        seg_iter, info = wm.transcribe(
            tmp_path,
            language=lang_arg,
            initial_prompt=prompt_arg,
            temperature=temperature,
            vad_filter=vad_filter,
        )

        segments: list[dict[str, Any]] = []
        texts: list[str] = []
        for idx, seg in enumerate(seg_iter):
            txt = seg.text.strip()
            if txt:
                texts.append(txt)
            segments.append(
                {
                    "id": idx,
                    "start": round(float(seg.start), 3),
                    "end": round(float(seg.end), 3),
                    "text": txt,
                    "avg_logprob": round(float(seg.avg_logprob), 4),
                    "no_speech_prob": round(float(seg.no_speech_prob), 4),
                }
            )

        full_text = " ".join(texts).strip()
        elapsed_ms = round((time.perf_counter() - t0) * 1000.0, 2)

        if fmt == "text":
            return PlainTextResponse(full_text)
        if fmt == "srt":
            lines = []
            for i, s in enumerate(segments, 1):
                lines.append(f"{i}\n{_fmt_srt_time(s['start'])} --> {_fmt_srt_time(s['end'])}\n{s['text']}\n")
            return PlainTextResponse("\n".join(lines))
        if fmt == "vtt":
            lines = ["WEBVTT", ""]
            for s in segments:
                lines.append(f"{_fmt_vtt_time(s['start'])} --> {_fmt_vtt_time(s['end'])}\n{s['text']}\n")
            return PlainTextResponse("\n".join(lines))
        if fmt == "verbose_json":
            return JSONResponse(
                {
                    "task": "transcribe",
                    "language": info.language,
                    "language_probability": round(float(info.language_probability), 4),
                    "duration": round(float(info.duration), 3),
                    "elapsed_ms": elapsed_ms,
                    "text": full_text,
                    "segments": segments,
                }
            )
        return JSONResponse({"text": full_text})
    except HTTPException:
        raise
    except Exception as exc:
        raise HTTPException(status_code=500, detail=f"transcription failed: {exc}") from exc
    finally:
        if tmp_path and os.path.exists(tmp_path):
            try:
                os.remove(tmp_path)
            except OSError:
                pass
