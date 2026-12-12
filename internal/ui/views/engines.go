package views

import (
	"context"
	"errors"
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"tide-node/internal/config"
	"tide-node/internal/core"
	"tide-node/internal/providers"
)

// EnginesState holds reactive signals for Engines management, version switching, and Ollama takeover.
type EnginesState struct {
	Cards          *ui.Signal[[]core.ProviderStatusCard]
	Updates        *ui.Signal[map[string]core.UpdateInfo]
	CheckingUpdate *ui.Signal[bool]
	Loading        *ui.Signal[bool]
	ImmichTagInput *ui.Signal[string]
	ActiveOpKey    *ui.Signal[string]
	Progress       *ui.Signal[string]
	ProgressPct    *ui.Signal[float64]
	Busy           *ui.Signal[bool]
	Notice         *ui.Signal[string]
}

func NewEnginesState() *EnginesState {
	return &EnginesState{
		Cards:          ui.NewSignalFunc([]core.ProviderStatusCard(nil), func(a, b []core.ProviderStatusCard) bool { return false }),
		Updates:        ui.NewSignalFunc(map[string]core.UpdateInfo{}, func(a, b map[string]core.UpdateInfo) bool { return false }),
		CheckingUpdate: ui.NewSignal(false),
		Loading:        ui.NewSignal(true),
		ImmichTagInput: ui.NewSignal("main"),
		ActiveOpKey:    ui.NewSignal(""),
		Progress:       ui.NewSignal(""),
		ProgressPct:    ui.NewSignal(0.0),
		Busy:           ui.NewSignal(false),
		Notice:         ui.NewSignal(""),
	}
}

func RefreshEngines(mgr *core.Manager, st *EnginesState, post func(func())) {
	if len(st.Cards.Peek()) == 0 {
		st.Loading.Set(true)
	}
	go func() {
		cards := mgr.ProviderCards(context.Background())
		ver := mgr.Config().Providers.ImmichML.Version
		post(func() {
			st.Cards.Set(cards)
			if ver != "" {
				st.ImmichTagInput.Set(ver)
			}
			st.Loading.Set(false)
		})
	}()
}

func engineIcon(id string) (*ui.SVG, s.Color, s.Color) {
	switch id {
	case "ollama":
		return IconSparkles, ColBlueBg, ColBlue
	case "immich_ml":
		return IconImage, ColGreenBg, ColGreen
	case "vision":
		return IconEye, ColAmberBg, ColAmber
	case "whisper":
		return IconMic, ColBlueBg, ColBlue
	default:
		return IconCpu, ColSubtle, ColInk
	}
}

