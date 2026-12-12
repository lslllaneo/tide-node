package views

import (
	"context"
	"fmt"
	"math"
	"net/netip"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"tide-node/internal/config"
	"tide-node/internal/core"
	"tide-node/internal/version"
)

type settingsSnapshot struct {
	DataDir       string
	MirrorPreset  string
	LAMQDevice    string
	LAMQRouter    string
	LAMQModel     string
	ImmichExtra   string
	ImmichVersion string
	VisionExtra   string
	VisionTagger  string
	WhisperExtra  string
	WhisperModel  string
	DecisionMode  string
	DecisionModel string
	ListenAddr    string
	AllowedCIDRs  string
	BearerToken   string
	ImmichKey     string
	GPUConc       float64
	ResumeIdle    float64
	WebhookURL    string
}

// SettingsState holds reactive signals for the 4-tab Settings experience with dirty tracking.
type SettingsState struct {
	SubTab        *ui.Signal[int] // 0: 常规与外观, 1: 网关与安全, 2: 进程避让, 3: 安装与关于
	DataDir       *ui.Signal[string]
	ListenAddr    *ui.Signal[string]
	AllowedCIDRs  *ui.Signal[string]
	BearerToken   *ui.Signal[string]
	ImmichKey     *ui.Signal[string]
	GPUConc       *ui.Signal[float64]
	AutoStart     *ui.Signal[bool]
	MirrorPreset  *ui.Signal[string]
	LAMQDevice    *ui.Signal[string]
	LAMQRouter    *ui.Signal[string]
	LAMQModel     *ui.Signal[string]
	ImmichExtra   *ui.Signal[string]
	ImmichVersion *ui.Signal[string]
	VisionExtra   *ui.Signal[string]
	VisionTagger  *ui.Signal[string]
	WhisperExtra  *ui.Signal[string]
	WhisperModel  *ui.Signal[string]
	DecisionMode  *ui.Signal[string]
	DecisionModel *ui.Signal[string]
	DecisionCPU   *ui.Signal[bool]
	MaskSecrets   *ui.Signal[bool]
	NeedRestart   *ui.Signal[bool]
	AvoidList     *ui.Signal[[]string]
	RunningProcs  *ui.Signal[[]string]
	ProcFilter    *ui.Signal[string]
	ResumeIdle    *ui.Signal[float64]
	WebhookURL    *ui.Signal[string]
	InstallStatus *ui.Signal[core.InstallStatus]

	SavedSnap     *ui.Signal[settingsSnapshot]
	UninstallOpen *ui.Signal[bool]
}

func snapshotFromConfig(cfg *config.Config) settingsSnapshot {
	return settingsSnapshot{
		DataDir:       cfg.Node.DataDir,
		MirrorPreset:  cfg.Node.MirrorPreset,
		LAMQDevice:    cfg.Providers.LAMQ.Device,
		LAMQRouter:    cfg.Providers.LAMQ.RouterMode,
		LAMQModel:     cfg.Providers.LAMQ.Model,
		ImmichExtra:   cfg.Providers.ImmichML.Extra,
		ImmichVersion: cfg.Providers.ImmichML.Version,
		VisionExtra:   cfg.Providers.Vision.Extra,
		VisionTagger:  cfg.Providers.Vision.TaggerModel,
		WhisperExtra:  cfg.Providers.Whisper.Extra,
		WhisperModel:  cfg.Providers.Whisper.Model,
		DecisionMode:  cfg.Providers.Decision.Mode,
		DecisionModel: cfg.Providers.Decision.Model,
		ListenAddr:    cfg.Gateway.ListenAddr,
		AllowedCIDRs:  strings.Join(cfg.Gateway.AllowedCIDRs, ", "),
		BearerToken:   cfg.Gateway.BearerToken,
		ImmichKey:     cfg.Gateway.ImmichPathKey,
		GPUConc:       float64(max(cfg.Gateway.GPUMaxConcurrency, 1)),
		ResumeIdle:    float64(max(cfg.Schedule.ResumeIdleSeconds, 10)),
		WebhookURL:    cfg.Schedule.IdleWebhookURL,
	}
}

