package views

import (
	"context"
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"tide-node/internal/core"
)

// OverviewState holds reactive signals for the Bento Overview dashboard.
type OverviewState struct {
	NodeState     *ui.Signal[core.NodeState]
	StateReason   *ui.Signal[string]
	GPU           *ui.Signal[core.GPUSnapshot]
	Endpoints     *ui.Signal[[]core.EndpointCard]
	ActiveModels  *ui.Signal[[]core.ActiveModelEntry]
	Metrics       *ui.Signal[core.GatewayMetrics]
	ProbeResults  *ui.Signal[[]core.ProbeResult]
	Probing       *ui.Signal[bool]
	RevealSecrets *ui.Signal[bool]
	OnlineCount   *ui.Signal[int]
	TotalCount    *ui.Signal[int]
	Busy          *ui.Signal[bool]
}

func NewOverviewState(mgr *core.Manager) *OverviewState {
	st, reason := mgr.StateWithReason()
	return &OverviewState{
		NodeState:     ui.NewSignal(st),
		StateReason:   ui.NewSignal(reason),
		GPU:           ui.NewSignal(mgr.SampleGPU()),
		Endpoints:     ui.NewSignalFunc(mgr.Endpoints(), func(a, b []core.EndpointCard) bool { return false }),
		ActiveModels:  ui.NewSignalFunc([]core.ActiveModelEntry(nil), func(a, b []core.ActiveModelEntry) bool { return false }),
		Metrics:       ui.NewSignal(mgr.Metrics()),
		ProbeResults:  ui.NewSignalFunc([]core.ProbeResult(nil), func(a, b []core.ProbeResult) bool { return false }),
		Probing:       ui.NewSignal(false),
		RevealSecrets: ui.NewSignal(false),
		OnlineCount:   ui.NewSignal(0),
		TotalCount:    ui.NewSignal(len(mgr.Registry().All())),
		Busy:          ui.NewSignal(false),
	}
}

func RefreshOverviewStats(mgr *core.Manager, st *OverviewState, post func(func())) {
	go func() {
		snap := mgr.OverviewSnapshot(context.Background())
		post(func() {
			st.OnlineCount.Set(snap.OnlineCount)
			st.TotalCount.Set(snap.TotalCount)
			st.Endpoints.Set(snap.Endpoints)
			st.ActiveModels.Set(snap.ActiveModels)
			st.Metrics.Set(snap.Metrics)
		})
	}()
}

func maskEndpointURL(id, rawURL string, reveal bool) string {
	if reveal || id != "immich" {
		return rawURL
	}
	if idx := strings.Index(rawURL, "/immich/"); idx >= 0 {
		prefix := rawURL[:idx+len("/immich/")]
		key := rawURL[idx+len("/immich/"):]
		if len(key) > 6 {
			return prefix + key[:4] + "••••••" + key[len(key)-2:]
		}
		return prefix + "••••••"
	}
	return rawURL
}

