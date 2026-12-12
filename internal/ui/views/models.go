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
	"tide-node/internal/providers/lamq"
	"tide-node/internal/providers/ollama"
)

// pendingDelete represents a model or cache item awaiting confirmation in the styled in-app dialog.
type pendingDelete struct {
	ProviderID string
	Name       string
	SizeLabel  string
	IsCache    bool
}

// ModelsState holds reactive signals for the Model Hub: online search, cancellable pulls, and collapsible local management.
type ModelsState struct {
	SubTab          *ui.Signal[int] // 0: 发现, 1: 已安装
	ExploreSource   *ui.Signal[int] // 0: Ollama 模型库, 1: HuggingFace 市场
	Query           *ui.Signal[string]
	LocalFilter     *ui.Signal[string]
	Searching       *ui.Signal[bool]
	LoadingLocal    *ui.Signal[bool]
	OllamaOnline    *ui.Signal[bool]
	Results         *ui.Signal[[]providers.ModelSearchResult]
	LocalModels     *ui.Signal[[]providers.ModelInfo]
	LAMQModels      *ui.Signal[[]providers.ModelInfo]
	ImmichModels    *ui.Signal[[]providers.ModelInfo]
	VisionModels    *ui.Signal[[]providers.ModelInfo]
	WhisperModels   *ui.Signal[[]providers.ModelInfo]
	CustomTag       *ui.Signal[string]
	Progress        *ui.Signal[string]
	ProgressPct     *ui.Signal[float64]
	PullingTag      *ui.Signal[string]
	PullingProvider *ui.Signal[string]
	Busy            *ui.Signal[bool]
	TotalVRAMMB     uint64
	GPUName         string

	// Collapsible state for each installed model/cache group
	OpenOllama  *ui.Signal[bool]
	OpenLAMQ    *ui.Signal[bool]
	OpenImmich  *ui.Signal[bool]
	OpenVision  *ui.Signal[bool]
	OpenWhisper *ui.Signal[bool]

	ConfirmOpen *ui.Signal[bool]
	PendingDel  *ui.Signal[pendingDelete]
}

func NewModelsState(mgr *core.Manager) *ModelsState {
	g := mgr.SampleGPU()
	vram := g.VRAMTotalMB
	if vram == 0 {
		vram = 12288
	}
	return &ModelsState{
		SubTab:          ui.NewSignal(0),
		ExploreSource:   ui.NewSignal(0),
		Query:           ui.NewSignal(""),
		LocalFilter:     ui.NewSignal(""),
		Searching:       ui.NewSignal(false),
		LoadingLocal:    ui.NewSignal(true),
		OllamaOnline:    ui.NewSignal(true),
		Results:         ui.NewSignalFunc([]providers.ModelSearchResult(nil), func(a, b []providers.ModelSearchResult) bool { return false }),
		LocalModels:     ui.NewSignalFunc([]providers.ModelInfo(nil), func(a, b []providers.ModelInfo) bool { return false }),
		LAMQModels:      ui.NewSignalFunc([]providers.ModelInfo(nil), func(a, b []providers.ModelInfo) bool { return false }),
		ImmichModels:    ui.NewSignalFunc([]providers.ModelInfo(nil), func(a, b []providers.ModelInfo) bool { return false }),
		VisionModels:    ui.NewSignalFunc([]providers.ModelInfo(nil), func(a, b []providers.ModelInfo) bool { return false }),
		WhisperModels:   ui.NewSignalFunc([]providers.ModelInfo(nil), func(a, b []providers.ModelInfo) bool { return false }),
		CustomTag:       ui.NewSignal(""),
		Progress:        ui.NewSignal(""),
		ProgressPct:     ui.NewSignal(0.0),
		PullingTag:      ui.NewSignal(""),
		PullingProvider: ui.NewSignal("ollama"),
		Busy:            ui.NewSignal(false),
		TotalVRAMMB:     vram,
		GPUName:         g.Name,
		OpenOllama:      ui.NewSignal(true),
		OpenLAMQ:        ui.NewSignal(true),
		OpenImmich:      ui.NewSignal(true),
		OpenVision:      ui.NewSignal(true),
		OpenWhisper:     ui.NewSignal(true),
		ConfirmOpen:     ui.NewSignal(false),
		PendingDel:      ui.NewSignal(pendingDelete{}),
	}
}

