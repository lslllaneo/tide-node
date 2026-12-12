# Tide Node

面向 Windows 11 主机（如 RTX 4070 Ti 12GB）的轻量级本地 AI 算力托管与局域网单端口网关，供群晖 NAS（Immich、内网网关、自建媒体工具等）按需调用。

- **纯原生单文件**：Go 1.27+ / MyGo，无 WebView、免 cgo、免 Docker Desktop、免 WSL2。
- **数据盘物理隔离**：引擎、Python 虚拟环境、模型权重与日志统一存于自定义数据目录（如 `D:\TideNodeData`），不污染 C 盘。
- **显存保护**：关窗即销毁渲染上下文并缩回托盘；支持一键勿扰、前台游戏/软件自动避让与 Windows 休眠联动。

---

## 快速使用

1. 直接运行 `tide-node.exe`（便携模式），或在 **设置 → 安装** 中一键安装到当前用户目录（自动创建开始菜单/桌面快捷方式及系统「应用和功能」卸载项）。
2. 首次启动按向导选择数据盘目录、放行 Windows 防火墙入站端口（默认 `9000`），并安装所需引擎：
   - **Ollama**：本地大模型推理，支持在线搜索、12GB 显存适配估算、断点取消与模型删除。
   - **Immich ML**：纯 Windows 原生 `uv` + Python + CUDA 12 / cuDNN 9 托管，支持版本锁定与缓存清理。
   - **Vision**：纯 ONNX Runtime CUDA 12 视觉分析（WD-Tagger v3 动漫角色/标签、AnimeFace + CCIP 动漫人脸聚类向量、SigLIP 2 照片整图物体分类），支持单图与多图 Batch 批量提交。
   - **Whisper**：纯原生 Faster-Whisper（CTranslate2 CUDA 12，`large-v3-turbo`），兼容 OpenAI `/v1/audio/transcriptions`，支持 JSON / SRT / VTT 字幕输出。
   - **System One**：轻量结构化路由决策，可选任意已拉取的 Ollama 开源小模型（默认 `num_gpu=0` 纯 CPU 运行）或内置规则兜底。
3. 在 **总览** 页复制接口地址填入群晖或内网客户端即可。

---

## 对外接口（默认端口 `:9000`）

所有接口先经局域网 CIDR 白名单校验（基于真实 `RemoteAddr`），节点处于「勿扰」或「正在关机」时业务接口立即返回 `503 Service Unavailable`。

| 接口 | 用途 | 鉴权 |
| :--- | :--- | :--- |
| `GET /health` | 节点状态、显存与各引擎健康检查 | 无（仅白名单） |
| `ANY /v1/*` | OpenAI 兼容接口（透传 Ollama，支持 SSE 流式） | `Authorization: Bearer <token>` |
| `GET /immich/<key>/ping`<br>`POST /immich/<key>/predict` | 群晖 Immich Remote ML 协议 | URL 路径密钥（日志自动脱敏） |
| `POST /v1/vision/analyze` | 动漫角色/人脸聚类向量与整图物体分类（支持多图 Batch） | `Authorization: Bearer <token>` |
| `POST /v1/audio/transcriptions` | 视频/音频语音转字幕（兼容 OpenAI Whisper，支持 JSON/SRT/VTT） | `Authorization: Bearer <token>` |
| `POST /v1/systemone` | 结构化 JSON 决策接口（不占 GPU 信号量） | `Authorization: Bearer <token>` |

### 群晖 Immich 配置方式

在 Immich 管理后台 **系统设置 → 机器学习设置 → URL** 中填入总览页复制的地址（形如 `http://192.168.x.x:9000/immich/imk_xxxx`），保存即可。

> **说明**：Immich ML 官方协议会将 `clip` 和 `facial-recognition[].embedding` 序列化为 JSON 字符串返回以直接写入 `pgvector`。如果你自己的脚本直接调用 `/immich/<key>/predict`，对字符串字段做一次 `json.loads` 即可，勿修改代理返回格式以免破坏官方 Immich 兼容。

### Vision 批量分析调用示例

```bash
curl -X POST http://192.168.x.x:9000/v1/vision/analyze \
  -H "Authorization: Bearer <token>" \
  -F "tasks=tags,anime_faces,objects" \
  -F "labels=cat,anime figurine,food,sunset" \
  -F "images=@frame1.jpg" \
  -F "images=@frame2.jpg"
```

- `tasks` 支持按需组合：`tags`（WD-Tagger v3 角色+通用标签+分级）、`anime_faces`（动漫人脸框 + CCIP 角色聚类 float 向量）、`objects`（SigLIP 2 开放词表整图物体/场景分类，支持可选自定义 `labels`）。
- 未请求的模型不会加载；加载后空闲 `model_ttl_seconds`（默认 180 秒）自动释放显存。

### Whisper 视频转字幕调用示例

```bash
curl -X POST http://192.168.x.x:9000/v1/audio/transcriptions \
  -H "Authorization: Bearer <token>" \
  -F "file=@video_audio.mp3" \
  -F "language=zh" \
  -F "response_format=srt"
```

- 支持直接传入 `.mp3`、`.m4a`、`.wav`、`.ogg`、`.flac` 或 `.mp4`；建议消费端用 FFmpeg 抽取低码率音频上传，减少局域网传输体积。
- `response_format` 支持 `json`、`verbose_json`（带时间戳分段）、`text`、`srt`、`vtt`；默认开启 Silero VAD 防静音幻觉。

---

## 数据与日志路径

假设数据目录为 `D:\TideNodeData`：

- `D:\TideNodeData\bin\`：便携 `ollama.exe`、`uv.exe` 与独立 Python
- `D:\TideNodeData\engines\immich-ml\`：Immich ML 源码与 `.venv` 虚拟环境
- `D:\TideNodeData\models\ollama\`：Ollama 模型权重
- `D:\TideNodeData\models\immich-ml\`：CLIP / InsightFace 视觉模型缓存（可在「模型 → 已安装」查看与清理）
- `D:\TideNodeData\models\vision\`：Vision ONNX 视觉模型缓存（可在「模型 → 已安装」查看与清理）
- `D:\TideNodeData\models\whisper\`：Whisper CTranslate2 语音模型缓存（可在「模型 → 已安装」查看与清理）
- `D:\TideNodeData\logs\tide-node.log`：持久化运行日志（超过 5 MB 自动轮转保留一份 `.prev.log`，亦可在「日志」页一键导出）

---

## 从源码构建

环境要求：Windows 11 + Go 1.27+。

```powershell
# 运行静态检查与单元测试
go vet ./...
go test ./...

# 构建带版本号与图标的发布版 tide-node.exe
.\scripts\build.ps1 -Version 0.5.0
```

更完整的架构设计与协议契约见 [docs/SPEC.md](docs/SPEC.md)。
