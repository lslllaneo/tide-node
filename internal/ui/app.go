package ui

import (
	"context"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"tide-node/internal/config"
	"tide-node/internal/core"
	"tide-node/internal/ui/views"
)

// AppController owns the MyGo system tray, power lifecycle hooks, and ephemeral native windows.
// Closing the main window destroys its D3D11 GPU surface completely while leaving the tray & gateway alive.
type AppController struct {
	mgr *core.Manager

	mu        sync.Mutex
	tray      *mygo.Tray
	mainWin   *mygo.Window
	wizardWin *mygo.Window

	menuStatus *mygo.MenuItem
	menuDND    *mygo.MenuItem
	menuOllama *mygo.MenuItem
	menuImmich *mygo.MenuItem
	menuDecide *mygo.MenuItem
	unsubTray  func()
	offSuspend func()
	offResume  func()
}

func NewAppController(mgr *core.Manager) *AppController {
	return &AppController{mgr: mgr}
}

// Run blocks on the MyGo main thread until the user quits via tray menu or OS shutdown.
func (a *AppController) Run() error {
	app := mygo.App
	app.SetName("Tide Node")
	app.SetVersion("0.4.0")

	if !app.RequestSingleInstanceLock() {
		log.Println("Tide Node 已在运行中，已唤醒现有实例")
		return nil
	}

	app.OnSecondInstance(func(_ []string, _ string) {
		a.OpenMainWindow()
	})

	// Critical for Tray Residency + Close-to-Destroy: keep app running when all windows are destroyed.
	app.OnWindowAllClosed(func() {})

	app.OnBeforeQuit(func(_ *mygo.QuitEvent) {
		a.mgr.Shutdown(context.Background())
	})
	app.OnWillQuit(func(_ *mygo.QuitEvent) {
		if a.unsubTray != nil {
			a.unsubTray()
		}
		if a.offSuspend != nil {
			a.offSuspend()
		}
		if a.offResume != nil {
			a.offResume()
		}
		a.mu.Lock()
		t := a.tray
		a.tray = nil
		a.mu.Unlock()
		if t != nil {
			t.Destroy()
		}
	})

	app.WhenReady(func() {
		a.onReady()
	})

	return app.Run()
}

func applyTheme(theme string) {
	switch theme {
	case "dark":
		mygo.Theme.SetSource(mygo.ThemeDark)
	case "light":
		mygo.Theme.SetSource(mygo.ThemeLight)
	default:
		mygo.Theme.SetSource(mygo.ThemeSystem)
	}
}

func (a *AppController) onReady() {
	// Apply persisted user theme preference on startup.
	cfg := a.mgr.Config()
	applyTheme(cfg.Node.Theme)

	go func() {
		if err := a.mgr.Start(context.Background()); err != nil {
			a.mgr.Log(core.LogError, "core", "节点启动异常: "+err.Error())
		}
	}()

	a.offSuspend = mygo.Power.OnSuspend(func() {
		go a.mgr.BeginSuspend(context.Background())
	})
	a.offResume = mygo.Power.OnResume(func() {
		go a.mgr.ResumeFromSuspend(context.Background())
	})

	a.setupTray()

	a.unsubTray = a.mgr.Bus().Subscribe(func(ev core.Event) {
		switch ev.Type {
		case core.EventStateChanged, core.EventConfigChanged, core.EventProviderUpdated:
			a.syncTray()
		case core.EventNotify:
			if mygo.NotificationsSupported() && ev.Title != "" {
				_ = mygo.NewNotification(mygo.NotificationOptions{
					Title: ev.Title,
					Body:  ev.Reason,
				}).Show()
			}
		}
	})

	if !cfg.Node.WizardCompleted {
		a.OpenWizardWindow()
	} else if !mygo.App.WasOpenedAtLogin() {
		a.OpenMainWindow()
	}
}

