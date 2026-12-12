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

// EnginesState holds reactive signals for the 2-column Bento Engines page.
type EnginesState struct {
	Cards          *ui.Signal[[]core.ProviderStatusCard]
	Updates        *ui.Signal[map[string]core.UpdateInfo]
	CheckingUpdate *ui.Signal[bool]
	Loading        *ui.Signal[bool]
	ImmichTagInput *ui.Signal[string]
	ActiveOpKey    *ui.Signal[string]
	Progress       *ui.Signal[string]
	ProgressPct    *ui.Signal[float64]
	BusyIDs        *ui.Signal[map[string]bool]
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
		BusyIDs:        ui.NewSignalFunc(map[string]bool{}, func(a, b map[string]bool) bool { return false }),
	}
}

func (st *EnginesState) setBusy(id string, busy bool) {
	prev := st.BusyIDs.Peek()
	next := make(map[string]bool, len(prev)+1)
	for k, v := range prev {
		if v {
			next[k] = true
		}
	}
	if busy {
		next[id] = true
	} else {
		delete(next, id)
	}
	st.BusyIDs.Set(next)
}

func (st *EnginesState) isBusy(id string) bool {
	return st.BusyIDs.Get()[id]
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
		return IconSparkles, ColIconBg, ColIconFg
	case "lamq":
		return IconZap, ColIconBg, ColIconFg
	case "immich_ml":
		return IconImage, ColIconBg, ColIconFg
	case "vision":
		return IconEye, ColIconBg, ColIconFg
	case "whisper":
		return IconMic, ColIconBg, ColIconFg
	default:
		return IconCpu, ColIconBg, ColIconFg
	}
}