func RenderEngines(mgr *core.Manager, st *EnginesState, post func(func())) {
	RefreshEngines(mgr, st, post)

	ui.ScrollView().Style(Canvas).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(4, 30, 24, 30), s.Gap(16)).Children(func() {
			PageHeader(
				"引擎",
				"",
				func() {
					ui.Show(st.Loading, func() {
						ui.Spinner().Style(s.TextColor(ColInkMuted))
					})
					IconBtnDynamic(
						func() *ui.SVG { return IconUpgrade },
						func() string {
							if st.CheckingUpdate.Get() {
								return "检测中..."
							}
							return "检查更新"
						},
						BtnGhost,
						func() {
							st.CheckingUpdate.Set(true)
							go func() {
								res := mgr.CheckAllUpdates(context.Background())
								post(func() {
									st.CheckingUpdate.Set(false)
									st.Updates.Set(res)
									if im, ok := res["immich_ml"]; ok && im.Latest != "" {
										st.ImmichTagInput.Set(im.Latest)
									}
									var parts []string
									for _, u := range res {
										if u.Error != "" {
											parts = append(parts, fmt.Sprintf("%s 检测失败", u.ProviderID))
										} else if u.HasUpdate {
											parts = append(parts, fmt.Sprintf("%s 有新版 %s（当前 %s）", u.ProviderID, u.Latest, u.Current))
										} else if u.Latest != "" {
											parts = append(parts, fmt.Sprintf("%s 已是最新 (%s)", u.ProviderID, u.Latest))
										}
									}
									if len(parts) > 0 {
										st.Notice.Set(strings.Join(parts, "；"))
									}
								})
							}()
						},
					).Disabled(st.CheckingUpdate)
					IconBtn(IconRefresh, "刷新", BtnGhost, func() {
						RefreshEngines(mgr, st, post)
					})
				},
			)

			DismissibleToast(st.Notice)

			// Cancellable install / upgrade progress card
			ui.Show(func() bool { return st.Progress.Get() != "" }, func() {
				ui.Column().Style(Card).Children(func() {
					ui.Row().Style(RowGap12).Children(func() {
						ui.Icon(IconDownload).Style(s.Width(16), s.Height(16), s.TextColor(ColInk))
						ui.Text(st.Progress).Style(Body, Grow1, s.SingleLine(true))
						ui.Text(func() string { return fmt.Sprintf("%.0f%%", st.ProgressPct.Get()) }).Style(MonoMuted)
						IconBtn(IconX, "取消", BtnDanger, func() {
							key := st.ActiveOpKey.Peek()
							mgr.CancelOperation(key)
							st.Notice.Set("正在取消当前任务...")
						})
					})
					ui.ProgressBar(func() float64 { return st.ProgressPct.Get() / 100.0 }).Style(s.Width(s.Fill), s.Height(5), s.TextColor(ColInk), s.Background(ColHairline))
				})
			})

			ui.For(st.Cards, func(c core.ProviderStatusCard) string {
				return fmt.Sprintf("%s|%v|%v|%v|%s|%s|%s",
					c.Meta.ID, c.Enabled, c.Health.Online, c.Env.Installed, c.Health.ActiveModel, c.Version, c.Health.ManagedMode)
			}, func(card core.ProviderStatusCard) {
				id := card.Meta.ID
				ic, bg, fg := engineIcon(id)
				ui.Column().Style(Card).Children(func() {
					ui.Row().Style(RowGap12).Children(func() {
						IconSquare(ic, bg, fg, 40)

						ui.Column().Style(ColGap4, Grow1).Children(func() {
							ui.Row().Style(RowGap8, s.Wrap(true)).Children(func() {
								ui.Text(card.Meta.Name).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(ColInk))
								if card.Version != "" {
									ui.Text(card.Version).Style(MonoMuted)
								}
								if card.Health.Online {
									Pill("运行中", PillGreen, true)
								} else if card.Enabled {
									Pill("未启动", PillAmber, true)
								} else {
									Pill("已停用", PillNeutral, false)
								}
								ui.Dynamic(func() {
									if u, ok := st.Updates.Get()[id]; ok && u.HasUpdate && u.Latest != "" {
										Pill("新版 "+u.Latest, PillAmber, true)
									}
								})
								if id == "ollama" && card.Health.Online && card.Health.ManagedMode == "external" {
									Pill("外部实例", PillAmber, false)
								}
							})
							ui.Text(card.Meta.Description).Style(Muted)
						})

						ui.Row().Style(RowGap8).Children(func() {
							if !card.Env.Installed && card.Env.CanAutoFix {
								IconBtn(IconDownload, "安装", BtnPrimary, func() {
									st.Busy.Set(true)
									st.ActiveOpKey.Set("install:" + id)
									st.Progress.Set("正在安装 " + card.Meta.Name + "...")
									st.ProgressPct.Set(2)
									go func() {
										err := mgr.InstallProvider(context.Background(), id)
										post(func() {
											st.Busy.Set(false)
											st.ActiveOpKey.Set("")
											st.Progress.Set("")
											if errors.Is(err, context.Canceled) {
												st.Notice.Set("已取消安装。")
											} else if err != nil {
												fe := core.TranslateError(err)
												st.Notice.Set(fe.Title + "：" + fe.Detail)
											} else {
												st.Notice.Set(card.Meta.Name + " 安装完成。")
											}
											RefreshEngines(mgr, st, post)
										})
									}()
								}).Disabled(st.Busy)
							}

							if card.Enabled && !card.Health.Online && card.Env.Installed {
								IconBtn(IconPlay, "启动", BtnPrimary, func() {
									st.Busy.Set(true)
									go func() {
										err := mgr.StartProvider(context.Background(), id)
										post(func() {
											st.Busy.Set(false)
											if err != nil {
												fe := core.TranslateError(err)
												st.Notice.Set(fe.Title + "：" + fe.Detail)
											} else {
												st.Notice.Set(card.Meta.Name + " 已启动。")
											}
											RefreshEngines(mgr, st, post)
										})
									}()
								}).Disabled(st.Busy)
							} else if card.Health.Online {
								IconBtn(IconStop, "停止", BtnGhost, func() {
									st.Busy.Set(true)
									go func() {
										err := mgr.StopProvider(context.Background(), id)
										post(func() {
											st.Busy.Set(false)
											if err != nil {
												st.Notice.Set("停止失败：" + err.Error())
											} else {
												st.Notice.Set(card.Meta.Name + " 已停止。")
											}
											RefreshEngines(mgr, st, post)
										})
									}()
								}).Disabled(st.Busy)
							}

							toggleText := "启用"
							if card.Enabled {
								toggleText = "停用"
							}
							IconBtn(IconPower, toggleText, BtnSubtle, func() {
								next := !card.Enabled
								st.Busy.Set(true)
								go func() {
									err := mgr.SetProviderEnabled(context.Background(), id, next)
									post(func() {
										st.Busy.Set(false)
										if err != nil {
											fe := core.TranslateError(err)
											st.Notice.Set(fe.Title + "：" + fe.Detail)
										} else {
											st.Notice.Set(fmt.Sprintf("已更新 %s 启用状态。", card.Meta.Name))
										}
										RefreshEngines(mgr, st, post)
									})
								}()
							}).Disabled(st.Busy)
						})
					})

					// Inline error banner when an enabled engine fails or is offline with an error
					if card.Enabled && !card.Health.Online && card.Health.Error != "" {
						ui.Row().Style(s.Width(s.Fill), s.Padding(9, 12), s.Gap(8), s.Radius(8), s.Background(ColRoseBg), s.Align(s.Center)).Children(func() {
							ui.Icon(IconAlertCircle).Style(s.Width(14), s.Height(14), s.TextColor(ColRose))
							ui.Text(card.Health.Error).Style(s.FontSize(12), s.TextColor(ColRose), Grow1)
						})
					}

					// Extra actionable strip for Ollama external-instance warning
					if id == "ollama" && card.Health.Online && card.Health.ManagedMode == "external" {
						ui.Row().Style(SubCard, RowGap12).Children(func() {
							ui.Icon(IconAlertCircle).Style(s.Width(14), s.Height(14), s.TextColor(ColAmber))
							ui.Text("11434 端口正复用外部 Ollama，可改用 11435 端口独立托管至数据盘。").Style(Muted, Grow1)
							IconBtn(IconZap, "改用 11435 托管", BtnGhost, func() {
								st.Busy.Set(true)
								go func() {
									_ = mgr.UpdateConfig(func(c *config.Config) {
										c.Providers.Ollama.InternalPort = 11435
									})
									err := mgr.StartProvider(context.Background(), "ollama")
									mgr.ReloadGatewayRoutes()
									post(func() {
										st.Busy.Set(false)
										if err != nil {
											st.Notice.Set("切换失败：" + err.Error())
										} else {
											st.Notice.Set("已切换至 127.0.0.1:11435 托管。")
										}
										RefreshEngines(mgr, st, post)
									})
								}()
							}).Disabled(st.Busy)
						})
					}

					// Version management strip for VersionedProviders (Ollama & Immich ML)
					resTag := "CPU"
					if card.Meta.Resource == providers.ResourceGPU {
						resTag = "GPU"
					}
					if card.CanUpgrade && card.Env.Installed {
						RowDivider()
						ui.Row().Style(RowGap12).Children(func() {
							ui.Text(fmt.Sprintf("127.0.0.1:%d · %s", card.Meta.DefaultPort, resTag)).Style(MonoMuted)
							ui.Text(envSummary(card.Env)).Style(Faint, Grow1, s.SingleLine(true))
							if id == "immich_ml" {
								ui.TextInput(st.ImmichTagInput).Placeholder("v2.x.x / latest").Style(s.Width(120))
								IconBtn(IconUpgrade, "切换版本", BtnGhost, func() {
									ver := strings.TrimSpace(st.ImmichTagInput.Peek())
									if ver == "" {
										ver = "main"
									}
									st.Busy.Set(true)
									st.ActiveOpKey.Set("install:immich_ml")
									st.Progress.Set("正在检查 Immich ML " + ver + "...")
									st.ProgressPct.Set(5)
									go func() {
										err := mgr.UpgradeProvider(context.Background(), "immich_ml", ver)
										if err == nil {
											_ = mgr.UpdateConfig(func(c *config.Config) {
												c.Providers.ImmichML.Version = ver
											})
										}
										post(func() {
											st.Busy.Set(false)
											st.ActiveOpKey.Set("")
											st.Progress.Set("")
											var upToDate core.AlreadyUpToDateError
											if errors.As(err, &upToDate) {
												st.Notice.Set(upToDate.Error())
											} else if errors.Is(err, context.Canceled) {
												st.Notice.Set("已取消版本切换。")
											} else if err != nil {
												st.Notice.Set("切换失败：" + err.Error())
											} else {
												st.Notice.Set("Immich ML 已切换至 " + ver + "。")
											}
											RefreshEngines(mgr, st, post)
										})
									}()
								}).Disabled(st.Busy)
							} else if id == "ollama" {
								IconBtn(IconUpgrade, "更新", BtnGhost, func() {
									st.Busy.Set(true)
									st.ActiveOpKey.Set("install:ollama")
									st.Progress.Set("正在检查 Ollama 更新...")
									st.ProgressPct.Set(5)
									go func() {
										err := mgr.UpgradeProvider(context.Background(), "ollama", "latest")
										post(func() {
											st.Busy.Set(false)
											st.ActiveOpKey.Set("")
											st.Progress.Set("")
											var upToDate core.AlreadyUpToDateError
											if errors.As(err, &upToDate) {
												st.Notice.Set(upToDate.Error())
											} else if errors.Is(err, context.Canceled) {
												st.Notice.Set("已取消更新。")
											} else if err != nil {
												st.Notice.Set("更新失败：" + err.Error())
											} else {
												st.Notice.Set("Ollama 已更新至最新版。")
											}
											RefreshEngines(mgr, st, post)
										})
									}()
								}).Disabled(st.Busy)
							}
						})
					} else {
						RowDivider()
						ui.Row().Style(RowGap16).Children(func() {
							ui.Text(fmt.Sprintf("127.0.0.1:%d · %s", card.Meta.DefaultPort, resTag)).Style(MonoMuted)
							ui.Text(envSummary(card.Env)).Style(Faint, Grow1, s.SingleLine(true))
							if card.Health.ActiveModel != "" {
								ui.Text(card.Health.ActiveModel).Style(MonoMuted)
							}
						})
					}
				})
			})
		})
	})
}

func envSummary(env providers.EnvReport) string {
	if env.MissingHint != "" && !env.Installed {
		return env.MissingHint
	}
	if env.Detail != "" {
		return env.Detail
	}
	if env.Installed {
		return "环境已就绪"
	}
	return "待安装"
}
