package ui

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"tide-node/internal/config"
	"tide-node/internal/core"
	"tide-node/internal/ui/views"
	"tide-node/internal/version"
)

// AppController owns the MyGo system tray, power lifecycle hooks, and ephemeral native windows.
// Closing the main window destroys its D3D11 GPU surface completely while leaving the tray & gateway alive.
type AppController struct {
	mgr *core.Manager

	mu        sync.Mutex
	tray      *mygo.Tray
	mainWin   *mygo.Window
	wizardWin *mygo.Window

	menuStatus  *mygo.MenuItem
	menuDND     *mygo.MenuItem
	menuOllama  *mygo.MenuItem
	menuLAMQ    *mygo.MenuItem
	menuImmich  *mygo.MenuItem
	menuVision  *mygo.MenuItem
	menuWhisper *mygo.MenuItem
	menuDecide  *mygo.MenuItem
	unsubTray   func()
	offSuspend  func()
	offResume   func()
}

func NewAppController(mgr *core.Manager) *AppController {
	return &AppController{mgr: mgr}
}

// Run blocks on the MyGo main thread until the user quits via tray menu or OS shutdown.
func (a *AppController) Run() error {
	app := mygo.App
	app.SetName("Tide Node")
	app.SetVersion(version.Version)

	// Guard against a zombie previous instance (e.g. an older version stuck after MSI WM_ENDSESSION)
	// holding MyGo's single-instance file lock without answering the socket. Healthy instances answer
	// in <50ms; if still waiting after 3s, reap unresponsive zombie sibling processes automatically.
	lockDone := make(chan struct{})
	go func() {
		select {
		case <-lockDone:
			return
		case <-time.After(3 * time.Second):
			if n := terminateOtherTideNodeProcesses(); n > 0 {
				log.Printf("已自动清理 %d 个无响应的旧 Tide Node 残留进程", n)
			}
		}
	}()
	gotLock := app.RequestSingleInstanceLock()
	close(lockDone)
	if !gotLock {
		log.Println("Tide Node 已在运行中，已唤醒现有实例")
		return nil
	}

	app.OnSecondInstance(func(_ []string, _ string) {
		a.OpenMainWindow()
	})

	// Critical for Tray Residency + Close-to-Destroy: keep app running when all windows are destroyed.
	app.OnWindowAllClosed(func() {})

	app.OnBeforeQuit(func(ev *mygo.QuitEvent) {
		// Unsubscribe tray updates before shutting down so state transitions don't touch a dying UI loop.
		if a.unsubTray != nil {
			a.unsubTray()
			a.unsubTray = nil
		}
		// Hard-exit safety net: guarantees the process releases its single-instance lock even if
		// Windows MSI Restart Manager sends WM_ENDSESSION or a driver blocks exit.
		time.AfterFunc(8*time.Second, func() { os.Exit(0) })
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		a.mgr.Shutdown(ctx)
		cancel()
		_ = ev
	})
	app.OnWillQuit(func(ev *mygo.QuitEvent) {
		if a.unsubTray != nil {
			a.unsubTray()
			a.unsubTray = nil
		}
		if a.offSuspend != nil {
			a.offSuspend()
			a.offSuspend = nil
		}
		if a.offResume != nil {
			a.offResume()
			a.offResume = nil
		}
		a.mu.Lock()
		t := a.tray
		a.tray = nil
		a.mu.Unlock()
		if t != nil {
			t.Destroy()
		}
		// MyGo's WM_ENDSESSION path (triggered by MSI upgrades) runs OnBeforeQuit + OnWillQuit
		// without calling backend().Quit(), leaving the process alive holding the single-instance lock.
		// Explicitly exit shortly after cleanup finishes so upgrades and restarts never hang.
		exitDelay := 1200 * time.Millisecond
		if ev != nil && ev.SessionEnding {
			exitDelay = 200 * time.Millisecond
		}
		time.AfterFunc(exitDelay, func() { os.Exit(0) })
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

func normalizeTheme(theme string) string {
	switch theme {
	case "light", "dark":
		return theme
	default:
		return "system"
	}
}

func (a *AppController) onReady() {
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

	// If the user already has installed engines or configured models/decisions (e.g. after switching
	// from Portable to MSI Installed mode), mark onboarding complete and go straight to the main window.
	wizardDone := cfg.Node.WizardCompleted
	if !wizardDone && hasExistingSetup(cfg) {
		wizardDone = true
		_ = a.mgr.UpdateConfig(func(c *config.Config) {
			c.Node.WizardCompleted = true
		})
	}

	if !wizardDone {
		a.OpenWizardWindow()
	} else if !mygo.App.WasOpenedAtLogin() {
		a.OpenMainWindow()
	}
}

func hasExistingSetup(cfg *config.Config) bool {
	if cfg == nil {
		return false
	}
	if len(cfg.Providers.Decision.EffectiveModels()) > 0 ||
		len(cfg.Providers.Ollama.ExposedModels) > 0 ||
		len(cfg.Providers.LAMQ.ExposedModels) > 0 {
		return true
	}
	if dir := strings.TrimSpace(cfg.Node.DataDir); dir != "" {
		if _, err := os.Stat(filepath.Join(dir, "bin", "ollama", "ollama.exe")); err == nil {
			return true
		}
		if _, err := os.Stat(filepath.Join(dir, "models", "ollama")); err == nil {
			return true
		}
	}
	return false
}

func (a *AppController) setupTray() {
	cfg := a.mgr.Config()
	a.menuStatus = &mygo.MenuItem{
		ID:       "status",
		Label:    fmt.Sprintf("初始化中 (:%s)", cfg.ListenPort()),
		Disabled: true,
	}
	a.menuDND = &mygo.MenuItem{
		ID:      "toggle-dnd",
		Label:   "勿扰模式",
		Type:    mygo.MenuItemCheckbox,
		Checked: a.mgr.State() == core.StateDND,
		Click: func(it *mygo.MenuItem, _ *mygo.Window) {
			toDND := it.IsChecked()
			go func() {
				_ = a.mgr.SetDND(context.Background(), toDND, "")
			}()
		},
	}
	a.menuOllama = &mygo.MenuItem{
		ID:      "prov-ollama",
		Label:   "Ollama",
		Type:    mygo.MenuItemCheckbox,
		Checked: cfg.Providers.Ollama.Enabled,
		Click: func(it *mygo.MenuItem, _ *mygo.Window) {
			checked := it.IsChecked()
			go func() { _ = a.mgr.SetProviderEnabled(context.Background(), "ollama", checked) }()
		},
	}
	a.menuLAMQ = &mygo.MenuItem{
		ID:      "prov-lamq",
		Label:   "LookAtMyQuant",
		Type:    mygo.MenuItemCheckbox,
		Checked: cfg.Providers.LAMQ.Enabled,
		Click: func(it *mygo.MenuItem, _ *mygo.Window) {
			checked := it.IsChecked()
			go func() { _ = a.mgr.SetProviderEnabled(context.Background(), "lamq", checked) }()
		},
	}
	a.menuImmich = &mygo.MenuItem{
		ID:      "prov-immich",
		Label:   "Immich ML",
		Type:    mygo.MenuItemCheckbox,
		Checked: cfg.Providers.ImmichML.Enabled,
		Click: func(it *mygo.MenuItem, _ *mygo.Window) {
			checked := it.IsChecked()
			go func() { _ = a.mgr.SetProviderEnabled(context.Background(), "immich_ml", checked) }()
		},
	}
	a.menuVision = &mygo.MenuItem{
		ID:      "prov-vision",
		Label:   "Vision",
		Type:    mygo.MenuItemCheckbox,
		Checked: cfg.Providers.Vision.Enabled,
		Click: func(it *mygo.MenuItem, _ *mygo.Window) {
			checked := it.IsChecked()
			go func() { _ = a.mgr.SetProviderEnabled(context.Background(), "vision", checked) }()
		},
	}
	a.menuWhisper = &mygo.MenuItem{
		ID:      "prov-whisper",
		Label:   "Whisper",
		Type:    mygo.MenuItemCheckbox,
		Checked: cfg.Providers.Whisper.Enabled,
		Click: func(it *mygo.MenuItem, _ *mygo.Window) {
			checked := it.IsChecked()
			go func() { _ = a.mgr.SetProviderEnabled(context.Background(), "whisper", checked) }()
		},
	}
	a.menuDecide = &mygo.MenuItem{
		ID:      "prov-decision",
		Label:   "System One",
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
		{
			Label: "打开主面板",
			Click: func(*mygo.MenuItem, *mygo.Window) { a.OpenMainWindow() },
		},
		a.menuDND,
		{
			Label: "清空显存",
			Click: func(*mygo.MenuItem, *mygo.Window) {
				go func() { _ = a.mgr.UnloadAllVRAM(context.Background()) }()
			},
		},
		{
			Label: "算力引擎",
			Submenu: []*mygo.MenuItem{
				a.menuOllama,
				a.menuLAMQ,
				a.menuImmich,
				a.menuVision,
				a.menuWhisper,
				a.menuDecide,
			},
		},
		mygo.Separator(),
		{
			Label: "退出",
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
		a.menuStatus.SetLabel(fmt.Sprintf("算力在线 (:%s)", port))
		a.menuDND.SetChecked(false)
	case core.StateDND:
		tray.SetToolTip("Tide Node — 勿扰模式（显存已释放 / 网关 503）")
		a.menuStatus.SetLabel("勿扰模式 (503)")
		a.menuDND.SetChecked(true)
	case core.StateShuttingDown:
		tray.SetToolTip("Tide Node — 正在下线")
		a.menuStatus.SetLabel("正在下线...")
		a.menuDND.SetChecked(false)
	default:
		tray.SetToolTip("Tide Node — 正在初始化")
		a.menuStatus.SetLabel("初始化中...")
		a.menuDND.SetChecked(false)
	}
	a.menuOllama.SetChecked(cfg.Providers.Ollama.Enabled)
	a.menuLAMQ.SetChecked(cfg.Providers.LAMQ.Enabled)
	a.menuImmich.SetChecked(cfg.Providers.ImmichML.Enabled)
	a.menuVision.SetChecked(cfg.Providers.Vision.Enabled)
	a.menuWhisper.SetChecked(cfg.Providers.Whisper.Enabled)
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
		Width:           1120,
		Height:          740,
		MinWidth:        920,
		MinHeight:       620,
		TitleBarStyle:   mygo.TitleBarHidden,
		TitleBarHeight:  46,
		BackgroundColor: "light-dark(#f5f6f8, #0c0f14)",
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
		Height:          680,
		MinWidth:        760,
		MinHeight:       560,
		TitleBarStyle:   mygo.TitleBarHidden,
		TitleBarHeight:  44,
		BackgroundColor: "light-dark(#f5f6f8, #0c0f14)",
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
	index    int
	label    string
	subtitle string
	icon     *ui.SVG
}

var navItems = []navItem{
	{0, "总览", "局域网 AI 算力状态与快速接入", views.IconDashboard},
	{1, "引擎", "管理本地推理引擎的启停、安装与版本", views.IconCpu},
	{2, "模型", "探索、拉取与清理本地模型及视觉缓存", views.IconBox},
	{3, "设置", "运行环境、局域网安全与智能避让策略", views.IconSliders},
	{4, "日志", "实时网关审计、运行诊断与导出", views.IconTerminal},
}

func (a *AppController) buildMainView(winRef **mygo.Window) func() {
	return func() {
		winCtx := ui.Current()

		post := func(fn func()) {
			w := *winRef
			if w != nil && !w.IsDestroyed() {
				w.Update(fn)
			}
		}

		activePage := ui.NewSignal(0)
		themeMode := ui.NewSignal(normalizeTheme(a.mgr.Config().Node.Theme))
		sidebarDND := ui.NewSignal(false)

		overviewSt := views.NewOverviewState(a.mgr)
		enginesSt := views.NewEnginesState()
		modelsSt := views.NewModelsState(a.mgr)
		settingsSt := views.NewSettingsState(a.mgr)
		logsSt := views.NewLogsState(a.mgr)

		setTheme := func(mode string) {
			norm := normalizeTheme(mode)
			themeMode.Set(norm)
			applyTheme(norm)
			_ = a.mgr.UpdateConfig(func(c *config.Config) {
				c.Node.Theme = norm
			})
		}

		nav := &views.NavActions{
			GoToOverview: func() { activePage.Set(0) },
			GoToEngines:  func() { activePage.Set(1) },
			GoToModels:   func() { activePage.Set(2) },
			GoToSettings: func() { activePage.Set(3) },
			GoToLogs: func(filterQuery string) {
				if filterQuery != "" {
					logsSt.Filter.Set("ALL")
					logsSt.Query.Set(filterQuery)
				}
				activePage.Set(4)
			},
			OpenWizard:  a.OpenWizardWindow,
			SetTheme:    setTheme,
			ThemeSignal: themeMode,
			Notify:      views.ShowToast,
		}

		// Auto-refresh fresh data when switching tabs
		firstPage := true
		ui.Watch(activePage.Get, func(page, prev int) {
			if firstPage {
				firstPage = false
				return
			}
			if page == prev {
				return
			}
			switch page {
			case 0:
				views.RefreshOverviewStats(a.mgr, overviewSt, post)
			case 1:
				views.RefreshEngines(a.mgr, enginesSt, post)
			case 2:
				views.RefreshLocalModels(a.mgr, modelsSt, post)
			case 3:
				settingsSt.InstallStatus.Set(a.mgr.InstallStatus())
			}
		})

		// Global desktop keyboard shortcuts
		ui.Shortcut(ui.Cmd, ui.Key1, func() { activePage.Set(0) })
		ui.Shortcut(ui.Cmd, ui.Key2, func() { activePage.Set(1) })
		ui.Shortcut(ui.Cmd, ui.Key3, func() { activePage.Set(2) })
		ui.Shortcut(ui.Cmd, ui.Key4, func() { activePage.Set(3) })
		ui.Shortcut(ui.Cmd, ui.Key5, func() { activePage.Set(4) })
		ui.Shortcut(ui.Cmd, ui.KeyR, func() {
			switch activePage.Peek() {
			case 0:
				views.RefreshOverviewStats(a.mgr, overviewSt, post)
				views.ShowToast(views.ToastInfo, "已刷新总览数据")
			case 1:
				views.RefreshEngines(a.mgr, enginesSt, post)
				views.ShowToast(views.ToastInfo, "已刷新引擎状态")
			case 2:
				views.RefreshLocalModels(a.mgr, modelsSt, post)
				views.ShowToast(views.ToastInfo, "已刷新本地模型")
			}
		})
		ui.Shortcut(ui.Cmd, ui.KeyS, func() {
			if activePage.Peek() == 3 {
				views.SaveSettings(a.mgr, settingsSt, nav)
			}
		})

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
				cfgNow := a.mgr.Config()
				post(func() {
					if settingsSt.DecisionCPU.Peek() != cfgNow.Providers.Decision.ForceCPU {
						settingsSt.DecisionCPU.Set(cfgNow.Providers.Decision.ForceCPU)
					}
				})
				views.RefreshOverviewStats(a.mgr, overviewSt, post)
				views.RefreshEngines(a.mgr, enginesSt, post)
				views.RefreshLocalModels(a.mgr, modelsSt, post)
			case core.EventProviderUpdated:
				views.RefreshEngines(a.mgr, enginesSt, post)
				views.RefreshLocalModels(a.mgr, modelsSt, post)
				views.RefreshOverviewStats(a.mgr, overviewSt, post)
			case core.EventDownloadQueue:
				tasks := a.mgr.DownloadTasks()
				post(func() {
					modelsSt.DownloadTasks.Set(tasks)
				})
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
						default:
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
				if logFlushScheduled.CompareAndSwap(false, true) {
					time.AfterFunc(120*time.Millisecond, func() {
						logFlushScheduled.Store(false)
						snap := a.mgr.Logs().SnapshotNewestFirst()
						metrics := a.mgr.Metrics()
						post(func() {
							if !logsSt.Paused.Peek() {
								logsSt.Logs.Set(snap)
							}
							overviewSt.Metrics.Set(metrics)
						})
					})
				}
			}
		})
		ui.OnCleanup(unsub)

		titleBar := winCtx.TitleBar()

		// Wrap the entire shell in our bespoke Tide Air theme
		ui.Themed(func() *ui.Theme {
			return views.BuildTheme(winCtx.Theme().Dark)
		}).Style(views.FillAll, s.Background(views.ColCanvas)).Children(func() {
			// Register global floating toast stack
			views.MountToastViewport()

			ui.Row().Style(views.FillAll, s.Background(views.ColCanvas)).Children(func() {
				// Left Frosted Navigation Rail
				ui.Column().Style(
					s.Width(232),
					s.Height(s.Fill),
					s.Background(views.ColRail),
					s.BorderWidth(0, 1, 0, 0),
					s.BorderColor(views.ColHairline),
				).Children(func() {
					// Brand Header (height aligned with right unified topbar)
					ui.Row().DragWindow().Style(
						s.Width(s.Fill),
						s.Height(52),
						s.Padding(0, 16),
						s.Gap(10),
						s.Align(s.Center),
						s.BorderWidth(0, 0, 1, 0),
						s.BorderColor(views.ColHairline),
					).Children(func() {
						views.BrandMark(28)
						ui.Column().Style(s.Gap(1), views.Grow1).Children(func() {
							ui.Text("Tide Node").Style(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(views.ColInk))
							ui.Text("本地算力节点 · "+version.Display()).Style(s.FontSize(10), s.TextColor(views.ColInkFaint), s.SingleLine(true))
						})
					})

					// Navigation Menu
					ui.Column().Style(s.Width(s.Fill), s.Padding(14, 12, 12, 12), s.Gap(4), views.Grow1).Children(func() {
						for _, item := range navItems {
							idx := item.index
							label := item.label
							ic := item.icon
							shortcutHint := fmt.Sprintf("Ctrl+%d", idx+1)
							ui.ButtonBase().
								Label(label).
								Tooltip(label + " (" + shortcutHint + ")").
								Style(s.Dynamic(func() s.Attr {
									base := s.Of(
										s.Direction(s.Horizontal),
										s.Width(s.Fill),
										s.Padding(9, 12),
										s.Gap(10),
										s.Radius(10),
										s.Align(s.Center),
										s.Cursor(s.CursorPointer),
									)
									if activePage.Get() == idx {
										return s.Of(
											base,
											s.Background(views.ColAccentMist),
											s.BorderWidth(1),
											s.BorderColor(views.ColAccentBorder),
										)
									}
									return s.Of(
										base,
										s.BorderWidth(1),
										s.BorderColor(s.Transparent),
										s.Hover(s.Background(views.ColSubtle)),
										s.Pressed(s.Background(views.ColSubtleHover)),
									)
								})).
								OnClick(func() { activePage.Set(idx) }).
								Children(func() {
									// Crisp vertical accent pill for active item
									ui.Box().Style(s.Dynamic(func() s.Attr {
										col := s.Transparent
										if activePage.Get() == idx {
											col = views.ColAccent
										}
										return s.Of(s.Width(3), s.Height(16), s.Radius(99), s.Background(col))
									}))
									ui.Icon(ic).Style(s.Width(16), s.Height(16), s.Dynamic(func() s.Attr {
										if activePage.Get() == idx {
											return s.TextColor(views.ColAccent)
										}
										return s.TextColor(views.ColInkMuted)
									}))
									ui.Text(label).Style(views.Grow1, s.Dynamic(func() s.Attr {
										if activePage.Get() == idx {
											return s.Of(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(views.ColInk))
										}
										return s.Of(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(views.ColInkSecondary))
									}))
									// Live engine count badge on Engines nav item
									if idx == 1 {
										ui.Text(func() string {
											return fmt.Sprintf("%d/%d", overviewSt.OnlineCount.Get(), overviewSt.TotalCount.Get())
										}).Style(
											s.FontSize(11),
											s.FontWeight(s.Medium),
											views.Tabular,
											s.Padding(2, 7),
											s.Radius(999),
											s.Background(views.ColSubtle),
											s.TextColor(views.ColInkMuted),
										)
									}
								})
						}

						ui.Spacer()

						// Sidebar Quick Node Control + Live VRAM Card (accessible from every tab)
						ui.Column().Style(
							s.Width(s.Fill),
							s.Padding(12, 12),
							s.Gap(10),
							s.Radius(13),
							s.Background(views.ColCard),
							s.BorderWidth(1),
							s.BorderColor(views.ColHairline),
							s.Shadow(views.CardShadowSubtle),
						).Children(func() {
							// Node mode + quick DND button
							ui.Row().Style(views.RowGap6, s.Width(s.Fill)).Children(func() {
								ui.Dynamic(func() {
									switch overviewSt.NodeState.Get() {
									case core.StateReady:
										views.Pill("算力在线", views.PillGreen, true)
									case core.StateDND:
										views.Pill("勿扰模式", views.PillAmber, true)
									default:
										views.Pill("启动中", views.PillNeutral, true)
									}
								})
								ui.Spacer()
								ui.ButtonBase().
									Label("切换勿扰模式").
									Tooltip(func() string {
										if overviewSt.NodeState.Get() == core.StateDND {
											return "点击恢复局域网算力服务"
										}
										return "一键切入勿扰模式并释放显存"
									}).
									Disabled(sidebarDND).
									Style(s.Dynamic(func() s.Attr {
										if overviewSt.NodeState.Get() == core.StateDND {
											return s.Of(views.BtnSoftAccent, s.Padding(4, 8), s.FontSize(11))
										}
										return s.Of(views.BtnSubtle, s.Padding(4, 8), s.FontSize(11))
									})).
									OnClick(func() {
										if sidebarDND.Peek() {
											return
										}
										toDND := overviewSt.NodeState.Peek() != core.StateDND
										sidebarDND.Set(true)
										go func() {
											err := a.mgr.SetDND(context.Background(), toDND, "")
											post(func() {
												sidebarDND.Set(false)
												if err != nil {
													views.ShowToast(views.ToastError, "切换状态失败", err.Error())
												} else if toDND {
													views.ShowToast(views.ToastWarning, "已切入勿扰模式", "显存已释放，业务请求返回 503")
												} else {
													views.ShowToast(views.ToastSuccess, "已恢复算力服务", "局域网网关重新开始调度")
												}
												views.RefreshOverviewStats(a.mgr, overviewSt, post)
											})
										}()
									}).
									Children(func() {
										ui.Icon(func() *ui.SVG {
											if overviewSt.NodeState.Get() == core.StateDND {
												return views.IconZap
											}
											return views.IconMoon
										}).Style(s.Width(12), s.Height(12))
										ui.Text(func() string {
											if overviewSt.NodeState.Get() == core.StateDND {
												return "恢复"
											}
											return "勿扰"
										})
									})
							})

							views.RowDivider()

							// Live VRAM bar
							ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
								ui.Row().Style(views.RowGap6).Children(func() {
									ui.Icon(views.IconMemory).Style(s.Width(13), s.Height(13), s.TextColor(views.ColInkMuted))
									ui.Text("显存").Style(views.Faint, views.Grow1)
									ui.Text(func() string {
										g := overviewSt.GPU.Get()
										if !g.Available {
											return "CPU 模式"
										}
										return fmt.Sprintf("%.1f / %.0f GB", float64(g.VRAMUsedMB)/1024.0, float64(g.VRAMTotalMB)/1024.0)
									}).Style(views.MonoMuted, s.FontWeight(s.Semibold))
								})
								views.MetricBar(func() float64 {
									g := overviewSt.GPU.Get()
									if !g.Available || g.VRAMTotalMB == 0 {
										return 0
									}
									return float64(g.VRAMUsedMB) / float64(g.VRAMTotalMB)
								}, 6)
								ui.Row().Style(views.RowGap6).Children(func() {
									ui.Text(func() string {
										g := overviewSt.GPU.Get()
										if !g.Available {
											return "纯 CPU 调度"
										}
										return fmt.Sprintf("%d°C · 负载 %d%%", g.TempC, g.UtilGPU)
									}).Style(views.Faint, views.Tabular, views.Grow1)
									ui.Text(func() string {
										g := overviewSt.GPU.Get()
										if !g.Available || g.VRAMTotalMB == 0 {
											return ""
										}
										return fmt.Sprintf("%.0f%%", float64(g.VRAMUsedMB)*100/float64(g.VRAMTotalMB))
									}).Style(views.MonoMuted)
								})
							})
						})
					})

					// Bottom Utility Bar: compact, understated icon buttons (theme, wizard, tray minimize)
					ui.Row().Style(
						s.Width(s.Fill),
						s.Padding(10, 12),
						s.Gap(6),
						s.Align(s.Center),
						s.BorderWidth(1, 0, 0, 0),
						s.BorderColor(views.ColHairline),
					).Children(func() {
						ui.Text(version.Display()).Style(views.Faint, views.Tabular, views.Grow1, s.SingleLine(true))

						views.IconBtn(views.IconWand, "", s.Of(views.BtnGhost, s.Gap(0), s.Padding(6, 8)), a.OpenWizardWindow).
							Label("初始化向导").
							Tooltip("重新打开初始化向导")

						views.IconBtnDynamic(
							func() *ui.SVG {
								switch themeMode.Get() {
								case "light":
									return views.IconSun
								case "dark":
									return views.IconMoon
								default:
									return views.IconMonitor
								}
							},
							func() string { return "" },
							s.Of(views.BtnGhost, s.Gap(0), s.Padding(6, 8)),
							func() {
								var next string
								switch themeMode.Peek() {
								case "light":
									next = "dark"
								case "dark":
									next = "system"
								default:
									next = "light"
								}
								setTheme(next)
								label := map[string]string{"light": "浅色", "dark": "深色", "system": "跟随系统"}[next]
								views.ShowToast(views.ToastInfo, "外观已切换为"+label)
							},
						).Label("切换外观主题").Tooltip(func() string {
							switch themeMode.Get() {
							case "light":
								return "当前：浅色主题（点击切至深色）"
							case "dark":
								return "当前：深色主题（点击跟随系统）"
							default:
								return "当前：跟随系统（点击切至浅色）"
							}
						})

						views.IconBtn(views.IconMinimize, "", s.Of(views.BtnGhost, s.Gap(0), s.Padding(6, 8)), func() {
							if w := *winRef; w != nil && !w.IsDestroyed() {
								w.Close()
							}
						}).Label("最小化到托盘").Tooltip("收起到系统托盘（后台继续运行）")
					})
				})

				// Right Main Stage with unified aligned Topbar
				ui.Column().Style(s.Height(s.Fill), s.Grow(1), s.Background(views.ColCanvas)).Children(func() {
					// Unified Topbar (height 52px matches sidebar brand header; right edge avoids Windows caption buttons)
					ui.Row().DragWindow().Style(s.Dynamic(func() s.Attr {
						b := titleBar.Get()
						rightPad := b.Right
						if rightPad < 140 {
							rightPad = 140
						}
						return s.Of(
							s.Width(s.Fill),
							s.Height(52),
							s.Padding(0, rightPad+12, 0, 28),
							s.Align(s.Center),
							s.Gap(12),
							s.Background(views.ColTopbar),
							s.BorderWidth(0, 0, 1, 0),
							s.BorderColor(views.ColHairline),
						)
					})).Children(func() {
						ui.Row().Style(views.RowGap10).Children(func() {
							ui.Text(func() string {
								idx := activePage.Get()
								if idx >= 0 && idx < len(navItems) {
									return navItems[idx].label
								}
								return "Tide Node"
							}).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(views.ColInk))
							ui.Box().Style(s.Width(1), s.Height(14), s.Background(views.ColBorderSoft))
							ui.Text(func() string {
								idx := activePage.Get()
								if idx >= 0 && idx < len(navItems) {
									return navItems[idx].subtitle
								}
								return ""
							}).Style(views.Muted, s.SingleLine(true))
						})
						ui.Spacer()
						// Subtle LAN address pill in topbar
						ui.Row().Style(
							views.RowGap6,
							s.Padding(4, 10),
							s.Radius(999),
							s.Background(views.ColSubtle),
						).Children(func() {
							ui.Box().Style(s.Dynamic(func() s.Attr {
								col := views.ColInkFaint
								switch overviewSt.NodeState.Get() {
								case core.StateReady:
									col = views.ColGreen
								case core.StateDND:
									col = views.ColAmber
								}
								return s.Of(s.Width(6), s.Height(6), s.Radius(999), s.Background(col))
							}))
							ui.Text(fmt.Sprintf("%s:%s", core.PrimaryLANIP(), a.mgr.Config().ListenPort())).Style(views.MonoMuted)
						})
					})

					ui.TabPanels(activePage,
						func() { views.RenderOverview(a.mgr, overviewSt, post, nav) },
						func() { views.RenderEngines(a.mgr, enginesSt, post, nav) },
						func() { views.RenderModels(a.mgr, modelsSt, post, nav) },
						func() { views.RenderSettings(a.mgr, settingsSt, post, nav) },
						func() { views.RenderLogs(a.mgr, logsSt, post, nav) },
					).Style(s.Width(s.Fill), s.Grow(1))
				})
			})
		})
	}
}
