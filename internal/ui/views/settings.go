package views

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"tide-node/internal/config"
	"tide-node/internal/core"
	"tide-node/internal/version"
)

// SettingsState holds signals for network/security, process avoidance, and install/portable/uninstall management.
type SettingsState struct {
	SubTab        *ui.Signal[int] // 0: 网络与安全, 1: 游戏避让, 2: 安装与卸载
	DataDir       *ui.Signal[string]
	ListenAddr    *ui.Signal[string]
	AllowedCIDRs  *ui.Signal[string]
	BearerToken   *ui.Signal[string]
	ImmichKey     *ui.Signal[string]
	GPUConc       *ui.Signal[string]
	AutoStart     *ui.Signal[bool]
	MirrorPreset  *ui.Signal[string]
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
	ResumeIdle    *ui.Signal[string]
	WebhookURL    *ui.Signal[string]
	InstallStatus *ui.Signal[core.InstallStatus]
	Notice        *ui.Signal[string]
}

func NewSettingsState(mgr *core.Manager) *SettingsState {
	cfg := mgr.Config()
	return &SettingsState{
		SubTab:        ui.NewSignal(0),
		DataDir:       ui.NewSignal(cfg.Node.DataDir),
		ListenAddr:    ui.NewSignal(cfg.Gateway.ListenAddr),
		AllowedCIDRs:  ui.NewSignal(strings.Join(cfg.Gateway.AllowedCIDRs, ", ")),
		BearerToken:   ui.NewSignal(cfg.Gateway.BearerToken),
		ImmichKey:     ui.NewSignal(cfg.Gateway.ImmichPathKey),
		GPUConc:       ui.NewSignal(strconv.Itoa(cfg.Gateway.GPUMaxConcurrency)),
		AutoStart:     ui.NewSignal(cfg.Node.AutoStart),
		MirrorPreset:  ui.NewSignal(cfg.Node.MirrorPreset),
		ImmichExtra:   ui.NewSignal(cfg.Providers.ImmichML.Extra),
		ImmichVersion: ui.NewSignal(cfg.Providers.ImmichML.Version),
		VisionExtra:   ui.NewSignal(cfg.Providers.Vision.Extra),
		VisionTagger:  ui.NewSignal(cfg.Providers.Vision.TaggerModel),
		WhisperExtra:  ui.NewSignal(cfg.Providers.Whisper.Extra),
		WhisperModel:  ui.NewSignal(cfg.Providers.Whisper.Model),
		DecisionMode:  ui.NewSignal(cfg.Providers.Decision.Mode),
		DecisionModel: ui.NewSignal(cfg.Providers.Decision.Model),
		DecisionCPU:   ui.NewSignal(cfg.Providers.Decision.ForceCPU),
		MaskSecrets:   ui.NewSignal(true),
		NeedRestart:   ui.NewSignal(false),
		AvoidList:     ui.NewSignalFunc(append([]string(nil), cfg.Schedule.AvoidProcesses...), func(a, b []string) bool { return false }),
		RunningProcs:  ui.NewSignalFunc([]string(nil), func(a, b []string) bool { return false }),
		ProcFilter:    ui.NewSignal(""),
		ResumeIdle:    ui.NewSignal(strconv.Itoa(cfg.Schedule.ResumeIdleSeconds)),
		WebhookURL:    ui.NewSignal(cfg.Schedule.IdleWebhookURL),
		InstallStatus: ui.NewSignal(mgr.InstallStatus()),
		Notice:        ui.NewSignal(""),
	}
}

