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

// LogsState holds reactive signals for the searchable, directly-selectable virtualized log viewer.
type LogsState struct {
	ViewMode    *ui.Signal[int] // 0: 列表视图（支持鼠标拖选）, 1: 纯文本视图（Ctrl+A / 自由选中）
	Filter      *ui.Signal[string]
	Query       *ui.Signal[string]
	Logs        *ui.Signal[[]core.LogEntry]
	PlainText   *ui.Signal[string]
	SelectedLog *ui.Signal[string]
	Notice      *ui.Signal[string]
}

func NewLogsState(mgr *core.Manager) *LogsState {
	return &LogsState{
		ViewMode:    ui.NewSignal(0),
		Filter:      ui.NewSignal("ALL"),
		Query:       ui.NewSignal(""),
		Logs:        ui.NewSignalFunc(mgr.Logs().SnapshotNewestFirst(), func(a, b []core.LogEntry) bool { return false }),
		PlainText:   ui.NewSignal(""),
		SelectedLog: ui.NewSignal(""),
		Notice:      ui.NewSignal(""),
	}
}

func formatLogLine(e core.LogEntry) string {
	return fmt.Sprintf("[%s] [%s] [%s] %s", e.Timestamp.Format("15:04:05"), e.Level, e.Source, e.Message)
}

func RenderLogs(mgr *core.Manager, st *LogsState, post func(func())) {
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

	// Keep plain-text copy buffer synced with filtered logs for native TextArea selection.
	ui.Effect(func() {
		entries := filtered.Get()
		var b strings.Builder
		for _, e := range entries {
			b.WriteString(formatLogLine(e))
			b.WriteByte('\n')
		}
		st.PlainText.Set(b.String())
	})

	ui.Column().Style(Canvas, s.Padding(4, 30, 20, 30), s.Gap(12)).Children(func() {
		PageHeader(
			"日志",
			"",
			func() {
				SegmentedBar(st.ViewMode, "列表", "文本")
				IconBtn(IconCopy, "复制", BtnGhost, func() {
					txt := st.PlainText.Peek()
					if txt == "" {
						st.Notice.Set("当前无日志。")
						return
					}
					mygo.Clipboard.WriteText(txt)
					st.Notice.Set(fmt.Sprintf("已复制 %d 条日志。", len(filtered.Peek())))
				})
				IconBtn(IconDownload, "导出", BtnGhost, func() {
					txt := st.PlainText.Peek()
					if txt == "" {
						st.Notice.Set("当前无日志可导出。")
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
							post(func() { st.Notice.Set("导出失败：" + wErr.Error()) })
						} else {
							post(func() { st.Notice.Set("已导出至：" + savePath) })
						}
					}()
				})
				IconBtn(IconTrash, "清空", BtnGhost, func() {
					mgr.Logs().Clear()
					st.Logs.Set(nil)
					st.SelectedLog.Set("")
				})
			},
		)

		DismissibleToast(st.Notice)

		// Search + Level Filter Toolbar
		ui.Row().Style(RowGap12).Children(func() {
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
							return s.Of(BtnPrimary, s.Padding(5, 12), s.FontSize(12), s.Radius(999))
						}
						return BtnChip
					})).OnClick(func() {
						st.Filter.Set(id)
					}).Children(func() {
						ui.Text(label)
					})
				}
			})

			ui.SearchField(st.Query).Placeholder("搜索日志...").Style(Grow1)
		})

		ui.TabPanels(st.ViewMode,
			// Mode 0: Directly selectable structured virtualized list
			func() {
				ui.Column().Style(FillAll, s.Gap(12)).Children(func() {
					ui.Column().Selectable().Style(CardTight, s.Grow(1), s.Padding(8, 12)).Children(func() {
						ui.List(filtered, func(e core.LogEntry) uint64 { return e.Seq }, func(e core.LogEntry, _ ui.ListRow) {
							entry := e
							fullLine := formatLogLine(entry)
							lvlCol := ColInkMuted
							switch entry.Level {
							case core.LogError:
								lvlCol = ColRose
							case core.LogWarn:
								lvlCol = ColAmber
							case core.LogAudit:
								lvlCol = ColBlue
							}
							ui.Row().Style(
								s.Width(s.Fill),
								s.Gap(10),
								s.Align(s.Center),
								s.Padding(3, 8),
								s.Radius(6),
								s.Hover(s.Background(ColSubtle)),
							).Children(func() {
								ui.Text(entry.Timestamp.Format("15:04:05")).Style(MonoMuted, s.Width(64))
								ui.Text(fmt.Sprintf("%-5s", entry.Level)).Style(s.Font("Consolas"), s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(lvlCol), s.Width(46))
								ui.Text(entry.Source).Style(MonoMuted, s.Width(76), s.SingleLine(true))
								ui.Text(entry.Message).Style(MonoSmall, Grow1, s.SingleLine(true))
								ui.ButtonBase().Label("展开完整日志").Style(s.Padding(3, 6), s.Radius(6), s.Cursor(s.CursorPointer), s.Hover(s.Background(ColSubtleHover))).OnClick(func() {
									st.SelectedLog.Set(fullLine)
								}).Children(func() {
									ui.Icon(IconEye).Style(s.Width(12), s.Height(12), s.TextColor(ColInkMuted))
								})
								ui.ButtonBase().Label("复制该行").Style(s.Padding(3, 6), s.Radius(6), s.Cursor(s.CursorPointer), s.Hover(s.Background(ColSubtleHover))).OnClick(func() {
									mygo.Clipboard.WriteText(fullLine)
									st.Notice.Set("已复制单条日志。")
								}).Children(func() {
									ui.Icon(IconCopy).Style(s.Width(12), s.Height(12), s.TextColor(ColInkMuted))
								})
							})
						}).RowHeight(28).Style(s.Width(s.Fill), s.Grow(1))
					})

					// Expandable selectable detail panel for long stack traces
					ui.Show(func() bool { return st.SelectedLog.Get() != "" }, func() {
						ui.Column().Selectable().Style(Card, s.Padding(12, 16), s.Gap(8)).Children(func() {
							ui.Row().Style(RowGap8).Children(func() {
								ui.Icon(IconTerminal).Style(s.Width(14), s.Height(14), s.TextColor(ColInkMuted))
								ui.Text("日志详情").Style(H2, Grow1)
								IconBtn(IconCopy, "复制", BtnGhost, func() {
									mygo.Clipboard.WriteText(st.SelectedLog.Peek())
									st.Notice.Set("已复制。")
								})
								IconBtn(IconX, "", s.Of(BtnSubtle, s.Gap(0), s.Padding(5, 7)), func() {
									st.SelectedLog.Set("")
								})
							})
							ui.Text(st.SelectedLog).Style(MonoSmall)
						})
					})
				})
			},

			// Mode 1: Native Read-Only TextArea for effortless Ctrl+A / mouse drag across multi-line tracebacks
			func() {
				ui.Column().Style(CardTight, FillAll, s.Padding(8)).Children(func() {
					ui.TextArea(st.PlainText).
						ReadOnly(true).
						Style(s.Width(s.Fill), s.Grow(1), s.Font("Consolas"), s.FontSize(12), s.Background(ColCard), s.BorderWidth(0))
				})
			},
		).Style(s.Width(s.Fill), s.Grow(1))
	})
}
