package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"path/filepath"

	"github.com/egoist/mygo"

	"tide-node/internal/config"
	"tide-node/internal/core"
	"tide-node/internal/gateway"
	"tide-node/internal/providers"
	"tide-node/internal/providers/decision"
	"tide-node/internal/providers/immich"
	"tide-node/internal/providers/lamq"
	"tide-node/internal/providers/ollama"
	"tide-node/internal/providers/vision"
	"tide-node/internal/providers/whisper"
	"tide-node/internal/ui"
)

func main() {
	doInstall := flag.Bool("install", false, "Install Tide Node to %LOCALAPPDATA%\\Programs\\TideNode with shortcuts & Windows uninstaller")
	doUninstall := flag.Bool("uninstall", false, "Uninstall Tide Node from Windows")
	flag.Parse()

	cfgPath := config.DefaultConfigPath()

	if *doInstall {
		dst, err := core.InstallToSystem(context.Background(), cfgPath, true)
		if err != nil {
			log.Fatalf("install failed: %v", err)
		}
		fmt.Printf("Tide Node 已安装至 %s\n", dst)
		return
	}

	if *doUninstall {
		runInteractiveUninstall(cfgPath)
		return
	}

	cfg, _, err := config.Load(cfgPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	catalog, err := config.LoadCatalog(
		filepath.Join(filepath.Dir(cfgPath), "catalog.yaml"),
		filepath.Join(cfg.Node.DataDir, "catalog.yaml"),
	)
	if err != nil {
		log.Fatalf("load catalog: %v", err)
	}

	reg := providers.NewRegistry()
	mgr := core.NewManager(cfgPath, cfg, catalog, reg)

	// Register standard Provider plugins (L4).
	_ = reg.Register(ollama.New(mgr.Config, catalog, func(line string) {
		mgr.Log(core.LogInfo, "ollama", line)
	}))
	_ = reg.Register(lamq.New(mgr.Config, catalog, func(line string) {
		mgr.Log(core.LogInfo, "lamq", line)
	}))
	_ = reg.Register(immich.New(mgr.Config, catalog, func(line string) {
		mgr.Log(core.LogInfo, "immich_ml", line)
	}))
	_ = reg.Register(decision.New(mgr.Config, catalog, func(line string) {
		mgr.Log(core.LogInfo, "decision", line)
	}))
	_ = reg.Register(vision.New(mgr.Config, catalog, func(line string) {
		mgr.Log(core.LogInfo, "vision", line)
	}))
	_ = reg.Register(whisper.New(mgr.Config, catalog, func(line string) {
		mgr.Log(core.LogInfo, "whisper", line)
	}))

	// Mount unified single-port LAN Gateway (L3) onto Core (L2).
	gw := gateway.NewServer(cfg.Gateway, mgr)
	mgr.AttachGateway(gw)

	// Launch pure-native MyGo Tray & UI Controller (L1).
	app := ui.NewAppController(mgr)
	if err := app.Run(); err != nil {
		log.Fatalf("tide-node exited with error: %v", err)
	}
}

// runInteractiveUninstall handles Windows Apps & Features uninstall cleanly with a native dialog.
func runInteractiveUninstall(cfgPath string) {
	cfg, _, _ := config.Load(cfgPath)
	dataDir := ""
	if cfg != nil {
		dataDir = cfg.Node.DataDir
	}

	mygo.App.SetName("Tide Node 卸载程序")
	mygo.App.WhenReady(func() {
		res, err := mygo.Dialog.Message(mygo.MessageOptions{
			Type:    mygo.MessageQuestion,
			Message: "确认卸载 Tide Node？",
			Detail:  fmt.Sprintf("你可以选择仅卸载客户端与快捷方式（保留 %s 中的模型和引擎），或彻底清理全部数据。", dataDir),
			Buttons: []string{"仅卸载程序（保留模型）", "彻底卸载并删除全部模型", "取消"},
		})
		if err == nil && res.Button != 2 {
			_ = mygo.App.SetOpenAtLogin(false)
			deleteData := res.Button == 1
			_ = core.UninstallFromSystem(deleteData, dataDir)
			_, _ = mygo.Dialog.Message(mygo.MessageOptions{
				Type:    mygo.MessageInfo,
				Message: "Tide Node 已卸载完成",
				Detail:  "快捷方式、系统应用列表及程序文件已清理。",
				Buttons: []string{"确定"},
			})
		}
		mygo.App.Quit()
	})
	_ = mygo.App.Run()
}
