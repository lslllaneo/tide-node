# Tide Node (`tide-node`) 技术规格与架构设计文档

**文档状态**：v1.2（已升级为纯 Windows 原生免 Docker / 免 WSL2 方案）  
**技术栈**：Go 1.27+ / MyGo 纯原生（`github.com/egoist/mygo` + `ui` + `style`，无 WebView，免 cgo）  
**目标宿主**：Windows 11（Intel 13 代 i7 / RTX 4070 Ti 12GB / 32GB RAM，白天按需开机）  
**核心消费端**：群晖 DS920+（24 小时在线，运行 Immich、内网网关及未来自建媒体管理工具）

---

## 1. 产品需求文档（PRD）

### 1.1 背景与产品定位

将日常办公/娱乐用的 Windows 高性能主机封装为“零命令行、即开即用、安全收口、不抢显卡”的家庭局域网 AI 算力节点。`tide-node` 作为极轻量的桌面托管启动器（Launcher）与统一反向代理网关（Gateway），对内屏蔽引擎安装与进程/容器管理细节，对外向群晖及内网服务暴露标准 API 契约。

### 1.2 范围边界

- **在范围内（In-Scope）**：底层 AI 引擎自动安装与生命周期托管、单端口局域网安全网关、12GB 显存防冲突与勿扰调度、Windows 电源与前台进程感知、纯原生托盘与向导式图形界面。
- **不在范围内（Out-of-Scope）**：不自研底层推理引擎、不直接暴露至公网（公网访问由 NAS 或内网穿透层负责）、不替代 Immich 或自建媒体工具的业务存储与数据库聚类逻辑。

### 1.3 核心功能需求

| 模块编号 | 模块名称 | 功能描述与验收要点 |
| :--- | :--- | :--- |
| **F1** | **零命令行首次向导** | 1. **环境体检与静默修复**：自动检测 NVIDIA 驱动与显存、数据盘可用空间、Windows 防火墙规则及各引擎就绪状态；全程免 Docker Desktop / 免 WSL2，不弹命令行黑框。<br>2. **按显存推荐能力包**：用户选择独立数据盘符（避开 C 盘）并勾选场景包，基于 12GB 显存推荐最新 2026 模型（`qwen3.5:9b`、`qwen4:35b-a3b`、`qwen3.5:4b`、`qwen3-embedding:0.6b`），一键拉取并支持切换镜像源。<br>3. **傻瓜式对接卡片**：自动获取本机局域网 IPv4 并生成高熵随机密钥，按消费端（Immich / OpenAI / System One）提供完整地址、一键复制与连通性自检。 |
| **F2** | **底层引擎托管** | 所有引擎强制仅绑定 `127.0.0.1`，由客户端以受控原生子进程（Windows Job Object 防孤儿进程）统一托管：<br>• **本地大模型（Ollama）**：自动下载便携版或复用已安装可执行文件，硬注入 `OLLAMA_HOST`、`OLLAMA_MODELS`、`OLLAMA_KEEP_ALIVE=5m`；支持图形化拉取、删除及一键卸载显存。<br>• **相册视觉 ML（纯 Windows 原生 `uv`）**：免 Docker、免 WSL2！自动下载便携 `uv.exe` 与 `immich-machine-learning` 源码，在数据盘创建隔离 Python 3.11 虚拟环境并同步 `cuda` / `directml` 依赖（含国内 PyPI / HF 镜像加速），注入 `MACHINE_LEARNING_MODEL_TTL=180` 实现空闲释放显存；切入勿扰时立即终止进程，显存与内存瞬间归零。<br>• **结构化决策（Decision / Ollaya）**：托管轻量级 System One 决策引擎，默认强制绑定 CPU 运行，不占用 GPU 显存；内置轻量规则兜底模式便于零依赖联调。 |
| **F3** | **统一局域网网关** | 单端口（默认 `:9000`）对外提供反向代理与统一安全边界：<br>• 局域网网段/指定 IP 白名单拦截（直取 `RemoteAddr`，禁止信任 `X-Forwarded-For`；默认同时包含 `127.0.0.1/32` 与 `::1/128`）。<br>• 统一鉴权（恒定时间校验 Bearer Token 与路径密钥双模式，日志自动脱敏）。<br>• 最长前缀优先动态路由、SSE 零缓冲流式透传、GPU 并发信号量限流与环形缓冲区审计日志。 |
| **F4** | **显存保护与生命周期调度** | 1. **算力 / 勿扰模式一键切换**：切入勿扰时并发执行「卸载所有已占显存模型 + 终止视觉引擎子进程瞬清显存 + 网关对新业务请求秒返 503」；切回算力模式时自动恢复此前启用的视觉引擎。<br>2. **电源事件联动**：通过 MyGo `Power` 与系统事件监听休眠、重启、关机，断网前将状态置为 `shutting_down` 并秒返 503，优雅停止托管进程。<br>3. **进程避让与空闲通知**：支持点选本机运行中 `.exe` 加入自动避让名单（检测到自动切勿扰，退出空闲 `resume_idle_seconds` 后自动恢复）；支持开机/恢复 GPU 空闲后发送 Webhook 通知 NAS 补扫。 |
| **F5** | **极简原生交互** | 1. **托盘常驻 + 关窗即销毁**：右键菜单提供模式切换、引擎开关、一键清显存、打开主面板和退出；关闭主窗口即销毁窗口与 D3D11 渲染上下文，并取消 EventBus 订阅与高频 NVML 轮询。<br>2. **三页主面板**：总览与对接页（状态大开关 + 显存条 + 对接卡片）、引擎与模型页（卡片式状态/启停/拉取管理）、设置与实时日志页（端口/密钥/避让名单/防火墙放行/虚拟滚动日志）。<br>3. **单实例锁与人话报错**：利用 `mygo.App.RequestSingleInstanceLock()` 防止重复多开；将端口冲突、Docker 未启动、显存不足等底层错误映射为中文提示与快捷操作。 |

