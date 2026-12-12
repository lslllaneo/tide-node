package views

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"tide-node/internal/core"
)

// LogsState holds reactive signals for the searchable, pausable virtualized log viewer.
type LogsState struct {
	ViewMode    *ui.Signal[int] // 0: 结构化列表, 1: 纯文本视图
	Filter      *ui.Signal[string]
	Query       *ui.Signal[string]
	Paused      *ui.Signal[bool]
	Logs        *ui.Signal[[]core.LogEntry]
	PlainText   *ui.Signal[string]
	SelectedSeq *ui.Signal[uint64]
	SelectedLog *ui.Signal[string]
}

func NewLogsState(mgr *core.Manager) *LogsState {
	return &LogsState{
		ViewMode:    ui.NewSignal(0),
		Filter:      ui.NewSignal("ALL"),
		Query:       ui.NewSignal(""),
		Paused:      ui.NewSignal(false),
		Logs:        ui.NewSignalFunc(mgr.Logs().SnapshotNewestFirst(), func(a, b []core.LogEntry) bool { return false }),
		PlainText:   ui.NewSignal(""),
		SelectedSeq: ui.NewSignal(uint64(0)),
		SelectedLog: ui.NewSignal(""),
	}
}

func formatLogLine(e core.LogEntry) string {
	return fmt.Sprintf("[%s] [%s] [%s] %s", e.Timestamp.Format("15:04:05"), e.Level, e.Source, e.Message)
}

func joinLogEntries(entries []core.LogEntry) string {
	var b strings.Builder
	for _, e := range entries {
		b.WriteString(formatLogLine(e))
		b.WriteByte('\n')
	}
	return b.String()
}