func RenderOverview(mgr *core.Manager, st *OverviewState, post func(func()), nav *NavActions) {
	RefreshOverviewStats(mgr, st, post)

	lanEndpoint := fmt.Sprintf("http://%s:%s", core.PrimaryLANIP(), mgr.Config().ListenPort())

	ui.ScrollView().Style(Canvas).Children(func() {
		ui.Column().Style(PagePad).Children(func() {
			// 1. Clean Flat Elevated Hero Node Status Card (zero gradient)
			ui.Row().Style(Card, s.Padding(18, 22), s.Gap(16), s.Align(s.Center)).Children(func() {
				ui.Dynamic(func() {
					switch st.NodeState.Get() {
					case core.StateReady:
						IconSquare(IconZap, ColIconBg, ColInk, 42)
					case core.StateDND:
						IconSquare(IconMoon, ColIconBg, ColInk, 42)
					default:
						IconSquare(IconActivity, ColIconBg, ColInkMuted, 42)
					}
				})

				ui.Column().Style(ColGap4, Grow1).Children(func() {
					ui.Row().Style(RowGap10).Children(func() {
						ui.Text(func() string {
							switch st.NodeState.Get() {
							case core.StateReady:
								return "算力节点运行中"
							case core.StateDND:
								return "勿扰模式已开启"
							case core.StateShuttingDown:
								return "正在优雅下线"
							default:
								return "节点初始化中"
							}
						}).Style(s.FontSize(17), s.FontWeight(s.Bold), s.TextColor(ColInk))

						ui.Dynamic(func() {
							switch st.NodeState.Get() {
							case core.StateReady:
								Pill("网关就绪", PillGreen, true)
							case core.StateDND:
								Pill("网关 503", PillAmber, true)
							default:
								Pill("启动中", PillNeutral, true)
							}
						})
					})

					ui.Row().Style(RowGap8).Children(func() {
						ui.Text(func() string {
							if st.NodeState.Get() == core.StateDND {
								return "已释放 GPU 显存，暂停响应局域网业务请求"
							}
							if r := st.StateReason.Get(); r != "" {
								return r
							}
							return "局域网统一网关监听于 " + lanEndpoint
						}).Style(Muted)
					})
				})

				ui.Row().Style(RowGap8).Children(func() {
					IconBtnDynamic(
						func() *ui.SVG { return IconActivity },
						func() string {
							if st.Probing.Get() {
								return "检测中..."
							}
							return "全链路自检"
						},
						BtnGhost,
						func() {
							st.Probing.Set(true)
							go func() {
								results := mgr.ProbeAll(context.Background())
								post(func() {
									st.Probing.Set(false)
									st.ProbeResults.Set(results)
									okCount := 0
									for _, r := range results {
										if r.OK {
											okCount++
										}
									}
									if okCount == len(results) {
										nav.Toast(ToastSuccess, "全链路自检通过", fmt.Sprintf("%d/%d 路由响应正常", okCount, len(results)))
									} else {
										nav.Toast(ToastWarning, "部分路由未就绪", fmt.Sprintf("%d/%d 路由正常，可查看详情", okCount, len(results)))
									}
								})
							}()
						},
					).Disabled(st.Probing).Tooltip("探测网关与各后端引擎的连通性")

					IconBtn(IconRefresh, "清显存", BtnGhost, func() {
						if st.Busy.Peek() {
							return
						}
						st.Busy.Set(true)
						go func() {
							err := mgr.UnloadAllVRAM(context.Background())
							post(func() {
								st.Busy.Set(false)
								if err != nil {
									nav.Toast(ToastError, "清理显存失败", err.Error())
								} else {
									nav.Toast(ToastSuccess, "已释放 GPU 显存", "当前加载的模型已从显存卸载")
								}
							})
						}()
					}).Disabled(st.Busy).Tooltip("主动卸载已加载到显存中的模型")

					IconBtnDynamic(
						func() *ui.SVG {
							if st.NodeState.Get() == core.StateDND {
								return IconZap
							}
							return IconMoon
						},
						func() string {
							if st.NodeState.Get() == core.StateDND {
								return "恢复服务"
							}
							return "勿扰模式"
						},
						BtnPrimary,
						func() {
							if st.Busy.Peek() {
								return
							}
							toDND := st.NodeState.Peek() != core.StateDND
							st.Busy.Set(true)
							go func() {
								err := mgr.SetDND(context.Background(), toDND, "")
								post(func() {
									st.Busy.Set(false)
									if err != nil {
										nav.Toast(ToastError, "切换状态失败", err.Error())
									} else if toDND {
										nav.Toast(ToastWarning, "已切换至勿扰模式", "显存已释放，适合游戏或高负载渲染")
									} else {
										nav.Toast(ToastSuccess, "已恢复算力服务")
									}
									RefreshOverviewStats(mgr, st, post)
								})
							}()
						},
					).Disabled(st.Busy)
				})
			})

			// 4-route Probe Strip (shown after clicking 全链路自检)
			ui.Show(func() bool { return len(st.ProbeResults.Get()) > 0 }, func() {
				ui.Row().Style(Card, s.Padding(12, 16), RowGap10, s.Wrap(true)).Children(func() {
					ui.Text("自检结果").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(ColInkSecondary))
					ui.For(st.ProbeResults, func(r core.ProbeResult) string {
						return fmt.Sprintf("%s|%v|%s", r.ID, r.OK, r.Detail)
					}, func(r core.ProbeResult) {
						bg, bd, icCol := ColAmberBg, ColAmberBorder, ColAmber
						ic := IconAlertCircle
						if r.OK {
							bg, bd, icCol = ColGreenBg, ColGreenBorder, ColGreen
							ic = IconCheckCircle
						}
						ui.Row().Style(RowGap6, s.Padding(5, 10), s.Radius(8), s.Background(bg), s.BorderWidth(1), s.BorderColor(bd)).Children(func() {
							ui.Icon(ic).Style(s.Width(13), s.Height(13), s.TextColor(icCol))
							ui.Text(r.Name).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(ColInk))
							ui.Text(r.Detail).Style(MonoMuted)
						})
					})
					ui.Spacer()
					IconBtn(IconX, "", s.Of(BtnSubtle, s.Gap(0), s.Padding(5, 6)), func() {
						st.ProbeResults.Set(nil)
					}).Tooltip("关闭自检结果")
				})
			})

			// 2. Three-Column Equal-Height Bento Telemetry Grid (clean monochrome icons)
			ui.Row().Style(s.Width(s.Fill), s.Gap(14), s.Align(s.Stretch)).Children(func() {
				// KPI 1: VRAM
				ui.Column().Style(Card, s.Padding(16, 18), s.Gap(10), Grow1, s.Width(0)).Children(func() {
					ui.Row().Style(RowGap8).Children(func() {
						IconSquare(IconMemory, ColIconBg, ColIconFg, 28)
						ui.Text("显存占用").Style(BodyMed, Grow1)
						ui.Text(func() string {
							g := st.GPU.Get()
							if !g.Available || g.VRAMTotalMB == 0 {
								return "CPU"
							}
							return fmt.Sprintf("%.0f%%", float64(g.VRAMUsedMB)*100/float64(g.VRAMTotalMB))
						}).Style(s.FontSize(11), s.FontWeight(s.Medium), Tabular, s.Padding(2, 8), s.Radius(999), s.Background(ColSubtle), s.TextColor(ColInkMuted))
					})
					ui.Text(func() string {
						g := st.GPU.Get()
						if !g.Available {
							return "CPU 模式"
						}
						return fmt.Sprintf("%.1f / %.1f GB", float64(g.VRAMUsedMB)/1024.0, float64(g.VRAMTotalMB)/1024.0)
					}).Style(KPINum)
					MetricBar(func() float64 {
						g := st.GPU.Get()
						if !g.Available || g.VRAMTotalMB == 0 {
							return 0
						}
						return float64(g.VRAMUsedMB) / float64(g.VRAMTotalMB)
					}, 6)
					ui.Text(func() string {
						g := st.GPU.Get()
						if !g.Available {
							return "未检测到 NVIDIA GPU，使用 CPU 调度"
						}
						return fmt.Sprintf("剩余可用 %d MB", g.VRAMFreeMB)
					}).Style(Faint, Tabular)
				})

				// KPI 2: GPU Thermal & Utilization
				ui.Column().Style(Card, s.Padding(16, 18), s.Gap(10), Grow1, s.Width(0)).Children(func() {
					ui.Row().Style(RowGap8).Children(func() {
						IconSquare(IconThermometer, ColIconBg, ColIconFg, 28)
						ui.Text("显卡负载").Style(BodyMed, Grow1)
						ui.Dynamic(func() {
							g := st.GPU.Get()
							if !g.Available {
								Pill("无独显", PillNeutral, false)
								return
							}
							switch {
							case g.TempC >= 80:
								Pill("温度偏高", PillRose, true)
							case g.TempC >= 65:
								Pill("负载运行", PillAmber, true)
							default:
								Pill("正常", PillGreen, true)
							}
						})
					})
					ui.Text(func() string {
						g := st.GPU.Get()
						if !g.Available {
							return "--"
						}
						return fmt.Sprintf("%d°C · %d%%", g.TempC, g.UtilGPU)
					}).Style(KPINum)
					MetricBar(func() float64 {
						g := st.GPU.Get()
						if !g.Available {
							return 0
						}
						return float64(g.UtilGPU) / 100.0
					}, 6)
					ui.Text(func() string {
						g := st.GPU.Get()
						if !g.Available {
							return "纯 CPU 推理"
						}
						return g.Name
					}).Style(Faint, s.SingleLine(true))
				})

				// KPI 3: Gateway Requests & Online Engines (clickable jump to Engines)
				ui.Column().Style(Card, s.Padding(16, 18), s.Gap(10), Grow1, s.Width(0)).Children(func() {
					ui.Row().Style(RowGap8).Children(func() {
						IconSquare(IconCpu, ColIconBg, ColIconFg, 28)
						ui.Text("网关调度").Style(BodyMed, Grow1)
						ui.ButtonBase().
							Label("查看引擎").
							Tooltip("点击前往引擎管理页").
							Style(s.Of(
								s.Direction(s.Horizontal),
								s.Align(s.Center),
								s.Gap(4),
								s.Padding(3, 9),
								s.Radius(999),
								s.Background(ColSubtle),
								s.TextColor(ColInkSecondary),
								s.FontSize(11),
								s.FontWeight(s.Medium),
								s.Cursor(s.CursorPointer),
								s.Hover(s.Background(ColSubtleHover), s.TextColor(ColInk)),
							)).
							OnClick(func() { nav.GoEngines() }).
							Children(func() {
								ui.Text(func() string {
									return fmt.Sprintf("%d/%d 引擎在线", st.OnlineCount.Get(), st.TotalCount.Get())
								}).Style(Tabular)
								ui.Icon(IconArrowRight).Style(s.Width(11), s.Height(11))
							})
					})
					ui.Row().Style(RowGap8, s.Align(s.End)).Children(func() {
						ui.Text(func() string {
							return fmt.Sprintf("%d", st.Metrics.Get().TotalRequests)
						}).Style(KPINum)
						ui.Text("次业务请求").Style(Faint, s.Padding(0, 0, 3, 0))
					})
					ui.Spacer()
					ui.Text(func() string {
						m := st.Metrics.Get()
						if m.TotalRequests == 0 {
							return "等待局域网设备调用 · 平均延迟 --"
						}
						return fmt.Sprintf("LLM %d · 视觉 %d · 决策 %d · 均耗 %dms",
							m.OllamaReqs, m.ImmichReqs+m.VisionReqs, m.DecisionReqs, m.AvgLatencyMs)
					}).Style(Faint, Tabular, s.SingleLine(true))
				})
			})

			// 3. Active Resident Models Strip (shows exactly what is loaded in VRAM/RAM right now)
			ui.Column().Style(Card, s.Padding(13, 18), s.Gap(10)).Children(func() {
				ui.Row().Style(RowGap10, s.Width(s.Fill), s.Align(s.Center)).Children(func() {
					IconSquare(IconSparkles, ColIconBg, ColIconFg, 28)
					ui.Column().Style(s.Gap(1), Grow1).Children(func() {
						ui.Text("当前运行中的模型").Style(BodyMed)
						ui.Text(func() string {
							list := st.ActiveModels.Get()
							if len(list) == 0 {
								return "当前无驻留模型 · 已下载的按需模型处于待命状态，收到请求时自动加载"
							}
							return fmt.Sprintf("共 %d 个模型正驻留显存/内存，空闲超时或点击卸载后自动释放", len(list))
						}).Style(Faint)
					})
					IconBtn(IconBox, "管理模型", BtnGhost, func() { nav.GoModels() })
				})

				ui.Show(func() bool { return len(st.ActiveModels.Get()) > 0 }, func() {
					RowDivider()
					ui.Dynamic(func() {
						list := st.ActiveModels.Get()
						ui.Row().Style(RowGap8, s.Wrap(true)).Children(func() {
							for _, am := range list {
								entry := am
								devLabel := entry.Device
								if entry.VRAMUsedMB > 0 {
									devLabel = fmt.Sprintf("%s %.1fGB", entry.Device, float64(entry.VRAMUsedMB)/1024.0)
								} else if entry.Device == "CPU" {
									devLabel = "CPU 0显存"
								}
								ui.Row().Style(
									RowGap8,
									s.Padding(6, 10),
									s.Radius(9),
									s.Background(ColSubtle),
									s.BorderWidth(1),
									s.BorderColor(ColHairline),
								).Children(func() {
									ui.Box().Style(s.Width(6), s.Height(6), s.Radius(999), s.Background(ColGreen))
									ui.Text(entry.ModelName).Style(MonoSmall, s.FontWeight(s.Semibold))
									Pill(entry.ProviderName+" · "+devLabel, PillNeutral, false)
									if entry.Unloadable {
										IconBtn(IconX, "卸载", s.Of(BtnSubtle, s.Padding(3, 7), s.FontSize(11)), func() {
											if st.Busy.Peek() {
												return
											}
											st.Busy.Set(true)
											go func() {
												err := mgr.UnloadModel(context.Background(), entry.ProviderID, entry.ModelName)
												post(func() {
													st.Busy.Set(false)
													if err != nil {
														nav.Toast(ToastError, "卸载失败", err.Error())
													} else {
														nav.Toast(ToastSuccess, "已卸载 "+entry.ModelName)
													}
													RefreshOverviewStats(mgr, st, post)
												})
											}()
										}).Disabled(st.Busy)
									}
								})
							}
						})
					})
				})
			})

			// 4. Unified Service Topology & Exposed Endpoints (Endpoints <-> Backing Engines <-> Callable Models)
			ui.Column().Style(ColGap12).Children(func() {
				SectionHeader(
					"对外暴露接口与可用模型",
					"直观查看每个局域网接口的真实在线状态、承载引擎及可调用模型（点击模型标签直接复制 model 参数）",
					func() {
						IconBtn(IconRefresh, "刷新", BtnGhost, func() {
							RefreshOverviewStats(mgr, st, post)
							nav.Toast(ToastInfo, "已刷新服务拓扑")
						})
						IconBtnDynamic(
							func() *ui.SVG {
								if st.RevealSecrets.Get() {
									return IconEyeOff
								}
								return IconEye
							},
							func() string {
								if st.RevealSecrets.Get() {
									return "隐藏密钥"
								}
								return "显示密钥"
							},
							BtnGhost,
							func() {
								st.RevealSecrets.Set(!st.RevealSecrets.Peek())
							},
						)
					},
				)

				ui.Column().Style(CardTight).Children(func() {
					ui.Dynamic(func() {
						eps := st.Endpoints.Get()
						for i, card := range eps {
							c := card
							if i > 0 {
								RowDivider()
							}
							ui.Column().Style(
								s.Width(s.Fill),
								s.Padding(13, 18),
								s.Gap(8),
								s.Hover(s.Background(ColCardHover)),
							).Children(func() {
								// Primary Row: Service Name + Real Status + URL + Copy/curl Actions
								ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Center)).Children(func() {
									// Service Name + Real Live Dot (green=ready, amber=warning, gray=disabled)
									ui.Row().Style(RowGap10, s.Width(178)).Children(func() {
										dotCol := ColInkFaint
										dotBg := ColSubtle
										switch c.Status {
										case "ready":
											dotCol = ColGreen
											dotBg = ColGreenBg
										case "warning":
											dotCol = ColAmber
											dotBg = ColAmberBg
										}
										ui.Row().Style(s.Width(20), s.Height(20), s.Radius(999), s.Background(dotBg), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
											ui.Box().Style(s.Width(7), s.Height(7), s.Radius(999), s.Background(dotCol))
										})
										ui.Column().Style(s.Gap(1)).Children(func() {
											ui.Text(shortEndpointName(c.ID, c.Title)).Style(BodyMed)
											ui.Text(endpointRoleHint(c.ID)).Style(Faint)
										})
									})

									// Real status badge
									statusKind := PillNeutral
									switch c.Status {
									case "ready":
										statusKind = PillGreen
									case "warning":
										statusKind = PillAmber
									}
									if c.StatusText != "" {
										Pill(c.StatusText, statusKind, c.Status != "disabled")
									}

									// URL Pill Container
									ui.Row().Style(
										Grow1,
										s.Padding(6, 11),
										s.Radius(8),
										s.Background(ColSubtle),
										s.Align(s.Center),
									).Children(func() {
										ui.Text(func() string {
											return maskEndpointURL(c.ID, c.URL, st.RevealSecrets.Get())
										}).Style(MonoSmall, Grow1, s.SingleLine(true))
									})

									// In-place feedback copy buttons
									ui.Row().Style(RowGap6).Children(func() {
										CopyBtn(
											IconCopy,
											"复制",
											"复制接口地址",
											BtnGhost,
											func() string { return c.URL },
											"已复制 "+shortEndpointName(c.ID, c.Title)+" 地址",
										)
										CopyBtn(
											IconTerminal,
											"curl",
											"复制 curl 测试命令",
											BtnSubtle,
											func() string { return c.ExampleCurl },
											"已复制 curl 命令",
										)
									})
								})

								// Topology Sub-row: Backing Engines + Callable Models + Instant Decision CPU/GPU Toggle
								if c.Enabled && (len(c.Backends) > 0 || len(c.Models) > 0) {
									ui.Row().Style(s.Width(s.Fill), s.Padding(0, 0, 0, 30), s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
										if len(c.Backends) > 0 {
											ui.Text("引擎：" + strings.Join(c.Backends, "  +  ")).Style(Faint)
										}
										if len(c.Models) > 0 {
											ui.Text("·").Style(Faint)
											maxShow := min(len(c.Models), 6)
											for _, mp := range c.Models[:maxShow] {
												mItem := mp
												chipLabel := mItem.ID
												if idx := strings.LastIndex(chipLabel, "/"); idx >= 0 && len(chipLabel) > 34 {
													chipLabel = chipLabel[idx+1:]
												}
												if mItem.Running {
													if mItem.VRAMUsedMB > 0 {
														chipLabel += fmt.Sprintf(" · GPU %.1fG", float64(mItem.VRAMUsedMB)/1024.0)
													} else if mItem.Device != "" {
														chipLabel += " · " + mItem.Device
													} else {
														chipLabel += " · 运行中"
													}
												}
												btnStyle := BtnChip
												if mItem.Running {
													btnStyle = s.Of(BtnChip, s.Background(ColGreenBg), s.BorderColor(ColGreenBorder), s.TextColor(ColGreen))
												}
												tip := fmt.Sprintf("点击复制 model 参数：%s（%s · %s）", mItem.ID, mItem.ProviderName, mItem.RoleHint)
												CopyBtn(IconCopy, chipLabel, tip, btnStyle, func() string { return mItem.ID }, "已复制模型名 "+mItem.ID)
											}
											if len(c.Models) > maxShow {
												ui.Text(fmt.Sprintf("+%d 个", len(c.Models)-maxShow)).Style(Faint)
											}
										} else if c.ID == "openai" {
											IconBtn(IconBox, "去模型页选择开启的模型", s.Of(BtnSoftAccent, s.Padding(3, 9), s.FontSize(11)), func() {
												nav.GoModels()
											}).Tooltip("前往模型页勾选要对外开放到 /v1 的模型")
										}
										// Instant CPU / GPU toggle & unset for System One decision model right in Overview!
										if c.ID == "decision" && c.DecisionCanToggleGPU {
											nextForceCPU := c.DecisionGPU
											toggleLabel := "切到 GPU"
											toggleIcon := IconZap
											if c.DecisionGPU {
												toggleLabel = "切回 CPU"
												toggleIcon = IconCpu
											}
											IconBtn(toggleIcon, toggleLabel, s.Of(BtnSoftAccent, s.Padding(3, 9), s.FontSize(11)), func() {
												if err := mgr.SetDecisionDevice(nextForceCPU); err != nil {
													nav.Toast(ToastError, "切换设备失败", err.Error())
													return
												}
												if nextForceCPU {
													nav.Toast(ToastSuccess, "决策模型已切回纯 CPU", "0 显存占用，绕过 GPU 并发锁")
												} else {
													nav.Toast(ToastSuccess, "决策模型已切至 GPU", "将通过 Ollama GPU 加速并遵守并发锁")
												}
												RefreshOverviewStats(mgr, st, post)
											}).Tooltip("即时切换 System One 决策模型的执行设备（CPU / GPU）")

											IconBtn(IconX, "取消决策", s.Of(BtnSubtle, s.Padding(3, 8), s.FontSize(11)), func() {
												if err := mgr.ClearDecisionModel(); err != nil {
													nav.Toast(ToastError, "取消失败", err.Error())
													return
												}
												nav.Toast(ToastInfo, "已取消决策模型绑定", "System One 已恢复为内置 CPU 规则引擎")
												RefreshOverviewStats(mgr, st, post)
											}).Tooltip("取消当前决策模型绑定")
										}
									})
								}
							})
						}
					})
				})
			})
		})
	})
}

func shortEndpointName(id, fallback string) string {
	switch id {
	case "openai":
		return "OpenAI /v1"
	case "immich":
		return "Immich ML"
	case "vision":
		return "Vision"
	case "whisper":
		return "Whisper"
	case "decision":
		return "System One"
	case "health":
		return "Health"
	default:
		return fallback
	}
}

func endpointRoleHint(id string) string {
	switch id {
	case "openai":
		return "对话与补全接口"
	case "immich":
		return "相册人脸与检索"
	case "vision":
		return "图像标签与识别"
	case "whisper":
		return "音频转文字字幕"
	case "decision":
		return "轻量路由决策"
	case "health":
		return "节点健康探针"
	default:
		return "局域网服务"
	}
}