### 1.4 非功能需求与资源红线

| 指标项 | 约束目标 | 实现手段 |
| :--- | :--- | :--- |
| **发布产物形态** | 单文件绿色 `.exe` | Go 静态编译，无 WebView / 外部 DLL 依赖，启用 `-trimpath -ldflags="-s -w -H=windowsgui"` |
| **数据隔离** | 本体与数据目录彻底物理分离 | 客户端仅存 `config.yaml`，引擎与模型全部落盘至 `node.data_dir` |
| **后台常驻内存** | 15–25 MB（窗口销毁缩回托盘态） | 无状态 UI，关窗销毁窗口实例；日志存于固定容量（500 条）环形缓冲区 |
| **后台显存占用** | 0 MB（缩回托盘态） | 销毁图形窗口释放 D3D11 显存；引擎空闲 TTL 自动卸载 |
| **静默 CPU 占用** | ~0%（无请求且关窗时） | 事件驱动更新；纯 `syscall` 加载 `nvml.dll`，关窗停止高频轮询，按需采样 |

---

## 2. 四层解耦架构设计

### 2.1 架构分层与单向依赖原则

严格采用 **四层单向依赖 + 插件化 Provider** 架构，禁止跨层反向调用：

1. **调用链（自上而下）**：`internal/ui` → `internal/core` → `internal/gateway` & `internal/providers` → `internal/runtime`。
2. **状态通知链（自下而上）**：底层引擎状态变更、下载进度、显存快照和请求审计日志统一汇入 `core.EventBus`；UI 窗口打开时订阅 EventBus 并通过 `win.Update` / `ui.Current().Post` 安全回写 Signal，窗口关闭时通过 `ui.OnCleanup` 自动取消订阅。

### 2.2 各层职责与边界

| 层级 | 包路径 | 核心职责 | 严守边界 |
| :--- | :--- | :--- | :--- |
| **L1 表现层** | `internal/ui` | MyGo 原生托盘、三步向导、三页主面板、剪贴板与文件夹选择弹窗。 | 彻底无状态；不持有业务真相，不直接操作网关或进程，仅调用 `core.Manager` 命令。 |
| **L2 编排中枢** | `internal/core` | 全局状态机、`EventBus`、环形与轮转文件日志、NVML 采样、电源与进程避让调度、Webhook、防火墙与安装/卸载助手。 | 全系统唯一状态真相源（Single Source of Truth）；协调状态切换与显存释放。 |
| **L3 统一网关** | `internal/gateway` | 单端口 HTTP Server、最长前缀动态路由、6 层中间件管道、SSE/路径剥离反向代理。 | 零硬编码引擎逻辑；完全根据 Registry 提供的 `RouteSpec` 动态装载转发规则。 |
| **L4 插件与驱动层** | `internal/providers` `internal/runtime` | `runtime` 提供便携进程守护（含 Windows Job Object）；`providers` 将具体引擎封装为插件。 | 各 Provider 零耦合，扩展新引擎仅需新增插件并注册。 |

### 2.3 全局状态机与关键机制

- **状态流转**：`initializing` → `ready` ⇄ `dnd` → `shutting_down`。
  - 进入 `dnd`（手动或进程避让触发）：立即切换状态（网关 1ms 内秒返 503），并发调用所有已启用 GPU Provider 的 `UnloadVRAM(ctx)`。
  - 离开 `dnd` 回到 `ready`：恢复此前因勿扰暂停的容器类 GPU Provider，置为 `ready` 放行流量。
  - 进入 `shutting_down`（休眠/关机/退出）：立即置为 `shutting_down` 秒返 503，优雅停止所有托管 Provider 并关闭 HTTP Server。