func NewSettingsState(mgr *core.Manager) *SettingsState {
	cfg := mgr.Config()
	snap := snapshotFromConfig(cfg)
	return &SettingsState{
		SubTab:        ui.NewSignal(0),
		DataDir:       ui.NewSignal(snap.DataDir),
		ListenAddr:    ui.NewSignal(snap.ListenAddr),
		AllowedCIDRs:  ui.NewSignal(snap.AllowedCIDRs),
		BearerToken:   ui.NewSignal(snap.BearerToken),
		ImmichKey:     ui.NewSignal(snap.ImmichKey),
		GPUConc:       ui.NewSignal(snap.GPUConc),
		AutoStart:     ui.NewSignal(cfg.Node.AutoStart),
		MirrorPreset:  ui.NewSignal(snap.MirrorPreset),
		LAMQDevice:    ui.NewSignal(snap.LAMQDevice),
		LAMQRouter:    ui.NewSignal(snap.LAMQRouter),
		LAMQModel:     ui.NewSignal(snap.LAMQModel),
		ImmichExtra:   ui.NewSignal(snap.ImmichExtra),
		ImmichVersion: ui.NewSignal(snap.ImmichVersion),
		VisionExtra:   ui.NewSignal(snap.VisionExtra),
		VisionTagger:  ui.NewSignal(snap.VisionTagger),
		WhisperExtra:  ui.NewSignal(snap.WhisperExtra),
		WhisperModel:  ui.NewSignal(snap.WhisperModel),
		DecisionMode:  ui.NewSignal(snap.DecisionMode),
		DecisionModel: ui.NewSignal(snap.DecisionModel),
		DecisionCPU:   ui.NewSignal(cfg.Providers.Decision.ForceCPU),
		MaskSecrets:   ui.NewSignal(true),
		NeedRestart:   ui.NewSignal(false),
		AvoidList:     ui.NewSignalFunc(append([]string(nil), cfg.Schedule.AvoidProcesses...), func(a, b []string) bool { return false }),
		RunningProcs:  ui.NewSignalFunc([]string(nil), func(a, b []string) bool { return false }),
		ProcFilter:    ui.NewSignal(""),
		ResumeIdle:    ui.NewSignal(snap.ResumeIdle),
		WebhookURL:    ui.NewSignal(snap.WebhookURL),
		InstallStatus: ui.NewSignal(mgr.InstallStatus()),
		SavedSnap:     ui.NewSignal(snap),
		UninstallOpen: ui.NewSignal(false),
	}
}

func (st *SettingsState) currentSnapshot() settingsSnapshot {
	return settingsSnapshot{
		DataDir:       strings.TrimSpace(st.DataDir.Get()),
		MirrorPreset:  st.MirrorPreset.Get(),
		LAMQDevice:    st.LAMQDevice.Get(),
		LAMQRouter:    st.LAMQRouter.Get(),
		LAMQModel:     strings.TrimSpace(st.LAMQModel.Get()),
		ImmichExtra:   st.ImmichExtra.Get(),
		ImmichVersion: strings.TrimSpace(st.ImmichVersion.Get()),
		VisionExtra:   st.VisionExtra.Get(),
		VisionTagger:  strings.TrimSpace(st.VisionTagger.Get()),
		WhisperExtra:  st.WhisperExtra.Get(),
		WhisperModel:  strings.TrimSpace(st.WhisperModel.Get()),
		DecisionMode:  st.DecisionMode.Get(),
		DecisionModel: strings.TrimSpace(st.DecisionModel.Get()),
		ListenAddr:    strings.TrimSpace(st.ListenAddr.Get()),
		AllowedCIDRs:  strings.TrimSpace(st.AllowedCIDRs.Get()),
		BearerToken:   strings.TrimSpace(st.BearerToken.Get()),
		ImmichKey:     strings.TrimSpace(st.ImmichKey.Get()),
		GPUConc:       math.Round(st.GPUConc.Get()),
		ResumeIdle:    math.Round(st.ResumeIdle.Get()),
		WebhookURL:    strings.TrimSpace(st.WebhookURL.Get()),
	}
}

func (st *SettingsState) restoreSnapshot(snap settingsSnapshot) {
	st.DataDir.Set(snap.DataDir)
	st.MirrorPreset.Set(snap.MirrorPreset)
	st.LAMQDevice.Set(snap.LAMQDevice)
	st.LAMQRouter.Set(snap.LAMQRouter)
	st.LAMQModel.Set(snap.LAMQModel)
	st.ImmichExtra.Set(snap.ImmichExtra)
	st.ImmichVersion.Set(snap.ImmichVersion)
	st.VisionExtra.Set(snap.VisionExtra)
	st.VisionTagger.Set(snap.VisionTagger)
	st.WhisperExtra.Set(snap.WhisperExtra)
	st.WhisperModel.Set(snap.WhisperModel)
	st.DecisionMode.Set(snap.DecisionMode)
	st.DecisionModel.Set(snap.DecisionModel)
	st.ListenAddr.Set(snap.ListenAddr)
	st.AllowedCIDRs.Set(snap.AllowedCIDRs)
	st.BearerToken.Set(snap.BearerToken)
	st.ImmichKey.Set(snap.ImmichKey)
	st.GPUConc.Set(snap.GPUConc)
	st.ResumeIdle.Set(snap.ResumeIdle)
	st.WebhookURL.Set(snap.WebhookURL)
}