func RenderEngines(mgr *core.Manager, st *EnginesState, post func(func()), nav *NavActions) {
	RefreshEngines(mgr, st, post)

	ui.ScrollView().Style(Canvas).Children(func() {
		ui.Column().Style(PagePad).Children(func() {
			// Action Summary Bar
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
				ui.Row().Style(RowGap8, Grow1).Children(func() {
					ui.Text(func() string {
						cards := st.Cards.Get()
						enabled, online := 0, 0
						for _, c := range cards {
							if c.Enabled {
								enabled++
							}
							if c.Health.Online {
								online++
							}
						}
						return fmt.Sprintf("共 %d 个算力引擎 · 已启用 %d 个 · 运行中 %d 个", len(cards), enabled, online)
					}).Style(Muted, Tabular)
					ui.Show(st.Loading, func() {
						ui.Spinner().Style(s.TextColor(ColAccent))
					})
				})

				IconBtnDynamic(
					func() *ui.SVG { return IconUpgrade },
					func() string {
						if st.CheckingUpdate.Get() {
							return "检测更新中..."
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
								hasAny := false
								for _, u := range res {
									if u.Error != "" {
										parts = append(parts, fmt.Sprintf("%s 检测失败", u.ProviderID))
									} else if u.HasUpdate {
										hasAny = true
										parts = append(parts, fmt.Sprintf("%s 可升级至 %s", u.ProviderID, u.Latest))
									} else if u.Latest != "" {
										parts = append(parts, fmt.Sprintf("%s 已最新 (%s)", u.ProviderID, u.Latest))
									}
								}
								if len(parts) > 0 {
									kind := ToastInfo
									if hasAny {
										kind = ToastSuccess
									}
									nav.Toast(kind, "版本检查完成", strings.Join(parts, " · "))
								}
							})
						}()
					},
				).Disabled(st.CheckingUpdate)

				IconBtn(IconRefresh, "刷新", BtnGhost, func() {
					RefreshEngines(mgr, st, post)
				})
			})

			// Cancellable install / upgrade progress card
			ui.Show(func() bool { return st.Progress.Get() != "" }, func() {
				ui.Column().Style(Card).Children(func() {
					ui.Row().Style(RowGap12).Children(func() {
						IconSquare(IconDownload, ColIconBg, ColIconFg, 32)
						ui.Column().Style(ColGap2, Grow1).Children(func() {
							ui.Text(st.Progress).Style(BodyMed, s.SingleLine(true))
							ui.Text("任务进行中，可随时安全取消").Style(Faint)
						})
						ui.Text(func() string { return fmt.Sprintf("%.0f%%", st.ProgressPct.Get()) }).Style(MonoSmall, s.FontWeight(s.Semibold))
						IconBtn(IconX, "取消", BtnDanger, func() {
							key := st.ActiveOpKey.Peek()
							mgr.CancelOperation(key)
							nav.Toast(ToastWarning, "正在取消当前任务...")
						})
					})
					MetricBar(func() float64 { return st.ProgressPct.Get() / 100.0 }, 6)
				})
			})

			// 2-Column Responsive Bento Grid for Engine Cards
			ui.Box().Style(
				s.Width(s.Fill),
				s.Columns(s.Repeat(2, s.Fr(1))),
				s.Gap(14),
				s.Align(s.Stretch),
			).Children(func() {
				ui.For(st.Cards, func(c core.ProviderStatusCard) string {
					return fmt.Sprintf("%s|%v|%v|%v|%s|%s|%s|%s|%s|%d",
						c.Meta.ID, c.Enabled, c.Health.Online, c.Env.Installed, c.Meta.Resource, c.Health.ActiveModel, c.Version, c.Health.ManagedMode, c.Health.Error, c.ModelCount)
				}, func(card core.ProviderStatusCard) {
					id := card.Meta.ID
					ic, bg, fg := engineIcon(id)
					enabledSig := ui.NewSignal(card.Enabled)

					resTag := "CPU"
					if card.Meta.Resource == providers.ResourceGPU {
						resTag = "GPU"
					}

					ui.Column().Style(Card, s.Padding(18, 20), s.Gap(12), s.Height(s.Fill)).Children(func() {
						// Card Header: Icon + Name/Status + Enable Switch
						ui.Row().Style(RowGap12, s.Align(s.Start)).Children(func() {
							IconSquare(ic, bg, fg, 42)

							ui.Column().Style(ColGap4, Grow1).Children(func() {
								ui.Row().Style(RowGap6, s.Wrap(true)).Children(func() {
									ui.Text(card.Meta.Name).Style(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(ColInk))
									if card.Version != "" {
										ui.Text(card.Version).Style(MonoMuted)
									}
								})
								ui.Row().Style(RowGap6, s.Wrap(true)).Children(func() {
									if card.Health.Online {
										Pill("运行中", PillGreen, true)
									} else if card.Enabled {
										Pill("未启动", PillAmber, true)
									} else {
										Pill("已停用", PillNeutral, false)
									}
									Pill(resTag, PillNeutral, false)
									ui.Dynamic(func() {
										if u, ok := st.Updates.Get()[id]; ok && u.HasUpdate && u.Latest != "" {
											Pill("新版 "+u.Latest, PillAccent, true)
										}
									})
									if id == "ollama" && card.Health.Online && card.Health.ManagedMode == "external" {
										Pill("外部复用", PillAmber, false)
									}
								})
							})

							// Clear Enable/Disable Switch (replaces confusing Stop + Disable pair)
							ui.Row().Style(RowGap6).Children(func() {
								ui.Show(func() bool { return st.isBusy(id) }, func() {
									ui.Spinner().Style(s.TextColor(ColAccent))
								})
								StyledSwitch(enabledSig, "启用或停用 "+card.Meta.Name, func(next bool) {
									if st.BusyIDs.Peek()[id] {
										enabledSig.Set(!next)
										return
									}
									st.setBusy(id, true)
									go func() {
										err := mgr.SetProviderEnabled(context.Background(), id, next)
										post(func() {
											st.setBusy(id, false)
											if err != nil {
												enabledSig.Set(!next)
												fe := core.TranslateError(err)
												nav.Toast(ToastError, fe.Title, fe.Detail)
											} else if next {
												nav.Toast(ToastSuccess, "已启用 "+card.Meta.Name)
											} else {
												nav.Toast(ToastInfo, "已停用 "+card.Meta.Name)
											}
											RefreshEngines(mgr, st, post)
										})
									}()
								}).Tooltip(func() string {
									if card.Enabled {
										return "点击停用此引擎（将停止并禁止自启）"
									}
									return "点击启用此引擎"
								})
							})
						})

						// Description
						ui.Text(card.Meta.Description).Style(Muted)

						// Inline Error Banner with direct "查看日志" jump
						if card.Enabled && !card.Health.Online && card.Health.Error != "" {
							ui.Row().Style(
								s.Width(s.Fill),
								s.Padding(9, 12),
								s.Gap(8),
								s.Radius(10),
								s.Background(ColRoseBg),
								s.BorderWidth(1),
								s.BorderColor(ColRoseBorder),
								s.Align(s.Center),
							).Children(func() {
								ui.Icon(IconAlertCircle).Style(s.Width(14), s.Height(14), s.TextColor(ColRose))
								ui.Text(card.Health.Error).Style(s.FontSize(12), s.TextColor(ColRose), Grow1)
								IconBtn(IconTerminal, "看日志", s.Of(BtnSubtle, s.Padding(4, 8), s.FontSize(11)), func() {
									nav.GoLogs(id)
								})
							})
						}

						// Actionable callout for Ollama external-instance takeover
						if id == "ollama" && card.Health.Online && card.Health.ManagedMode == "external" {
							ui.Row().Style(
								s.Width(s.Fill),
								s.Padding(9, 12),
								s.Gap(10),
								s.Radius(10),
								s.Background(ColAmberBg),
								s.BorderWidth(1),
								s.BorderColor(ColAmberBorder),
								s.Align(s.Center),
							).Children(func() {
								ui.Icon(IconAlertCircle).Style(s.Width(14), s.Height(14), s.TextColor(ColAmber))
								ui.Text("11434 正复用外部 Ollama，可切至 11435 独立托管。").Style(s.FontSize(11), s.TextColor(ColInkSecondary), Grow1)
								IconBtn(IconZap, "切至 11435", s.Of(BtnAmber, s.Padding(5, 9), s.FontSize(11)), func() {
									st.setBusy(id, true)
									go func() {
										_ = mgr.UpdateConfig(func(c *config.Config) {
											c.Providers.Ollama.InternalPort = 11435
										})
										err := mgr.StartProvider(context.Background(), "ollama")
										mgr.ReloadGatewayRoutes()
										post(func() {
											st.setBusy(id, false)
											if err != nil {
												nav.Toast(ToastError, "端口切换失败", err.Error())
											} else {
												nav.Toast(ToastSuccess, "已切换至 11435 托管")
											}
											RefreshEngines(mgr, st, post)
										})
									}()
								}).Disabled(func() bool { return st.isBusy(id) })
							})
						}

						ui.Spacer()

						// Meta info strip: Public Gateway Path + Local Port + Installed Models + Active Model
						ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
							ui.Row().Style(RowGap6, s.Wrap(true)).Children(func() {
								if card.PublicPath != "" {
									Pill("对外 "+card.PublicPath, PillAccent, false)
								}
								if card.HasModels {
									lbl := fmt.Sprintf("本地 %d 模型", card.ModelCount)
									if id != "ollama" && id != "lamq" {
										lbl = fmt.Sprintf("缓存 %d 项", card.ModelCount)
									}
									Pill(lbl, PillNeutral, false)
								}
								if card.Health.ActiveModel != "" {
									Pill("运行中: "+card.Health.ActiveModel, PillGreen, true)
								}
							})
							ui.Row().Style(RowGap8).Children(func() {
								ui.Text(fmt.Sprintf("127.0.0.1:%d", card.Meta.DefaultPort)).Style(MonoMuted)
								ui.Text("·").Style(Faint)
								ui.Text(envSummary(card.Env)).Style(Faint, Grow1, s.SingleLine(true))
							})
						})

						RowDivider()

						// Footer Actions Row
						ui.Row().Style(RowGap8, s.Width(s.Fill)).Children(func() {
							// Instant CPU / GPU toggle on the System One decision card when bound to Ollama decision model(s)
							if id == "decision" {
								dc := mgr.Config().Providers.Decision
								dMode := strings.ToLower(strings.TrimSpace(dc.Mode))
								if (dMode == "ollama" || dMode == "auto") && len(dc.EffectiveModels()) > 0 {
									nextForceCPU := !dc.ForceCPU
									btnTxt := "切到 GPU"
									btnIc := IconZap
									if !dc.ForceCPU {
										btnTxt = "切回 CPU"
										btnIc = IconCpu
									}
									IconBtn(btnIc, btnTxt, BtnSoftAccent, func() {
										if err := mgr.SetDecisionDevice(nextForceCPU); err != nil {
											nav.Toast(ToastError, "切换失败", err.Error())
											return
										}
										if nextForceCPU {
											nav.Toast(ToastSuccess, "System One 已切回纯 CPU", "0 显存占用，绕过 GPU 并发锁")
										} else {
											nav.Toast(ToastSuccess, "System One 已切至 GPU", "通过 Ollama GPU 加速并遵守并发锁")
										}
										RefreshEngines(mgr, st, post)
									}).Tooltip("在纯 CPU (0 显存) 与 Ollama GPU 模式间即时切换")
									IconBtn(IconX, "取消绑定", BtnGhost, func() {
										if err := mgr.ClearDecisionModel(); err != nil {
											nav.Toast(ToastError, "取消失败", err.Error())
											return
										}
										nav.Toast(ToastInfo, "已取消决策模型绑定", "已恢复为内置 CPU 规则引擎")
										RefreshEngines(mgr, st, post)
									}).Tooltip("取消当前 Ollama 决策模型绑定")
								}
							}
							// Version management on the left (for Immich / Ollama)
							if card.CanUpgrade && card.Env.Installed {
								if id == "immich_ml" {
									ui.TextInput(st.ImmichTagInput).
										Placeholder("v2.x.x / main").
										Style(s.Width(112))
									IconBtn(IconUpgrade, "切版本", BtnGhost, func() {
										ver := strings.TrimSpace(st.ImmichTagInput.Peek())
										if ver == "" {
											ver = "main"
										}
										st.setBusy(id, true)
										st.ActiveOpKey.Set("install:immich_ml")
										st.Progress.Set("正在部署 Immich ML " + ver + "...")
										st.ProgressPct.Set(5)
										go func() {
											err := mgr.UpgradeProvider(context.Background(), "immich_ml", ver)
											if err == nil {
												_ = mgr.UpdateConfig(func(c *config.Config) {
													c.Providers.ImmichML.Version = ver
												})
											}
											post(func() {
												st.setBusy(id, false)
												st.ActiveOpKey.Set("")
												st.Progress.Set("")
												var upToDate core.AlreadyUpToDateError
												if errors.As(err, &upToDate) {
													nav.Toast(ToastInfo, upToDate.Error())
												} else if errors.Is(err, context.Canceled) {
													nav.Toast(ToastWarning, "已取消版本切换")
												} else if err != nil {
													nav.Toast(ToastError, "切换版本失败", err.Error())
												} else {
													nav.Toast(ToastSuccess, "Immich ML 已切换至 "+ver)
												}
												RefreshEngines(mgr, st, post)
											})
										}()
									}).Disabled(func() bool { return st.isBusy(id) })
								} else if id == "ollama" || id == "lamq" {
									provID := id
									provName := card.Meta.Name
									IconBtn(IconUpgrade, "更新引擎", BtnGhost, func() {
										st.setBusy(provID, true)
										st.ActiveOpKey.Set("install:" + provID)
										st.Progress.Set("正在检查 " + provName + " 更新...")
										st.ProgressPct.Set(5)
										go func() {
											err := mgr.UpgradeProvider(context.Background(), provID, "latest")
											post(func() {
												st.setBusy(provID, false)
												st.ActiveOpKey.Set("")
												st.Progress.Set("")
												var upToDate core.AlreadyUpToDateError
												if errors.As(err, &upToDate) {
													nav.Toast(ToastInfo, upToDate.Error())
												} else if errors.Is(err, context.Canceled) {
													nav.Toast(ToastWarning, "已取消更新")
												} else if err != nil {
													nav.Toast(ToastError, "更新失败", err.Error())
												} else {
													nav.Toast(ToastSuccess, provName+" 已更新至最新版")
												}
												RefreshEngines(mgr, st, post)
											})
										}()
									}).Disabled(func() bool { return st.isBusy(provID) })
								}
							}

							// Repair / Reinstall button for all installed installable engines (preserves downloaded models)
							if card.CanReinstall && card.Env.Installed {
								provID := id
								provName := card.Meta.Name
								IconBtn(IconRefresh, "重装/修复", BtnGhost, func() {
									st.setBusy(provID, true)
									st.ActiveOpKey.Set("install:" + provID)
									st.Progress.Set("正在校验并修复/重装 " + provName + "（已下载模型不受影响）...")
									st.ProgressPct.Set(3)
									go func() {
										err := mgr.ReinstallProvider(context.Background(), provID)
										post(func() {
											st.setBusy(provID, false)
											st.ActiveOpKey.Set("")
											st.Progress.Set("")
											if errors.Is(err, context.Canceled) {
												nav.Toast(ToastWarning, "已取消重装/修复")
											} else if err != nil {
												fe := core.TranslateError(err)
												nav.Toast(ToastError, "重装/修复失败", fe.Detail)
											} else {
												nav.Toast(ToastSuccess, provName+" 已修复并通过完整性校验")
											}
											RefreshEngines(mgr, st, post)
										})
									}()
								}).Disabled(func() bool { return st.isBusy(provID) }).Tooltip("校验缺失依赖并修复或重装引擎，已下载模型不受影响")
							}

							ui.Spacer()

							// Contextual Primary Action on the right
							if !card.Env.Installed && card.Env.CanAutoFix {
								installLabel := "一键安装"
								if strings.Contains(card.Env.Detail, "不完整") {
									installLabel = "一键修复"
								}
								IconBtn(IconDownload, installLabel, BtnPrimary, func() {
									st.setBusy(id, true)
									st.ActiveOpKey.Set("install:" + id)
									st.Progress.Set("正在安装/修复 " + card.Meta.Name + "...")
									st.ProgressPct.Set(2)
									go func() {
										var err error
										if strings.Contains(card.Env.Detail, "不完整") && card.CanReinstall {
											err = mgr.ReinstallProvider(context.Background(), id)
										} else {
											err = mgr.InstallProvider(context.Background(), id)
										}
										post(func() {
											st.setBusy(id, false)
											st.ActiveOpKey.Set("")
											st.Progress.Set("")
											if errors.Is(err, context.Canceled) {
												nav.Toast(ToastWarning, "已取消安装")
											} else if err != nil {
												fe := core.TranslateError(err)
												nav.Toast(ToastError, fe.Title, fe.Detail)
											} else {
												nav.Toast(ToastSuccess, card.Meta.Name+" 安装完成并通过完整性校验")
											}
											RefreshEngines(mgr, st, post)
										})
									}()
								}).Disabled(func() bool { return st.isBusy(id) })
							} else if card.Enabled && !card.Health.Online && card.Env.Installed {
								IconBtn(IconPlay, "启动", BtnPrimary, func() {
									st.setBusy(id, true)
									go func() {
										err := mgr.StartProvider(context.Background(), id)
										post(func() {
											st.setBusy(id, false)
											if err != nil {
												fe := core.TranslateError(err)
												nav.Toast(ToastError, fe.Title, fe.Detail)
											} else {
												nav.Toast(ToastSuccess, card.Meta.Name+" 已启动")
											}
											RefreshEngines(mgr, st, post)
										})
									}()
								}).Disabled(func() bool { return st.isBusy(id) })
							} else if card.Health.Online {
								IconBtn(IconStop, "停止进程", BtnGhost, func() {
									st.setBusy(id, true)
									go func() {
										err := mgr.StopProvider(context.Background(), id)
										post(func() {
											st.setBusy(id, false)
											if err != nil {
												nav.Toast(ToastError, "停止失败", err.Error())
											} else {
												nav.Toast(ToastInfo, card.Meta.Name+" 已停止")
											}
											RefreshEngines(mgr, st, post)
										})
									}()
								}).Disabled(func() bool { return st.isBusy(id) })
							} else {
								ui.Text("开启右上角开关即可启用").Style(Faint)
							}
						})
					})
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
	return "尚未安装"
}
