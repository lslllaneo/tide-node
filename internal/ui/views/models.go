package views

import (
	"context"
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
	DownloadTasks   *ui.Signal[[]core.DownloadTask]
	Progress        *ui.Signal[string]
	ProgressPct     *ui.Signal[float64]
	PullingTag      *ui.Signal[string]
	PullingProvider *ui.Signal[string]
	Busy            *ui.Signal[bool]
	TotalVRAMMB     uint64
	GPUName         string

	// Collapsible state for each installed model/cache group
	OpenSystemOne *ui.Signal[bool]
	OpenOllama    *ui.Signal[bool]
	OpenLAMQ      *ui.Signal[bool]
	OpenImmich    *ui.Signal[bool]
	OpenVision    *ui.Signal[bool]
	OpenWhisper   *ui.Signal[bool]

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
		DownloadTasks:   ui.NewSignalFunc(mgr.DownloadTasks(), func(a, b []core.DownloadTask) bool { return false }),
		Progress:        ui.NewSignal(""),
		ProgressPct:     ui.NewSignal(0.0),
		PullingTag:      ui.NewSignal(""),
		PullingProvider: ui.NewSignal("ollama"),
		Busy:            ui.NewSignal(false),
		TotalVRAMMB:     vram,
		GPUName:         g.Name,
		OpenSystemOne:   ui.NewSignal(true),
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
			st.DownloadTasks.Set(mgr.DownloadTasks())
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
		return st.OpenSystemOne.Get() || st.OpenOllama.Get() || st.OpenLAMQ.Get() || st.OpenImmich.Get() || st.OpenVision.Get() || st.OpenWhisper.Get()
	}

	taskStatusFor := func(providerID, modelID string) (core.DownloadTask, bool) {
		target := strings.ToLower(strings.TrimSpace(modelID))
		for _, t := range st.DownloadTasks.Get() {
			if !strings.EqualFold(t.ProviderID, providerID) {
				continue
			}
			tn := strings.ToLower(strings.TrimSpace(t.ModelID))
			if tn == target || tn == target+":latest" || strings.TrimSuffix(tn, ":latest") == target {
				if t.Status != core.DownloadCompleted {
					return t, true
				}
			}
		}
		return core.DownloadTask{}, false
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

			// Multi-Model Download Queue Card (supports concurrent chunked download, queue, pause, resume & cancel)
			ui.Show(func() bool { return len(st.DownloadTasks.Get()) > 0 }, func() {
				ui.Column().Style(CardTight).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Padding(11, 16), s.Gap(10), s.Align(s.Center)).Children(func() {
						IconSquare(IconDownload, ColIconBg, ColIconFg, 28)
						ui.Column().Style(s.Gap(1), Grow1).Children(func() {
							ui.Text(func() string {
								tasks := st.DownloadTasks.Get()
								active, queued, paused := 0, 0, 0
								for _, t := range tasks {
									switch t.Status {
									case core.DownloadRunning:
										active++
									case core.DownloadQueued:
										queued++
									case core.DownloadPaused:
										paused++
									}
								}
								return fmt.Sprintf("下载队列（共 %d 项 · 下载中 %d · 排队 %d · 已暂停 %d）", len(tasks), active, queued, paused)
							}).Style(BodyMed)
							ui.Text("支持多模型排队、6 线程分块加速、随时暂停断点续传与 SHA256 完整性校验").Style(Faint)
						})
						IconBtn(IconTrash, "清理已完成", BtnSubtle, func() {
							mgr.ClearFinishedDownloads()
							st.DownloadTasks.Set(mgr.DownloadTasks())
						})
					})

					RowDivider()

					ui.Dynamic(func() {
						tasks := st.DownloadTasks.Get()
						for i, task := range tasks {
							t := task
							if i > 0 {
								RowDivider()
							}
							engineBadge := "Ollama"
							if t.ProviderID == "lamq" {
								engineBadge = "LookAtMyQuant"
							}
							statusKind := PillNeutral
							statusLabel := "排队中"
							switch t.Status {
							case core.DownloadRunning:
								statusKind = PillAccent
								statusLabel = fmt.Sprintf("下载中 %.0f%%", t.Percent)
							case core.DownloadPaused:
								statusKind = PillAmber
								statusLabel = fmt.Sprintf("已暂停 %.0f%%", t.Percent)
							case core.DownloadCompleted:
								statusKind = PillGreen
								statusLabel = "已完成"
							case core.DownloadFailed:
								statusKind = PillRose
								statusLabel = "失败"
							}
							ui.Column().Style(s.Width(s.Fill), s.Padding(11, 16), s.Gap(7)).Children(func() {
								ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
									ui.Text(t.ModelID).Style(MonoSmall, s.FontWeight(s.Semibold), Grow1, s.SingleLine(true))
									Pill(engineBadge, PillNeutral, false)
									Pill(statusLabel, statusKind, t.Status == core.DownloadRunning || t.Status == core.DownloadPaused)

									switch t.Status {
									case core.DownloadRunning:
										IconBtn(IconPause, "暂停", BtnGhost, func() {
											mgr.PauseModelDownload(t.ID)
											st.DownloadTasks.Set(mgr.DownloadTasks())
											nav.Toast(ToastInfo, "已暂停下载", t.ModelID+"（已保留断点分片）")
										})
										IconBtn(IconX, "取消", BtnDanger, func() {
											mgr.CancelModelDownload(t.ID)
											st.DownloadTasks.Set(mgr.DownloadTasks())
											nav.Toast(ToastWarning, "已取消下载", t.ModelID)
										})
									case core.DownloadPaused:
										IconBtn(IconPlay, "继续", BtnSoftAccent, func() {
											mgr.ResumeModelDownload(t.ID)
											st.DownloadTasks.Set(mgr.DownloadTasks())
											nav.Toast(ToastSuccess, "已恢复下载", t.ModelID)
										})
										IconBtn(IconX, "取消", BtnDanger, func() {
											mgr.CancelModelDownload(t.ID)
											st.DownloadTasks.Set(mgr.DownloadTasks())
										})
									case core.DownloadQueued:
										IconBtn(IconPause, "暂停", BtnGhost, func() {
											mgr.PauseModelDownload(t.ID)
											st.DownloadTasks.Set(mgr.DownloadTasks())
										})
										IconBtn(IconX, "移出", BtnDanger, func() {
											mgr.CancelModelDownload(t.ID)
											st.DownloadTasks.Set(mgr.DownloadTasks())
										})
									case core.DownloadFailed:
										IconBtn(IconRotateCw, "重试", BtnSoftAccent, func() {
											mgr.ResumeModelDownload(t.ID)
											st.DownloadTasks.Set(mgr.DownloadTasks())
										})
										IconBtn(IconX, "移除", BtnSubtle, func() {
											mgr.CancelModelDownload(t.ID)
											st.DownloadTasks.Set(mgr.DownloadTasks())
										})
									case core.DownloadCompleted:
										IconBtn(IconX, "移除", BtnSubtle, func() {
											mgr.CancelModelDownload(t.ID)
											st.DownloadTasks.Set(mgr.DownloadTasks())
										})
									}
								})
								if t.Status == core.DownloadRunning || t.Status == core.DownloadPaused {
									pct := t.Percent
									MetricBar(func() float64 { return pct / 100.0 }, 5)
								}
								if t.Message != "" {
									ui.Text(t.Message).Style(Faint, s.SingleLine(true))
								}
							})
						}
					})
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
													} else if tk, ok := taskStatusFor("lamq", repoName); ok {
														if tk.Status == core.DownloadPaused {
															IconBtn(IconPlay, fmt.Sprintf("继续 %.0f%%", tk.Percent), BtnSoftAccent, func() {
																mgr.ResumeModelDownload(tk.ID)
																st.DownloadTasks.Set(mgr.DownloadTasks())
															})
														} else {
															Pill("队列中", PillAccent, true)
														}
													} else {
														IconBtn(IconDownload, "加入下载队列", BtnGhost, func() {
															pullModelWithProvider(mgr, st, post, nav, "lamq", repoName)
														})
													}
												})
											} else if isHFGGUF {
												if len(item.Sizes) == 0 {
													fullTag := "hf.co/" + item.Name
													ui.Dynamic(func() {
														if isModelInstalled(st.LocalModels.Get(), fullTag) {
															Pill("已安装 (Ollama)", PillGreen, true)
														} else if _, ok := taskStatusFor("ollama", fullTag); ok {
															Pill("队列中", PillAccent, true)
														} else {
															IconBtn(IconDownload, "加入队列 (Ollama)", BtnGhost, func() {
																pullModelWithProvider(mgr, st, post, nav, "ollama", fullTag)
															})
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
															if _, ok := taskStatusFor("ollama", fullTag); ok {
																Pill(qTag+" · 队列中", PillAccent, true)
																return
															}
															IconBtn(IconDownload, "拉取 "+qTag, BtnChip, func() {
																pullModelWithProvider(mgr, st, post, nav, "ollama", fullTag)
															})
														})
													}
												}
											} else if !isHF && len(item.Sizes) == 0 {
												fullTag := item.Name
												ui.Dynamic(func() {
													if isModelInstalled(st.LocalModels.Get(), fullTag) {
														Pill("已安装 "+fullTag, PillGreen, true)
													} else if _, ok := taskStatusFor("ollama", fullTag); ok {
														Pill("队列中", PillAccent, true)
													} else {
														IconBtn(IconDownload, "拉取 "+fullTag, BtnGhost, func() {
															pullModelWithProvider(mgr, st, post, nav, "ollama", fullTag)
														})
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
														if _, ok := taskStatusFor("ollama", fullTag); ok {
															Pill(sizeTag+" · 队列中", PillAccent, true)
															return
														}
														dotCol := fitDotColor(fitLvl)
														ui.ButtonBase().
															Label("拉取 " + fullTag).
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
															} else if tk, ok := taskStatusFor("lamq", repoID); ok {
																if tk.Status == core.DownloadPaused {
																	IconBtn(IconPlay, fmt.Sprintf("继续 %.0f%%", tk.Percent), BtnSoftAccent, func() {
																		mgr.ResumeModelDownload(tk.ID)
																		st.DownloadTasks.Set(mgr.DownloadTasks())
																	})
																} else {
																	Pill("队列中", PillAccent, true)
																}
															} else {
																IconBtn(IconDownload, "下载", BtnGhost, func() {
																	pullModelWithProvider(mgr, st, post, nav, "lamq", repoID)
																})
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
														} else if tk, ok := taskStatusFor("ollama", modelID); ok {
															if tk.Status == core.DownloadPaused {
																IconBtn(IconPlay, fmt.Sprintf("继续 %.0f%%", tk.Percent), BtnSoftAccent, func() {
																	mgr.ResumeModelDownload(tk.ID)
																	st.DownloadTasks.Set(mgr.DownloadTasks())
																})
															} else {
																Pill("队列中", PillAccent, true)
															}
														} else {
															IconBtn(IconDownload, "拉取", BtnGhost, func() {
																pullModelWithProvider(mgr, st, post, nav, "ollama", modelID)
															})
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
							IconBtn(IconDownload, "加入下载队列", BtnGhost, submitSmartPull)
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
									st.OpenSystemOne.Set(next)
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

						// Group 0: Dedicated System One Decision Model group (clearly separated from chat LLMs)
						ui.Column().Style(CardTight).Children(func() {
							ui.ButtonBase().
								Label("展开或折叠 System One 决策模型").
								Style(s.Of(
									s.Direction(s.Horizontal),
									s.Width(s.Fill),
									s.Padding(13, 18),
									s.Gap(10),
									s.Align(s.Center),
									s.Cursor(s.CursorPointer),
									s.Hover(s.Background(ColCardHover)),
								)).
								OnClick(func() { st.OpenSystemOne.Set(!st.OpenSystemOne.Peek()) }).
								Children(func() {
									ui.Icon(func() *ui.SVG {
										if st.OpenSystemOne.Get() {
											return IconChevronDown
										}
										return IconChevronRight
									}).Style(s.Width(15), s.Height(15), s.TextColor(ColInkMuted))
									ui.Column().Style(s.Gap(1), Grow1).Children(func() {
										ui.Text("System One 决策模型（暴露至 POST /v1/systemone）").Style(H2)
										ui.Text("支持同时配置多个决策模型：请求传 model 按名路由，不传则走「默认」模型；GET /v1/systemone/models 可查看列表").Style(Faint)
									})
									ui.Dynamic(func() {
										dc := mgr.Config().Providers.Decision
										decModels := dc.EffectiveModels()
										if len(decModels) > 0 {
											ui.Row().Style(RowGap6).Children(func() {
												Pill(fmt.Sprintf("%d 个模型", len(decModels)), PillNeutral, false)
												if dc.ForceCPU {
													Pill("CPU · 0 显存", PillAccent, true)
												} else {
													Pill("GPU 加速", PillGreen, true)
												}
											})
										} else {
											Pill("内置 CPU 规则", PillNeutral, false)
										}
									})
								})

							ui.Show(st.OpenSystemOne, func() {
								RowDivider()
								ui.Dynamic(func() {
									cfg := mgr.Config()
									dc := cfg.Providers.Decision
									decModels := dc.EffectiveModels()
									decDefault := dc.DefaultModel()
									decForceCPU := dc.ForceCPU
									if len(decModels) == 0 {
										ui.Row().Style(s.Width(s.Fill), s.Padding(12, 18), s.Gap(10), s.Align(s.Center)).Children(func() {
											ui.Column().Style(s.Gap(2), Grow1).Children(func() {
												ui.Row().Style(RowGap8).Children(func() {
													ui.Text("builtin-systemone-cpu").Style(MonoSmall, s.FontWeight(s.Semibold))
													Pill("内置规则 · CPU", PillGreen, true)
												})
												ui.Text("尚未添加开源决策模型，当前由内置 Go 规则引擎响应 /v1/systemone（可在下方 Ollama 列表中点击「加入决策」，支持添加多个）").Style(Faint)
											})
										})
										return
									}

									// Shared System One execution device bar (applies to all decision models)
									ui.Row().Style(s.Width(s.Fill), s.Padding(10, 18), s.Gap(8), s.Align(s.Center), s.Background(ColCardHover)).Children(func() {
										devDesc := "当前执行设备：纯 CPU（0 显存，绕过 GPU 并发锁）"
										nextForceCPU := false
										devBtnText := "统一切到 GPU"
										devBtnIcon := IconZap
										if !decForceCPU {
											devDesc = "当前执行设备：GPU 加速（通过 Ollama 调度并遵守并发锁）"
											nextForceCPU = true
											devBtnText = "统一切回 CPU"
											devBtnIcon = IconCpu
										}
										ui.Text(devDesc).Style(Faint, Grow1, s.SingleLine(true))
										IconBtn(devBtnIcon, devBtnText, s.Of(BtnSoftAccent, s.Padding(4, 10), s.FontSize(11)), func() {
											if err := mgr.SetDecisionDevice(nextForceCPU); err != nil {
												nav.Toast(ToastError, "切换失败", err.Error())
												return
											}
											if nextForceCPU {
												nav.Toast(ToastSuccess, "决策模型已切回纯 CPU", "0 显存占用，绕过 GPU 并发锁")
											} else {
												nav.Toast(ToastSuccess, "决策模型已切至 GPU", "通过 Ollama GPU 加速")
											}
											RefreshLocalModels(mgr, st, post)
										}).Tooltip("即时切换 System One 决策模型的执行设备（CPU / GPU）")
										if len(decModels) > 1 {
											IconBtn(IconX, "全部移出", s.Of(BtnGhost, s.Padding(4, 9), s.FontSize(11)), func() {
												if err := mgr.ClearDecisionModel(); err != nil {
													nav.Toast(ToastError, "清空失败", err.Error())
													return
												}
												nav.Toast(ToastInfo, "已清空决策模型列表", "模型已移回下方 Ollama 列表，System One 恢复内置规则")
												RefreshLocalModels(mgr, st, post)
											}).Tooltip("将所有决策模型移回普通 Ollama 列表")
										}
									})

									localList := st.LocalModels.Get()
									for idx, dm := range decModels {
										modelName := dm
										isDefault := strings.EqualFold(modelName, decDefault) ||
											strings.EqualFold(strings.TrimSuffix(modelName, ":latest"), strings.TrimSuffix(decDefault, ":latest"))

										var matched *providers.ModelInfo
										for _, item := range localList {
											if strings.EqualFold(item.Name, modelName) ||
												strings.EqualFold(strings.TrimSuffix(item.Name, ":latest"), strings.TrimSuffix(modelName, ":latest")) {
												cp := item
												matched = &cp
												break
											}
										}

										RowDivider()
										_ = idx
										ui.Row().Style(s.Width(s.Fill), s.Padding(12, 18), s.Gap(10), s.Align(s.Center), s.Hover(s.Background(ColCardHover))).Children(func() {
											ui.Column().Style(s.Gap(2), Grow1).Children(func() {
												ui.Row().Style(RowGap8, s.Wrap(true)).Children(func() {
													ui.Text(modelName).Style(MonoSmall, s.FontWeight(s.Semibold))
													if isDefault {
														Pill("默认", PillAccent, true)
													} else {
														Pill("备选", PillNeutral, false)
													}
													if matched != nil && matched.LoadedVRAM {
														if matched.VRAMUsedMB > 0 {
															Pill(fmt.Sprintf("GPU 运行中 · %.1fGB", float64(matched.VRAMUsedMB)/1024.0), PillGreen, true)
														} else {
															Pill("CPU 运行中", PillBlue, true)
														}
													} else {
														Pill("已就绪 · 按需加载", PillGreen, false)
													}
												})
												sizeHint := "已配置"
												if matched != nil {
													sizeHint = "占用 " + formatModelSize(matched.SizeBytes)
												}
												routeHint := fmt.Sprintf(`请求传 "model": "%s"`, modelName)
												if isDefault {
													routeHint = fmt.Sprintf(`默认响应 POST /v1/systemone（或显式传 "model": "%s"）`, modelName)
												}
												ui.Text(fmt.Sprintf("%s · %s", sizeHint, routeHint)).Style(Faint, s.SingleLine(true))
											})

											if !isDefault {
												IconBtn(IconSparkles, "设为默认", BtnSoftAccent, func() {
													if err := mgr.SetDefaultDecisionModel(modelName); err != nil {
														nav.Toast(ToastError, "设置默认失败", err.Error())
														return
													}
													nav.Toast(ToastSuccess, "已设为默认决策模型", modelName+" 将响应未指定 model 的请求")
													RefreshLocalModels(mgr, st, post)
												}).Tooltip("设为 /v1/systemone 未传 model 时的默认决策模型")
											}

											CopyBtn(IconCopy, "复制名", "复制决策模型名称", BtnSubtle, func() string { return modelName }, "已复制模型名 "+modelName)

											if matched != nil && matched.LoadedVRAM {
												IconBtn(IconStop, "卸载", BtnGhost, func() {
													st.Busy.Set(true)
													go func() {
														err := mgr.UnloadModel(context.Background(), "ollama", modelName)
														post(func() {
															st.Busy.Set(false)
															if err != nil {
																nav.Toast(ToastError, "卸载失败", err.Error())
															} else {
																nav.Toast(ToastSuccess, "已卸载 "+modelName)
															}
															RefreshLocalModels(mgr, st, post)
														})
													}()
												}).Disabled(st.Busy)
											}

											IconBtn(IconX, "移出决策", BtnGhost, func() {
												if err := mgr.RemoveDecisionModel(modelName); err != nil {
													nav.Toast(ToastError, "移出失败", err.Error())
													return
												}
												nav.Toast(ToastInfo, "已移出决策模型组", modelName+" 已移回下方 Ollama 列表")
												RefreshLocalModels(mgr, st, post)
											}).Tooltip("从 System One 移出并放回普通 Ollama 模型列表")

											if matched != nil {
												delBytes := matched.SizeBytes
												IconBtn(IconTrash, "删除", BtnDanger, func() {
													st.PendingDel.Set(pendingDelete{
														ProviderID: "ollama",
														Name:       modelName,
														SizeLabel:  formatModelSize(delBytes),
														IsCache:    false,
													})
													st.ConfirmOpen.Set(true)
												}).Disabled(st.Busy)
											}
										})
									}
								})
							})
						})

						// Group 1: Regular Ollama LLMs (excludes models currently assigned to System One above)
						filteredRegularOllama := ui.NewMemoFunc(func() []providers.ModelInfo {
							dc := mgr.Config().Providers.Decision
							all := filteredLocal.Get()
							if len(dc.EffectiveModels()) == 0 {
								return all
							}
							out := make([]providers.ModelInfo, 0, len(all))
							for _, m := range all {
								if dc.HasModel(m.Name) {
									continue
								}
								out = append(out, m)
							}
							return out
						}, func(a, b []providers.ModelInfo) bool { return false })

						renderCollapsibleGroup(
							"Ollama 普通大模型（按开关开放至 POST /v1/*）",
							"打开左侧开关即对外开放至 /v1/models（收到请求按需加载），关闭则隐藏并释放显存；点击「加入决策」可添加到上方 System One 组（支持多个）",
							st.OpenOllama,
							filteredRegularOllama,
							func(items []providers.ModelInfo) {
								for i, m := range items {
									modelName := m.Name
									modelBytes := m.SizeBytes
									loaded := m.LoadedVRAM
									vramMB := m.VRAMUsedMB
									exposed := mgr.IsModelExposed("ollama", modelName)
									exposedSig := ui.NewSignal(exposed)
									if i > 0 {
										RowDivider()
									}
									ui.Row().Style(
										s.Width(s.Fill),
										s.Padding(12, 18),
										s.Gap(10),
										s.Align(s.Center),
										s.Hover(s.Background(ColCardHover)),
									).Children(func() {
										StyledSwitch(exposedSig, "开放 "+modelName+" 至 /v1/*", func(on bool) {
											go func() {
												err := mgr.SetModelExposed(context.Background(), "ollama", modelName, on)
												post(func() {
													if err != nil {
														exposedSig.Set(!on)
														nav.Toast(ToastError, "更新失败", err.Error())
													} else if on {
														nav.Toast(ToastSuccess, "已开启对外服务", modelName+" 已开放至 /v1")
													} else {
														nav.Toast(ToastInfo, "已关闭对外服务", modelName+" 已从 /v1 隐藏并释放显存")
													}
													RefreshLocalModels(mgr, st, post)
												})
											}()
										}).Tooltip(func() string {
											if exposed {
												return "点击关闭：从 /v1 隐藏并释放显存"
											}
											return "点击开启：将此模型开放至局域网 /v1 接口"
										})

										ui.Column().Style(s.Gap(2), Grow1).Children(func() {
											ui.Row().Style(RowGap8, s.Wrap(true)).Children(func() {
												ui.Text(modelName).Style(MonoSmall, s.FontWeight(s.Semibold))
												if loaded {
													if vramMB > 0 {
														Pill(fmt.Sprintf("GPU 运行中 · %.1fGB", float64(vramMB)/1024.0), PillGreen, true)
													} else {
														Pill("CPU 运行中", PillBlue, true)
													}
												} else if exposed {
													Pill("已开启 · 待命", PillGreen, false)
												} else {
													Pill("未开启", PillNeutral, false)
												}
											})
											subText := fmt.Sprintf("占用 %s · 仅本地存档（打开左侧开关可开放至 /v1）", formatModelSize(modelBytes))
											if exposed {
												subText = fmt.Sprintf("占用 %s · 已开放 /v1 · model: %s", formatModelSize(modelBytes), modelName)
											}
											ui.Text(subText).Style(Faint, s.SingleLine(true))
										})

										CopyBtn(IconCopy, "复制名", "复制 OpenAI API model 参数名", BtnSubtle, func() string { return modelName }, "已复制模型名 "+modelName)

										if loaded {
											IconBtn(IconStop, "卸载", BtnGhost, func() {
												st.Busy.Set(true)
												go func() {
													err := mgr.UnloadModel(context.Background(), "ollama", modelName)
													post(func() {
														st.Busy.Set(false)
														if err != nil {
															nav.Toast(ToastError, "卸载失败", err.Error())
														} else {
															nav.Toast(ToastSuccess, "已卸载 "+modelName)
														}
														RefreshLocalModels(mgr, st, post)
													})
												}()
											}).Disabled(st.Busy)
										}

										IconBtn(IconCpu, "加入决策", BtnGhost, func() {
											hadModels := len(mgr.Config().Providers.Decision.EffectiveModels()) > 0
											if err := mgr.AddDecisionModel(modelName, false); err != nil {
												nav.Toast(ToastError, "添加失败", err.Error())
											} else {
												hint := "已设为默认决策模型，可继续添加更多备选模型"
												if hadModels {
													hint = "已加入备选决策模型，可在上方设为默认或通过请求 model 参数调用"
												}
												nav.Toast(ToastSuccess, "已加入 System One 决策模型", modelName+"（"+hint+"）")
												RefreshLocalModels(mgr, st, post)
											}
										}).Tooltip("加入 System One 决策模型组（支持同时配置多个）")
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
							"LookAtMyQuant 模型 · HuggingFace（按开关开放至 POST /v1/*）",
							"打开开关即对外开放至 /v1/models（请求到达时自动切换加载），关闭则隐藏并释放显存",
							st.OpenLAMQ,
							filteredLAMQ,
							func(items []providers.ModelInfo) {
								cfg := mgr.Config()
								activeLAMQ := cfg.Providers.LAMQ.Model
								lamqEnabled := cfg.Providers.LAMQ.Enabled
								for i, m := range items {
									repoName := m.Name
									modelBytes := m.SizeBytes
									loaded := m.LoadedVRAM
									exposed := mgr.IsModelExposed("lamq", repoName)
									exposedSig := ui.NewSignal(exposed)
									if i > 0 {
										RowDivider()
									}
									ui.Row().Style(
										s.Width(s.Fill),
										s.Padding(12, 18),
										s.Gap(10),
										s.Align(s.Center),
										s.Hover(s.Background(ColCardHover)),
									).Children(func() {
										StyledSwitch(exposedSig, "开放 "+repoName+" 至 /v1/*", func(on bool) {
											go func() {
												err := mgr.SetModelExposed(context.Background(), "lamq", repoName, on)
												post(func() {
													if err != nil {
														exposedSig.Set(!on)
														nav.Toast(ToastError, "更新失败", err.Error())
													} else if on {
														nav.Toast(ToastSuccess, "已开启对外服务", repoName+" 已开放至 /v1")
													} else {
														nav.Toast(ToastInfo, "已关闭对外服务", repoName+" 已从 /v1 隐藏并释放显存")
													}
													RefreshLocalModels(mgr, st, post)
												})
											}()
										}).Tooltip(func() string {
											if exposed {
												return "点击关闭：从 /v1 隐藏并停止运行"
											}
											return "点击开启：将此模型开放至局域网 /v1 接口"
										})

										ui.Column().Style(s.Gap(2), Grow1).Children(func() {
											ui.Row().Style(RowGap8, s.Wrap(true)).Children(func() {
												ui.Text(repoName).Style(MonoSmall, s.FontWeight(s.Semibold))
												if loaded {
													Pill("运行中", PillGreen, true)
												} else if exposed && lamqEnabled {
													Pill("已开启 · 按需切换", PillGreen, false)
												} else if exposed {
													Pill("已开启 · 引擎未启用", PillAmber, false)
												} else {
													Pill("未开启", PillNeutral, false)
												}
												if strings.EqualFold(activeLAMQ, repoName) {
													Pill("默认模型", PillAccent, false)
												}
											})
											subText := fmt.Sprintf("占用 %s · 仅本地存档（打开左侧开关可开放至 /v1）", formatModelSize(modelBytes))
											if exposed {
												subText = fmt.Sprintf("占用 %s · 已开放 /v1 · model: %s", formatModelSize(modelBytes), repoName)
											}
											ui.Text(subText).Style(Faint, s.SingleLine(true))
										})

										CopyBtn(IconCopy, "复制名", "复制 OpenAI API model 参数名", BtnSubtle, func() string { return repoName }, "已复制模型名 "+repoName)

										if loaded {
											IconBtn(IconStop, "卸载", BtnGhost, func() {
												st.Busy.Set(true)
												go func() {
													err := mgr.UnloadModel(context.Background(), "lamq", repoName)
													post(func() {
														st.Busy.Set(false)
														if err != nil {
															nav.Toast(ToastError, "卸载失败", err.Error())
														} else {
															nav.Toast(ToastSuccess, "已停止并释放 "+repoName)
														}
														RefreshLocalModels(mgr, st, post)
													})
												}()
											}).Disabled(st.Busy)
										}

										if !strings.EqualFold(activeLAMQ, repoName) || !loaded {
											btnLbl := "设为当前"
											if strings.EqualFold(activeLAMQ, repoName) && lamqEnabled && !loaded {
												btnLbl = "立即加载"
											}
											IconBtn(IconZap, btnLbl, BtnGhost, func() {
												err := mgr.UpdateConfig(func(c *config.Config) {
													c.Providers.LAMQ.Model = repoName
												})
												if err != nil {
													nav.Toast(ToastError, "设置失败", err.Error())
													return
												}
												nav.Toast(ToastSuccess, "已设为 LookAtMyQuant 当前模型", repoName)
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

						// Groups 2-4: Collapsible Engine Internal Cache Sections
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

						renderCollapsibleGroup("Immich ML 内置缓存（/immich/{key}/*）", "相册人脸识别与 CLIP 语义检索权重，由引擎按需自动下载和释放", st.OpenImmich, filteredImmich, renderCacheRows("immich_ml"))
						renderCollapsibleGroup("Vision ONNX 内置缓存（/v1/vision/analyze）", "图像标签与动漫角色识别权重，由引擎按需自动下载和释放", st.OpenVision, filteredVision, renderCacheRows("vision"))
						renderCollapsibleGroup("Whisper 语音内置缓存（/v1/audio/transcriptions）", "本地音频转写与字幕模型权重，由引擎按需自动下载和释放", st.OpenWhisper, filteredWhisper, renderCacheRows("whisper"))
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
	_, alreadyActive := mgr.EnqueueModelDownload(providerID, modelID)
	st.DownloadTasks.Set(mgr.DownloadTasks())
	if alreadyActive {
		nav.Toast(ToastInfo, "已在下载队列中", modelID)
	} else {
		nav.Toast(ToastSuccess, "已加入下载队列", modelID+"（支持排队、暂停与断点续传）")
	}
}