func validateCIDRs(raw string) string {
	parts := strings.Split(raw, ",")
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if _, err := netip.ParsePrefix(p); err != nil {
			return fmt.Sprintf("无效网段：%s（示例：192.168.0.0/16）", p)
		}
	}
	return ""
}

func RenderSettings(mgr *core.Manager, st *SettingsState, post func(func()), nav *NavActions) {
	isDirty := ui.NewMemo(func() bool {
		return st.currentSnapshot() != st.SavedSnap.Get()
	})

	cidrErr := ui.NewMemo(func() string {
		return validateCIDRs(st.AllowedCIDRs.Get())
	})

	// Local fallback theme signal if nav is nil (e.g. unit tests)
	themeSig := ui.NewSignal(mgr.Config().Node.Theme)
	if nav != nil && nav.ThemeSignal != nil {
		themeSig = nav.ThemeSignal
	}
	themeIdx := ui.NewSignal(themeModeToIdx(themeSig.Peek()))
	firstThemeWatch := true
	ui.Watch(themeSig.Get, func(m, _ string) {
		if firstThemeWatch {
			firstThemeWatch = false
			return
		}
		themeIdx.Set(themeModeToIdx(m))
	})
	firstThemeIdxWatch := true
	ui.Watch(themeIdx.Get, func(idx, prev int) {
		if firstThemeIdxWatch {
			firstThemeIdxWatch = false
			return
		}
		if idx == prev {
			return
		}
		mode := idxToThemeMode(idx)
		if themeSig.Peek() != mode {
			nav.ChangeTheme(mode)
		}
	})

	// Styled In-App Uninstall Dialog
	ui.DialogBase(st.UninstallOpen, func(backdrop, panel ui.Element) {
		dataDir := mgr.Config().Node.DataDir
		backdrop.Style(
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Background(s.RGBA(15, 23, 42, 0.42)),
		)
		panel.Style(
			s.Width(460),
			s.Padding(22, 24),
			s.Gap(14),
			s.Radius(16),
			s.Background(ColCard),
			s.BorderWidth(1),
			s.BorderColor(ColBorderSoft),
			s.Shadow(FloatShadow),
		)
		ui.Row().Style(RowGap12).Children(func() {
			IconSquare(IconTrash, ColRoseBg, ColRose, 40)
			ui.Column().Style(ColGap2, Grow1).Children(func() {
				ui.Text("确认卸载 Tide Node？").Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(ColInk))
				ui.Text("你可以仅移除客户端并保留模型数据，或彻底清理全部文件。").Style(Muted)
			})
		})
		ui.Row().Style(SubCard, RowGap8).Children(func() {
			ui.Icon(IconFolder).Style(s.Width(14), s.Height(14), s.TextColor(ColInkMuted))
			ui.Text("数据目录："+dataDir).Style(MonoMuted, Grow1, s.SingleLine(true))
		})
		ui.Column().Style(s.Width(s.Fill), s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
			IconBtn(IconPackage, "仅卸载客户端（保留模型与引擎数据）", s.Of(BtnGhost, s.Width(s.Fill)), func() {
				st.UninstallOpen.Set(false)
				go func() {
					_ = mygo.App.SetOpenAtLogin(false)
					mgr.Shutdown(context.Background())
					_ = core.UninstallFromSystem(false, dataDir)
					mygo.App.Quit()
				}()
			})
			IconBtn(IconTrash, "彻底卸载并删除全部模型数据", s.Of(BtnDangerSolid, s.Width(s.Fill)), func() {
				st.UninstallOpen.Set(false)
				go func() {
					_ = mygo.App.SetOpenAtLogin(false)
					mgr.Shutdown(context.Background())
					_ = core.UninstallFromSystem(true, dataDir)
					mygo.App.Quit()
				}()
			})
			IconBtn(nil, "取消", s.Of(BtnSubtle, s.Width(s.Fill)), func() {
				st.UninstallOpen.Set(false)
			})
		})
	})

	ui.Column().Style(FillAll, s.Background(ColCanvas)).Children(func() {
		ui.ScrollView().Style(s.Width(s.Fill), Grow1, s.Background(ColCanvas)).Children(func() {
			ui.Column().Style(PagePad).Children(func() {
				// Top Segmented Switcher (4 clean tabs)
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
					SegmentedBar(st.SubTab, "常规与外观", "网关与安全", "进程避让", "安装与关于")
					ui.Spacer()
					ui.Show(isDirty, func() {
						Pill("有未保存修改", PillAmber, true)
					})
				})

				// One-click Relaunch bar whenever gateway ListenAddr is modified
				ui.Show(st.NeedRestart, func() {
					ui.Row().Style(Card, s.BorderColor(ColAmberBorder), s.Background(ColAmberBg), RowGap12).Children(func() {
						IconSquare(IconRotateCw, ColCard, ColAmber, 32)
						ui.Column().Style(ColGap2, Grow1).Children(func() {
							ui.Text("监听地址已更改，需要重启生效").Style(BodyMed)
							ui.Text("重启后局域网网关将绑定至新端口").Style(Faint)
						})
						IconBtn(IconRotateCw, "立即重启", BtnPrimary, func() {
							mgr.Shutdown(context.Background())
							mygo.App.Relaunch()
							mygo.App.Quit()
						})
					})
				})

				ui.TabPanels(st.SubTab,
					// Sub-tab 0: General, Appearance & Engine Backends
					func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(18)).Children(func() {
							ui.Column().Style(ColGap8).Children(func() {
								SectionHeader("外观与系统", "开关类选项立即生效，无需手动保存", nil)
								ui.Column().Style(CardTight).Children(func() {
									SettingRow("界面外观", "支持清透浅色、深色或跟随 Windows 主题自动切换", func() {
										SegmentedBar(themeIdx, "跟随系统", "浅色", "深色")
									})
									RowDivider()
									SettingRow("开机自启", "登录 Windows 后静默运行于系统托盘（即时生效）", func() {
										StyledSwitch(st.AutoStart, "开机自启", func(on bool) {
											if err := mgr.UpdateConfig(func(c *config.Config) {
												c.Node.AutoStart = on
											}); err != nil {
												nav.Toast(ToastError, "更新开机自启失败", err.Error())
												return
											}
											_ = mygo.App.SetOpenAtLogin(on)
											if on {
												nav.Toast(ToastSuccess, "已开启开机自启")
											} else {
												nav.Toast(ToastInfo, "已关闭开机自启")
											}
										})
									})
									RowDivider()
									SettingRow("决策模型仅用 CPU", "开启时强制 0 显存并绕过 GPU 并发锁；关闭后走 Ollama GPU 加速并遵守并发锁（即时生效）", func() {
										StyledSwitch(st.DecisionCPU, "决策模型仅用 CPU", func(on bool) {
											if mgr.Config().Providers.Decision.ForceCPU == on {
												return
											}
											if err := mgr.SetDecisionDevice(on); err != nil {
												nav.Toast(ToastError, "保存失败", err.Error())
												return
											}
											if on {
												nav.Toast(ToastSuccess, "决策模型已切回纯 CPU")
											} else {
												nav.Toast(ToastSuccess, "决策模型已切至 GPU")
											}
										})
									})
								})
							})

							ui.Column().Style(ColGap8).Children(func() {
								SectionHeader("存储与加速引擎", "修改以下目录或后端参数后，点击底部保存条应用", nil)
								ui.Column().Style(CardTight).Children(func() {
									SettingRow("数据目录", "引擎、虚拟环境与模型存放位置（建议避开 C 盘）", func() {
										ui.TextInput(st.DataDir).Style(s.Width(240))
										IconBtn(IconFolder, "浏览", BtnGhost, func() {
											go func() {
												paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
													Title:     "选择数据目录",
													Directory: true,
												})
												if err == nil && len(paths) > 0 {
													post(func() { st.DataDir.Set(paths[0]) })
												}
											}()
										})
									})
									RowDivider()
									SettingRow("下载镜像源", "下载引擎、Python 依赖与模型权重时优先使用", func() {
										ui.SelectNamed(st.MirrorPreset, []string{"cn", "default"}, func(v string) string {
											if v == "cn" {
												return "国内镜像加速 (CN)"
											}
											return "官方直连 (Default)"
										})
									})
									RowDivider()
									SettingRow("LookAtMyQuant 后端与模型", "HuggingFace 极限量化引擎设备、路由模式与默认启动模型", func() {
										ui.SelectNamed(st.LAMQDevice, []string{"cuda", "cpu"}, backendLabel)
										ui.SelectNamed(st.LAMQRouter, []string{"stock", "balanced", "fast"}, func(v string) string {
											switch v {
											case "fast":
												return "Fast（低 IO 极速）"
											case "balanced":
												return "Balanced（均衡）"
											default:
												return "Stock（高精度默认）"
											}
										})
										ui.TextInput(st.LAMQModel).Placeholder("owner/repo").Style(s.Width(210))
									})
									RowDivider()
									SettingRow("Immich ML 后端与版本", "相册视觉加速后端及发布版本 Tag", func() {
										ui.SelectNamed(st.ImmichExtra, []string{"cuda", "directml", "cpu"}, backendLabel)
										ui.TextInput(st.ImmichVersion).Placeholder("main / v2.x.x").Style(s.Width(130))
									})
									RowDivider()
									SettingRow("Vision 后端与标签模型", "ONNX 加速后端及默认 WD-Tagger 模型", func() {
										ui.SelectNamed(st.VisionExtra, []string{"cuda", "directml", "cpu"}, backendLabel)
										ui.SelectNamed(st.VisionTagger, []string{
											"SmilingWolf/wd-swinv2-tagger-v3",
											"SmilingWolf/wd-eva02-large-tagger-v3",
										}, func(v string) string {
											if strings.Contains(v, "eva02") {
												return "WD-EVA02-Large v3（高精度）"
											}
											return "WD-SwinV2 v3（均衡推荐）"
										})
									})
									RowDivider()
									SettingRow("Whisper 后端与语音模型", "音频转文字加速后端与默认识别模型", func() {
										ui.SelectNamed(st.WhisperExtra, []string{"cuda", "cpu"}, backendLabel)
										ui.SelectNamed(st.WhisperModel, []string{
											"large-v3-turbo",
											"medium",
											"small",
											"tiny",
										}, func(v string) string {
											switch v {
											case "large-v3-turbo":
												return "large-v3-turbo（高精度快推）"
											case "medium":
												return "medium（均衡）"
											case "small":
												return "small（轻量）"
											default:
												return "tiny（极速）"
											}
										})
									})
									RowDivider()
									SettingRow("System One 决策模型", "结构化路由决策模式与 Ollama 小模型名", func() {
										ui.SelectNamed(st.DecisionMode, []string{"auto", "ollama", "builtin", "external"}, func(v string) string {
											switch v {
											case "auto":
												return "自动选择 (Auto)"
											case "ollama":
												return "Ollama 小模型"
											case "builtin":
												return "内置规则引擎"
											default:
												return "外部服务"
											}
										})
										ui.TextInput(st.DecisionModel).Placeholder("如 qwen3.5:0.8b").Style(s.Width(150))
									})
								})
							})
						})
					},

					// Sub-tab 1: LAN Gateway & Security
					func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(18)).Children(func() {
							ui.Column().Style(ColGap8).Children(func() {
								SectionHeader("局域网监听与鉴权", "保护内网算力仅被受信任的设备和密钥访问", func() {
									IconBtnDynamic(
										func() *ui.SVG {
											if st.MaskSecrets.Get() {
												return IconEye
											}
											return IconEyeOff
										},
										func() string {
											if st.MaskSecrets.Get() {
												return "显示密钥"
											}
											return "隐藏密钥"
										},
										BtnGhost,
										func() {
											st.MaskSecrets.Set(!st.MaskSecrets.Peek())
										},
									)
								})

								ui.Column().Style(CardTight).Children(func() {
									SettingRow("监听地址", "默认 0.0.0.0:9000（修改端口后需重启生效）", func() {
										ui.TextInput(st.ListenAddr).Placeholder("0.0.0.0:9000").Style(s.Width(180))
									})
									RowDivider()
									SettingRow("GPU 最大并发数", "同时允许占用显存的推理任务数，建议设为 1 防止爆显存", func() {
										ui.NumberInput(st.GPUConc, 1, 8, 1).Style(s.Width(100))
									})
									RowDivider()
									SettingRow("IP 白名单 (CIDR)", "逗号分隔，仅放行列表内的局域网网段", func() {
										ui.Column().Style(ColGap4, s.Align(s.End)).Children(func() {
											ui.TextInput(st.AllowedCIDRs).Style(s.Width(310))
											ui.Show(func() bool { return cidrErr.Get() != "" }, func() {
												ui.Text(cidrErr).Style(s.FontSize(11), s.TextColor(ColRose))
											})
										})
									})
									RowDivider()
									SettingRow("Bearer Token", "OpenAI / Vision / Whisper / System One 接口鉴权令牌", func() {
										ui.TextInput(st.BearerToken).Password(st.MaskSecrets).Style(s.Width(220))
										CopyBtn(IconCopy, "", "复制 Bearer Token", s.Of(BtnGhost, s.Gap(0), s.Padding(7, 9)), func() string {
											return st.BearerToken.Peek()
										}, "已复制 Bearer Token")
										IconBtn(IconRefresh, "重置", BtnGhost, func() {
											st.BearerToken.Set(config.GenerateToken("ain_live_", 18))
										}).Tooltip("生成新的随机令牌（需保存生效）")
									})
									RowDivider()
									SettingRow("Immich 路径密钥", "嵌入 Remote Machine Learning URL 路径中", func() {
										ui.TextInput(st.ImmichKey).Password(st.MaskSecrets).Style(s.Width(220))
										CopyBtn(IconCopy, "", "复制路径密钥", s.Of(BtnGhost, s.Gap(0), s.Padding(7, 9)), func() string {
											return st.ImmichKey.Peek()
										}, "已复制 Immich 路径密钥")
										IconBtn(IconRefresh, "重置", BtnGhost, func() {
											st.ImmichKey.Set(config.GenerateToken("imk_", 16))
										}).Tooltip("生成新的随机路径密钥（需保存生效）")
									})
								})
							})

							ui.Column().Style(ColGap8).Children(func() {
								SectionHeader("快捷网络工具", "快速配置 Windows 入站防火墙或重新运行初始化引导", nil)
								ui.Column().Style(CardTight).Children(func() {
									SettingRow("Windows 防火墙", "自动放行当前网关监听端口的局域网 TCP 入站流量", func() {
										IconBtn(IconShield, "一键放行端口", BtnGhost, func() {
											go func() {
												err := core.EnsureFirewallRule(context.Background(), mgr.Config().ListenPort())
												post(func() {
													if err != nil {
														nav.Toast(ToastError, "防火墙配置失败", err.Error())
													} else {
														nav.Toast(ToastSuccess, "防火墙入站规则已就绪")
													}
												})
											}()
										})
									})
									RowDivider()
									SettingRow("初始化向导", "重新检测环境、选择引擎并验证接口连通性", func() {
										IconBtn(IconWand, "打开向导", BtnGhost, func() { nav.Wizard() })
									})
								})
							})
						})
					},

					// Sub-tab 2: Process Avoidance & Idle Webhook
					func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(18)).Children(func() {
							ui.Column().Style(ColGap8).Children(func() {
								SectionHeader("自动调度与回调", "避让进程退出后自动恢复局域网算力服务", nil)
								ui.Column().Style(CardTight).Children(func() {
									SettingRow("空闲恢复延迟（秒）", "避让进程全部退出后等待多少秒再恢复算力", func() {
										ui.NumberInput(st.ResumeIdle, 10, 3600, 10).Style(s.Width(110))
									})
									RowDivider()
									SettingRow("空闲 Webhook（可选）", "GPU 恢复空闲状态时向 NAS / 自动化系统发送 POST 通知", func() {
										ui.TextInput(st.WebhookURL).Placeholder("http://nas-ip:port/webhook").Style(s.Width(280))
									})
								})
							})

							ui.Column().Style(Card, s.Gap(12)).Children(func() {
								ui.Row().Style(RowGap12).Children(func() {
									IconSquare(IconGamepad, ColIconBg, ColIconFg, 36)
									ui.Column().Style(ColGap2, Grow1).Children(func() {
										ui.Text("游戏与高负载避让名单").Style(H2)
										ui.Text("检测到以下进程运行时自动切入勿扰并释放显存（点击标签即时增删并生效）").Style(Muted)
									})
									IconBtn(IconRefresh, "扫描运行中进程", BtnGhost, func() {
										go func() {
											procs, err := core.ListRunningProcesses()
											post(func() {
												if err != nil {
													nav.Toast(ToastError, "读取进程列表失败", err.Error())
													return
												}
												st.RunningProcs.Set(procs)
												nav.Toast(ToastInfo, fmt.Sprintf("已扫描到 %d 个运行中的进程", len(procs)))
											})
										}()
									})
								})

								ui.Show(func() bool { return len(st.AvoidList.Get()) == 0 }, func() {
									ui.Row().Style(SubCard, RowGap8).Children(func() {
										ui.Icon(IconInfo).Style(s.Width(14), s.Height(14), s.TextColor(ColInkMuted))
										ui.Text("暂无避让进程。点击右上角“扫描运行中进程”快速勾选游戏或剪辑软件。").Style(Muted)
									})
								})

								ui.Row().Style(RowGap8, s.Wrap(true)).Children(func() {
									ui.For(st.AvoidList, func(p string) string { return p }, func(proc string) {
										name := proc
										IconBtn(IconX, name, s.Of(BtnChip, s.Background(ColAccentMist), s.BorderColor(ColAccentBorder), s.TextColor(ColAccent)), func() {
											cur := st.AvoidList.Peek()
											next := make([]string, 0, len(cur))
											for _, item := range cur {
												if !strings.EqualFold(item, name) {
													next = append(next, item)
												}
											}
											st.AvoidList.Set(next)
											saveAvoidListInstant(mgr, next, nav)
										}).Tooltip("点击移出避让名单")
									})
								})

								ui.Show(func() bool { return len(st.RunningProcs.Get()) > 0 }, func() {
									RowDivider()
									ui.SearchField(st.ProcFilter).Placeholder("筛选运行中的 .exe 进程（例如 steam / blender / cyberpunk）").Style(s.Width(s.Fill))
									filtered := ui.NewMemoFunc(func() []string {
										q := strings.ToLower(strings.TrimSpace(st.ProcFilter.Get()))
										all := st.RunningProcs.Get()
										out := make([]string, 0, min(len(all), 36))
										for _, p := range all {
											if q == "" || strings.Contains(strings.ToLower(p), q) {
												out = append(out, p)
												if len(out) >= 36 {
													break
												}
											}
										}
										return out
									}, func(a, b []string) bool { return false })

									ui.Row().Style(RowGap8, s.Wrap(true)).Children(func() {
										ui.For(filtered, func(p string) string { return p }, func(proc string) {
											name := proc
											IconBtn(nil, "+ "+name, BtnGhost, func() {
												cur := st.AvoidList.Peek()
												for _, existing := range cur {
													if strings.EqualFold(existing, name) {
														nav.Toast(ToastInfo, name+" 已在避让名单中")
														return
													}
												}
												next := append(append([]string(nil), cur...), name)
												st.AvoidList.Set(next)
												saveAvoidListInstant(mgr, next, nav)
											})
										})
									})
								})
							})
						})
					},

					// Sub-tab 3: Client Installation, Portable Mode & Uninstaller
					func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(18)).Children(func() {
							ui.Column().Style(ColGap8).Children(func() {
								SectionHeader("客户端信息", "当前运行实例路径与配置位置", nil)
								ui.Column().Style(CardTight).Children(func() {
									SettingRow("版本", "", func() {
										Pill(version.Display(), PillNeutral, false)
									})
									RowDivider()
									SettingRow("运行模式", "", func() {
										ui.Dynamic(func() {
											if st.InstallStatus.Get().Mode == "installed" {
												Pill("系统安装版", PillGreen, true)
											} else {
												Pill("便携绿色版", PillNeutral, true)
											}
										})
									})
									RowDivider()
									SettingRow("程序路径", "", func() {
										ui.Text(func() string { return st.InstallStatus.Get().CurrentExe }).Style(MonoMuted)
									})
									RowDivider()
									SettingRow("配置文件", "", func() {
										ui.Text(func() string { return st.InstallStatus.Get().ConfigPath }).Style(MonoMuted)
									})
								})
							})

							ui.Column().Style(ColGap8).Children(func() {
								SectionHeader("安装、迁移与卸载", "支持在系统安装版与绿色便携版之间无损切换", nil)
								ui.Column().Style(CardTight).Children(func() {
									SettingRow("安装到系统", "安装至 %LOCALAPPDATA%\\Programs\\TideNode 并注册开始菜单与卸载项", func() {
										IconBtn(IconPackage, "安装到系统", BtnPrimary, func() {
											go func() {
												dst, err := core.InstallToSystem(context.Background(), mgr.ConfigPath(), true)
												post(func() {
													if err != nil {
														nav.Toast(ToastError, "安装失败", err.Error())
													} else {
														st.InstallStatus.Set(mgr.InstallStatus())
														nav.Toast(ToastSuccess, "已安装至系统", dst)
													}
												})
											}()
										})
									})
									RowDivider()
									SettingRow("导出便携版", "打包 exe 与当前配置到 U 盘或指定目录", func() {
										IconBtn(IconFolder, "导出...", BtnGhost, func() {
											go func() {
												paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
													Title:     "选择导出目录",
													Directory: true,
												})
												if err != nil || len(paths) == 0 {
													return
												}
												if err := core.ExportPortable(paths[0], mgr.ConfigPath()); err != nil {
													post(func() { nav.Toast(ToastError, "导出失败", err.Error()) })
												} else {
													post(func() { nav.Toast(ToastSuccess, "便携版导出成功", paths[0]) })
												}
											}()
										})
									})
									RowDivider()
									SettingRow("卸载 Tide Node", "移除客户端程序与快捷方式，可选择保留已下载的大模型", func() {
										IconBtn(IconTrash, "卸载...", BtnDanger, func() {
											st.UninstallOpen.Set(true)
										})
									})
								})
							})
						})
					},
				)
			})
		})

		// Sticky Bottom Unsaved Changes Bar (appears smoothly whenever text/number/select fields are dirty)
		ui.Show(isDirty, func() {
			ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(12, 28),
				s.Gap(12),
				s.Align(s.Center),
				s.Background(ColCard),
				s.BorderWidth(1, 0, 0, 0),
				s.BorderColor(ColBorderSoft),
				s.Shadow(FloatShadow),
			).Children(func() {
				IconSquare(IconSave, ColIconBg, ColIconFg, 30)
				ui.Column().Style(ColGap2, Grow1).Children(func() {
					ui.Text("检测到未保存的配置更改").Style(BodyMed)
					ui.Text(func() string {
						if e := cidrErr.Get(); e != "" {
							return e
						}
						return "按 Ctrl+S 或点击右侧按钮立即应用并热生效"
					}).Style(s.Dynamic(func() s.Attr {
						if cidrErr.Get() != "" {
							return s.Of(s.FontSize(11), s.TextColor(ColRose))
						}
						return Faint
					}))
				})
				IconBtn(IconRotateCw, "还原", BtnGhost, func() {
					st.restoreSnapshot(st.SavedSnap.Peek())
					nav.Toast(ToastInfo, "已放弃未保存的更改")
				})
				IconBtn(IconSave, "保存并应用", BtnPrimary, func() {
					SaveSettings(mgr, st, nav)
				}).Disabled(func() bool { return cidrErr.Get() != "" })
			})
		})
	})
}

