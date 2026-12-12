package views

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"tide-node/internal/config"
	"tide-node/internal/core"
	"tide-node/internal/providers"
	"tide-node/internal/providers/ollama"
)

// ModelsState holds reactive signals for the Model Hub: online search, cancellable pulls, and local deletion.
type ModelsState struct {
	SubTab       *ui.Signal[int] // 0: 发现, 1: 已安装
	Query        *ui.Signal[string]
	LocalFilter  *ui.Signal[string]
	Searching    *ui.Signal[bool]
	LoadingLocal *ui.Signal[bool]
	Results      *ui.Signal[[]providers.ModelSearchResult]
	LocalModels  *ui.Signal[[]providers.ModelInfo]
	ImmichModels  *ui.Signal[[]providers.ModelInfo]
	VisionModels  *ui.Signal[[]providers.ModelInfo]
	WhisperModels *ui.Signal[[]providers.ModelInfo]
	CustomTag     *ui.Signal[string]
	Progress     *ui.Signal[string]
	ProgressPct  *ui.Signal[float64]
	Busy         *ui.Signal[bool]
	Notice       *ui.Signal[string]
	TotalVRAMMB  uint64
}

func NewModelsState(mgr *core.Manager) *ModelsState {
	vram := mgr.SampleGPU().VRAMTotalMB
	if vram == 0 {
		vram = 12288
	}
	return &ModelsState{
		SubTab:       ui.NewSignal(0),
		Query:        ui.NewSignal(""),
		LocalFilter:  ui.NewSignal(""),
		Searching:    ui.NewSignal(false),
		LoadingLocal: ui.NewSignal(true),
		Results:      ui.NewSignalFunc([]providers.ModelSearchResult(nil), func(a, b []providers.ModelSearchResult) bool { return false }),
		LocalModels:  ui.NewSignalFunc([]providers.ModelInfo(nil), func(a, b []providers.ModelInfo) bool { return false }),
		ImmichModels:  ui.NewSignalFunc([]providers.ModelInfo(nil), func(a, b []providers.ModelInfo) bool { return false }),
		VisionModels:  ui.NewSignalFunc([]providers.ModelInfo(nil), func(a, b []providers.ModelInfo) bool { return false }),
		WhisperModels: ui.NewSignalFunc([]providers.ModelInfo(nil), func(a, b []providers.ModelInfo) bool { return false }),
		CustomTag:     ui.NewSignal(""),
		Progress:     ui.NewSignal(""),
		ProgressPct:  ui.NewSignal(0.0),
		Busy:         ui.NewSignal(false),
		Notice:       ui.NewSignal(""),
		TotalVRAMMB:  vram,
	}
}

func RefreshLocalModels(mgr *core.Manager, st *ModelsState, post func(func())) {
	if len(st.LocalModels.Peek()) == 0 && len(st.ImmichModels.Peek()) == 0 && len(st.VisionModels.Peek()) == 0 && len(st.WhisperModels.Peek()) == 0 {
		st.LoadingLocal.Set(true)
	}
	go func() {
		ollamaList, _ := mgr.ListModels(context.Background(), "ollama")
		immichList, _ := mgr.ListModels(context.Background(), "immich_ml")
		visionList, _ := mgr.ListModels(context.Background(), "vision")
		whisperList, _ := mgr.ListModels(context.Background(), "whisper")
		post(func() {
			st.LocalModels.Set(ollamaList)
			st.ImmichModels.Set(immichList)
			st.VisionModels.Set(visionList)
			st.WhisperModels.Set(whisperList)
			st.LoadingLocal.Set(false)
		})
	}()
}

func RunModelSearch(mgr *core.Manager, st *ModelsState, post func(func()), q string) {
	st.Query.Set(q)
	st.Searching.Set(true)
	go func() {
		res, err := mgr.SearchModels(context.Background(), "ollama", q)
		post(func() {
			st.Searching.Set(false)
			st.Results.Set(res)
			if err != nil {
				st.Notice.Set(err.Error())
			} else if q != "" {
				st.Notice.Set(fmt.Sprintf("已找到 %d 个与 “%s” 相关的模型，点击参数徽章即可开始拉取。", len(res), q))
			}
		})
	}()
}