func RenderLogs(mgr *core.Manager, st *LogsState, post func(func()), nav *NavActions) {
	// Escape closes the expanded detail panel
	ui.Shortcut(0, ui.KeyEscape, func() {
		if st.SelectedLog.Peek() != "" {
			st.SelectedLog.Set("")
			st.SelectedSeq.Set(0)
		}
	})

	filtered := ui.NewMemoFunc(func() []core.LogEntry {
		f := st.Filter.Get()
		q := strings.ToLower(strings.TrimSpace(st.Query.Get()))
		all := st.Logs.Get()
		out := make([]core.LogEntry, 0, len(all))
		for _, e := range all {
			if f != "ALL" && string(e.Level) != f {
				continue
			}
			if q != "" {
				hay := strings.ToLower(string(e.Level) + " " + e.Source + " " + e.Message)
				if !strings.Contains(hay, q) {
					continue
				}
			}
			out = append(out, e)
		}
		return out
	}, func(a, b []core.LogEntry) bool { return false })

	// Only rebuild PlainText buffer when in Text view mode to avoid wasted string allocations in List mode.
	ui.Effect(func() {
		if st.ViewMode.Get() != 1 {
			return
		}
		st.PlainText.Set(joinLogEntries(filtered.Get()))
	})

	countLevel := func(level string) int {
		all := st.Logs.Get()
		if level == "ALL" {
			return len(all)
		}
		n := 0
		for _, e := range all {
			if string(e.Level) == level {
				n++
			}
		}
		return n
	}

	ui.Column().Style(Canvas, s.Padding(16, 28, 22, 28), s.Gap(12)).Children(func() {
		// Top Action Toolbar
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
			SegmentedBar(st.ViewMode, "结构化列表", "纯文本")

			IconBtnDynamic(
				func() *ui.SVG {
					if st.Paused.Get() {
						return IconPlay
					}
					return IconPause
				},
				func() string {
					if st.Paused.Get() {
						return "已暂停"
					}
					return "实时跟随"
				},
				s.Dynamic(func() s.Attr {
					if st.Paused.Get() {
						return BtnAmber
					}
					return BtnGhost
				}),
				func() {
					next := !st.Paused.Peek()
					st.Paused.Set(next)
					if !next {
						st.Logs.Set(mgr.Logs().SnapshotNewestFirst())
						nav.Toast(ToastInfo, "已恢复实时日志跟随")
					} else {
						nav.Toast(ToastWarning, "已暂停日志刷新", "方便定位和复制日志内容")
					}
				},
			).Tooltip("暂停或恢复实时日志流更新")

			ui.Spacer()

			CopyBtn(
				IconCopy,
				"复制全部",
				"复制当前筛选结果中的全部日志",
				BtnGhost,
				func() string {
					entries := filtered.Peek()
					if len(entries) == 0 {
						nav.Toast(ToastInfo, "当前无日志可复制")
						return ""
					}
					return joinLogEntries(entries)
				},
				"已复制筛选日志",
			)

			IconBtn(IconDownload, "导出", BtnGhost, func() {
				txt := joinLogEntries(filtered.Peek())
				if txt == "" {
					nav.Toast(ToastInfo, "当前无日志可导出")
					return
				}
				defaultName := fmt.Sprintf("tide-node-%s.log", time.Now().Format("20060102-150405"))
				go func() {
					savePath, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
						Title:       "导出日志",
						DefaultPath: defaultName,
						Filters:     []mygo.FileFilter{{Name: "日志文件", Extensions: []string{"log", "txt"}}},
					})
					if err != nil || savePath == "" {
						return
					}
					if wErr := os.WriteFile(savePath, []byte(txt), 0o644); wErr != nil {
						post(func() { nav.Toast(ToastError, "导出失败", wErr.Error()) })
					} else {
						post(func() { nav.Toast(ToastSuccess, "日志已导出", savePath) })
					}
				}()
			})

			IconBtn(IconTrash, "清空", BtnGhost, func() {
				mgr.Logs().Clear()
				st.Logs.Set(nil)
				st.SelectedLog.Set("")
				st.SelectedSeq.Set(0)
				nav.Toast(ToastInfo, "已清空内存日志缓冲")
			})
		})

		// Level Filter Pills (with live counts) + Search Input
		ui.Row().Style(RowGap10).Children(func() {
			ui.Row().Style(RowGap6).Children(func() {
				for _, lvl := range []struct {
					id    string
					label string
				}{
					{"ALL", "全部"},
					{"AUDIT", "审计"},
					{"INFO", "信息"},
					{"WARN", "警告"},
					{"ERROR", "错误"},
				} {
					id, label := lvl.id, lvl.label
					ui.ButtonBase().Label(label).Style(s.Dynamic(func() s.Attr {
						if st.Filter.Get() == id {
							switch id {
							case "ERROR":
								return s.Of(BtnChip, s.Background(ColRoseBg), s.BorderColor(ColRoseBorder), s.TextColor(ColRose), s.FontWeight(s.Semibold))
							case "WARN":
								return s.Of(BtnChip, s.Background(ColAmberBg), s.BorderColor(ColAmberBorder), s.TextColor(ColAmber), s.FontWeight(s.Semibold))
							case "AUDIT":
								return s.Of(BtnChip, s.Background(ColBlueBg), s.BorderColor(ColBlueBorder), s.TextColor(ColBlue), s.FontWeight(s.Semibold))
							default:
								return s.Of(BtnChip, s.Background(ColAccent), s.BorderColor(ColAccent), s.TextColor(ColAccentText), s.FontWeight(s.Semibold))
							}
						}
						return BtnChip
					})).OnClick(func() {
						st.Filter.Set(id)
					}).Children(func() {
						ui.Text(func() string {
							c := countLevel(id)
							if c > 0 {
								return fmt.Sprintf("%s %d", label, c)
							}
							return label
						}).Style(Tabular)
					})
				}
			})

			ui.SearchField(st.Query).Placeholder("按模块、路径或关键词搜索日志...").Style(Grow1)
		})

		ui.TabPanels(st.ViewMode,
			// Mode 0: Structured virtualized list with row selection highlight & empty state
			func() {
				ui.Column().Style(FillAll, s.Gap(12)).Children(func() {
					ui.Show(func() bool { return len(filtered.Get()) == 0 }, func() {
						EmptyStateCard(
							IconTerminal,
							"暂无匹配的日志记录",
							"节点产生的网关请求与引擎事件会实时汇总于此。",
							func() {
								ui.Show(func() bool { return st.Filter.Get() != "ALL" || strings.TrimSpace(st.Query.Get()) != "" }, func() {
									IconBtn(IconX, "重置筛选条件", BtnSoftAccent, func() {
										st.Filter.Set("ALL")
										st.Query.Set("")
									})
								})
							},
						)
					}, func() {
						ui.Column().Selectable().Style(CardTight, s.Grow(1), s.Padding(8, 10)).Children(func() {
							ui.List(filtered, func(e core.LogEntry) uint64 { return e.Seq }, func(e core.LogEntry, _ ui.ListRow) {
								entry := e
								fullLine := formatLogLine(entry)
								lvlCol := ColInkMuted
								lvlBg := ColSubtle
								switch entry.Level {
								case core.LogError:
									lvlCol, lvlBg = ColRose, ColRoseBg
								case core.LogWarn:
									lvlCol, lvlBg = ColAmber, ColAmberBg
								case core.LogAudit:
									lvlCol, lvlBg = ColBlue, ColBlueBg
								case core.LogInfo:
									lvlCol, lvlBg = ColInkSecondary, ColSubtle
								}
								ui.Row().Style(s.Dynamic(func() s.Attr {
									base := s.Of(
										s.Width(s.Fill),
										s.Gap(10),
										s.Align(s.Center),
										s.Padding(3, 8),
										s.Radius(8),
									)
									if st.SelectedSeq.Get() == entry.Seq {
										return s.Of(base, s.Background(ColAccentMist))
									}
									return s.Of(base, s.Hover(s.Background(ColSubtle)))
								})).Children(func() {
									ui.Text(entry.Timestamp.Format("15:04:05")).Style(MonoMuted, s.Width(62))
									ui.Row().Style(
										s.Width(50),
										s.Justify(s.Center),
										s.Padding(1, 5),
										s.Radius(5),
										s.Background(lvlBg),
									).Children(func() {
										ui.Text(string(entry.Level)).Style(s.Font("Consolas"), s.FontSize(10), s.FontWeight(s.Bold), s.TextColor(lvlCol))
									})
									ui.Text(entry.Source).Style(MonoMuted, s.Width(76), s.SingleLine(true))
									ui.Text(entry.Message).Style(MonoSmall, Grow1, s.SingleLine(true))

									ui.ButtonBase().
										Label("展开详情").
										Tooltip("查看完整日志内容").
										Style(s.Padding(4, 6), s.Radius(6), s.Cursor(s.CursorPointer), s.Hover(s.Background(ColSubtleHover))).
										OnClick(func() {
											st.SelectedSeq.Set(entry.Seq)
											st.SelectedLog.Set(fullLine)
										}).
										Children(func() {
											ui.Icon(IconEye).Style(s.Width(13), s.Height(13), s.TextColor(ColInkMuted))
										})

									CopyBtn(
										IconCopy,
										"",
										"复制该行日志",
										s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center), s.Padding(4, 6), s.Radius(6), s.Cursor(s.CursorPointer), s.Hover(s.Background(ColSubtleHover)), s.TextColor(ColInkMuted)),
										func() string { return fullLine },
										"",
									)
								})
							}).RowHeight(30).Style(s.Width(s.Fill), s.Grow(1))
						})
					})

					// Expandable selectable detail panel for long stack traces
					ui.Show(func() bool { return st.SelectedLog.Get() != "" }, func() {
						ui.Column().Selectable().Style(Card, s.Padding(14, 18), s.Gap(8)).Children(func() {
							ui.Row().Style(RowGap8).Children(func() {
								IconSquare(IconTerminal, ColIconBg, ColIconFg, 26)
								ui.Text("日志详情").Style(H2, Grow1)
								ui.Text("按 Esc 关闭").Style(Faint)
								CopyBtn(IconCopy, "复制", "复制完整日志", BtnGhost, func() string {
									return st.SelectedLog.Peek()
								}, "已复制日志详情")
								IconBtn(IconX, "", s.Of(BtnSubtle, s.Gap(0), s.Padding(5, 7)), func() {
									st.SelectedLog.Set("")
									st.SelectedSeq.Set(0)
								}).Tooltip("关闭详情")
							})
							ui.Row().Style(SubCard, s.Padding(10, 12)).Children(func() {
								ui.Text(st.SelectedLog).Style(MonoSmall, Grow1)
							})
						})
					})
				})
			},

			// Mode 1: Read-Only TextArea for Ctrl+A / drag selection
			func() {
				ui.Column().Style(CardTight, FillAll, s.Padding(10)).Children(func() {
					ui.TextArea(st.PlainText).
						ReadOnly(true).
						Style(s.Width(s.Fill), s.Grow(1), s.Font("Consolas"), s.FontSize(12), s.Background(ColCard), s.BorderWidth(0))
				})
			},
		).Style(s.Width(s.Fill), s.Grow(1))
	})
}