func (a *AppController) setupTray() {
	cfg := a.mgr.Config()
	a.menuStatus = &mygo.MenuItem{
		ID:       "status",
		Label:    fmt.Sprintf("状态：初始化中 (%s:%s)", core.PrimaryLANIP(), cfg.ListenPort()),
		Disabled: true,
	}
	a.menuDND = &mygo.MenuItem{
		ID:    "toggle-dnd",
		Label: "切换至勿扰模式（释放显存）",
		Click: func(*mygo.MenuItem, *mygo.Window) {
			go func() {
				toDND := a.mgr.State() != core.StateDND
				_ = a.mgr.SetDND(context.Background(), toDND, "")
			}()
		},
	}
	a.menuOllama = &mygo.MenuItem{
		ID:      "prov-ollama",
		Label:   "本地大模型 (Ollama)",
		Type:    mygo.MenuItemCheckbox,
		Checked: cfg.Providers.Ollama.Enabled,
		Click: func(it *mygo.MenuItem, _ *mygo.Window) {
			checked := it.IsChecked()
			go func() { _ = a.mgr.SetProviderEnabled(context.Background(), "ollama", checked) }()
		},
	}
	a.menuImmich = &mygo.MenuItem{
		ID:      "prov-immich",
		Label:   "相册视觉加速 (Immich ML 原生版)",
		Type:    mygo.MenuItemCheckbox,
		Checked: cfg.Providers.ImmichML.Enabled,
		Click: func(it *mygo.MenuItem, _ *mygo.Window) {
			checked := it.IsChecked()
			go func() { _ = a.mgr.SetProviderEnabled(context.Background(), "immich_ml", checked) }()
		},
	}
	a.menuDecide = &mygo.MenuItem{
		ID:      "prov-decision",
		Label:   "结构化决策 (System One CPU)",
		Type:    mygo.MenuItemCheckbox,
		Checked: cfg.Providers.Decision.Enabled,
		Click: func(it *mygo.MenuItem, _ *mygo.Window) {
			checked := it.IsChecked()
			go func() { _ = a.mgr.SetProviderEnabled(context.Background(), "decision", checked) }()
		},
	}

	menu := mygo.NewMenu([]*mygo.MenuItem{
		a.menuStatus,
		mygo.Separator(),
		a.menuDND,
		{
			Label: "一键清空 GPU 显存",
			Click: func(*mygo.MenuItem, *mygo.Window) {
				go func() { _ = a.mgr.UnloadAllVRAM(context.Background()) }()
			},
		},
		mygo.Separator(),
		a.menuOllama,
		a.menuImmich,
		a.menuDecide,
		mygo.Separator(),
		{
			Label: "打开主面板",
			Click: func(*mygo.MenuItem, *mygo.Window) { a.OpenMainWindow() },
		},
		{
			Label: "初始化向导",
			Click: func(*mygo.MenuItem, *mygo.Window) { a.OpenWizardWindow() },
		},
		mygo.Separator(),
		{
			Label: "退出 Tide Node",
			Click: func(*mygo.MenuItem, *mygo.Window) { mygo.App.Quit() },
		},
	})

	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:      "tide-node-tray",
		Icon:    makeTrayIcon(a.mgr.State()),
		ToolTip: "Tide Node — 本地 AI 算力管家",
		Menu:    menu,
	})
	if err != nil {
		log.Println("create tray failed:", err)
		return
	}
	tray.OnClick(func() {
		a.OpenMainWindow()
	})
	a.mu.Lock()
	a.tray = tray
	a.mu.Unlock()
	a.syncTray()
}

func (a *AppController) syncTray() {
	a.mu.Lock()
	tray := a.tray
	a.mu.Unlock()
	if tray == nil {
		return
	}
	st := a.mgr.State()
	cfg := a.mgr.Config()
	ip := core.PrimaryLANIP()
	port := cfg.ListenPort()

	_ = tray.SetIcon(makeTrayIcon(st), false)
	switch st {
	case core.StateReady:
		tray.SetToolTip(fmt.Sprintf("Tide Node — 算力在线 (%s:%s)", ip, port))
		a.menuStatus.SetLabel(fmt.Sprintf("状态：算力在线 (%s:%s)", ip, port))
		a.menuDND.SetLabel("切换至勿扰模式（释放显存）")
	case core.StateDND:
		tray.SetToolTip("Tide Node — 勿扰模式（显存已释放 / 网关 503）")
		a.menuStatus.SetLabel("状态：勿扰模式 (网关秒返 503)")
		a.menuDND.SetLabel("恢复算力服务模式")
	case core.StateShuttingDown:
		tray.SetToolTip("Tide Node — 正在下线")
		a.menuStatus.SetLabel("状态：正在优雅下线")
	default:
		tray.SetToolTip("Tide Node — 正在初始化")
		a.menuStatus.SetLabel("状态：初始化中...")
	}
	a.menuOllama.SetChecked(cfg.Providers.Ollama.Enabled)
	a.menuImmich.SetChecked(cfg.Providers.ImmichML.Enabled)
	a.menuDecide.SetChecked(cfg.Providers.Decision.Enabled)
}