func RefreshLocalModels(mgr *core.Manager, st *ModelsState, post func(func())) {
	if len(st.LocalModels.Peek()) == 0 && len(st.LAMQModels.Peek()) == 0 && len(st.ImmichModels.Peek()) == 0 && len(st.VisionModels.Peek()) == 0 && len(st.WhisperModels.Peek()) == 0 {
		st.LoadingLocal.Set(true)
	}
	go func() {
		ollamaList, ollamaErr := mgr.ListModels(context.Background(), "ollama")
		lamqList, _ := mgr.ListModels(context.Background(), "lamq")
		immichList, _ := mgr.ListModels(context.Background(), "immich_ml")
		visionList, _ := mgr.ListModels(context.Background(), "vision")
		whisperList, _ := mgr.ListModels(context.Background(), "whisper")
		post(func() {
			st.OllamaOnline.Set(ollamaErr == nil)
			st.LocalModels.Set(ollamaList)
			st.LAMQModels.Set(lamqList)
			st.ImmichModels.Set(immichList)
			st.VisionModels.Set(visionList)
			st.WhisperModels.Set(whisperList)
			st.LoadingLocal.Set(false)
		})
	}()
}

func RunModelSearch(mgr *core.Manager, st *ModelsState, post func(func()), nav *NavActions, q string) {
	st.Query.Set(q)
	st.Searching.Set(true)
	providerID := "ollama"
	if st.ExploreSource.Peek() == 1 {
		providerID = "lamq"
	}
	go func() {
		res, err := mgr.SearchModels(context.Background(), providerID, q)
		post(func() {
			st.Searching.Set(false)
			st.Results.Set(res)
			if err != nil {
				nav.Toast(ToastError, "搜索失败", err.Error())
			} else if q != "" {
				nav.Toast(ToastInfo, fmt.Sprintf("找到 %d 个与 “%s” 相关的模型", len(res), q))
			}
		})
	}()
}

func isModelInstalled(local []providers.ModelInfo, tag string) bool {
	target := strings.ToLower(strings.TrimSpace(tag))
	if target == "" {
		return false
	}
	for _, m := range local {
		name := strings.ToLower(strings.TrimSpace(m.Name))
		if name == target || name == target+":latest" || strings.TrimSuffix(name, ":latest") == target {
			return true
		}
	}
	return false
}