- **GPU 并发信号量**：
  - 对声明 `ResourceGPU` 的路由绑定共享带缓冲通道信号量（默认并发 `1`，等待上限 `gpu_queue_timeout_ms` 默认 `3000ms`），超时或取消时立即释放并返回 `429 Too Many Requests`（带 `Retry-After`）。
  - 声明 `ResourceCPU` 的路由完全绕过 GPU 信号量。
- **免 cgo NVML 采样**：
  - `internal/core/gpu_monitor.go` 使用 `syscall.NewLazyDLL("nvml.dll")` 直调 `nvmlInit_v2`、`nvmlDeviceGetHandleByIndex_v2`、`nvmlDeviceGetName`、`nvmlDeviceGetMemoryInfo`、`nvmlDeviceGetTemperature`、`nvmlDeviceGetUtilizationRates`；无 NVIDIA 驱动时平滑降级为 CPU 模式。

### 2.4 仓库目录结构

```text
tide-node/
├── cmd/app/
│   └── main.go                  # 组装依赖、注册 Providers、启动 MyGo 托盘与服务
├── configs/
│   └── catalog.yaml             # 内置引擎版本、镜像源与 12GB 显存推荐模型清单（go:embed + 本地覆写）
├── docs/
│   └── SPEC.md                  # 本技术规格文档
├── internal/
│   ├── config/
│   │   └── config.go            # config.yaml / catalog.yaml 读写、默认配置、安全随机密钥生成
│   ├── core/
│   │   ├── manager.go           # 全局状态机与生命周期编排中枢
│   │   ├── eventbus.go          # 状态快照、进度与日志广播总线
│   │   ├── ringlog.go           # 固定容量环形日志 + 5MB 自动轮转文件落盘
│   │   ├── gpu_monitor.go       # 纯 syscall nvml.dll 显存/温度按需采样器
│   │   ├── sys_windows.go       # 进程扫描、netsh 防火墙、本机 LAN IP 探测
│   │   ├── install_windows.go   # 系统安装、便携版导出与标准应用卸载
│   │   └── scheduler.go         # 进程避让自动勿扰、空闲恢复与空闲 Webhook 触发
│   ├── gateway/
│   │   ├── server.go            # 单端口 HTTP Server、最长前缀动态路由与 /health
│   │   ├── middleware.go        # 白名单、状态机 503、双模式鉴权、GPU 信号量、审计日志
│   │   └── proxy.go             # 支持 SSE 零缓冲与路径剥离的反向代理
│   ├── runtime/
│   │   └── process/runner.go    # 便携包下载/SHA256/ZIP 解压、隐藏窗口子进程与 Job Object
│   ├── version/
│   │   └── version.go           # 构建版本号、Commit 与构建日期（ldflags 注入）
│   ├── providers/
│   │   ├── types.go             # Provider 统一接口与结构体定义
│   │   ├── registry.go          # Provider 注册中心
│   │   ├── ollama/provider.go   # 本地大模型插件（含模型列表/拉取/删除与 /api/ps 卸载显存）
│   │   ├── immich/provider.go   # 相册视觉 ML 插件（纯 Windows 原生 uv + CUDA 托管，免 Docker/WSL2）
│   │   ├── vision/provider.go   # 视觉分析插件（WD-Tagger v3 / AnimeFace + CCIP / SigLIP 2 ONNX）
│   │   ├── whisper/provider.go  # 语音转字幕插件（Faster-Whisper CTranslate2 CUDA 12）
│   │   └── decision/provider.go # CPU 决策引擎插件（外部 Ollaya / Ollama 纯 CPU + 内置轻量规则模式）
│   └── ui/
│       ├── app.go               # 托盘常驻生命周期、单实例、Power 联动与“关窗即销毁”控制器
│       ├── wizard.go            # 首次启动三步零命令行向导视图
│       └── views/               # 总览与对接页、引擎与模型页、设置与虚拟滚动日志页
├── go.mod
└── go.sum
```

---

## 3. 协议审计修正与统一网关 API 契约

### 3.1 相对初版草案的协议审计修正