func RenderSettings(mgr *core.Manager, st *SettingsState, post func(func()), openWizard func()) {
	ui.ScrollView().Style(Canvas).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(4, 30, 24, 30), s.Gap(16)).Children(func() {
			PageHeader(
				"设置",
				"",
				func() {
					SegmentedBar(st.SubTab, "常规", "进程避让", "安装")
					ui.Show(func() bool { return st.SubTab.Get() != 2 }, func() {
						IconBtn(IconShield, "保存", BtnPrimary, func() {
							saveSettings(mgr, st)
						})
					})
				},
			)

			DismissibleToast(st.Notice)

			// One-click Relaunch bar whenever gateway ListenAddr is modified
			ui.Show(st.NeedRestart, func() {
				ui.Row().Style(Card, RowGap12).Children(func() {
					ui.Icon(IconRotateCw).Style(s.Width(15), s.Height(15), s.TextColor(ColAmber))
					ui.Text("监听地址已更改，重启后生效。").Style(Body, Grow1)
					IconBtn(IconRotateCw, "立即重启", BtnPrimary, func() {
						mgr.Shutdown(context.Background())
						mygo.App.Relaunch()
						mygo.App.Quit()
					})
				})
			})

			ui.TabPanels(st.SubTab,
				// Sub-tab 0: General, Storage & Network
				func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
						ui.Column().Style(ColGap8).Children(func() {
							ui.Text("运行环境").Style(H2)
							ui.Column().Style(CardTight).Children(func() {
								SettingRow("数据目录", "引擎、虚拟环境与模型存放位置", func() {
									ui.TextInput(st.DataDir).Style(s.Width(220))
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
								SettingRow("镜像源", "下载加速源", func() {
									ui.Select(st.MirrorPreset, []string{"cn", "default"})
								})
								RowDivider()
								SettingRow("Immich ML 后端与版本", "加速后端及版本 Tag", func() {
									ui.Select(st.ImmichExtra, []string{"cuda", "directml", "cpu"})
									ui.TextInput(st.ImmichVersion).Placeholder("main / v2.x.x").Style(s.Width(130))
								})
								RowDivider()
								SettingRow("Vision 后端与标签模型", "ONNX 加速后端及 WD-Tagger 模型", func() {
									ui.Select(st.VisionExtra, []string{"cuda", "directml", "cpu"})
									ui.Select(st.VisionTagger, []string{
										"SmilingWolf/wd-swinv2-tagger-v3",
										"SmilingWolf/wd-eva02-large-tagger-v3",
									})
								})
								RowDivider()
								SettingRow("Whisper 后端与语音模型", "语音转字幕加速后端与默认模型", func() {
									ui.Select(st.WhisperExtra, []string{"cuda", "cpu"})
									ui.Select(st.WhisperModel, []string{
										"large-v3-turbo",
										"medium",
										"small",
										"tiny",
									})
								})
								RowDivider()
								SettingRow("System One 决策模型", "路由决策模式与 Ollama 小模型名", func() {
									ui.Select(st.DecisionMode, []string{"auto", "ollama", "builtin", "external"})
									ui.TextInput(st.DecisionModel).Placeholder("如 qwen3.5:0.8b").Style(s.Width(150))
								})
								RowDivider()
								SettingRow("决策模型仅用 CPU", "传入 num_gpu=0，不占用显存", func() {
									ui.Switch(st.DecisionCPU, "")
								})
								RowDivider()
								SettingRow("开机自启", "登录 Windows 后静默运行于托盘", func() {
									ui.Switch(st.AutoStart, "")
								})
							})
						})

						ui.Column().Style(ColGap8).Children(func() {
							ui.Row().Style(RowGap8).Children(func() {
								ui.Text("局域网网关").Style(H2, Grow1)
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
									BtnSubtle,
									func() {
										st.MaskSecrets.Set(!st.MaskSecrets.Peek())
									},
								)
							})
							ui.Column().Style(CardTight).Children(func() {
								SettingRow("监听地址与 GPU 并发", "修改端口后需重启", func() {
									ui.TextInput(st.ListenAddr).Style(s.Width(140))
									ui.Text("并发").Style(Muted)
									ui.TextInput(st.GPUConc).Style(s.Width(52))
								})
								RowDivider()
								SettingRow("IP 白名单 (CIDR)", "逗号分隔，仅放行列表内网段", func() {
									ui.TextInput(st.AllowedCIDRs).Style(s.Width(280))
								})
								RowDivider()
								SettingRow("Bearer Token", "OpenAI / System One 接口鉴权", func() {
									ui.TextInput(st.BearerToken).Password(st.MaskSecrets).Style(s.Width(220))
									IconBtn(IconCopy, "", s.Of(BtnGhost, s.Gap(0), s.Padding(7, 9)), func() {
										mygo.Clipboard.WriteText(st.BearerToken.Peek())
										st.Notice.Set("已复制 Bearer Token。")
									})
									IconBtn(IconRefresh, "重置", BtnGhost, func() {
										st.BearerToken.Set(config.GenerateToken("ain_live_", 18))
									})
								})
								RowDivider()
								SettingRow("Immich 路径密钥", "嵌入 Remote ML URL", func() {
									ui.TextInput(st.ImmichKey).Password(st.MaskSecrets).Style(s.Width(220))
									IconBtn(IconCopy, "", s.Of(BtnGhost, s.Gap(0), s.Padding(7, 9)), func() {
										mygo.Clipboard.WriteText(st.ImmichKey.Peek())
										st.Notice.Set("已复制路径密钥。")
									})
									IconBtn(IconRefresh, "重置", BtnGhost, func() {
										st.ImmichKey.Set(config.GenerateToken("imk_", 16))
									})
								})
								RowDivider()
								SettingRow("防火墙与向导", "放行入站 TCP 端口或重跑初始化", func() {
									IconBtn(IconShield, "放行防火墙", BtnGhost, func() {
										go func() {
											err := core.EnsureFirewallRule(context.Background(), mgr.Config().ListenPort())
											post(func() {
												if err != nil {
													st.Notice.Set("防火墙配置失败：" + err.Error())
												} else {
													st.Notice.Set("已添加防火墙入站规则。")
												}
											})
										}()
									})
									IconBtn(IconWand, "打开向导", BtnSubtle, openWizard)
								})
							})
						})
					})
				},

				// Sub-tab 1: Process Avoidance & Idle Webhook
				func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
						ui.Column().Style(CardTight).Children(func() {
							SettingRow("空闲恢复延迟", "避让进程全部退出后等待秒数", func() {
								ui.TextInput(st.ResumeIdle).Style(s.Width(90))
								ui.Text("秒").Style(Muted)
							})
							RowDivider()
							SettingRow("空闲 Webhook", "可选，GPU 空闲时 POST 回调", func() {
								ui.TextInput(st.WebhookURL).Placeholder("http://nas-ip:port/webhook").Style(s.Width(260))
							})
						})

						ui.Column().Style(Card).Children(func() {
							ui.Row().Style(RowGap12).Children(func() {
								ui.Column().Style(ColGap4, Grow1).Children(func() {
									ui.Text("避让进程名单").Style(H2)
									ui.Text("检测到以下进程运行时自动切入勿扰并释放显存").Style(Muted)
								})
								IconBtn(IconRefresh, "扫描进程", BtnGhost, func() {
									go func() {
										procs, err := core.ListRunningProcesses()
										post(func() {
											if err != nil {
												st.Notice.Set("读取进程列表失败：" + err.Error())
												return
											}
											st.RunningProcs.Set(procs)
										})
									}()
								})
							})

							ui.Show(func() bool { return len(st.AvoidList.Get()) == 0 }, func() {
								ui.Text("暂无避让进程，点击右上角“扫描进程”添加。").Style(Faint)
							})

							ui.Row().Style(RowGap8, s.Wrap(true)).Children(func() {
								ui.For(st.AvoidList, func(p string) string { return p }, func(proc string) {
									name := proc
									IconBtn(IconX, name, BtnChip, func() {
										cur := st.AvoidList.Peek()
										next := make([]string, 0, len(cur))
										for _, item := range cur {
											if !strings.EqualFold(item, name) {
												next = append(next, item)
											}
										}
										st.AvoidList.Set(next)
										saveSettings(mgr, st)
									})
								})
							})

							ui.Show(func() bool { return len(st.RunningProcs.Get()) > 0 }, func() {
								RowDivider()
								ui.SearchField(st.ProcFilter).Placeholder("筛选运行中的 .exe 进程（例如 steam / blender / game）").Style(s.Width(s.Fill))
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
													return
												}
											}
											st.AvoidList.Set(append(append([]string(nil), cur...), name))
											saveSettings(mgr, st)
										})
									})
								})
							})
						})
					})
				},

				// Sub-tab 2: Client Installation, Portable Mode & Uninstaller
				func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
						ui.Column().Style(CardTight).Children(func() {
							SettingRow("版本", "", func() {
								ui.Text(version.Display()).Style(MonoMuted)
							})
							RowDivider()
							SettingRow("运行模式", "", func() {
								ui.Dynamic(func() {
									if st.InstallStatus.Get().Mode == "installed" {
										Pill("系统安装版", PillGreen, true)
									} else {
										Pill("便携版", PillBlue, true)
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

						ui.Column().Style(CardTight).Children(func() {
							SettingRow("安装到系统", "安装至 %LOCALAPPDATA%\\Programs\\TideNode 并注册开始菜单与卸载项", func() {
								IconBtn(IconPackage, "安装到系统", BtnPrimary, func() {
									go func() {
										dst, err := core.InstallToSystem(context.Background(), mgr.ConfigPath(), true)
										post(func() {
											if err != nil {
												st.Notice.Set("安装失败：" + err.Error())
											} else {
												st.InstallStatus.Set(mgr.InstallStatus())
												st.Notice.Set("已安装至 " + dst)
											}
										})
									}()
								})
							})
							RowDivider()
							SettingRow("导出便携版", "导出 exe 与配置到指定目录", func() {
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
											post(func() { st.Notice.Set("导出失败：" + err.Error()) })
										} else {
											post(func() { st.Notice.Set("已导出至：" + paths[0]) })
										}
									}()
								})
							})
							RowDivider()
							SettingRow("卸载", "移除程序与快捷方式，可选保留模型数据", func() {
								IconBtn(IconTrash, "卸载...", BtnDanger, func() {
									go func() {
										dataDir := mgr.Config().Node.DataDir
										res, err := mygo.Dialog.Message(mygo.MessageOptions{
											Type:    mygo.MessageQuestion,
											Message: "确认卸载 Tide Node？",
											Detail:  fmt.Sprintf("你可以仅卸载客户端（保留 %s 中的模型和引擎），或彻底删除全部文件。", dataDir),
											Buttons: []string{"仅卸载程序（保留模型）", "彻底卸载并删除全部模型", "取消"},
										})
										if err != nil || res.Button == 2 {
											return
										}
										deleteData := res.Button == 1
										_ = mygo.App.SetOpenAtLogin(false)
										mgr.Shutdown(context.Background())
										_ = core.UninstallFromSystem(deleteData, dataDir)
										mygo.App.Quit()
									}()
								})
							})
						})
					})
				},
			)
		})
	})
}

