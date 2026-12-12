package ui

import (
	"context"
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"tide-node/internal/config"
	"tide-node/internal/core"
	"tide-node/internal/ui/views"
)

func (a *AppController) buildWizardView(win *mygo.Window, onComplete func()) func() {
	return func() {
		winCtx := ui.Current()
		titleBar := winCtx.TitleBar()

		post := func(fn func()) {
			if !win.IsDestroyed() {
				win.Update(fn)
			}
		}

		cfg := a.mgr.Config()
		step := ui.NewSignal(0)
		dataDir := ui.NewSignal(cfg.Node.DataDir)
		mirror := ui.NewSignal(cfg.Node.MirrorPreset)
		enableOllama := ui.NewSignal(cfg.Providers.Ollama.Enabled)
		enableImmich := ui.NewSignal(cfg.Providers.ImmichML.Enabled)
		enableVision := ui.NewSignal(cfg.Providers.Vision.Enabled)
		enableWhisper := ui.NewSignal(cfg.Providers.Whisper.Enabled)
		enableDecision := ui.NewSignal(cfg.Providers.Decision.Enabled)

		envSig := ui.NewSignalFunc(a.mgr.RunEnvCheck(context.Background()), func(x, y core.EnvCheckSummary) bool { return false })
		progressMsg := ui.NewSignal("")
		progressPct := ui.NewSignal(0.0)
		busy := ui.NewSignal(false)

		unsub := a.mgr.Bus().Subscribe(func(ev core.Event) {
			if ev.Type == core.EventProgress && ev.Progress != nil {
				msg := ev.Progress.Message
				pct := ev.Progress.Percent
				post(func() {
					progressMsg.Set(msg)
					progressPct.Set(pct)
				})
			}
		})
		ui.OnCleanup(unsub)

		refreshEnv := func() {
			go func() {
				res := a.mgr.RunEnvCheck(context.Background())
				post(func() { envSig.Set(res) })
			}()
		}

		ui.Themed(func() *ui.Theme {
			return views.BuildTheme(winCtx.Theme().Dark)
		}).Style(views.FillAll, s.Background(views.ColCanvas)).Children(func() {
			views.MountToastViewport()

			ui.Column().Style(views.FillAll, s.Background(views.ColCanvas)).Children(func() {
				// Custom seamless wizard topbar aligned with main window aesthetic
				ui.Row().DragWindow().Style(s.Dynamic(func() s.Attr {
					b := titleBar.Get()
					rightPad := b.Right
					if rightPad < 140 {
						rightPad = 140
					}
					return s.Of(
						s.Width(s.Fill),
						s.Height(50),
						s.Padding(0, rightPad+12, 0, 24),
						s.Align(s.Center),
						s.Gap(12),
						s.Background(views.ColTopbar),
						s.BorderWidth(0, 0, 1, 0),
						s.BorderColor(views.ColHairline),
					)
				})).Children(func() {
					views.BrandMark(26)
					ui.Text("Tide Node 初始化向导").Style(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(views.ColInk))
					ui.Spacer()
					views.SegmentedBar(step, "1. 环境检查", "2. 引擎与模型", "3. 接入验证")
				})

				// Main content stage
				ui.Column().Style(s.Width(s.Fill), views.Grow1, s.Padding(20, 28, 16, 28), s.Gap(14)).Children(func() {
					// Progress card if downloading/installing
					ui.Show(func() bool { return progressMsg.Get() != "" }, func() {
						ui.Column().Style(views.Card).Children(func() {
							ui.Row().Style(views.RowGap10).Children(func() {
								ui.Icon(views.IconDownload).Style(s.Width(15), s.Height(15), s.TextColor(views.ColInkSecondary))
								ui.Text(progressMsg).Style(views.BodyMed, views.Grow1, s.SingleLine(true))
								ui.Text(func() string { return fmt.Sprintf("%.0f%%", progressPct.Get()) }).Style(views.MonoSmall)
								views.IconBtn(views.IconX, "取消", views.BtnDanger, func() {
									a.mgr.CancelOperation("")
									views.ShowToast(views.ToastWarning, "正在取消当前下载/安装任务...")
								})
							})
							views.MetricBar(func() float64 { return progressPct.Get() / 100.0 }, 6)
						})
					})

					ui.TabPanels(step,
						// Step 1: Environment Diagnostics & Data Directory
						func() {
							ui.ScrollView().Style(views.FillAll).Children(func() {
								ui.Column().Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
									views.SectionHeader("确认运行环境与存储路径", "推荐将数据目录设置在剩余空间充足的非系统盘，方便后续存放模型权重", func() {
										views.IconBtn(views.IconRefresh, "重新检测", views.BtnGhost, func() {
											refreshEnv()
											views.ShowToast(views.ToastInfo, "已刷新本机环境信息")
										})
									})

									ui.Column().Style(views.CardTight).Children(func() {
										views.SettingRow("数据目录", "引擎、Python 虚拟环境与模型存放位置", func() {
											ui.TextInput(dataDir).Style(s.Width(250))
											views.IconBtn(views.IconFolder, "浏览", views.BtnGhost, func() {
												go func() {
													paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
														Title:     "选择数据目录",
														Directory: true,
													})
													if err == nil && len(paths) > 0 {
														post(func() {
															dataDir.Set(paths[0])
															_ = a.mgr.UpdateConfig(func(c *config.Config) { c.Node.DataDir = paths[0] })
															refreshEnv()
														})
													}
												}()
											})
										})
										views.RowDivider()
										views.SettingRow("显卡检测", "用于评估 GPU 显存容量及推荐模型规格", func() {
											ui.Dynamic(func() {
												g := envSig.Get().GPU
												if g.Available {
													views.Pill(fmt.Sprintf("%s · %.1f GB", g.Name, float64(g.VRAMTotalMB)/1024.0), views.PillGreen, true)
												} else {
													views.Pill("未检测到独显（纯 CPU 模式）", views.PillAmber, true)
												}
											})
										})
										views.RowDivider()
										views.SettingRow("磁盘与局域网 IP", "当前数据盘剩余空间与本机局域网地址", func() {
											ui.Text(func() string {
												e := envSig.Get()
												return fmt.Sprintf("%.1f GB 可用 · %s", e.DiskFreeGB, e.LANIP)
											}).Style(views.MonoSmall)
										})
										views.RowDivider()
										views.SettingRow("Windows 防火墙", "放行局域网入站端口以允许 NAS 和手机访问", func() {
											ui.Text(func() string { return envSig.Get().Firewall.Detail }).Style(views.Muted)
											views.IconBtn(views.IconShield, "一键放行", views.BtnSoftAccent, func() {
												go func() {
													err := core.EnsureFirewallRule(context.Background(), a.mgr.Config().ListenPort())
													post(func() {
														if err != nil {
															views.ShowToast(views.ToastError, "防火墙配置失败", err.Error())
														} else {
															views.ShowToast(views.ToastSuccess, "防火墙入站规则已添加")
														}
														refreshEnv()
													})
												}()
											})
										})
									})
								})
							})
						},

						// Step 2: Engine Selection & Recommended Models
						func() {
							ui.ScrollView().Style(views.FillAll).Children(func() {
								ui.Column().Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
									ui.Column().Style(views.Card, s.Gap(12)).Children(func() {
										ui.Row().Style(views.RowGap8).Children(func() {
											ui.Column().Style(views.ColGap2, views.Grow1).Children(func() {
												ui.Text("选择要启用的算力引擎").Style(views.H2)
												ui.Text("后续随时可在主界面的“引擎”页单独启停").Style(views.Faint)
											})
											ui.Text("镜像源").Style(views.Muted)
											ui.SelectNamed(mirror, []string{"cn", "default"}, func(v string) string {
												if v == "cn" {
													return "国内镜像 (CN)"
												}
												return "官方直连"
											})
										})

										views.StyledCheckboxCard(enableOllama, views.IconSparkles, views.ColIconBg, views.ColIconFg, "Ollama 本地大模型", "OpenAI 兼容对话与补全接口，支持多模态与工具调用", "GPU")
										views.StyledCheckboxCard(enableImmich, views.IconImage, views.ColIconBg, views.ColIconFg, "Immich ML 相册视觉", "原生 Windows 加速的人脸识别与 CLIP 语义搜图", "GPU")
										views.StyledCheckboxCard(enableDecision, views.IconCpu, views.ColIconBg, views.ColIconFg, "System One 决策路由", "超低延迟的结构化意图路由与轻量分类", "CPU")
										views.StyledCheckboxCard(enableVision, views.IconEye, views.ColIconBg, views.ColIconFg, "Vision 图像标签（可选）", "WD-Tagger / 角色识别等本地 ONNX 视觉能力", "GPU")
										views.StyledCheckboxCard(enableWhisper, views.IconMic, views.ColIconBg, views.ColIconFg, "Whisper 语音转字幕（可选）", "本地音频转写与多语言字幕生成", "GPU")

										ui.Row().Style(views.RowGap8, s.Padding(4, 0, 0, 0)).Children(func() {
											views.IconBtn(views.IconDownload, "保存并部署已选引擎", views.BtnPrimary, func() {
												busy.Set(true)
												views.ShowToast(views.ToastInfo, "正在应用配置并检查引擎部署...")
												enO, enI, enV, enW, enD := enableOllama.Peek(), enableImmich.Peek(), enableVision.Peek(), enableWhisper.Peek(), enableDecision.Peek()
												mir, dir := mirror.Peek(), dataDir.Peek()
												go func() {
													_ = a.mgr.UpdateConfig(func(c *config.Config) {
														c.Node.DataDir = dir
														c.Node.MirrorPreset = mir
														c.Providers.Ollama.Enabled = enO
														c.Providers.ImmichML.Enabled = enI
														c.Providers.Vision.Enabled = enV
														c.Providers.Whisper.Enabled = enW
														c.Providers.Decision.Enabled = enD
													})
													var failed []string
													for _, id := range []string{"ollama", "immich_ml", "vision", "whisper", "decision"} {
														if a.mgr.IsProviderEnabled(id) {
															if err := a.mgr.InstallProvider(context.Background(), id); err != nil {
																failed = append(failed, id+" 安装失败")
																continue
															}
															if err := a.mgr.StartProvider(context.Background(), id); err != nil {
																failed = append(failed, id+" 启动未就绪")
															}
														}
													}
													post(func() {
														busy.Set(false)
														progressMsg.Set("")
														if len(failed) > 0 {
															views.ShowToast(views.ToastWarning, "部分引擎部署未完成", strings.Join(failed, "；")+"（稍后可在引擎页查看日志或重试）")
														} else {
															views.ShowToast(views.ToastSuccess, "已选引擎部署完成", "可在下方拉取推荐模型或直接进入下一步")
														}
													})
												}()
											}).Disabled(busy)
										})
									})

									ui.Column().Style(views.ColGap8).Children(func() {
										views.SectionHeader("推荐模型快速拉取（可选）", "也可跳过，稍后在“模型”页随时搜索下载", nil)
										ui.Column().Style(views.CardTight).Children(func() {
											cat := a.mgr.Catalog()
											if cat != nil {
												for i, rm := range cat.Ollama.RecommendedModels12GB {
													modelID, label := rm.ID, rm.Label
													if i > 0 {
														views.RowDivider()
													}
													views.SettingRow(modelID, label, func() {
														views.IconBtn(views.IconDownload, "拉取", views.BtnSoftAccent, func() {
															busy.Set(true)
															progressMsg.Set("正在拉取 " + modelID + "...")
															go func() {
																err := a.mgr.PullModel(context.Background(), "ollama", modelID)
																post(func() {
																	busy.Set(false)
																	progressMsg.Set("")
																	if err != nil {
																		fe := core.TranslateError(err)
																		views.ShowToast(views.ToastError, fe.Title, fe.Detail)
																	} else {
																		views.ShowToast(views.ToastSuccess, "模型拉取完成", modelID)
																	}
																})
															}()
														}).Disabled(busy)
													})
												}
											}
										})
									})
								})
							})
						},

						// Step 3: Endpoints & Self-check
						func() {
							ui.ScrollView().Style(views.FillAll).Children(func() {
								ui.Column().Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
									views.SectionHeader("局域网服务地址", "将以下地址填入你的客户端或 NAS 服务即可接入", func() {
										views.IconBtn(views.IconActivity, "网关自检", views.BtnSoftAccent, func() {
											go func() {
												code, dur, err := a.mgr.ProbeSelf(context.Background())
												post(func() {
													if err != nil {
														views.ShowToast(views.ToastError, "自检失败", err.Error())
													} else {
														views.ShowToast(views.ToastSuccess, "网关健康自检通过", fmt.Sprintf("GET /health → HTTP %d (%dms)", code, dur.Milliseconds()))
													}
												})
											}()
										})
									})

									ui.Column().Style(views.CardTight).Children(func() {
										eps := a.mgr.Endpoints()
										for i, card := range eps {
											c := card
											if i > 0 {
												views.RowDivider()
											}
											views.SettingRow(c.Title, c.URL, func() {
												views.CopyBtn(views.IconCopy, "复制地址", "复制到剪贴板", views.BtnGhost, func() string {
													return c.URL
												}, "已复制 "+c.Title+" 地址")
											})
										}
									})
								})
							})
						},
					).Style(s.Width(s.Fill), views.Grow1)
				})

				// Docked Bottom Navigation Footer
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(12, 28),
					s.Gap(10),
					s.Align(s.Center),
					s.Background(views.ColCard),
					s.BorderWidth(1, 0, 0, 0),
					s.BorderColor(views.ColHairline),
				).Children(func() {
					views.IconBtn(nil, "上一步", views.BtnGhost, func() {
						if cur := step.Peek(); cur > 0 {
							step.Set(cur - 1)
						}
					}).Disabled(func() bool { return step.Get() == 0 })

					views.IconBtn(nil, "跳过引导", views.BtnSubtle, func() {
						_ = a.mgr.UpdateConfig(func(c *config.Config) {
							c.Node.WizardCompleted = true
						})
						win.Close()
						if onComplete != nil {
							onComplete()
						}
					})

					ui.Spacer()

					ui.Text(func() string {
						return fmt.Sprintf("步骤 %d / 3", step.Get()+1)
					}).Style(views.Faint, views.Tabular)

					ui.Show(func() bool { return step.Get() < 2 }, func() {
						views.IconBtn(views.IconArrowRight, "下一步", views.BtnPrimary, func() {
							step.Set(step.Peek() + 1)
						})
					}, func() {
						views.IconBtn(views.IconCheck, "完成并进入主界面", views.BtnPrimary, func() {
							_ = a.mgr.UpdateConfig(func(c *config.Config) {
								c.Node.WizardCompleted = true
							})
							win.Close()
							if onComplete != nil {
								onComplete()
							}
						})
					})
				})
			})
		})
	}
}
