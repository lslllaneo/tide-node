package ui

import (
	"context"
	"fmt"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"tide-node/internal/config"
	"tide-node/internal/core"
	"tide-node/internal/ui/views"
)

func (a *AppController) buildWizardView(win *mygo.Window, onComplete func()) func() {
	return func() {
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
		enableDecision := ui.NewSignal(cfg.Providers.Decision.Enabled)

		envSig := ui.NewSignalFunc(a.mgr.RunEnvCheck(context.Background()), func(x, y core.EnvCheckSummary) bool { return false })
		notice := ui.NewSignal("")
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

		ui.Column().Style(views.Canvas, s.Padding(24, 30), s.Gap(16)).Children(func() {
			views.PageHeader(
				"初始化设置",
				"",
				func() {
					views.SegmentedBar(step, "1. 环境", "2. 引擎", "3. 地址")
				},
			)

			views.DismissibleToast(notice)

			ui.Show(func() bool { return progressMsg.Get() != "" }, func() {
				ui.Column().Style(views.Card).Children(func() {
					ui.Row().Style(views.RowGap8).Children(func() {
						ui.Icon(views.IconDownload).Style(s.Width(15), s.Height(15), s.TextColor(views.ColInk))
						ui.Text(progressMsg).Style(views.Body, views.Grow1, s.SingleLine(true))
						ui.Text(func() string { return fmt.Sprintf("%.0f%%", progressPct.Get()) }).Style(views.MonoMuted)
						views.IconBtn(views.IconX, "取消", views.BtnDanger, func() {
							a.mgr.CancelOperation("")
							notice.Set("正在取消当前下载/安装任务...")
						})
					})
					ui.ProgressBar(func() float64 { return progressPct.Get() / 100.0 }).Style(s.Width(s.Fill), s.Height(5), s.TextColor(views.ColInk), s.Background(views.ColHairline))
				})
			})

			ui.TabPanels(step,
				// Step 1
				func() {
					ui.ScrollView().Style(views.FillAll).Children(func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
							ui.Column().Style(views.CardTight).Children(func() {
								views.SettingRow("数据目录", "引擎、虚拟环境与模型存放位置（建议避开 C 盘）", func() {
									ui.TextInput(dataDir).Style(s.Width(240))
									ui.Button("浏览").Style(views.BtnGhost).OnClick(func() {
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
								views.SettingRow("显卡", "", func() {
									ui.Text(func() string {
										g := envSig.Get().GPU
										if g.Available {
											return fmt.Sprintf("%s · %d MB", g.Name, g.VRAMTotalMB)
										}
										return "CPU 模式"
									}).Style(views.MonoSmall)
								})
								views.RowDivider()
								views.SettingRow("磁盘与局域网 IP", "", func() {
									ui.Text(func() string {
										e := envSig.Get()
										return fmt.Sprintf("%.1f GB 可用 · %s", e.DiskFreeGB, e.LANIP)
									}).Style(views.MonoSmall)
								})
								views.RowDivider()
								views.SettingRow("Windows 防火墙", "允许局域网设备访问端口", func() {
									ui.Text(func() string { return envSig.Get().Firewall.Detail }).Style(views.Muted)
									ui.Button("放行").Style(views.BtnGhost).OnClick(func() {
										go func() {
											err := core.EnsureFirewallRule(context.Background(), a.mgr.Config().ListenPort())
											post(func() {
												if err != nil {
													notice.Set("防火墙配置失败：" + err.Error())
												} else {
													notice.Set("已添加防火墙规则。")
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

				// Step 2
				func() {
					ui.ScrollView().Style(views.FillAll).Children(func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
							ui.Column().Style(views.Card).Children(func() {
								ui.Row().Style(views.RowGap8).Children(func() {
									ui.Text("选择启用的算力引擎").Style(views.H2, views.Grow1)
									ui.Text("镜像源").Style(views.Muted)
									ui.Select(mirror, []string{"cn", "default"})
								})
								ui.Checkbox(enableOllama, "Ollama — OpenAI 兼容大模型接口 (GPU)")
								ui.Checkbox(enableImmich, "Immich ML — 相册人脸与图像检索 (GPU)")
								ui.Checkbox(enableDecision, "System One — 结构化路由决策 (CPU)")
								ui.Row().Style(views.RowGap8).Children(func() {
									ui.Button("保存并安装").Style(views.BtnPrimary).Disabled(busy).OnClick(func() {
										busy.Set(true)
										notice.Set("正在应用引擎配置并检查安装...")
										enO, enI, enD := enableOllama.Peek(), enableImmich.Peek(), enableDecision.Peek()
										mir, dir := mirror.Peek(), dataDir.Peek()
										go func() {
											_ = a.mgr.UpdateConfig(func(c *config.Config) {
												c.Node.DataDir = dir
												c.Node.MirrorPreset = mir
												c.Providers.Ollama.Enabled = enO
												c.Providers.ImmichML.Enabled = enI
												c.Providers.Decision.Enabled = enD
											})
											for _, id := range []string{"ollama", "immich_ml", "decision"} {
												if a.mgr.IsProviderEnabled(id) {
													_ = a.mgr.InstallProvider(context.Background(), id)
													_ = a.mgr.StartProvider(context.Background(), id)
												}
											}
											post(func() {
												busy.Set(false)
												progressMsg.Set("")
												notice.Set("已选引擎部署完成，可在下方拉取模型或直接进入下一步。")
											})
										}()
									})
								})
							})

							ui.Column().Style(views.CardTight).Children(func() {
								cat := a.mgr.Catalog()
								if cat != nil {
									for i, rm := range cat.Ollama.RecommendedModels12GB {
										modelID, label := rm.ID, rm.Label
										if i > 0 {
											views.RowDivider()
										}
										views.SettingRow(modelID, label, func() {
											ui.Button("拉取").Style(views.BtnGhost).Disabled(busy).OnClick(func() {
												busy.Set(true)
												progressMsg.Set("正在拉取 " + modelID + "...")
												go func() {
													err := a.mgr.PullModel(context.Background(), "ollama", modelID)
													post(func() {
														busy.Set(false)
														progressMsg.Set("")
														if err != nil {
															notice.Set("拉取失败（请确认 Ollama 已启动）：" + err.Error())
														} else {
															notice.Set("模型 " + modelID + " 拉取完成！")
														}
													})
												}()
											})
										})
									}
								}
							})
						})
					})
				},

				// Step 3
				func() {
					ui.ScrollView().Style(views.FillAll).Children(func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
							ui.Row().Style(views.RowGap8).Children(func() {
								ui.Text("服务地址").Style(views.H2, views.Grow1)
								ui.Button("自检").Style(views.BtnGhost).OnClick(func() {
									go func() {
										code, dur, err := a.mgr.ProbeSelf(context.Background())
										post(func() {
											if err != nil {
												notice.Set("自检失败：" + err.Error())
											} else {
												notice.Set(fmt.Sprintf("网关健康自检通过：GET /health → HTTP %d (%dms)", code, dur.Milliseconds()))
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
										ui.Button("复制地址").Style(views.BtnGhost).OnClick(func() {
											mygo.Clipboard.WriteText(c.URL)
											notice.Set("已复制：" + c.URL)
										})
									})
								}
							})
						})
					})
				},
			).Style(s.Width(s.Fill), s.Grow(1))

			views.RowDivider()
			ui.Row().Style(views.RowGap8).Children(func() {
				ui.Button("上一步").Style(views.BtnGhost).Disabled(func() bool { return step.Get() == 0 }).OnClick(func() {
					if cur := step.Peek(); cur > 0 {
						step.Set(cur - 1)
					}
				})
				ui.Spacer()
				ui.Show(func() bool { return step.Get() < 2 }, func() {
					ui.Button("下一步").Style(views.BtnPrimary).OnClick(func() {
						step.Set(step.Peek() + 1)
					})
				}, func() {
					ui.Button("完成").Style(views.BtnPrimary).OnClick(func() {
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
	}
}