func RenderModels(mgr *core.Manager, st *ModelsState, post func(func())) {
	RefreshLocalModels(mgr, st, post)

	filteredLocal := ui.NewMemoFunc(func() []providers.ModelInfo {
		q := strings.ToLower(strings.TrimSpace(st.LocalFilter.Get()))
		all := st.LocalModels.Get()
		if q == "" {
			return all
		}
		out := make([]providers.ModelInfo, 0, len(all))
		for _, m := range all {
			if strings.Contains(strings.ToLower(m.Name), q) {
				out = append(out, m)
			}
		}
		return out
	}, func(a, b []providers.ModelInfo) bool { return false })

	filteredImmich := ui.NewMemoFunc(func() []providers.ModelInfo {
		q := strings.ToLower(strings.TrimSpace(st.LocalFilter.Get()))
		all := st.ImmichModels.Get()
		if q == "" {
			return all
		}
		out := make([]providers.ModelInfo, 0, len(all))
		for _, m := range all {
			if strings.Contains(strings.ToLower(m.Name), q) {
				out = append(out, m)
			}
		}
		return out
	}, func(a, b []providers.ModelInfo) bool { return false })

	filteredVision := ui.NewMemoFunc(func() []providers.ModelInfo {
		q := strings.ToLower(strings.TrimSpace(st.LocalFilter.Get()))
		all := st.VisionModels.Get()
		if q == "" {
			return all
		}
		out := make([]providers.ModelInfo, 0, len(all))
		for _, m := range all {
			if strings.Contains(strings.ToLower(m.Name), q) {
				out = append(out, m)
			}
		}
		return out
	}, func(a, b []providers.ModelInfo) bool { return false })

	filteredWhisper := ui.NewMemoFunc(func() []providers.ModelInfo {
		q := strings.ToLower(strings.TrimSpace(st.LocalFilter.Get()))
		all := st.WhisperModels.Get()
		if q == "" {
			return all
		}
		out := make([]providers.ModelInfo, 0, len(all))
		for _, m := range all {
			if strings.Contains(strings.ToLower(m.Name), q) {
				out = append(out, m)
			}
		}
		return out
	}, func(a, b []providers.ModelInfo) bool { return false })

	ui.ScrollView().Style(Canvas).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(4, 30, 24, 30), s.Gap(16)).Children(func() {
			PageHeader(
				"模型",
				"",
				func() {
					SegmentedBar(st.SubTab, "发现", "已安装")
				},
			)

			DismissibleToast(st.Notice)

			// Cancellable live download progress card
			ui.Show(func() bool { return st.Progress.Get() != "" }, func() {
				ui.Column().Style(Card).Children(func() {
					ui.Row().Style(RowGap12).Children(func() {
						ui.Icon(IconDownload).Style(s.Width(16), s.Height(16), s.TextColor(ColInk))
						ui.Text(st.Progress).Style(Body, Grow1, s.SingleLine(true))
						ui.Text(func() string { return fmt.Sprintf("%.0f%%", st.ProgressPct.Get()) }).Style(MonoMuted)
						IconBtn(IconX, "取消下载", BtnDanger, func() {
							mgr.CancelOperation("pull:ollama")
							st.Notice.Set("正在中止模型下载流...")
						})
					})
					ui.ProgressBar(func() float64 { return st.ProgressPct.Get() / 100.0 }).Style(s.Width(s.Fill), s.Height(5), s.TextColor(ColInk), s.Background(ColHairline))
				})
			})

			ui.TabPanels(st.SubTab,
				// Sub-tab 0: Explore & Online Search
				func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(18)).Children(func() {
						// Search bar card
						ui.Column().Style(Card).Children(func() {
							ui.Row().Style(RowGap8).Children(func() {
								ui.SearchField(st.Query).
									Placeholder("搜索 Ollama 模型，如 qwen4、qwen3.5、deepseek...").
									OnSubmit(func() {
										RunModelSearch(mgr, st, post, st.Query.Peek())
									}).
									Style(Grow1)
								IconBtnDynamic(
									func() *ui.SVG { return IconSearch },
									func() string {
										if st.Searching.Get() {
											return "搜索中..."
										}
										return "搜索"
									},
									BtnPrimary,
									func() {
										RunModelSearch(mgr, st, post, st.Query.Peek())
									},
								).Disabled(st.Searching)
							})

							ui.Row().Style(RowGap6, s.Wrap(true)).Children(func() {
								for _, kw := range []string{"qwen4", "qwen3.5", "deepseek", "gemma3", "embedding", "vision"} {
									term := kw
									IconBtn(nil, term, BtnChip, func() {
										RunModelSearch(mgr, st, post, term)
									})
								}
							})
						})

						// Online Search Results
						ui.Show(func() bool { return len(st.Results.Get()) > 0 }, func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
								ui.Row().Style(RowGap8).Children(func() {
									ui.Text("搜索结果").Style(H2, Grow1)
									IconBtn(IconX, "清除", BtnGhost, func() {
										st.Results.Set(nil)
										st.Query.Set("")
									})
								})

								ui.For(st.Results, func(r providers.ModelSearchResult) string {
									return r.Name + "|" + r.Pulls + "|" + strings.Join(r.Sizes, ",")
								}, func(res providers.ModelSearchResult) {
									item := res
									ui.Column().Style(Card).Children(func() {
										ui.Row().Style(RowGap8).Children(func() {
											ui.Text(item.Name).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(ColInk))
											for _, capName := range item.Capabilities {
												Pill(capName, PillNeutral, false)
											}
											ui.Spacer()
											if item.Pulls != "" {
												ui.Text(item.Pulls).Style(Faint)
											}
										})

										if item.Description != "" {
											ui.Text(item.Description).Style(Muted)
										}

										ui.Row().Style(RowGap8, s.Wrap(true)).Children(func() {
											if len(item.Sizes) == 0 {
												fullTag := item.Name
												IconBtn(IconDownload, "拉取 "+fullTag, BtnPrimary, func() {
													pullModel(mgr, st, post, fullTag)
												}).Disabled(st.Busy)
											} else {
												for _, sz := range item.Sizes {
													sizeTag := sz
													fullTag := item.Name + ":" + sizeTag
													if sizeTag == "latest" {
														fullTag = item.Name
													}
													fitLvl, fitLabel := ollama.EstimateVRAMFit(sizeTag, st.TotalVRAMMB)
													btnLabel := fmt.Sprintf("%s · %s", sizeTag, fitLabel)
													IconBtn(IconDownload, btnLabel, fitChipStyle(fitLvl), func() {
														pullModel(mgr, st, post, fullTag)
													}).Disabled(st.Busy)
												}
											}
										})
									})
								})
							})
						})

						// Curated recommendations (hidden while search results are active to keep focus clean)
						ui.Show(func() bool { return len(st.Results.Get()) == 0 }, func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
								ui.Row().Style(RowGap8).Children(func() {
									ui.Text("推荐模型").Style(H2, Grow1)
									ui.Text("12GB 显存参考").Style(Faint)
								})

								ui.Column().Style(CardTight).Children(func() {
									cat := mgr.Catalog()
									if cat != nil {
										for i, rm := range cat.Ollama.RecommendedModels12GB {
											modelID, label, vram := rm.ID, rm.Label, rm.VRAMMB
											if i > 0 {
												RowDivider()
											}
											ui.Row().Style(s.Width(s.Fill), s.Padding(12, 16), s.Gap(14), s.Align(s.Center)).Children(func() {
												ui.Column().Style(ColGap4, Grow1).Children(func() {
													ui.Row().Style(RowGap8).Children(func() {
														ui.Text(modelID).Style(MonoSmall, s.FontWeight(s.Semibold))
														if vram <= 4000 {
															Pill("轻量", PillGreen, false)
														} else if vram <= 10500 {
															Pill("12GB 流畅", PillGreen, false)
														} else {
															Pill("内存卸载", PillAmber, false)
														}
													})
													ui.Text(label).Style(Muted)
												})
												IconBtn(IconDownload, "拉取", BtnGhost, func() {
													pullModel(mgr, st, post, modelID)
												}).Disabled(st.Busy)
											})
										}
									}
								})
							})
						})

						// Custom exact tag pull
						ui.Row().Style(Card, RowGap8).Children(func() {
							ui.TextInput(st.CustomTag).
								Placeholder("输入精确 Tag 拉取，如 qwen4:35b-a3b").
								OnSubmit(func() {
									if tag := strings.TrimSpace(st.CustomTag.Peek()); tag != "" {
										pullModel(mgr, st, post, tag)
									}
								}).
								Style(Grow1)
							IconBtn(IconDownload, "拉取", BtnGhost, func() {
								tag := strings.TrimSpace(st.CustomTag.Peek())
								if tag == "" {
									st.Notice.Set("请输入模型名称。")
									return
								}
								pullModel(mgr, st, post, tag)
							}).Disabled(st.Busy)
						})
					})
				},

				// Sub-tab 1: Installed Local Models (Ollama + Immich ML Cache)
				func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
						ui.Row().Style(RowGap8).Children(func() {
							ui.SearchField(st.LocalFilter).Placeholder("筛选本地模型或视觉缓存...").Style(Grow1)
							ui.Show(st.LoadingLocal, func() {
								ui.Spinner().Style(s.TextColor(ColInkMuted))
							})
							ui.Text(func() string {
								return fmt.Sprintf("%d 项", len(st.LocalModels.Get())+len(st.ImmichModels.Get())+len(st.VisionModels.Get())+len(st.WhisperModels.Get()))
							}).Style(MonoMuted)
							IconBtn(IconRefresh, "刷新", BtnGhost, func() {
								RefreshLocalModels(mgr, st, post)
							})
						})

						ui.Show(func() bool {
							return !st.LoadingLocal.Get() && len(filteredLocal.Get()) == 0 && len(filteredImmich.Get()) == 0 && len(filteredVision.Get()) == 0 && len(filteredWhisper.Get()) == 0
						}, func() {
							ui.Column().Style(Card, s.Align(s.Center), s.Padding(32, 20), s.Gap(6)).Children(func() {
								ui.Text("暂无本地模型").Style(H2)
								ui.Text("确认引擎已启动，或在“发现”页拉取模型。").Style(Muted)
							})
						})

						// Ollama local models section
						ui.Show(func() bool { return len(filteredLocal.Get()) > 0 }, func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
								ui.Row().Style(RowGap8).Children(func() {
									ui.Text("Ollama 模型").Style(H2, Grow1)
									ui.Text(func() string {
										var total int64
										for _, m := range filteredLocal.Get() {
											total += m.SizeBytes
										}
										return formatModelSize(total)
									}).Style(MonoMuted)
								})
								ui.Column().Style(CardTight).Children(func() {
									ui.For(filteredLocal, func(m providers.ModelInfo) string {
										return fmt.Sprintf("%s|%d|%v", m.Name, m.SizeBytes, m.LoadedVRAM)
									}, func(m providers.ModelInfo) {
										modelName := m.Name
										modelBytes := m.SizeBytes
										ui.Row().Style(
											s.Width(s.Fill),
											s.Padding(12, 16),
											s.Gap(12),
											s.Align(s.Center),
											s.BorderWidth(0, 0, 1, 0),
											s.BorderColor(ColHairline),
										).Children(func() {
											ui.Text(modelName).Style(MonoSmall, Grow1)
											ui.Text(formatModelSize(modelBytes)).Style(MonoMuted)
											if m.LoadedVRAM {
												Pill("显存中", PillGreen, true)
											}
											if strings.EqualFold(mgr.Config().Providers.Decision.Model, modelName) {
												Pill("决策模型", PillBlue, true)
											} else {
												IconBtn(IconCpu, "设为决策", BtnGhost, func() {
													err := mgr.UpdateConfig(func(c *config.Config) {
														c.Providers.Decision.Mode = "ollama"
														c.Providers.Decision.Model = modelName
														c.Providers.Decision.ForceCPU = true
													})
													if err != nil {
														st.Notice.Set("设置失败：" + err.Error())
													} else {
														st.Notice.Set(fmt.Sprintf("已将 %s 设为决策模型（纯 CPU）。", modelName))
														RefreshLocalModels(mgr, st, post)
													}
												})
											}
											IconBtn(IconTrash, "删除", BtnDanger, func() {
												szStr := formatModelSize(modelBytes)
												go func() {
													res, dlgErr := mygo.Dialog.Message(mygo.MessageOptions{
														Type:    mygo.MessageWarning,
														Message: fmt.Sprintf("确认删除模型 %s？", modelName),
														Detail:  fmt.Sprintf("将从数据盘删除约 %s 的模型文件。", szStr),
														Buttons: []string{"确认删除", "取消"},
													})
													if dlgErr != nil || res.Button != 0 {
														return
													}
													post(func() { st.Busy.Set(true) })
													err := mgr.DeleteModel(context.Background(), "ollama", modelName)
													post(func() {
														st.Busy.Set(false)
														if err != nil {
															st.Notice.Set("删除失败：" + err.Error())
														} else {
															st.Notice.Set("已删除：" + modelName)
														}
														RefreshLocalModels(mgr, st, post)
													})
												}()
											}).Disabled(st.Busy)
										})
									})
								})
							})
						})

						// Immich ML local cached weights section
						ui.Show(func() bool { return len(filteredImmich.Get()) > 0 }, func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
								ui.Row().Style(RowGap8).Children(func() {
									ui.Text("Immich ML 缓存").Style(H2, Grow1)
									ui.Text(func() string {
										var total int64
										for _, m := range filteredImmich.Get() {
											total += m.SizeBytes
										}
										return formatModelSize(total)
									}).Style(MonoMuted)
								})
								ui.Column().Style(CardTight).Children(func() {
									ui.For(filteredImmich, func(m providers.ModelInfo) string {
										return fmt.Sprintf("%s|%d", m.Name, m.SizeBytes)
									}, func(m providers.ModelInfo) {
										cacheName := m.Name
										cacheBytes := m.SizeBytes
										ui.Row().Style(
											s.Width(s.Fill),
											s.Padding(12, 16),
											s.Gap(12),
											s.Align(s.Center),
											s.BorderWidth(0, 0, 1, 0),
											s.BorderColor(ColHairline),
										).Children(func() {
											ui.Text(cacheName).Style(MonoSmall, Grow1)
											ui.Text(formatModelSize(cacheBytes)).Style(MonoMuted)
											IconBtn(IconTrash, "清除", BtnDanger, func() {
												szStr := formatModelSize(cacheBytes)
												go func() {
													res, dlgErr := mygo.Dialog.Message(mygo.MessageOptions{
														Type:    mygo.MessageWarning,
														Message: fmt.Sprintf("确认清除缓存 %s？", cacheName),
														Detail:  fmt.Sprintf("将删除约 %s 的缓存权重，下次推理时会自动重新下载。", szStr),
														Buttons: []string{"确认清除", "取消"},
													})
													if dlgErr != nil || res.Button != 0 {
														return
													}
													post(func() { st.Busy.Set(true) })
													err := mgr.DeleteModel(context.Background(), "immich_ml", cacheName)
													post(func() {
														st.Busy.Set(false)
														if err != nil {
															st.Notice.Set("清除失败：" + err.Error())
														} else {
															st.Notice.Set("已清除缓存：" + cacheName)
														}
														RefreshLocalModels(mgr, st, post)
													})
												}()
											}).Disabled(st.Busy)
										})
									})
								})
							})
						})

						// Vision ONNX local cached weights section
						ui.Show(func() bool { return len(filteredVision.Get()) > 0 }, func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
								ui.Row().Style(RowGap8).Children(func() {
									ui.Text("Vision 缓存").Style(H2, Grow1)
									ui.Text(func() string {
										var total int64
										for _, m := range filteredVision.Get() {
											total += m.SizeBytes
										}
										return formatModelSize(total)
									}).Style(MonoMuted)
								})
								ui.Column().Style(CardTight).Children(func() {
									ui.For(filteredVision, func(m providers.ModelInfo) string {
										return fmt.Sprintf("%s|%d", m.Name, m.SizeBytes)
									}, func(m providers.ModelInfo) {
										cacheName := m.Name
										cacheBytes := m.SizeBytes
										ui.Row().Style(
											s.Width(s.Fill),
											s.Padding(12, 16),
											s.Gap(12),
											s.Align(s.Center),
											s.BorderWidth(0, 0, 1, 0),
											s.BorderColor(ColHairline),
										).Children(func() {
											ui.Text(cacheName).Style(MonoSmall, Grow1)
											ui.Text(formatModelSize(cacheBytes)).Style(MonoMuted)
											IconBtn(IconTrash, "清除", BtnDanger, func() {
												szStr := formatModelSize(cacheBytes)
												go func() {
													res, dlgErr := mygo.Dialog.Message(mygo.MessageOptions{
														Type:    mygo.MessageWarning,
														Message: fmt.Sprintf("确认清除缓存 %s？", cacheName),
														Detail:  fmt.Sprintf("将删除约 %s 的 ONNX 缓存文件，下次推理时会自动重新下载。", szStr),
														Buttons: []string{"确认清除", "取消"},
													})
													if dlgErr != nil || res.Button != 0 {
														return
													}
													post(func() { st.Busy.Set(true) })
													err := mgr.DeleteModel(context.Background(), "vision", cacheName)
													post(func() {
														st.Busy.Set(false)
														if err != nil {
															st.Notice.Set("清除失败：" + err.Error())
														} else {
															st.Notice.Set("已清除缓存：" + cacheName)
														}
														RefreshLocalModels(mgr, st, post)
													})
												}()
											}).Disabled(st.Busy)
										})
									})
								})
							})
						})

						// Whisper local cached models section
						ui.Show(func() bool { return len(filteredWhisper.Get()) > 0 }, func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
								ui.Row().Style(RowGap8).Children(func() {
									ui.Text("Whisper 缓存").Style(H2, Grow1)
									ui.Text(func() string {
										var total int64
										for _, m := range filteredWhisper.Get() {
											total += m.SizeBytes
										}
										return formatModelSize(total)
									}).Style(MonoMuted)
								})
								ui.Column().Style(CardTight).Children(func() {
									ui.For(filteredWhisper, func(m providers.ModelInfo) string {
										return fmt.Sprintf("%s|%d", m.Name, m.SizeBytes)
									}, func(m providers.ModelInfo) {
										cacheName := m.Name
										cacheBytes := m.SizeBytes
										ui.Row().Style(
											s.Width(s.Fill),
											s.Padding(12, 16),
											s.Gap(12),
											s.Align(s.Center),
											s.BorderWidth(0, 0, 1, 0),
											s.BorderColor(ColHairline),
										).Children(func() {
											ui.Text(cacheName).Style(MonoSmall, Grow1)
											ui.Text(formatModelSize(cacheBytes)).Style(MonoMuted)
											IconBtn(IconTrash, "清除", BtnDanger, func() {
												szStr := formatModelSize(cacheBytes)
												go func() {
													res, dlgErr := mygo.Dialog.Message(mygo.MessageOptions{
														Type:    mygo.MessageWarning,
														Message: fmt.Sprintf("确认清除缓存 %s？", cacheName),
														Detail:  fmt.Sprintf("将删除约 %s 的 Whisper 模型文件，下次转写时会自动重新下载。", szStr),
														Buttons: []string{"确认清除", "取消"},
													})
													if dlgErr != nil || res.Button != 0 {
														return
													}
													post(func() { st.Busy.Set(true) })
													err := mgr.DeleteModel(context.Background(), "whisper", cacheName)
													post(func() {
														st.Busy.Set(false)
														if err != nil {
															st.Notice.Set("清除失败：" + err.Error())
														} else {
															st.Notice.Set("已清除缓存：" + cacheName)
														}
														RefreshLocalModels(mgr, st, post)
													})
												}()
											}).Disabled(st.Busy)
										})
									})
								})
							})
						})
					})
				},
			)
		})
	})
}

