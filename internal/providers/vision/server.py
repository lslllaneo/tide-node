"""Tide Node native ONNX Vision worker (FastAPI + ONNX Runtime CUDA 12 / DirectML / CPU).

Provides batched whole-image tagging (WD-Tagger v3), anime face detection + CCIP
character clustering embeddings, and open-vocabulary photo object/scene classification
(SigLIP 2) with lazy loading and idle TTL VRAM eviction.
"""

from __future__ import annotations

import csv
import gc
import io
import json
import os
import threading
import time
from pathlib import Path
from typing import Any

import numpy as np
import onnxruntime as ort
from fastapi import FastAPI, File, Form, HTTPException, UploadFile
from fastapi.responses import PlainTextResponse
from huggingface_hub import hf_hub_download
from PIL import Image, ImageOps
from tokenizers import Tokenizer

# ---------------------------------------------------------------------------
# Configuration via environment variables injected by Tide Node
# ---------------------------------------------------------------------------
CACHE_DIR = Path(os.environ.get("VISION_CACHE_DIR", "./models/vision")).resolve()
EXTRA = os.environ.get("VISION_EXTRA", "cuda").strip().lower()
MODEL_TTL = max(30, int(os.environ.get("VISION_MODEL_TTL", "180")))

TAGGER_REPO = os.environ.get("VISION_TAGGER_MODEL", "SmilingWolf/wd-swinv2-tagger-v3").strip()
ANIME_FACE_REPO = os.environ.get("VISION_ANIME_FACE_REPO", "deepghs/anime_face_detection").strip()
ANIME_FACE_FILE = os.environ.get("VISION_ANIME_FACE_FILE", "face_detect_v1.4_s/model.onnx").strip()
CCIP_REPO = os.environ.get("VISION_CCIP_REPO", "deepghs/ccip_onnx").strip()
CCIP_FILE = os.environ.get("VISION_CCIP_FILE", "ccip-caformer-24-randaug-pruned/model_feat.onnx").strip()
SIGLIP_REPO = os.environ.get("VISION_SIGLIP_REPO", "onnx-community/siglip2-base-patch16-224-ONNX").strip()

# Curated everyday photo & scene vocabulary for zero-shot object/scene tagging.
DEFAULT_OBJECT_LABELS: list[str] = [
    # People & styles
    "person", "portrait", "group of people", "child", "baby", "selfie",
    "anime illustration", "comic or manga", "cosplay", "screenshot", "document or text",
    # Animals & pets
    "cat", "dog", "bird", "fish", "rabbit", "hamster", "horse", "butterfly", "wildlife",
    # Food & drink
    "food", "meal", "noodles", "ramen", "rice dish", "hotpot", "sushi", "pizza", "burger",
    "steak", "barbecue", "dumplings", "bread", "cake", "dessert", "ice cream", "fruit",
    "vegetables", "salad", "coffee", "tea", "milk tea", "beer", "wine", "drink",
    # Electronics & desk
    "smartphone", "laptop", "desktop computer", "monitor", "keyboard", "mouse", "tablet",
    "camera", "headphones", "earbuds", "game console", "television", "smartwatch", "speaker",
    # Collectibles & hobbies
    "anime figurine", "plush toy", "model kit", "lego", "book", "guitar", "piano",
    "painting", "board game", "bicycle", "skateboard",
    # Vehicles & transport
    "car", "motorcycle", "bus", "train", "subway", "airplane", "boat", "ship", "traffic",
    # Home & furniture
    "bed", "sofa", "chair", "desk", "table", "kitchen", "bedroom", "living room",
    "bathroom", "window", "balcony", "lamp", "clock", "mirror", "potted plant",
    # Clothing & accessories
    "bag", "backpack", "shoes", "sneakers", "glasses", "watch", "hat", "dress", "jacket",
    # Nature & outdoors
    "sky", "clouds", "sunset", "sunrise", "night sky", "moon", "stars", "rainbow",
    "mountain", "forest", "trees", "flower", "grass", "beach", "ocean", "lake", "river",
    "waterfall", "snow", "rain", "park", "garden",
    # Places & architecture
    "building", "skyscraper", "house", "street", "cityscape", "night city", "bridge",
    "temple", "shrine", "church", "museum", "cafe", "restaurant", "shopping mall",
    "supermarket", "airport", "train station", "hotel", "office", "classroom", "gym",
    # Events & moments
    "concert", "fireworks", "festival", "wedding", "birthday", "travel", "camping", "hiking",
]


