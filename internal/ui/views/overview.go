package views

import (
	"context"
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"tide-node/internal/core"
)

// OverviewState holds reactive signals for the compact single-screen Overview page.
type OverviewState struct {
	NodeState     *ui.Signal[core.NodeState]
	StateReason   *ui.Signal[string]
	GPU           *ui.Signal[core.GPUSnapshot]
	Endpoints     *ui.Signal[[]core.EndpointCard]
	Metrics       *ui.Signal[core.GatewayMetrics]
	ProbeResults  *ui.Signal[[]core.ProbeResult]
	Probing       *ui.Signal[bool]
	RevealSecrets *ui.Signal[bool]
	OnlineCount   *ui.Signal[int]
	TotalCount    *ui.Signal[int]
	Feedback      *ui.Signal[string]
	Busy          *ui.Signal[bool]
}

func NewOverviewState(mgr *core.Manager) *OverviewState {
	st, reason := mgr.StateWithReason()
	return &OverviewState{
		NodeState:     ui.NewSignal(st),
		StateReason:   ui.NewSignal(reason),
		GPU:           ui.NewSignal(mgr.SampleGPU()),
		Endpoints:     ui.NewSignalFunc(mgr.Endpoints(), func(a, b []core.EndpointCard) bool { return false }),
		Metrics:       ui.NewSignal(mgr.Metrics()),
		ProbeResults:  ui.NewSignalFunc([]core.ProbeResult(nil), func(a, b []core.ProbeResult) bool { return false }),
		Probing:       ui.NewSignal(false),
		RevealSecrets: ui.NewSignal(false),
		OnlineCount:   ui.NewSignal(0),
		TotalCount:    ui.NewSignal(len(mgr.Registry().All())),
		Feedback:      ui.NewSignal(""),
		Busy:          ui.NewSignal(false),
	}
}

