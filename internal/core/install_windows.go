//go:build windows

package core

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"tide-node/internal/version"
)

const (
	uninstallRegPath = `Software\Microsoft\Windows\CurrentVersion\Uninstall\TideNode`
)

// InstallStatus describes whether Tide Node is currently running as Installed or Portable.
type InstallStatus struct {
	Mode               string // "installed" | "portable"
	CurrentExe         string
	InstallDir         string
	InstalledExe       string
	InstalledExeExists bool
	ConfigPath         string
}

func InstallDirPath() string {
	localApp := os.Getenv("LOCALAPPDATA")
	if localApp == "" {
		if home, err := os.UserHomeDir(); err == nil {
			localApp = filepath.Join(home, "AppData", "Local")
		}
	}
	return filepath.Join(localApp, "Programs", "TideNode")
}

func CurrentInstallStatus(cfgPath string) InstallStatus {
	exe, _ := os.Executable()
	installDir := InstallDirPath()
	installedExe := filepath.Join(installDir, "tide-node.exe")

	mode := "portable"
	if exe != "" && strings.EqualFold(filepath.Clean(filepath.Dir(exe)), filepath.Clean(installDir)) {
		if _, err := os.Stat(filepath.Join(installDir, "portable.flag")); err != nil {
			mode = "installed"
		}
	}
	_, err := os.Stat(installedExe)
	return InstallStatus{
		Mode:               mode,
		CurrentExe:         exe,
		InstallDir:         installDir,
		InstalledExe:       installedExe,
		InstalledExeExists: err == nil,
		ConfigPath:         cfgPath,
	}
}

// InstallToSystem installs Tide Node into %LOCALAPPDATA%\Programs\TideNode,
// creates Start Menu & Desktop shortcuts, and registers Windows Apps & Features uninstaller.
func InstallToSystem(ctx context.Context, currentCfgPath string, createDesktopShortcut bool) (string, error) {
	srcExe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("定位当前程序路径失败: %w", err)
	}
	installDir := InstallDirPath()
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		return "", fmt.Errorf("创建安装目录失败: %w", err)
	}
	dstExe := filepath.Join(installDir, "tide-node.exe")
	if !strings.EqualFold(filepath.Clean(srcExe), filepath.Clean(dstExe)) {
		if err := copyFileAtomic(srcExe, dstExe); err != nil {
			return "", fmt.Errorf("复制程序至安装目录失败: %w", err)
		}
	}

	// Copy current config.yaml to %APPDATA%\TideNode\config.yaml if absent so settings carry over cleanly.
	if cfgDir, err := os.UserConfigDir(); err == nil && currentCfgPath != "" {
		appCfg := filepath.Join(cfgDir, "TideNode", "config.yaml")
		if _, err := os.Stat(appCfg); os.IsNotExist(err) {
			if _, srcErr := os.Stat(currentCfgPath); srcErr == nil {
				_ = os.MkdirAll(filepath.Dir(appCfg), 0o755)
				_ = copyFileAtomic(currentCfgPath, appCfg)
			}
		}
	}

	// Create Start Menu shortcut
	if appData := os.Getenv("APPDATA"); appData != "" {
		startMenuLnk := filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs", "Tide Node.lnk")
		_ = createShortcut(ctx, startMenuLnk, dstExe, installDir, "Tide Node — Windows AI 算力管家")
	}
	if createDesktopShortcut {
		if home, err := os.UserHomeDir(); err == nil {
			desktopLnk := filepath.Join(home, "Desktop", "Tide Node.lnk")
			_ = createShortcut(ctx, desktopLnk, dstExe, installDir, "Tide Node — Windows AI 算力管家")
		}
	}

	// Register standard Windows Add/Remove Programs (HKCU, zero UAC needed)
	if err := writeUninstallRegistry(installDir, dstExe); err != nil {
		return dstExe, fmt.Errorf("写入系统应用卸载项失败: %w", err)
	}
	return dstExe, nil
}