// OpenMainWindow creates the native D3D11 window on demand, or focuses it if open.
// Closing the window destroys it completely and stops NVML polling.
func (a *AppController) OpenMainWindow() {
	a.mu.Lock()
	if a.mainWin != nil && !a.mainWin.IsDestroyed() {
		w := a.mainWin
		a.mu.Unlock()
		w.Show()
		w.Focus()
		return
	}
	a.mu.Unlock()

	a.mgr.SetUIActive(true)
	var win *mygo.Window
	win = mygo.NewWindow(mygo.WindowOptions{
		Title:           "Tide Node",
		Width:           1060,
		Height:          720,
		MinWidth:        880,
		MinHeight:       600,
		TitleBarStyle:   mygo.TitleBarHidden,
		TitleBarHeight:  38,
		BackgroundColor: "light-dark(#f8f9fa, #09090b)",
		Content:         ui.View(a.buildMainView(&win)),
	})
	_ = win.SetIcon(makeAppIcon())

	win.OnClosed(func() {
		a.mgr.SetUIActive(false)
		a.mu.Lock()
		if a.mainWin == win {
			a.mainWin = nil
		}
		a.mu.Unlock()
	})

	a.mu.Lock()
	a.mainWin = win
	a.mu.Unlock()
	win.Show()
	win.Focus()
}

func (a *AppController) OpenWizardWindow() {
	a.mu.Lock()
	if a.wizardWin != nil && !a.wizardWin.IsDestroyed() {
		w := a.wizardWin
		a.mu.Unlock()
		w.Show()
		w.Focus()
		return
	}
	a.mu.Unlock()

	var win *mygo.Window
	win = mygo.NewWindow(mygo.WindowOptions{
		Title:           "Tide Node — 初始化向导",
		Width:           860,
		Height:          650,
		MinWidth:        740,
		MinHeight:       540,
		BackgroundColor: "light-dark(#fafafa, #09090b)",
		Content: ui.View(func() {
			a.buildWizardView(win, func() {
				a.OpenMainWindow()
			})()
		}),
	})
	_ = win.SetIcon(makeAppIcon())
	win.OnClosed(func() {
		a.mu.Lock()
		if a.wizardWin == win {
			a.wizardWin = nil
		}
		a.mu.Unlock()
	})
	a.mu.Lock()
	a.wizardWin = win
	a.mu.Unlock()
	win.Show()
	win.Focus()
}

type navItem struct {
	index int
	label string
	icon  *ui.SVG
}

var navItems = []navItem{
	{0, "总览", views.IconDashboard},
	{1, "引擎", views.IconCpu},
	{2, "模型", views.IconBox},
	{3, "设置", views.IconSliders},
	{4, "日志", views.IconTerminal},
}