func saveAvoidListInstant(mgr *core.Manager, list []string, nav *NavActions) {
	if err := mgr.UpdateConfig(func(c *config.Config) {
		c.Schedule.AvoidProcesses = append([]string(nil), list...)
	}); err != nil {
		nav.Toast(ToastError, "保存避让名单失败", err.Error())
		return
	}
	nav.Toast(ToastSuccess, "避让进程名单已更新并生效")
}

// SaveSettings validates and persists form changes, updating the dirty baseline snapshot.
func SaveSettings(mgr *core.Manager, st *SettingsState, nav *NavActions) {
	if errMsg := validateCIDRs(st.AllowedCIDRs.Peek()); errMsg != "" {
		nav.Toast(ToastError, "配置校验未通过", errMsg)
		return
	}

	cidrsRaw := strings.Split(st.AllowedCIDRs.Peek(), ",")
	cidrs := make([]string, 0, len(cidrsRaw))
	for _, c := range cidrsRaw {
		c = strings.TrimSpace(c)
		if c != "" {
			cidrs = append(cidrs, c)
		}
	}
	gpuConc := int(math.Round(st.GPUConc.Peek()))
	if gpuConc <= 0 {
		gpuConc = 1
	}
	resumeSec := int(math.Round(st.ResumeIdle.Peek()))
	if resumeSec <= 0 {
		resumeSec = 180
	}

	prevListen := mgr.Config().Gateway.ListenAddr
	nextListen := strings.TrimSpace(st.ListenAddr.Peek())
	if nextListen == "" {
		nextListen = "0.0.0.0:9000"
		st.ListenAddr.Set(nextListen)
	}

	if err := mgr.UpdateConfig(func(c *config.Config) {
		c.Node.DataDir = strings.TrimSpace(st.DataDir.Peek())
		c.Node.MirrorPreset = st.MirrorPreset.Peek()
		c.Providers.LAMQ.Device = st.LAMQDevice.Peek()
		c.Providers.LAMQ.RouterMode = st.LAMQRouter.Peek()
		c.Providers.LAMQ.Model = strings.TrimSpace(st.LAMQModel.Peek())
		c.Providers.ImmichML.Extra = st.ImmichExtra.Peek()
		c.Providers.ImmichML.Version = strings.TrimSpace(st.ImmichVersion.Peek())
		c.Providers.Vision.Extra = st.VisionExtra.Peek()
		c.Providers.Vision.TaggerModel = strings.TrimSpace(st.VisionTagger.Peek())
		c.Providers.Whisper.Extra = st.WhisperExtra.Peek()
		c.Providers.Whisper.Model = strings.TrimSpace(st.WhisperModel.Peek())
		c.Providers.Decision.Mode = st.DecisionMode.Peek()
		newDef := strings.TrimSpace(st.DecisionModel.Peek())
		c.Providers.Decision.Model = newDef
		if newDef != "" && !c.Providers.Decision.HasModel(newDef) {
			c.Providers.Decision.Models = append([]string{newDef}, c.Providers.Decision.Models...)
		}
		c.Gateway.ListenAddr = nextListen
		c.Gateway.AllowedCIDRs = cidrs
		c.Gateway.BearerToken = strings.TrimSpace(st.BearerToken.Peek())
		c.Gateway.ImmichPathKey = strings.TrimSpace(st.ImmichKey.Peek())
		c.Gateway.GPUMaxConcurrency = gpuConc
		c.Schedule.ResumeIdleSeconds = resumeSec
		c.Schedule.IdleWebhookURL = strings.TrimSpace(st.WebhookURL.Peek())
	}); err != nil {
		nav.Toast(ToastError, "保存配置失败", err.Error())
		return
	}

	st.SavedSnap.Set(snapshotFromConfig(mgr.Config()))
	if !strings.EqualFold(prevListen, nextListen) {
		st.NeedRestart.Set(true)
		nav.Toast(ToastWarning, "配置已保存", "新监听地址需重启客户端后生效")
	} else {
		nav.Toast(ToastSuccess, "配置已保存并热生效")
	}
}

func backendLabel(v string) string {
	switch v {
	case "cuda":
		return "NVIDIA CUDA（推荐）"
	case "directml":
		return "DirectML (Win GPU)"
	default:
		return "纯 CPU"
	}
}

func themeModeToIdx(mode string) int {
	switch mode {
	case "light":
		return 1
	case "dark":
		return 2
	default:
		return 0
	}
}

func idxToThemeMode(idx int) string {
	switch idx {
	case 1:
		return "light"
	case 2:
		return "dark"
	default:
		return "system"
	}
}