1. **Go 版本基线**：MyGo `v1.0.0-beta.12` 要求 **Go 1.27+**（原稿写 1.23+），已统一升级。
2. **动态路由最长前缀匹配**：`/v1/systemone`、`/v1/audio/transcriptions` 与 `/v1/` 共存时，网关必须按路径前缀长度降序匹配，避免 `/v1/` 误吞子协议。
3. **Immich 路径密钥剥离与日志脱敏**：匹配 `AuthPathKey` 时必须同时剥离 `StripPrefix`（`/immich`）与 `/{path_key}` 段，并采用 `subtle.ConstantTimeCompare` 校验；审计日志中将密钥段脱敏为 `***`。
4. **IP 白名单安全性与 IPv6 本地回环**：白名单严格使用 `r.RemoteAddr` 并执行 `netip.Addr.Unmap()`，默认包含 `127.0.0.1/32` 与 `::1/128`，防止本机 `localhost` 解析为 IPv6 时自检报 403。
5. **System One Schema 笔误修正**：示例字段 `"type": "noul"` 修正为 `"type": "bool"`。
6. **Windows 孤儿进程防护**：`runtime/process` 绑定 Windows Job Object（`KILL_ON_JOB_CLOSE`），主进程异常终止时内核自动回收托管引擎，避免显存泄露。

### 3.2 中间件处理管线（严格顺序）

所有发往 `http://{Windows_LAN_IP}:9000` 的请求按顺序经过 6 层中间件：

1. **IP 白名单中间件**：基于 `r.RemoteAddr` 校验 `allowed_cidrs`，未命中返回 `403 Forbidden`。
2. **审计日志包装中间件**（记录最外层真实状态码、脱敏路径与耗时至 Ring Buffer）。
3. **全局状态拦截中间件**：`/health` 交由健康处理器输出完整 JSON（`ready` 返回 `200`，`dnd`/`shutting_down` 返回 `503`）；其余业务路径在 `dnd` 或 `shutting_down` 时立即返回 `503 Service Unavailable`（带 `Retry-After` 与 `X-Node-Status`）。
4. **最长前缀动态路由 + 动态鉴权中间件**：按匹配路由的 `AuthMode` 校验 `Authorization: Bearer {token}` 或路径前缀 `/{path_key}`，失败返回 `401 Unauthorized`。
5. **GPU 并发控制中间件**：对 `ResourceGPU` 路由获取信号量（默认等待 `gpu_queue_timeout_ms`），超时返回 `429 Too Many Requests`；`ResourceCPU` 路由直接放行。
6. **反向代理转发**：按规则剥离前缀与路径密钥，按 `SupportSSE` 设置 `FlushInterval: -1`，透传至对应 `127.0.0.1` 上游。

### 3.3 对外端点总览

| 路径模式 | 协议标准 | 鉴权方式 | 算力类型 | 典型调用方 |
| :--- | :--- | :--- | :--- | :--- |
| `GET /health` | 节点健康探针 | 无（仅白名单） | 无 | 群晖网关、自建媒体工具调度器 |
| `ANY /v1/*`（`/v1/chat/completions`, `/v1/embeddings`, `/v1/models` 等） | OpenAI 兼容规范 | Bearer Token | GPU | 内网 AI 工具、群晖网关、自建媒体工具 |
| `GET /immich/{path_key}/ping`, `POST /immich/{path_key}/predict` | Immich ML 协议 | 路径密钥 | GPU | 群晖 Immich 服务端、自建媒体工具 |
| `POST /v1/vision/analyze` | Vision ONNX 批量分析 | Bearer Token | GPU | 自建媒体工具（动漫角色/人脸聚类/整图物体分类） |
| `POST /v1/systemone` | TypeSafe System One | Bearer Token | CPU | 自动化 Agent、自建媒体工具（过滤/分类） |
| `POST /v1/audio/transcriptions` | OpenAI Whisper 规范 | Bearer Token | GPU | 自建媒体工具（视频自动字幕，支持 JSON / SRT / VTT） |

### 3.4 System One 载荷示例（已修正）

```json
{
  "model": "laya-multilingual-322m",
  "state": {
    "filename": "IMG_20261212_102201.png",
    "width": 1170,
    "height": 2532,
    "has_exif_camera": false
  },
  "questions": {
    "is_screenshot": { "type": "bool", "prompt": "Is this file likely a mobile screenshot?" },
    "category": { "type": "choice", "choices": ["photo", "screenshot", "document", "meme"] }
  }
}
```

### 3.5 状态码与消费端回退约定

| HTTP 状态码 | 含义 | 建议消费端行为 |
| :--- | :--- | :--- |
| `200` | 推理成功 | 正常消费结果 |
| `401` / `403` | 密钥错误或非白名单 IP | 立即停止重试并告警 |
| `429` | GPU 并发锁已满 | 短退避重试（2–5 秒） |
| `502` | 底层引擎未启动或异常 | 触发回退节点并记录告警 |
| `503` | 节点处于勿扰或正在关机 | 实时链路秒切本地 CPU / 云端；异步队列暂停消费且不计失败 |