func RefreshOverviewStats(mgr *core.Manager, st *OverviewState, post func(func())) {
	go func() {
		cards := mgr.ProviderCards(context.Background())
		online := 0
		for _, c := range cards {
			if c.Health.Online {
				online++
			}
		}
		metrics := mgr.Metrics()
		post(func() {
			st.OnlineCount.Set(online)
			st.TotalCount.Set(len(cards))
			st.Endpoints.Set(mgr.Endpoints())
			st.Metrics.Set(metrics)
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

func RenderOverview(mgr *core.Manager, st *OverviewState, post func(func())) {
	RefreshOverviewStats(mgr, st, post)

	ui.ScrollView().Style(Canvas).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(4, 30, 24, 30), s.Gap(16)).Children(func() {
			PageHeader(
				"总览",
				"",
				func() {
					IconBtn(IconRefresh, "刷新", BtnGhost, func() {
						RefreshOverviewStats(mgr, st, post)
					})
					IconBtnDynamic(
						func() *ui.SVG { return IconActivity },
						func() string {
							if st.Probing.Get() {
								return "检测中"
							}
							return "自检"
						},
						BtnGhost,
						func() {
							st.Probing.Set(true)
							go func() {
								results := mgr.ProbeAll(context.Background())
								post(func() {
									st.Probing.Set(false)
									st.ProbeResults.Set(results)
								})
							}()
						},
					).Disabled(st.Probing)
				},
			)

			DismissibleToast(st.Feedback)

			// 4-route Probe Strip (only shown after clicking 自检)
			ui.Show(func() bool { return len(st.ProbeResults.Get()) > 0 }, func() {
				ui.Row().Style(Card, s.Padding(12, 16), RowGap12, s.Wrap(true)).Children(func() {
					ui.For(st.ProbeResults, func(r core.ProbeResult) string {
						return fmt.Sprintf("%s|%v|%s", r.ID, r.OK, r.Detail)
					}, func(r core.ProbeResult) {
						ui.Row().Style(RowGap6, s.Padding(5, 9), s.Radius(7), s.Background(ColSubtle)).Children(func() {
							if r.OK {
								ui.Icon(IconCheckCircle).Style(s.Width(13), s.Height(13), s.TextColor(ColGreen))
							} else {
								ui.Icon(IconAlertCircle).Style(s.Width(13), s.Height(13), s.TextColor(ColAmber))
							}
							ui.Text(r.Name).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(ColInk))
							ui.Text(r.Detail).Style(MonoMuted)
						})
					})
					ui.Spacer()
					IconBtn(IconX, "", s.Of(BtnSubtle, s.Gap(0), s.Padding(4, 6)), func() {
						st.ProbeResults.Set(nil)
					})
				})
			})

			// 1. Compact Single-Row Node Control Bar
			ui.Row().Style(Card, s.Padding(14, 18), RowGap12).Children(func() {
				ui.Dynamic(func() {
					switch st.NodeState.Get() {
					case core.StateReady:
						IconSquare(IconZap, ColGreenBg, ColGreen, 36)
					case core.StateDND:
						IconSquare(IconMoon, ColAmberBg, ColAmber, 36)
					default:
						IconSquare(IconActivity, ColSubtle, ColInkMuted, 36)
					}
				})

				ui.Column().Style(s.Gap(2), Grow1).Children(func() {
					ui.Row().Style(RowGap8).Children(func() {
						ui.Text(func() string {
							switch st.NodeState.Get() {
							case core.StateReady:
								return "服务在线"
							case core.StateDND:
								return "勿扰模式"
							case core.StateShuttingDown:
								return "正在退出"
							default:
								return "启动中"
							}
						}).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(ColInk))

						ui.Text(fmt.Sprintf("%s:%s", core.PrimaryLANIP(), mgr.Config().ListenPort())).Style(MonoMuted)
					})
					ui.Text(func() string {
						if st.NodeState.Get() == core.StateDND {
							return "显存已释放，业务请求返回 503"
						}
						if r := st.StateReason.Get(); r != "" {
							return r
						}
						return "局域网网关监听中"
					}).Style(Faint)
				})

				ui.Row().Style(RowGap8).Children(func() {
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
									st.Feedback.Set("清显存失败：" + err.Error())
								} else {
									st.Feedback.Set("已释放显存。")
								}
							})
						}()
					}).Disabled(st.Busy)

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
										st.Feedback.Set(err.Error())
									}
									RefreshOverviewStats(mgr, st, post)
								})
							}()
						},
					).Disabled(st.Busy)
				})
			})

			// 2. Three-Column Equal-Height Telemetry Strip
			ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Stretch)).Children(func() {
				// KPI 1: VRAM
				ui.Column().Style(Card, s.Padding(16, 18), s.Gap(10), Grow1, s.Width(0)).Children(func() {
					ui.Row().Style(RowGap8).Children(func() {
						ui.Icon(IconMemory).Style(s.Width(14), s.Height(14), s.TextColor(ColInkMuted))
						ui.Text("显存").Style(Muted, Grow1)
						ui.Text(func() string {
							g := st.GPU.Get()
							if !g.Available || g.VRAMTotalMB == 0 {
								return ""
							}
							return fmt.Sprintf("%.0f%%", float64(g.VRAMUsedMB)*100/float64(g.VRAMTotalMB))
						}).Style(MonoMuted)
					})
					ui.Text(func() string {
						g := st.GPU.Get()
						if !g.Available {
							return "CPU"
						}
						return fmt.Sprintf("%.1f / %.1f GB", float64(g.VRAMUsedMB)/1024.0, float64(g.VRAMTotalMB)/1024.0)
					}).Style(s.FontSize(21), s.FontWeight(s.Bold), s.TextColor(ColInk))
					ui.ProgressBar(func() float64 {
						g := st.GPU.Get()
						if !g.Available || g.VRAMTotalMB == 0 {
							return 0
						}
						return float64(g.VRAMUsedMB) / float64(g.VRAMTotalMB)
					}).Style(s.Width(s.Fill), s.Height(4), s.TextColor(ColInk), s.Background(ColHairline))
					ui.Text(func() string {
						g := st.GPU.Get()
						if !g.Available {
							return "未检测到 NVIDIA GPU"
						}
						return fmt.Sprintf("空闲 %d MB", g.VRAMFreeMB)
					}).Style(Faint)
				})

				// KPI 2: GPU Temp & Util
				ui.Column().Style(Card, s.Padding(16, 18), s.Gap(10), Grow1, s.Width(0)).Children(func() {
					ui.Row().Style(RowGap8).Children(func() {
						ui.Icon(IconThermometer).Style(s.Width(14), s.Height(14), s.TextColor(ColInkMuted))
						ui.Text("显卡").Style(Muted, Grow1)
					})
					ui.Text(func() string {
						g := st.GPU.Get()
						if !g.Available {
							return "--"
						}
						return fmt.Sprintf("%d°C · %d%%", g.TempC, g.UtilGPU)
					}).Style(s.FontSize(21), s.FontWeight(s.Bold), s.TextColor(ColInk))
					ui.Spacer()
					ui.Text(func() string {
						g := st.GPU.Get()
						if !g.Available {
							return "CPU 模式"
						}
						return g.Name
					}).Style(Faint, s.SingleLine(true))
				})

				// KPI 3: Requests & Online Engines
				ui.Column().Style(Card, s.Padding(16, 18), s.Gap(10), Grow1, s.Width(0)).Children(func() {
					ui.Row().Style(RowGap8).Children(func() {
						ui.Icon(IconCpu).Style(s.Width(14), s.Height(14), s.TextColor(ColInkMuted))
						ui.Text("请求").Style(Muted, Grow1)
						ui.Text(func() string {
							return fmt.Sprintf("%d/%d 引擎在线", st.OnlineCount.Get(), st.TotalCount.Get())
						}).Style(MonoMuted)
					})
					ui.Text(func() string {
						return fmt.Sprintf("%d", st.Metrics.Get().TotalRequests)
					}).Style(s.FontSize(21), s.FontWeight(s.Bold), s.TextColor(ColInk))
					ui.Spacer()
					ui.Text(func() string {
						m := st.Metrics.Get()
						if m.TotalRequests == 0 {
							return "暂无业务调用"
						}
						return fmt.Sprintf("LLM %d · 视觉 %d · 决策 %d · %dms", m.OllamaReqs, m.ImmichReqs, m.DecisionReqs, m.AvgLatencyMs)
					}).Style(Faint, s.SingleLine(true))
				})
			})

			// 3. Compact Connection Table
			ui.Column().Style(ColGap8).Children(func() {
				ui.Row().Style(RowGap8).Children(func() {
					ui.Text("接口地址").Style(H2, Grow1)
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
						BtnSubtle,
						func() {
							st.RevealSecrets.Set(!st.RevealSecrets.Peek())
						},
					)
				})

				ui.Column().Style(CardTight).Children(func() {
					ui.For(st.Endpoints, func(c core.EndpointCard) string {
						return fmt.Sprintf("%s|%s|%v", c.ID, c.URL, c.Enabled)
					}, func(card core.EndpointCard) {
						c := card
						ui.Row().Style(
							s.Width(s.Fill),
							s.Padding(11, 16),
							s.Gap(12),
							s.Align(s.Center),
							s.BorderWidth(0, 0, 1, 0),
							s.BorderColor(ColHairline),
						).Children(func() {
							ui.Row().Style(RowGap8, s.Width(160)).Children(func() {
								dotCol := ColInkFaint
								if c.Enabled {
									dotCol = ColGreen
								}
								ui.Box().Style(s.Width(6), s.Height(6), s.Radius(999), s.Background(dotCol))
								ui.Text(shortEndpointName(c.ID, c.Title)).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(ColInk))
							})

							ui.Text(func() string {
								return maskEndpointURL(c.ID, c.URL, st.RevealSecrets.Get())
							}).Style(MonoSmall, Grow1, s.SingleLine(true))

							ui.Row().Style(RowGap6).Children(func() {
								IconBtn(IconCopy, "复制", BtnGhost, func() {
									mygo.Clipboard.WriteText(c.URL)
									st.Feedback.Set("已复制 " + shortEndpointName(c.ID, c.Title) + " 地址")
								})
								IconBtn(IconTerminal, "curl", BtnSubtle, func() {
									mygo.Clipboard.WriteText(c.ExampleCurl)
									st.Feedback.Set("已复制 curl 命令")
								})
							})
						})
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