def _slug(repo_id: str) -> str:
    return repo_id.strip().split("/")[-1].replace(":", "_")


def _ort_providers() -> list[Any]:
    avail = set(ort.get_available_providers())
    if EXTRA == "cuda" and "CUDAExecutionProvider" in avail:
        return [
            ("CUDAExecutionProvider", {"arena_extend_strategy": "kSameAsRequested"}),
            "CPUExecutionProvider",
        ]
    if EXTRA == "directml" and "DmlExecutionProvider" in avail:
        return ["DmlExecutionProvider", "CPUExecutionProvider"]
    return ["CPUExecutionProvider"]


def _create_session(model_path: Path) -> ort.InferenceSession:
    opts = ort.SessionOptions()
    opts.graph_optimization_level = ort.GraphOptimizationLevel.ORT_ENABLE_ALL
    opts.log_severity_level = 3
    return ort.InferenceSession(str(model_path), sess_options=opts, providers=_ort_providers())


def _hf_fetch(repo_id: str, filename: str, local_dir: Path) -> Path:
    local_dir.mkdir(parents=True, exist_ok=True)
    target = local_dir / filename
    if target.exists() and target.stat().st_size > 0:
        return target
    downloaded = hf_hub_download(
        repo_id=repo_id,
        filename=filename,
        local_dir=str(local_dir),
    )
    return Path(downloaded)


def _l2_normalize(arr: np.ndarray) -> np.ndarray:
    norms = np.linalg.norm(arr, axis=-1, keepdims=True)
    return arr / np.maximum(norms, 1e-12)


def _sigmoid(x: np.ndarray) -> np.ndarray:
    x_clip = np.clip(x, -60.0, 60.0)
    return 1.0 / (1.0 + np.exp(-x_clip))