func RenderModels(mgr *core.Manager, st *ModelsState, post func(func()), nav *NavActions) {
	RefreshLocalModels(mgr, st, post)

	filterModels := func(src *ui.Signal[[]providers.ModelInfo]) *ui.Memo[[]providers.ModelInfo] {
		return ui.NewMemoFunc(func() []providers.ModelInfo {
			q := strings.ToLower(strings.TrimSpace(st.LocalFilter.Get()))
			all := src.Get()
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
	}

	filteredLocal := filterModels(st.LocalModels)
	filteredLAMQ := filterModels(st.LAMQModels)
	filteredImmich := filterModels(st.ImmichModels)
	filteredVision := filterModels(st.VisionModels)
	filteredWhisper := filterModels(st.WhisperModels)

	vramGB := float64(st.TotalVRAMMB) / 1024.0

	anyExpanded := func() bool {
		return st.OpenOllama.Get() || st.OpenLAMQ.Get() || st.OpenImmich.Get() || st.OpenVision.Get() || st.OpenWhisper.Get()
	}

	// Clear active search results when switching between Ollama and HuggingFace catalogs
	firstSrc := true
	ui.Watch(st.ExploreSource.Get, func(cur, prev int) {
		if firstSrc {
			firstSrc = false
			return
		}
		if cur != prev {
			st.Results.Set(nil)
			st.Query.Set("")
		}
	})

	// In-app styled confirmation dialog for deleting models or caches
	ui.DialogBase(st.ConfirmOpen, func(backdrop, panel ui.Element) {
		pd := st.PendingDel.Peek()
		backdrop.Style(
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Background(s.RGBA(17, 24, 39, 0.36)),
		)
		panel.Style(
			s.Width(430),
			s.Padding(22, 24),
			s.Gap(14),
			s.Radius(14),
			s.Background(ColCard),
			s.BorderWidth(1),
			s.BorderColor(ColBorderSoft),
			s.Shadow(FloatShadow),
		)
		title := fmt.Sprintf("确认删除模型 %s？", pd.Name)
		desc := fmt.Sprintf("将从数据盘移除约 %s 的模型权重文件。", pd.SizeLabel)
		confirmTxt := "确认删除"
		if pd.IsCache {
			title = fmt.Sprintf("确认清除缓存 %s？", pd.Name)
			desc = fmt.Sprintf("将释放约 %s 磁盘空间，下次推理需要时会自动重新下载。", pd.SizeLabel)
			confirmTxt = "确认清除"
		}
		ui.Row().Style(RowGap12).Children(func() {
			IconSquare(IconTrash, ColRoseBg, ColRose, 38)
			ui.Column().Style(ColGap2, Grow1).Children(func() {
				ui.Text(title).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(ColInk))
				ui.Text(desc).Style(Muted)
			})
		})
		ui.Row().Style(RowGap8, s.Width(s.Fill), s.Justify(s.End), s.Padding(4, 0, 0, 0)).Children(func() {
			IconBtn(nil, "取消", BtnGhost, func() { st.ConfirmOpen.Set(false) })
			IconBtn(IconTrash, confirmTxt, BtnDangerSolid, func() {
				st.ConfirmOpen.Set(false)
				st.Busy.Set(true)
				go func() {
					err := mgr.DeleteModel(context.Background(), pd.ProviderID, pd.Name)
					post(func() {
						st.Busy.Set(false)
						if err != nil {
							nav.Toast(ToastError, "删除失败", err.Error())
						} else {
							nav.Toast(ToastSuccess, "已移除 "+pd.Name)
						}
						RefreshLocalModels(mgr, st, post)
					})
				}()
			})
		})
	})

	// Reusable collapsible group card for the Installed tab
	renderCollapsibleGroup := func(title, desc string, openSig *ui.Signal[bool], itemsMemo *ui.Memo[[]providers.ModelInfo], renderRows func(list []providers.ModelInfo)) {
		ui.Show(func() bool { return len(itemsMemo.Get()) > 0 }, func() {
			ui.Column().Style(CardTight).Children(func() {
				// Clickable Group Header
				ui.ButtonBase().
					Label("展开或折叠 " + title).
					Style(s.Of(
						s.Direction(s.Horizontal),
						s.Width(s.Fill),
						s.Padding(13, 18),
						s.Gap(10),
						s.Align(s.Center),
						s.Cursor(s.CursorPointer),
						s.Hover(s.Background(ColCardHover)),
					)).
					OnClick(func() {
						openSig.Set(!openSig.Peek())
					}).
					Children(func() {
						ui.Icon(func() *ui.SVG {
							if openSig.Get() {
								return IconChevronDown
							}
							return IconChevronRight
						}).Style(s.Width(15), s.Height(15), s.TextColor(ColInkMuted))

						ui.Column().Style(s.Gap(1), Grow1).Children(func() {
							ui.Text(title).Style(H2)
							if desc != "" {
								ui.Text(desc).Style(Faint)
							}
						})

						ui.Text(func() string {
							return fmt.Sprintf("%d 项", len(itemsMemo.Get()))
						}).Style(s.FontSize(11), s.FontWeight(s.Medium), Tabular, s.Padding(2, 8), s.Radius(999), s.Background(ColSubtle), s.TextColor(ColInkMuted))

						ui.Text(func() string {
							var total int64
							for _, m := range itemsMemo.Get() {
								total += m.SizeBytes
							}
							return formatModelSize(total)
						}).Style(MonoMuted)
					})

				// Collapsible Body
				ui.Show(openSig, func() {
					RowDivider()
					ui.Dynamic(func() {
						renderRows(itemsMemo.Get())
					})
				})
			})
		})
	}

	ui.ScrollView().Style(Canvas).Children(func() {
		ui.Column().Style(PagePad).Children(func() {
			// Top Sub-tab bar + Neutral VRAM badge
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
				SegmentedBar(st.SubTab, "发现模型", "已安装")
				ui.Spacer()
				vramLabel := fmt.Sprintf("显存评估基准 · %.0f GB", vramGB)
				if st.GPUName != "" {
					vramLabel = fmt.Sprintf("%s · %.0f GB", st.GPUName, vramGB)
				}
				Pill(vramLabel, PillNeutral, false)
			})

			// Cancellable live download progress card
			ui.Show(func() bool { return st.Progress.Get() != "" }, func() {
				ui.Column().Style(Card).Children(func() {
					ui.Row().Style(RowGap12).Children(func() {
						IconSquare(IconDownload, ColIconBg, ColIconFg, 32)
						ui.Column().Style(ColGap2, Grow1).Children(func() {
							ui.Text(st.Progress).Style(BodyMed, s.SingleLine(true))
							ui.Text("模型拉取支持断点续传，取消不会损坏已有分片").Style(Faint)
						})
						ui.Text(func() string { return fmt.Sprintf("%.0f%%", st.ProgressPct.Get()) }).Style(MonoSmall, s.FontWeight(s.Semibold))
						IconBtn(IconX, "取消下载", BtnDanger, func() {
							prov := st.PullingProvider.Peek()
							if prov == "" {
								prov = "ollama"
							}
							mgr.CancelOperation("pull:" + prov)
							nav.Toast(ToastWarning, "正在中止模型下载流...")
						})
					})
					MetricBar(func() float64 { return st.ProgressPct.Get() / 100.0 }, 6)
				})
			})

			ui.TabPanels(st.SubTab,
				// Sub-tab 0: Explore & Online Search
				func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
						// Search card (Ollama + HuggingFace dual catalog)
						ui.Column().Style(Card, s.Gap(12)).Children(func() {
							ui.Row().Style(RowGap10, s.Align(s.Center)).Children(func() {
								SegmentedBar(st.ExploreSource, "Ollama 模型库", "HuggingFace 市场")
								ui.Spacer()
								ui.Text(func() string {
									if st.ExploreSource.Get() == 1 {
										return "支持 LookAtMyQuant 极限量化与 GGUF 仓库（国内自动走 hf-mirror）"
									}
									return "Windows 通用 GGUF 模型库（由 Ollama 托管运行）"
								}).Style(Faint)
							})

							ui.Row().Style(RowGap8).Children(func() {
								ui.SearchField(st.Query).
									Placeholder("搜索模型库，如 qwen4、LookAtMyQuant、GGUF、deepseek、gemma3...").
									OnSubmit(func() {
										RunModelSearch(mgr, st, post, nav, st.Query.Peek())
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
										RunModelSearch(mgr, st, post, nav, st.Query.Peek())
									},
								).Disabled(st.Searching)
							})

							ui.Dynamic(func() {
								hot := []string{"qwen4", "qwen3.5", "deepseek", "gemma3", "embedding", "vision"}
								if st.ExploreSource.Get() == 1 {
									hot = []string{"LookAtMyQuant", "Qwen4", "Inkling", "Qwen3.5 GGUF", "gemma3 GGUF"}
								}
								ui.Row().Style(RowGap6, s.Wrap(true)).Children(func() {
									ui.Text("热门：").Style(Faint)
									for _, kw := range hot {
										term := kw
										IconBtn(nil, term, BtnChip, func() {
											RunModelSearch(mgr, st, post, nav, term)
										})
									}
								})
							})
						})

						// Online Search Results
						ui.Show(func() bool { return len(st.Results.Get()) > 0 }, func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
								SectionHeader("搜索结果", "点击规格或拉取按钮即可下载（自动识别 Ollama GGUF 与 LookAtMyQuant 引擎）", func() {
									IconBtn(IconX, "清除结果", BtnGhost, func() {
										st.Results.Set(nil)
										st.Query.Set("")
									})
								})

								ui.For(st.Results, func(r providers.ModelSearchResult) string {
									return r.Source + "|" + r.Name + "|" + r.Pulls + "|" + strings.Join(r.Sizes, ",")
								}, func(res providers.ModelSearchResult) {
									item := res
									isHF := strings.HasPrefix(item.Source, "hf:")
									isLAMQ := item.Source == "hf:lamq" || item.Source == "hf:other"
									isHFGGUF := item.Source == "hf:gguf"
									isMLXName := strings.Contains(strings.ToLower(item.Name), "mlx")
									ui.Column().Style(Card, s.Gap(10)).Children(func() {
										ui.Row().Style(RowGap8, s.Wrap(true)).Children(func() {
											ui.Text(item.Name).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(ColInk))
											for _, capName := range item.Capabilities {
												pillStyle := PillNeutral
												if capName == "LookAtMyQuant" {
													pillStyle = PillAccent
												}
												Pill(capName, pillStyle, false)
											}
											if isMLXName && !isLAMQ {
												Pill("需 MLX-CUDA", PillAmber, false)
											}
											ui.Spacer()
											if item.Pulls != "" {
												ui.Text(item.Pulls).Style(Faint, Tabular)
											}
										})

										if item.Description != "" {
											ui.Text(item.Description).Style(Muted)
										}

										ui.Row().Style(RowGap8, s.Wrap(true)).Children(func() {
											if isLAMQ {
												repoName := item.Name
												ui.Dynamic(func() {
													if isModelInstalled(st.LAMQModels.Get(), repoName) {
														Pill("已下载 (LookAtMyQuant)", PillGreen, true)
													} else {
														IconBtn(IconDownload, "下载到 LookAtMyQuant", BtnGhost, func() {
															pullModelWithProvider(mgr, st, post, nav, "lamq", repoName)
														}).Disabled(st.Busy)
													}
												})
											} else if isHFGGUF {
												if len(item.Sizes) == 0 {
													fullTag := "hf.co/" + item.Name
													ui.Dynamic(func() {
														if isModelInstalled(st.LocalModels.Get(), fullTag) {
															Pill("已安装 (Ollama)", PillGreen, true)
														} else {
															IconBtn(IconDownload, "通过 Ollama 拉取", BtnGhost, func() {
																pullModelWithProvider(mgr, st, post, nav, "ollama", fullTag)
															}).Disabled(st.Busy)
														}
													})
												} else {
													for _, sz := range item.Sizes {
														qTag := sz
														fullTag := "hf.co/" + item.Name + ":" + qTag
														ui.Dynamic(func() {
															if isModelInstalled(st.LocalModels.Get(), fullTag) {
																Pill(qTag+" · 已安装", PillGreen, true)
																return
															}
															IconBtn(IconDownload, "Ollama 拉取 "+qTag, BtnChip, func() {
																pullModelWithProvider(mgr, st, post, nav, "ollama", fullTag)
															}).Disabled(st.Busy)
														})
													}
												}
											} else if !isHF && len(item.Sizes) == 0 {
												fullTag := item.Name
												ui.Dynamic(func() {
													if isModelInstalled(st.LocalModels.Get(), fullTag) {
														Pill("已安装 "+fullTag, PillGreen, true)
													} else {
														IconBtn(IconDownload, "拉取 "+fullTag, BtnGhost, func() {
															pullModelWithProvider(mgr, st, post, nav, "ollama", fullTag)
														}).Disabled(st.Busy)
													}
												})
											} else {
												for _, sz := range item.Sizes {
													sizeTag := sz
													fullTag := item.Name + ":" + sizeTag
													if sizeTag == "latest" {
														fullTag = item.Name
													}
													fitLvl, fitLabel := ollama.EstimateVRAMFit(sizeTag, st.TotalVRAMMB)
													ui.Dynamic(func() {
														if isModelInstalled(st.LocalModels.Get(), fullTag) {
															Pill(sizeTag+" · 已安装", PillGreen, true)
															return
														}
														dotCol := fitDotColor(fitLvl)
														ui.ButtonBase().
															Label("拉取 " + fullTag).
															Disabled(st.Busy).
															Style(BtnChip).
															OnClick(func() {
																pullModelWithProvider(mgr, st, post, nav, "ollama", fullTag)
															}).
															Children(func() {
																ui.Box().Style(s.Width(6), s.Height(6), s.Radius(999), s.Background(dotCol))
																ui.Text(fmt.Sprintf("%s · %s", sizeTag, fitLabel))
															})
													})
												}
											}
										})
									})
								})
							})
						})

						// Curated recommendations (switches between Ollama 12GB GGUF and HuggingFace LookAtMyQuant)
						ui.Show(func() bool { return len(st.Results.Get()) == 0 }, func() {
							ui.Dynamic(func() {
								if st.ExploreSource.Get() == 1 {
									ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
										SectionHeader(
											"HuggingFace · LookAtMyQuant 精选",
											"冷热专家分层极限量化模型，支持断点续传下载并由内置 LookAtMyQuant CUDA 引擎运行",
											nil,
										)
										ui.Column().Style(CardTight).Children(func() {
											cat := mgr.Catalog()
											if cat != nil {
												for i, rm := range cat.LAMQ.RecommendedModels {
													repoID, label, reqVRAM := rm.ID, rm.Label, rm.VRAMMB
													if i > 0 {
														RowDivider()
													}
													ui.Row().Style(s.Width(s.Fill), s.Padding(13, 18), s.Gap(14), s.Align(s.Center), s.Hover(s.Background(ColCardHover))).Children(func() {
														ui.Column().Style(ColGap4, Grow1).Children(func() {
															ui.Row().Style(RowGap8, s.Wrap(true)).Children(func() {
																ui.Text(repoID).Style(MonoSmall, s.FontWeight(s.Semibold))
																Pill("LookAtMyQuant", PillAccent, false)
																avail := int(st.TotalVRAMMB)
																switch {
																case reqVRAM <= int(float64(avail)*0.88):
																	Pill("全显存流畅", PillGreen, true)
																case reqVRAM <= int(float64(avail)*1.45):
																	Pill("需内存卸载", PillAmber, true)
																default:
																	Pill("高显存需求", PillRose, true)
																}
																ui.Text(fmt.Sprintf("峰值约 %.1f GB", float64(reqVRAM)/1024.0)).Style(Faint, Tabular)
															})
															ui.Text(label).Style(Muted)
														})
														ui.Dynamic(func() {
															if isModelInstalled(st.LAMQModels.Get(), repoID) {
																Pill("已下载", PillGreen, true)
															} else {
																IconBtn(IconDownload, "下载", BtnGhost, func() {
																	pullModelWithProvider(mgr, st, post, nav, "lamq", repoID)
																}).Disabled(st.Busy)
															}
														})
													})
												}
											}
										})
									})
									return
								}

								ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
									SectionHeader(
										"精选推荐",
										fmt.Sprintf("已根据本机 %.0f GB 显存评估流畅度，均为 Windows 兼容 GGUF 模型", vramGB),
										nil,
									)

									ui.Column().Style(CardTight).Children(func() {
										cat := mgr.Catalog()
										if cat != nil {
											for i, rm := range cat.Ollama.RecommendedModels12GB {
												modelID, label, reqVRAM := rm.ID, rm.Label, rm.VRAMMB
												if i > 0 {
													RowDivider()
												}
												ui.Row().Style(s.Width(s.Fill), s.Padding(13, 18), s.Gap(14), s.Align(s.Center), s.Hover(s.Background(ColCardHover))).Children(func() {
													ui.Column().Style(ColGap4, Grow1).Children(func() {
														ui.Row().Style(RowGap8).Children(func() {
															ui.Text(modelID).Style(MonoSmall, s.FontWeight(s.Semibold))
															avail := int(st.TotalVRAMMB)
															switch {
															case reqVRAM <= avail/3:
																Pill("极速轻量", PillGreen, true)
															case reqVRAM <= int(float64(avail)*0.88):
																Pill("全显存流畅", PillGreen, true)
															case reqVRAM <= int(float64(avail)*1.45):
																Pill("需内存卸载", PillAmber, true)
															default:
																Pill("超出显存", PillRose, true)
															}
															ui.Text(fmt.Sprintf("约 %.1f GB", float64(reqVRAM)/1024.0)).Style(Faint, Tabular)
														})
														ui.Text(label).Style(Muted)
													})
													ui.Dynamic(func() {
														if isModelInstalled(st.LocalModels.Get(), modelID) {
															Pill("已安装", PillGreen, true)
														} else {
															IconBtn(IconDownload, "拉取", BtnGhost, func() {
																pullModelWithProvider(mgr, st, post, nav, "ollama", modelID)
															}).Disabled(st.Busy)
														}
													})
												})
											}
										}
									})
								})
							})
						})

						// Smart URL / HF Repo / Ollama Tag pull
						submitSmartPull := func() {
							raw := strings.TrimSpace(st.CustomTag.Peek())
							if raw == "" {
								nav.Toast(ToastWarning, "请输入 Ollama Tag 或 HuggingFace 链接/仓库名")
								return
							}
							prefer := "ollama"
							if st.ExploreSource.Peek() == 1 {
								prefer = "lamq"
							}
							provID, targetID := lamq.ResolveModelPullTarget(raw, prefer)
							pullModelWithProvider(mgr, st, post, nav, provID, targetID)
						}
						ui.Row().Style(Card, RowGap10).Children(func() {
							ui.Icon(IconBox).Style(s.Width(16), s.Height(16), s.TextColor(ColInkMuted))
							ui.TextInput(st.CustomTag).
								Placeholder("粘贴 HuggingFace 链接/仓库名（自动识别 LookAtMyQuant / GGUF）或输入 Ollama Tag，如 qwen3.5:9b").
								OnSubmit(submitSmartPull).
								Style(Grow1)
							IconBtn(IconDownload, "智能拉取", BtnGhost, submitSmartPull).Disabled(st.Busy)
						})
					})
				},

				// Sub-tab 1: Collapsible Installed Local Models (Ollama + Immich ML + Vision + Whisper)
				func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
						// Filter + Collapse-All + Total Disk Footprint Bar
						ui.Row().Style(RowGap8).Children(func() {
							ui.SearchField(st.LocalFilter).Placeholder("筛选已安装的本地模型或视觉/语音缓存...").Style(Grow1)
							ui.Show(st.LoadingLocal, func() {
								ui.Spinner().Style(s.TextColor(ColInkMuted))
							})
							ui.Text(func() string {
								count := len(st.LocalModels.Get()) + len(st.LAMQModels.Get()) + len(st.ImmichModels.Get()) + len(st.VisionModels.Get()) + len(st.WhisperModels.Get())
								var total int64
								for _, m := range st.LocalModels.Get() {
									total += m.SizeBytes
								}
								for _, m := range st.LAMQModels.Get() {
									total += m.SizeBytes
								}
								for _, m := range st.ImmichModels.Get() {
									total += m.SizeBytes
								}
								for _, m := range st.VisionModels.Get() {
									total += m.SizeBytes
								}
								for _, m := range st.WhisperModels.Get() {
									total += m.SizeBytes
								}
								return fmt.Sprintf("%d 项 · %s", count, formatModelSize(total))
							}).Style(MonoMuted, s.Padding(5, 10), s.Radius(999), s.Background(ColCard), s.BorderWidth(1), s.BorderColor(ColHairline))

							IconBtnDynamic(
								func() *ui.SVG {
									if anyExpanded() {
										return IconChevronRight
									}
									return IconChevronDown
								},
								func() string {
									if anyExpanded() {
										return "全部折叠"
									}
									return "全部展开"
								},
								BtnGhost,
								func() {
									next := !anyExpanded()
									st.OpenOllama.Set(next)
									st.OpenLAMQ.Set(next)
									st.OpenImmich.Set(next)
									st.OpenVision.Set(next)
									st.OpenWhisper.Set(next)
								},
							)

							IconBtn(IconRefresh, "刷新", BtnGhost, func() {
								RefreshLocalModels(mgr, st, post)
							})
						})

						// Smart Empty State
						ui.Show(func() bool {
							return !st.LoadingLocal.Get() && len(filteredLocal.Get()) == 0 && len(filteredLAMQ.Get()) == 0 && len(filteredImmich.Get()) == 0 && len(filteredVision.Get()) == 0 && len(filteredWhisper.Get()) == 0
						}, func() {
							ui.Dynamic(func() {
								if !st.OllamaOnline.Get() {
									EmptyStateCard(
										IconAlertCircle,
										"未能连接到 Ollama 引擎",
										"Ollama 当前可能未启动，启动后即可列出和管理本地大模型。",
										func() {
											IconBtn(IconCpu, "前往引擎页启动", BtnPrimary, func() { nav.GoEngines() })
											IconBtn(IconRefresh, "重试", BtnGhost, func() { RefreshLocalModels(mgr, st, post) })
										},
									)
								} else if strings.TrimSpace(st.LocalFilter.Get()) != "" {
									EmptyStateCard(
										IconSearch,
										"没有匹配的本地模型",
										"试试换个关键词，或清空筛选条件。",
										func() {
											IconBtn(IconX, "清空筛选", BtnGhost, func() { st.LocalFilter.Set("") })
										},
									)
								} else {
									EmptyStateCard(
										IconBox,
										"尚未下载本地模型",
										"前往“发现模型”挑选适合当前显存的模型一键拉取。",
										func() {
											IconBtn(IconSparkles, "去发现模型", BtnPrimary, func() { st.SubTab.Set(0) })
										},
									)
								}
							})
						})

						// Group 1: Ollama local models (collapsible)
						renderCollapsibleGroup(
							"Ollama 大模型",
							"支持指定为 System One 纯 CPU 路由决策模型",
							st.OpenOllama,
							filteredLocal,
							func(items []providers.ModelInfo) {
								decModel := mgr.Config().Providers.Decision.Model
								for i, m := range items {
									modelName := m.Name
									modelBytes := m.SizeBytes
									loaded := m.LoadedVRAM
									if i > 0 {
										RowDivider()
									}
									ui.Row().Style(
										s.Width(s.Fill),
										s.Padding(12, 18),
										s.Gap(12),
										s.Align(s.Center),
										s.Hover(s.Background(ColCardHover)),
									).Children(func() {
										ui.Text(modelName).Style(MonoSmall, s.FontWeight(s.Semibold), Grow1)
										ui.Text(formatModelSize(modelBytes)).Style(MonoMuted)
										if loaded {
											Pill("显存中", PillGreen, true)
										}
										if strings.EqualFold(decModel, modelName) {
											Pill("决策模型", PillAccent, true)
										} else {
											IconBtn(IconCpu, "设为决策", BtnGhost, func() {
												err := mgr.UpdateConfig(func(c *config.Config) {
													c.Providers.Decision.Mode = "ollama"
													c.Providers.Decision.Model = modelName
													c.Providers.Decision.ForceCPU = true
												})
												if err != nil {
													nav.Toast(ToastError, "设置失败", err.Error())
												} else {
													nav.Toast(ToastSuccess, "已设为决策模型", modelName+"（纯 CPU 推理）")
													RefreshLocalModels(mgr, st, post)
												}
											})
										}
										IconBtn(IconTrash, "删除", BtnDanger, func() {
											st.PendingDel.Set(pendingDelete{
												ProviderID: "ollama",
												Name:       modelName,
												SizeLabel:  formatModelSize(modelBytes),
												IsCache:    false,
											})
											st.ConfirmOpen.Set(true)
										}).Disabled(st.Busy)
									})
								}
							},
						)

						// Group 1b: LookAtMyQuant HuggingFace models (collapsible)
						renderCollapsibleGroup(
							"LookAtMyQuant 模型 (HuggingFace)",
							"极限冷热分层量化模型，可一键设为 LookAtMyQuant 引擎当前启动模型",
							st.OpenLAMQ,
							filteredLAMQ,
							func(items []providers.ModelInfo) {
								activeLAMQ := mgr.Config().Providers.LAMQ.Model
								for i, m := range items {
									repoName := m.Name
									modelBytes := m.SizeBytes
									loaded := m.LoadedVRAM
									if i > 0 {
										RowDivider()
									}
									ui.Row().Style(
										s.Width(s.Fill),
										s.Padding(12, 18),
										s.Gap(12),
										s.Align(s.Center),
										s.Hover(s.Background(ColCardHover)),
									).Children(func() {
										ui.Text(repoName).Style(MonoSmall, s.FontWeight(s.Semibold), Grow1)
										ui.Text(formatModelSize(modelBytes)).Style(MonoMuted)
										if loaded {
											Pill("运行中", PillGreen, true)
										}
										if strings.EqualFold(activeLAMQ, repoName) {
											Pill("当前模型", PillAccent, true)
										} else {
											IconBtn(IconZap, "设为当前", BtnGhost, func() {
												err := mgr.UpdateConfig(func(c *config.Config) {
													c.Providers.LAMQ.Model = repoName
												})
												if err != nil {
													nav.Toast(ToastError, "设置失败", err.Error())
													return
												}
												nav.Toast(ToastSuccess, "已切换 LookAtMyQuant 默认模型", repoName)
												if mgr.IsProviderEnabled("lamq") {
													go func() {
														_ = mgr.StopProvider(context.Background(), "lamq")
														_ = mgr.StartProvider(context.Background(), "lamq")
														RefreshLocalModels(mgr, st, post)
													}()
												} else {
													RefreshLocalModels(mgr, st, post)
												}
											})
										}
										IconBtn(IconTrash, "删除", BtnDanger, func() {
											st.PendingDel.Set(pendingDelete{
												ProviderID: "lamq",
												Name:       repoName,
												SizeLabel:  formatModelSize(modelBytes),
												IsCache:    false,
											})
											st.ConfirmOpen.Set(true)
										}).Disabled(st.Busy)
									})
								}
							},
						)

						// Groups 2-4: Collapsible Cache Sections
						renderCacheRows := func(providerID string) func([]providers.ModelInfo) {
							return func(list []providers.ModelInfo) {
								for i, m := range list {
									cacheName := m.Name
									cacheBytes := m.SizeBytes
									if i > 0 {
										RowDivider()
									}
									ui.Row().Style(
										s.Width(s.Fill),
										s.Padding(12, 18),
										s.Gap(12),
										s.Align(s.Center),
										s.Hover(s.Background(ColCardHover)),
									).Children(func() {
										ui.Text(cacheName).Style(MonoSmall, Grow1)
										ui.Text(formatModelSize(cacheBytes)).Style(MonoMuted)
										IconBtn(IconTrash, "清除", BtnDanger, func() {
											st.PendingDel.Set(pendingDelete{
												ProviderID: providerID,
												Name:       cacheName,
												SizeLabel:  formatModelSize(cacheBytes),
												IsCache:    true,
											})
											st.ConfirmOpen.Set(true)
										}).Disabled(st.Busy)
									})
								}
							}
						}

						renderCollapsibleGroup("Immich ML 视觉缓存", "相册人脸识别与 CLIP 语义检索权重", st.OpenImmich, filteredImmich, renderCacheRows("immich_ml"))
						renderCollapsibleGroup("Vision ONNX 缓存", "图像标签与角色识别模型缓存", st.OpenVision, filteredVision, renderCacheRows("vision"))
						renderCollapsibleGroup("Whisper 语音缓存", "本地音频转写与字幕生成模型缓存", st.OpenWhisper, filteredWhisper, renderCacheRows("whisper"))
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