// ExportPortable copies the executable & current config.yaml + portable.flag into targetDir.
func ExportPortable(targetDir, currentCfgPath string) error {
	srcExe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return err
	}
	dstExe := filepath.Join(targetDir, "tide-node.exe")
	if !strings.EqualFold(filepath.Clean(srcExe), filepath.Clean(dstExe)) {
		if err := copyFileAtomic(srcExe, dstExe); err != nil {
			return err
		}
	}
	_ = os.WriteFile(filepath.Join(targetDir, "portable.flag"), []byte("portable=true\n"), 0o644)
	if currentCfgPath != "" {
		dstCfg := filepath.Join(targetDir, "config.yaml")
		if !strings.EqualFold(filepath.Clean(currentCfgPath), filepath.Clean(dstCfg)) {
			if _, err := os.Stat(currentCfgPath); err == nil {
				_ = copyFileAtomic(currentCfgPath, dstCfg)
			}
		}
	}
	return nil
}

// UninstallFromSystem removes shortcuts, registry entries, AppData config, installed binary,
// and optionally the data directory containing engines & models.
func UninstallFromSystem(deleteDataDir bool, dataDir string) error {
	installDir := InstallDirPath()

	// 1. Remove Start Menu & Desktop shortcuts
	if appData := os.Getenv("APPDATA"); appData != "" {
		_ = os.Remove(filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs", "Tide Node.lnk"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		_ = os.Remove(filepath.Join(home, "Desktop", "Tide Node.lnk"))
	}

	// 2. Remove Add/Remove Programs registry entry
	_ = registry.DeleteKey(registry.CURRENT_USER, uninstallRegPath)

	// 3. Remove AppData config directory
	if cfgDir, err := os.UserConfigDir(); err == nil {
		_ = os.RemoveAll(filepath.Join(cfgDir, "TideNode"))
	}

	// 4. Optional: remove engines & models data_dir
	if deleteDataDir && strings.TrimSpace(dataDir) != "" {
		cleanData := filepath.Clean(dataDir)
		// Safety guard: never delete a drive root like C:\ or D:\
		if len(cleanData) > 4 {
			_ = os.RemoveAll(cleanData)
		}
	}

	// 5. Schedule delayed removal of %LOCALAPPDATA%\Programs\TideNode after process exits.
	if _, err := os.Stat(installDir); err == nil {
		cmd := exec.Command("cmd.exe", "/C", fmt.Sprintf(`ping 127.0.0.1 -n 3 >nul & rmdir /s /q "%s"`, installDir))
		cmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: windows.CREATE_NO_WINDOW,
		}
		_ = cmd.Start()
	}
	return nil
}

func writeUninstallRegistry(installDir, exePath string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, uninstallRegPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()

	_ = key.SetStringValue("DisplayName", "Tide Node")
	_ = key.SetStringValue("DisplayVersion", version.Version)
	_ = key.SetStringValue("Publisher", "Tide Node")
	_ = key.SetStringValue("InstallLocation", installDir)
	_ = key.SetStringValue("DisplayIcon", exePath)
	_ = key.SetStringValue("UninstallString", fmt.Sprintf(`"%s" --uninstall`, exePath))
	_ = key.SetDWordValue("NoModify", 1)
	_ = key.SetDWordValue("NoRepair", 1)
	return nil
}

func createShortcut(ctx context.Context, lnkPath, targetExe, workDir, desc string) error {
	ps := fmt.Sprintf(
		`$s=(New-Object -COM WScript.Shell).CreateShortcut('%s');$s.TargetPath='%s';$s.WorkingDirectory='%s';$s.Description='%s';$s.Save()`,
		escapePS(lnkPath), escapePS(targetExe), escapePS(workDir), escapePS(desc),
	)
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-WindowStyle", "Hidden", "-Command", ps)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	return cmd.Run()
}

func escapePS(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}

func copyFileAtomic(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Remove(dst)
	return os.Rename(tmp, dst)
}