func (a *AppController) buildMainView(winRef **mygo.Window) func() {
	return func() {
		post := func(fn func()) {
			w := *winRef
			if w != nil && !w.IsDestroyed() {
				w.Update(fn)
			}
		}

		activePage := ui.NewSignal(0)
		overviewSt := views.NewOverviewState(a.mgr)
		enginesSt := views.NewEnginesState()
		modelsSt := views.NewModelsState(a.mgr)
		settingsSt := views.NewSettingsState(a.mgr)
		logsSt := views.NewLogsState(a.mgr)

		var logFlushScheduled atomic.Bool

		unsub := a.mgr.Bus().Subscribe(func(ev core.Event) {
			switch ev.Type {
			case core.EventStateChanged:
				st, reason := ev.State, ev.Reason
				post(func() {
					overviewSt.NodeState.Set(st)
					overviewSt.StateReason.Set(reason)
				})
			case core.EventGPUUpdated:
				if ev.GPU != nil {
					g := *ev.GPU
					post(func() { overviewSt.GPU.Set(g) })
				}
			case core.EventConfigChanged:
				eps := a.mgr.Endpoints()
				post(func() { overviewSt.Endpoints.Set(eps) })
			case core.EventProviderUpdated:
				views.RefreshEngines(a.mgr, enginesSt, post)
				views.RefreshLocalModels(a.mgr, modelsSt, post)
				views.RefreshOverviewStats(a.mgr, overviewSt, post)
			case core.EventProgress:
				if ev.Progress != nil {
					kind, stage, msg, pct := ev.Progress.Kind, ev.Progress.Stage, ev.Progress.Message, ev.Progress.Percent
					post(func() {
						clear := stage == "done" || stage == "error"
						switch kind {
						case "model":
							if clear {
								modelsSt.Progress.Set("")
								modelsSt.ProgressPct.Set(0)
							} else {
								modelsSt.Progress.Set(msg)
								modelsSt.ProgressPct.Set(pct)
							}
						default: // "engine"
							if clear {
								enginesSt.Progress.Set("")
								enginesSt.ProgressPct.Set(0)
							} else {
								enginesSt.Progress.Set(msg)
								enginesSt.ProgressPct.Set(pct)
							}
						}
					})
				}
			case core.EventLog:
				// Coalesce high-frequency log bursts (max 1 UI flush per 120ms) for smooth rendering.
				if logFlushScheduled.CompareAndSwap(false, true) {
					time.AfterFunc(120*time.Millisecond, func() {
						logFlushScheduled.Store(false)
						snap := a.mgr.Logs().SnapshotNewestFirst()
						metrics := a.mgr.Metrics()
						post(func() {
							logsSt.Logs.Set(snap)
							overviewSt.Metrics.Set(metrics)
						})
					})
				}
			}
		})
		ui.OnCleanup(unsub)

		titleBar := ui.Current().TitleBar()

		// Style C Seamless Two-Pane Swiss Shell with TitleBarHidden + DragWindow
		ui.Row().Style(views.FillAll, s.Background(views.ColCanvas)).Children(func() {
			// Left Navigation Rail (seamless top-to-bottom)
			ui.Column().Style(
				s.Width(214),
				s.Height(s.Fill),
				s.Padding(0, 14, 16, 14),
				s.Gap(16),
				s.Background(views.ColRail),
				s.BorderWidth(0, 1, 0, 0),
				s.BorderColor(views.ColHairline),
			).Children(func() {
				// Draggable top brand strip
				ui.Column().DragWindow().Style(s.Width(s.Fill), s.Padding(16, 8, 2, 8), s.Gap(10)).Children(func() {
					ui.Row().Style(views.RowGap8).Children(func() {
						views.IconSquare(views.IconWave, views.ColPrimaryBg, views.ColPrimaryText, 26)
						ui.Text("Tide Node").Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(views.ColInk))
					})
					ui.Dynamic(func() {
						switch overviewSt.NodeState.Get() {
						case core.StateReady:
							views.Pill("运行中", views.PillGreen, true)
						case core.StateDND:
							views.Pill("勿扰", views.PillAmber, true)
						default:
							views.Pill("启动中", views.PillNeutral, true)
						}
					})
				})

				// Clean vertical navigation list with crisp vector icons
				ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
					for _, item := range navItems {
						idx := item.index
						label := item.label
						ic := item.icon
						ui.Row().
							Role(ui.RoleButton).
							Focusable().
							Style(s.Dynamic(func() s.Attr {
								base := s.Of(
									s.Width(s.Fill),
									s.Padding(9, 12),
									s.Gap(10),
									s.Radius(9),
									s.Align(s.Center),
									s.Cursor(s.CursorPointer),
								)
								if activePage.Get() == idx {
									return s.Of(base, s.Background(views.ColSubtle), s.BorderWidth(1), s.BorderColor(views.ColHairline), s.Shadow(views.CardShadow))
								}
								return s.Of(base, s.Hover(s.Background(views.ColSubtle)))
							})).
							OnClick(func() { activePage.Set(idx) }).
							Children(func() {
								ui.Icon(ic).Style(s.Width(16), s.Height(16), s.Dynamic(func() s.Attr {
									if activePage.Get() == idx {
										return s.TextColor(views.ColInk)
									}
									return s.TextColor(views.ColInkMuted)
								}))
								ui.Text(label).Style(s.Dynamic(func() s.Attr {
									if activePage.Get() == idx {
										return s.Of(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(views.ColInk))
									}
									return s.Of(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(views.ColInkMuted))
								}))
							})
					}
				})

				ui.Spacer()

				// Live Sidebar VRAM Micro-Card (visible across every tab)
				ui.Column().Style(
					s.Width(s.Fill),
					s.Padding(10, 12),
					s.Gap(6),
					s.Radius(10),
					s.Background(views.ColSubtle),
					s.BorderWidth(1),
					s.BorderColor(views.ColHairline),
				).Children(func() {
					ui.Row().Style(views.RowGap6).Children(func() {
						ui.Icon(views.IconMemory).Style(s.Width(13), s.Height(13), s.TextColor(views.ColInkMuted))
						ui.Text("显存").Style(views.Faint, views.Grow1)
						ui.Text(func() string {
							g := overviewSt.GPU.Get()
							if !g.Available {
								return "CPU"
							}
							return fmt.Sprintf("%.1f/%.0fG", float64(g.VRAMUsedMB)/1024.0, float64(g.VRAMTotalMB)/1024.0)
						}).Style(views.MonoMuted)
					})
					ui.ProgressBar(func() float64 {
						g := overviewSt.GPU.Get()
						if !g.Available || g.VRAMTotalMB == 0 {
							return 0
						}
						return float64(g.VRAMUsedMB) / float64(g.VRAMTotalMB)
					}).Style(s.Width(s.Fill), s.Height(4), s.TextColor(views.ColInk), s.Background(views.ColHairline))
					ui.Text(func() string {
						g := overviewSt.GPU.Get()
						if !g.Available {
							return "纯 CPU 调度模式"
						}
						return fmt.Sprintf("%d°C · 负载 %d%%", g.TempC, g.UtilGPU)
					}).Style(views.Faint)
				})

				// Bottom utility bar
				ui.Row().Style(s.Width(s.Fill), s.Padding(10, 2, 0, 2), s.Gap(6), s.BorderWidth(1, 0, 0, 0), s.BorderColor(views.ColHairline)).Children(func() {
					views.IconBtn(views.IconWand, "向导", views.BtnGhost, a.OpenWizardWindow).Style(views.Grow1)
					isDark := ui.NewSignal(a.mgr.Config().Node.Theme == "dark")
					views.IconBtnDynamic(
						func() *ui.SVG {
							if isDark.Get() {
								return views.IconSun
							}
							return views.IconMoon
						},
						func() string { return "" },
						s.Of(views.BtnGhost, s.Gap(0), s.Padding(7, 9)),
						func() {
							next := !isDark.Peek()
							isDark.Set(next)
							themeVal := "light"
							if next {
								themeVal = "dark"
							}
							applyTheme(themeVal)
							_ = a.mgr.UpdateConfig(func(c *config.Config) {
								c.Node.Theme = themeVal
							})
						},
					).Label("切换浅色/深色主题")
					views.IconBtn(views.IconMinimize, "", s.Of(views.BtnGhost, s.Gap(0), s.Padding(7, 9)), func() {
						if w := *winRef; w != nil && !w.IsDestroyed() {
							w.Close()
						}
					}).Label("最小化到托盘")
				})
			})

			// Right Main Stage with minimal top drag handle clearance for Windows min/max/close
			ui.Column().Style(s.Height(s.Fill), s.Grow(1), s.Background(views.ColCanvas)).Children(func() {
				ui.Row().DragWindow().Style(s.Dynamic(func() s.Attr {
					b := titleBar.Get()
					h := b.Height
					if h < 28 {
						h = 28
					}
					return s.Of(s.Width(s.Fill), s.Height(h))
				}))

				ui.TabPanels(activePage,
					func() { views.RenderOverview(a.mgr, overviewSt, post) },
					func() { views.RenderEngines(a.mgr, enginesSt, post) },
					func() { views.RenderModels(a.mgr, modelsSt, post) },
					func() { views.RenderSettings(a.mgr, settingsSt, post, a.OpenWizardWindow) },
					func() { views.RenderLogs(a.mgr, logsSt, post) },
				).Style(s.Width(s.Fill), s.Grow(1))
			})
		})
	}
}