func fitDotColor(lvl ollama.VRAMFitLevel) s.Color {
	switch lvl {
	case ollama.VRAMFitLight, ollama.VRAMFitSmooth:
		return ColGreen
	case ollama.VRAMFitOffload:
		return ColAmber
	case ollama.VRAMFitTooBig:
		return ColRose
	default:
		return ColInkFaint
	}
}

func pullModelWithProvider(mgr *core.Manager, st *ModelsState, post func(func()), nav *NavActions, providerID, modelID string) {
	if providerID == "" {
		providerID = "ollama"
	}
	st.Busy.Set(true)
	st.PullingProvider.Set(providerID)
	st.PullingTag.Set(modelID)
	engineLabel := "Ollama"
	if providerID == "lamq" {
		engineLabel = "LookAtMyQuant"
	}
	st.Progress.Set(fmt.Sprintf("正在通过 %s 拉取 %s...", engineLabel, modelID))
	st.ProgressPct.Set(0)
	go func() {
		err := mgr.PullModel(context.Background(), providerID, modelID)
		post(func() {
			st.Busy.Set(false)
			st.PullingTag.Set("")
			st.Progress.Set("")
			if errors.Is(err, context.Canceled) {
				nav.Toast(ToastWarning, "已取消下载", modelID)
			} else if err != nil {
				fe := core.TranslateError(err)
				nav.Toast(ToastError, fe.Title, fe.Detail)
			} else {
				nav.Toast(ToastSuccess, "模型拉取完成", modelID)
			}
			RefreshLocalModels(mgr, st, post)
		})
	}()
}