func formatModelSize(bytes int64) string {
	const (
		mb = 1024 * 1024
		gb = 1024 * 1024 * 1024
	)
	if bytes >= gb {
		return fmt.Sprintf("%.2f GB", float64(bytes)/float64(gb))
	}
	if bytes >= mb {
		return fmt.Sprintf("%.0f MB", float64(bytes)/float64(mb))
	}
	if bytes <= 0 {
		return "0 MB"
	}
	return fmt.Sprintf("%.1f KB", float64(bytes)/1024.0)
}

func fitChipStyle(lvl ollama.VRAMFitLevel) s.Attr {
	switch lvl {
	case ollama.VRAMFitLight, ollama.VRAMFitSmooth:
		return s.Of(BtnChip, s.Background(ColGreenBg), s.TextColor(ColGreen), s.BorderColor(ColHairline))
	case ollama.VRAMFitOffload:
		return s.Of(BtnChip, s.Background(ColAmberBg), s.TextColor(ColAmber), s.BorderColor(ColHairline))
	case ollama.VRAMFitTooBig:
		return s.Of(BtnChip, s.Background(ColRoseBg), s.TextColor(ColRose), s.BorderColor(ColHairline))
	default:
		return BtnChip
	}
}

func pullModel(mgr *core.Manager, st *ModelsState, post func(func()), modelID string) {
	st.Busy.Set(true)
	st.Progress.Set("正在拉取 " + modelID + "...")
	st.ProgressPct.Set(0)
	go func() {
		err := mgr.PullModel(context.Background(), "ollama", modelID)
		post(func() {
			st.Busy.Set(false)
			st.Progress.Set("")
			if errors.Is(err, context.Canceled) {
				st.Notice.Set("已取消下载模型：" + modelID)
			} else if err != nil {
				st.Notice.Set("拉取失败（请确认 Ollama 已启动）：" + err.Error())
			} else {
				st.Notice.Set("模型 " + modelID + " 拉取完成！")
			}
			RefreshLocalModels(mgr, st, post)
		})
	}()
}