# ---------------------------------------------------------------------------
# Lazy-loaded ONNX Runners
# ---------------------------------------------------------------------------
class WDTaggerRunner:
    """SmilingWolf WD-Tagger v3 (character + general + rating whole-image tagger)."""

    def __init__(self, repo_id: str) -> None:
        self.repo_id = repo_id
        local_dir = CACHE_DIR / "tagger" / _slug(repo_id)
        model_path = _hf_fetch(repo_id, "model.onnx", local_dir)
        csv_path = _hf_fetch(repo_id, "selected_tags.csv", local_dir)

        self.session = _create_session(model_path)
        inp = self.session.get_inputs()[0]
        self.input_name = inp.name
        self.output_name = self.session.get_outputs()[0].name
        shape = inp.shape  # e.g. [batch, 448, 448, 3] or [1, 3, 448, 448]

        self.dynamic_batch = not isinstance(shape[0], int)
        if len(shape) == 4 and shape[1] == 3:
            self.nchw = True
            self.size = int(shape[2]) if isinstance(shape[2], int) else 448
        else:
            self.nchw = False
            self.size = int(shape[1]) if isinstance(shape[1], int) else 448

        self.tags: list[tuple[str, int]] = []
        with open(csv_path, "r", encoding="utf-8", newline="") as f:
            reader = csv.DictReader(f)
            for row in reader:
                self.tags.append((row["name"], int(row["category"])))

    def _preprocess(self, img: Image.Image) -> np.ndarray:
        if img.mode in ("RGBA", "LA") or (img.mode == "P" and "transparency" in img.info):
            rgba = img.convert("RGBA")
            canvas = Image.new("RGBA", rgba.size, (255, 255, 255, 255))
            canvas.alpha_composite(rgba)
            rgb = canvas.convert("RGB")
        else:
            rgb = img.convert("RGB")

        w, h = rgb.size
        max_dim = max(w, h)
        if w != h:
            padded = Image.new("RGB", (max_dim, max_dim), (255, 255, 255))
            padded.paste(rgb, ((max_dim - w) // 2, (max_dim - h) // 2))
            rgb = padded
        if rgb.size != (self.size, self.size):
            rgb = rgb.resize((self.size, self.size), Image.Resampling.BICUBIC)

        # Official SmilingWolf WD-Tagger v3 expects BGR float32 in 0..255 range.
        arr = np.asarray(rgb, dtype=np.float32)[:, :, ::-1]
        if self.nchw:
            arr = np.transpose(arr, (2, 0, 1))
        return np.ascontiguousarray(arr)

    def predict_batch(
        self,
        images: list[Image.Image],
        threshold: float = 0.35,
        character_threshold: float = 0.85,
        max_general: int = 40,
        max_characters: int = 10,
    ) -> list[dict[str, Any]]:
        if not images:
            return []
        batch_arr = np.stack([self._preprocess(im) for im in images], axis=0)
        if self.dynamic_batch or len(images) == 1:
            raw = self.session.run([self.output_name], {self.input_name: batch_arr})[0]
        else:
            chunks = [
                self.session.run([self.output_name], {self.input_name: batch_arr[i : i + 1]})[0]
                for i in range(len(images))
            ]
            raw = np.concatenate(chunks, axis=0)

        if raw.size > 0 and (float(raw.min()) < -0.01 or float(raw.max()) > 1.01):
            probs_batch = _sigmoid(raw)
        else:
            probs_batch = raw

        results: list[dict[str, Any]] = []
        for probs in probs_batch:
            rating: dict[str, float] = {}
            characters: list[dict[str, Any]] = []
            general: list[dict[str, Any]] = []

            for idx, (name, cat) in enumerate(self.tags):
                if idx >= len(probs):
                    break
                score = float(probs[idx])
                if cat == 9:
                    rating[name] = round(score, 4)
                elif cat == 4:
                    if score >= character_threshold:
                        characters.append({"name": name, "score": round(score, 4)})
                elif cat == 0:
                    if score >= threshold:
                        general.append({"name": name, "score": round(score, 4)})

            characters.sort(key=lambda x: x["score"], reverse=True)
            general.sort(key=lambda x: x["score"], reverse=True)
            results.append(
                {
                    "model": self.repo_id,
                    "characters": characters[:max_characters],
                    "general": general[:max_general],
                    "rating": rating,
                }
            )
        return results


class AnimeFaceRunner:
    """DeepGHS YOLOv8 anime face detector + CCIP anime character embedding extractor."""

    def __init__(self) -> None:
        face_dir = CACHE_DIR / "anime-face" / Path(ANIME_FACE_FILE).parent.name
        face_model = _hf_fetch(ANIME_FACE_REPO, ANIME_FACE_FILE, face_dir)
        self.face_sess = _create_session(face_model)
        face_inp = self.face_sess.get_inputs()[0]
        self.face_input_name = face_inp.name
        self.face_output_name = self.face_sess.get_outputs()[0].name
        self.face_size = int(face_inp.shape[2]) if isinstance(face_inp.shape[2], int) else 640

        ccip_dir = CACHE_DIR / "ccip" / Path(CCIP_FILE).parent.name
        ccip_model = _hf_fetch(CCIP_REPO, CCIP_FILE, ccip_dir)
        self.ccip_sess = _create_session(ccip_model)
        ccip_inp = self.ccip_sess.get_inputs()[0]
        self.ccip_input_name = ccip_inp.name
        self.ccip_output_name = self.ccip_sess.get_outputs()[0].name
        self.ccip_dynamic_batch = not isinstance(ccip_inp.shape[0], int)
        self.ccip_size = int(ccip_inp.shape[2]) if isinstance(ccip_inp.shape[2], int) else 384

    def _letterbox(self, img: Image.Image) -> tuple[np.ndarray, float, float, float]:
        rgb = img.convert("RGB")
        orig_w, orig_h = rgb.size
        scale = min(self.face_size / orig_w, self.face_size / orig_h)
        new_w = max(1, int(round(orig_w * scale)))
        new_h = max(1, int(round(orig_h * scale)))
        resized = rgb.resize((new_w, new_h), Image.Resampling.BILINEAR)
        canvas = Image.new("RGB", (self.face_size, self.face_size), (114, 114, 114))
        pad_x = (self.face_size - new_w) // 2
        pad_y = (self.face_size - new_h) // 2
        canvas.paste(resized, (pad_x, pad_y))
        arr = np.asarray(canvas, dtype=np.float32) / 255.0
        arr = np.transpose(arr, (2, 0, 1))[None, ...]
        return np.ascontiguousarray(arr), scale, float(pad_x), float(pad_y)

    @staticmethod
    def _nms(boxes: np.ndarray, scores: np.ndarray, iou_thresh: float = 0.45) -> list[int]:
        if len(boxes) == 0:
            return []
        x1, y1, x2, y2 = boxes[:, 0], boxes[:, 1], boxes[:, 2], boxes[:, 3]
        areas = np.maximum(0.0, x2 - x1) * np.maximum(0.0, y2 - y1)
        order = scores.argsort()[::-1]
        keep: list[int] = []
        while order.size > 0:
            i = int(order[0])
            keep.append(i)
            if order.size == 1:
                break
            xx1 = np.maximum(x1[i], x1[order[1:]])
            yy1 = np.maximum(y1[i], y1[order[1:]])
            xx2 = np.minimum(x2[i], x2[order[1:]])
            yy2 = np.minimum(y2[i], y2[order[1:]])
            inter = np.maximum(0.0, xx2 - xx1) * np.maximum(0.0, yy2 - yy1)
            iou = inter / np.maximum(areas[i] + areas[order[1:]] - inter, 1e-6)
            order = order[1:][iou <= iou_thresh]
        return keep

    def _detect_single(self, img: Image.Image, conf_thresh: float = 0.35) -> list[tuple[list[int], float]]:
        orig_w, orig_h = img.size
        inp, scale, pad_x, pad_y = self._letterbox(img)
        out = self.face_sess.run([self.face_output_name], {self.face_input_name: inp})[0]
        pred = out[0]
        if pred.ndim == 2 and pred.shape[0] < pred.shape[1]:
            pred = pred.T  # [8400, 5+]

        if pred.shape[1] < 5:
            return []
        scores = pred[:, 4] if pred.shape[1] == 5 else pred[:, 4:].max(axis=1)
        mask = scores >= conf_thresh
        if not np.any(mask):
            return []

        filtered = pred[mask]
        f_scores = scores[mask]
        cx, cy, bw, bh = filtered[:, 0], filtered[:, 1], filtered[:, 2], filtered[:, 3]
        x1 = np.clip((cx - bw / 2.0 - pad_x) / scale, 0.0, orig_w)
        y1 = np.clip((cy - bh / 2.0 - pad_y) / scale, 0.0, orig_h)
        x2 = np.clip((cx + bw / 2.0 - pad_x) / scale, 0.0, orig_w)
        y2 = np.clip((cy + bh / 2.0 - pad_y) / scale, 0.0, orig_h)
        boxes = np.stack([x1, y1, x2, y2], axis=1)

        keep = self._nms(boxes, f_scores, 0.45)
        detections: list[tuple[list[int], float]] = []
        for idx in keep[:16]:
            b = boxes[idx]
            if (b[2] - b[0]) < 8 or (b[3] - b[1]) < 8:
                continue
            detections.append(([int(round(b[0])), int(round(b[1])), int(round(b[2])), int(round(b[3]))], float(f_scores[idx])))
        return detections

    def _preprocess_ccip_crop(self, img: Image.Image, box: list[int]) -> np.ndarray:
        rgb = img.convert("RGB")
        orig_w, orig_h = rgb.size
        x1, y1, x2, y2 = box
        bw, bh = x2 - x1, y2 - y1
        cx, cy = (x1 + x2) / 2.0, (y1 + y2) / 2.0
        # Expand slightly around face to include hair/ears/headwear for stronger CCIP identity.
        half_w = bw * 0.80
        half_h = bh * 0.85
        cx1 = max(0, int(round(cx - half_w)))
        cy1 = max(0, int(round(cy - half_h * 1.15)))
        cx2 = min(orig_w, int(round(cx + half_w)))
        cy2 = min(orig_h, int(round(cy + half_h * 0.85)))
        crop = rgb.crop((cx1, cy1, max(cx1 + 1, cx2), max(cy1 + 1, cy2)))
        crop = crop.resize((self.ccip_size, self.ccip_size), Image.Resampling.BICUBIC)
        arr = np.asarray(crop, dtype=np.float32) / 255.0
        mean = np.array([0.485, 0.456, 0.406], dtype=np.float32)
        std = np.array([0.229, 0.224, 0.225], dtype=np.float32)
        arr = (arr - mean) / std
        arr = np.transpose(arr, (2, 0, 1))
        return np.ascontiguousarray(arr)

    def predict_batch(self, images: list[Image.Image], conf_thresh: float = 0.35) -> list[list[dict[str, Any]]]:
        per_image_dets: list[list[tuple[list[int], float]]] = [
            self._detect_single(im, conf_thresh) for im in images
        ]
        all_crops: list[np.ndarray] = []
        mapping: list[tuple[int, int]] = []
        for img_idx, dets in enumerate(per_image_dets):
            for det_idx, (box, _) in enumerate(dets):
                all_crops.append(self._preprocess_ccip_crop(images[img_idx], box))
                mapping.append((img_idx, det_idx))

        results: list[list[dict[str, Any]]] = [[] for _ in images]
        if not all_crops:
            return results

        batch_arr = np.stack(all_crops, axis=0)
        if self.ccip_dynamic_batch or len(all_crops) == 1:
            feats = self.ccip_sess.run([self.ccip_output_name], {self.ccip_input_name: batch_arr})[0]
        else:
            chunks = [
                self.ccip_sess.run([self.ccip_output_name], {self.ccip_input_name: batch_arr[i : i + 1]})[0]
                for i in range(len(all_crops))
            ]
            feats = np.concatenate(chunks, axis=0)

        feats = _l2_normalize(feats.astype(np.float32))
        for flat_idx, (img_idx, det_idx) in enumerate(mapping):
            box, score = per_image_dets[img_idx][det_idx]
            emb = [round(float(v), 6) for v in feats[flat_idx]]
            results[img_idx].append(
                {
                    "box": box,
                    "score": round(score, 4),
                    "embedding": emb,
                }
            )
        return results


class SigLIPObjectRunner:
    """SigLIP 2 zero-shot whole-image object & scene classifier (open-vocabulary)."""

    def __init__(self, repo_id: str) -> None:
        self.repo_id = repo_id
        local_dir = CACHE_DIR / "objects" / _slug(repo_id)
        vision_path = _hf_fetch(repo_id, "onnx/vision_model.onnx", local_dir)
        text_path = _hf_fetch(repo_id, "onnx/text_model.onnx", local_dir)
        tok_path = _hf_fetch(repo_id, "tokenizer.json", local_dir)
        cfg_path = _hf_fetch(repo_id, "config.json", local_dir)

        self.vision_sess = _create_session(vision_path)
        self.text_sess = _create_session(text_path)
        self.tokenizer = Tokenizer.from_file(str(tok_path))

        cfg = json.loads(cfg_path.read_text(encoding="utf-8"))
        v_cfg = cfg.get("vision_config", {})
        t_cfg = cfg.get("text_config", {})
        self.image_size = int(v_cfg.get("image_size", 224))
        self.max_len = int(t_cfg.get("max_position_embeddings", 64))
        self.pad_id = int(t_cfg.get("pad_token_id", 0))
        self.tokenizer.enable_truncation(max_length=self.max_len)
        self.tokenizer.enable_padding(length=self.max_len, pad_id=self.pad_id)

        self.vision_inp_name = self.vision_sess.get_inputs()[0].name
        self.vision_out_name = self._pick_embed_output(self.vision_sess)
        self.text_inp_names = {i.name for i in self.text_sess.get_inputs()}
        self.text_out_name = self._pick_embed_output(self.text_sess)

        self._label_cache_lock = threading.Lock()
        self._label_cache: dict[tuple[str, ...], np.ndarray] = {}
        # Pre-encode default vocabulary once at load time (~15ms on GPU).
        self._encode_labels(DEFAULT_OBJECT_LABELS)

    @staticmethod
    def _pick_embed_output(sess: ort.InferenceSession) -> str:
        outs = sess.get_outputs()
        for o in outs:
            if o.name in ("pooler_output", "image_embeds", "text_embeds"):
                return o.name
        for o in outs:
            if len(o.shape) == 2:
                return o.name
        return outs[-1].name

    def _encode_labels(self, labels: list[str]) -> np.ndarray:
        key = tuple(labels)
        with self._label_cache_lock:
            cached = self._label_cache.get(key)
            if cached is not None:
                return cached

        prompts = [f"a photo of {lbl.lower()}" if lbl.isascii() else lbl for lbl in labels]
        encs = self.tokenizer.encode_batch(prompts)
        input_ids = np.array([e.ids for e in encs], dtype=np.int64)
        feeds: dict[str, np.ndarray] = {"input_ids": input_ids}
        if "attention_mask" in self.text_inp_names:
            feeds["attention_mask"] = np.array([e.attention_mask for e in encs], dtype=np.int64)

        text_emb = self.text_sess.run([self.text_out_name], feeds)[0]
        text_emb = _l2_normalize(text_emb.astype(np.float32))

        with self._label_cache_lock:
            if len(self._label_cache) > 64:
                self._label_cache.clear()
            self._label_cache[key] = text_emb
        return text_emb

    def _preprocess_image(self, img: Image.Image) -> np.ndarray:
        rgb = img.convert("RGB").resize((self.image_size, self.image_size), Image.Resampling.BILINEAR)
        arr = np.asarray(rgb, dtype=np.float32) / 255.0
        # SigLIP / SigLIP 2 standard image normalization: mean=0.5, std=0.5 -> [-1, 1]
        arr = (arr - 0.5) / 0.5
        arr = np.transpose(arr, (2, 0, 1))
        return np.ascontiguousarray(arr)

    def predict_batch(
        self,
        images: list[Image.Image],
        labels: list[str] | None = None,
        threshold: float = 0.15,
        top_k: int = 10,
    ) -> list[list[dict[str, Any]]]:
        if not images:
            return []
        vocab = labels if labels else DEFAULT_OBJECT_LABELS
        text_emb = self._encode_labels(vocab)

        batch_arr = np.stack([self._preprocess_image(im) for im in images], axis=0)
        img_emb = self.vision_sess.run([self.vision_out_name], {self.vision_inp_name: batch_arr})[0]
        img_emb = _l2_normalize(img_emb.astype(np.float32))

        # Calibrated SigLIP2 probability mapping: cosine sim -> sigmoid(sim * 110 - 13)
        # (matching labels typically have cos >= 0.12 -> prob >= 0.55; unrelated cos <= 0.07 -> prob <= 0.005)
        cos_matrix = img_emb @ text_emb.T
        probs_matrix = _sigmoid(cos_matrix * 110.0 - 13.0)

        results: list[list[dict[str, Any]]] = []
        for row_idx in range(len(images)):
            probs = probs_matrix[row_idx]
            sims = cos_matrix[row_idx]
            order = np.argsort(probs)[::-1]
            items: list[dict[str, Any]] = []
            for idx in order[: max(1, top_k)]:
                p = float(probs[idx])
                if p < threshold and len(items) > 0:
                    break
                if p >= threshold:
                    items.append(
                        {
                            "label": vocab[int(idx)],
                            "score": round(p, 4),
                            "cosine": round(float(sims[idx]), 4),
                        }
                    )
            results.append(items)
        return results


# ---------------------------------------------------------------------------
# TTL-managed Lazy Model Pool
# ---------------------------------------------------------------------------
class ModelPool:
    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._models: dict[str, Any] = {}
        self._last_used: dict[str, float] = {}
        self._reaper = threading.Thread(target=self._reap_loop, daemon=True)
        self._reaper.start()

    def get_tagger(self) -> WDTaggerRunner:
        with self._lock:
            self._last_used["tags"] = time.monotonic()
            if "tags" not in self._models:
                self._models["tags"] = WDTaggerRunner(TAGGER_REPO)
            return self._models["tags"]

    def get_anime_face(self) -> AnimeFaceRunner:
        with self._lock:
            self._last_used["anime_faces"] = time.monotonic()
            if "anime_faces" not in self._models:
                self._models["anime_faces"] = AnimeFaceRunner()
            return self._models["anime_faces"]

    def get_objects(self) -> SigLIPObjectRunner:
        with self._lock:
            self._last_used["objects"] = time.monotonic()
            if "objects" not in self._models:
                self._models["objects"] = SigLIPObjectRunner(SIGLIP_REPO)
            return self._models["objects"]

    def loaded_names(self) -> list[str]:
        with self._lock:
            return sorted(self._models.keys())

    def unload_all(self) -> int:
        with self._lock:
            count = len(self._models)
            self._models.clear()
            self._last_used.clear()
        gc.collect()
        return count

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


pool = ModelPool()
app = FastAPI(title="Tide Node Vision Worker", version="1.0.0")


@app.get("/ping", response_class=PlainTextResponse)
def ping() -> str:
    return "pong"


@app.get("/v1/vision/health")
def health() -> dict[str, Any]:
    return {
        "status": "ok",
        "extra": EXTRA,
        "available_providers": ort.get_available_providers(),
        "loaded_models": pool.loaded_names(),
        "tagger_model": TAGGER_REPO,
        "ttl_seconds": MODEL_TTL,
    }


@app.post("/v1/vision/unload")
def unload() -> dict[str, Any]:
    cleared = pool.unload_all()
    return {"status": "ok", "unloaded": cleared}


def _parse_labels(raw: str | None) -> list[str] | None:
    if not raw or not raw.strip():
        return None
    s = raw.strip()
    if s.startswith("["):
        try:
            arr = json.loads(s)
            if isinstance(arr, list):
                out = [str(x).strip() for x in arr if str(x).strip()]
                return out or None
        except Exception:
            pass
    out = [part.strip() for part in s.split(",") if part.strip()]
    return out or None


def _decode_image(data: bytes, filename: str) -> Image.Image:
    try:
        im = Image.open(io.BytesIO(data))
        im.load()
        return ImageOps.exif_transpose(im)
    except Exception as exc:
        raise HTTPException(status_code=400, detail=f"invalid image '{filename}': {exc}") from exc


@app.post("/v1/vision/analyze")
async def analyze(
    images: list[UploadFile] | None = File(default=None),
    image: UploadFile | None = File(default=None),
    tasks: str = Form(default="tags,anime_faces,objects"),
    threshold: float = Form(default=0.35),
    character_threshold: float = Form(default=0.85),
    face_threshold: float = Form(default=0.35),
    object_threshold: float = Form(default=0.15),
    top_k: int = Form(default=10),
    labels: str | None = Form(default=None),
) -> dict[str, Any]:
    files: list[UploadFile] = []
    if images:
        files.extend(images)
    if image is not None:
        files.append(image)
    if not files:
        raise HTTPException(status_code=400, detail="at least one file in 'images' or 'image' is required")
    if len(files) > 32:
        raise HTTPException(status_code=400, detail="maximum 32 images per batch")

    task_set = {t.strip().lower() for t in tasks.split(",") if t.strip()}
    if not task_set:
        task_set = {"tags", "anime_faces", "objects"}
    unknown = task_set - {"tags", "anime_faces", "objects"}
    if unknown:
        raise HTTPException(status_code=400, detail=f"unsupported tasks: {sorted(unknown)}")

    t0 = time.perf_counter()
    pil_images: list[Image.Image] = []
    filenames: list[str] = []
    for f in files:
        raw = await f.read()
        fname = f.filename or f"image_{len(filenames)}"
        pil_images.append(_decode_image(raw, fname))
        filenames.append(fname)

    n = len(pil_images)
    tag_results: list[dict[str, Any]] | None = None
    face_results: list[list[dict[str, Any]]] | None = None
    obj_results: list[list[dict[str, Any]]] | None = None

    if "tags" in task_set:
        runner = pool.get_tagger()
        tag_results = runner.predict_batch(
            pil_images,
            threshold=threshold,
            character_threshold=character_threshold,
        )

    if "anime_faces" in task_set:
        runner = pool.get_anime_face()
        face_results = runner.predict_batch(pil_images, conf_thresh=face_threshold)

    if "objects" in task_set:
        runner = pool.get_objects()
        custom_labels = _parse_labels(labels)
        obj_results = runner.predict_batch(
            pil_images,
            labels=custom_labels,
            threshold=object_threshold,
            top_k=top_k,
        )

    items: list[dict[str, Any]] = []
    for i in range(n):
        w, h = pil_images[i].size
        entry: dict[str, Any] = {
            "index": i,
            "filename": filenames[i],
            "width": w,
            "height": h,
        }
        if tag_results is not None:
            entry["tags"] = tag_results[i]
        if face_results is not None:
            entry["anime_faces"] = face_results[i]
        if obj_results is not None:
            entry["objects"] = obj_results[i]
        items.append(entry)

    elapsed_ms = round((time.perf_counter() - t0) * 1000.0, 2)
    return {
        "count": n,
        "elapsed_ms": elapsed_ms,
        "tasks": sorted(task_set),
        "results": items,
    }