func saveSettings(mgr *core.Manager, st *SettingsState) {
	cidrsRaw := strings.Split(st.AllowedCIDRs.Peek(), ",")
	cidrs := make([]string, 0, len(cidrsRaw))
	for _, c := range cidrsRaw {
		c = strings.TrimSpace(c)
		if c != "" {
			cidrs = append(cidrs, c)
		}
	}
	gpuConc, err := strconv.Atoi(strings.TrimSpace(st.GPUConc.Peek()))
	if err != nil || gpuConc <= 0 {
		gpuConc = 1
	}
	resumeSec, err := strconv.Atoi(strings.TrimSpace(st.ResumeIdle.Peek()))
	if err != nil || resumeSec <= 0 {
		resumeSec = 180
	}
	autoStart := st.AutoStart.Peek()

	prevListen := mgr.Config().Gateway.ListenAddr
	nextListen := strings.TrimSpace(st.ListenAddr.Peek())

	if err := mgr.UpdateConfig(func(c *config.Config) {
		c.Node.DataDir = strings.TrimSpace(st.DataDir.Peek())
		c.Node.AutoStart = autoStart
		c.Node.MirrorPreset = st.MirrorPreset.Peek()
		c.Providers.ImmichML.Extra = st.ImmichExtra.Peek()
		c.Providers.ImmichML.Version = strings.TrimSpace(st.ImmichVersion.Peek())
		c.Providers.Vision.Extra = st.VisionExtra.Peek()
		c.Providers.Vision.TaggerModel = strings.TrimSpace(st.VisionTagger.Peek())
		c.Providers.Whisper.Extra = st.WhisperExtra.Peek()
		c.Providers.Whisper.Model = strings.TrimSpace(st.WhisperModel.Peek())
		c.Providers.Decision.Mode = st.DecisionMode.Peek()
		c.Providers.Decision.Model = strings.TrimSpace(st.DecisionModel.Peek())
		c.Providers.Decision.ForceCPU = st.DecisionCPU.Peek()
		c.Gateway.ListenAddr = nextListen
		c.Gateway.AllowedCIDRs = cidrs
		c.Gateway.BearerToken = strings.TrimSpace(st.BearerToken.Peek())
		c.Gateway.ImmichPathKey = strings.TrimSpace(st.ImmichKey.Peek())
		c.Gateway.GPUMaxConcurrency = gpuConc
		c.Schedule.AvoidProcesses = append([]string(nil), st.AvoidList.Peek()...)
		c.Schedule.ResumeIdleSeconds = resumeSec
		c.Schedule.IdleWebhookURL = strings.TrimSpace(st.WebhookURL.Peek())
	}); err != nil {
		st.Notice.Set("保存配置失败：" + err.Error())
		return
	}
	_ = mygo.App.SetOpenAtLogin(autoStart)
	if !strings.EqualFold(prevListen, nextListen) {
		st.NeedRestart.Set(true)
		st.Notice.Set("配置已保存，请点击上方“立即重启生效”应用新监听地址。")
	} else {
		st.Notice.Set("配置已保存并热生效。")
	}
}
