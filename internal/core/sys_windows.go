//go:build windows

package core

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const firewallRuleName = "Tide Node LAN Gateway"

// DetectLANIPs returns local IPv4 addresses sorted with typical home LAN interfaces first.
func DetectLANIPs() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return []string{"127.0.0.1"}
	}
	type scoredIP struct {
		ip    string
		score int
	}
	var list []scoredIP
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		nameLower := strings.ToLower(iface.Name)
		isVirtual := strings.Contains(nameLower, "vethernet") ||
			strings.Contains(nameLower, "wsl") ||
			strings.Contains(nameLower, "docker") ||
			strings.Contains(nameLower, "virtualbox") ||
			strings.Contains(nameLower, "vmware") ||
			strings.Contains(nameLower, "tailscale") ||
			strings.Contains(nameLower, "zerotier")

		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			v4 := ipNet.IP.To4()
			if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() {
				continue
			}
			score := 10
			if !isVirtual {
				score += 50
			}
			if v4[0] == 192 && v4[1] == 168 {
				score += 30
			} else if v4[0] == 10 {
				score += 20
			} else if v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31 {
				score += 15
			}
			list = append(list, scoredIP{ip: v4.String(), score: score})
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].score != list[j].score {
			return list[i].score > list[j].score
		}
		return list[i].ip < list[j].ip
	})
	if len(list) == 0 {
		return []string{"127.0.0.1"}
	}
	out := make([]string, 0, len(list))
	seen := make(map[string]struct{}, len(list))
	for _, item := range list {
		if _, ok := seen[item.ip]; ok {
			continue
		}
		seen[item.ip] = struct{}{}
		out = append(out, item.ip)
	}
	return out
}

// PrimaryLANIP returns the best guess LAN IPv4 address for Synology / client connection cards.
func PrimaryLANIP() string {
	ips := DetectLANIPs()
	if len(ips) == 0 {
		return "127.0.0.1"
	}
	return ips[0]
}

// ListRunningProcesses enumerates running Windows .exe image names via CreateToolhelp32Snapshot
// with zero subprocess overhead.
func ListRunningProcesses() ([]string, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return nil, err
	}

	seen := make(map[string]string)
	for {
		name := windows.UTF16ToString(entry.ExeFile[:])
		if name != "" {
			lower := strings.ToLower(name)
			if _, ok := seen[lower]; !ok {
				seen[lower] = name
			}
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}

	out := make([]string, 0, len(seen))
	for _, v := range seen {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i]) < strings.ToLower(out[j])
	})
	return out, nil
}

// FreeDiskSpaceGB returns available free disk space in GiB for the volume containing path.
func FreeDiskSpaceGB(path string) (float64, error) {
	if path == "" {
		path = `C:\`
	}
	vol := filepath.VolumeName(path)
	if vol != "" {
		path = vol + `\`
	}
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var freeBytesAvailable, totalBytes, totalFreeBytes uint64
	if err := windows.GetDiskFreeSpaceEx(ptr, &freeBytesAvailable, &totalBytes, &totalFreeBytes); err != nil {
		return 0, err
	}
	return float64(freeBytesAvailable) / (1024 * 1024 * 1024), nil
}

// FirewallStatus describes whether the Tide Node inbound firewall rule is active.
type FirewallStatus struct {
	Configured bool   `json:"configured"`
	Detail     string `json:"detail"`
}

func runHiddenCmd(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.CombinedOutput()
}

// CheckFirewallRule checks whether the Windows Firewall inbound rule exists for Tide Node.
func CheckFirewallRule(ctx context.Context, port string) FirewallStatus {
	out, err := runHiddenCmd(ctx, "netsh", "advfirewall", "firewall", "show", "rule", "name="+firewallRuleName)
	text := string(out)
	if err == nil && strings.Contains(text, firewallRuleName) && strings.Contains(text, port) {
		return FirewallStatus{
			Configured: true,
			Detail:     fmt.Sprintf("已放行局域网 TCP %s 端口", port),
		}
	}
	return FirewallStatus{
		Configured: false,
		Detail:     fmt.Sprintf("尚未配置 TCP %s 局域网防火墙放行规则", port),
	}
}

// EnsureFirewallRule creates or updates the inbound Windows Firewall rule for the gateway port.
// If current process is not elevated, it requests UAC elevation via ShellExecuteW("runas").
func EnsureFirewallRule(ctx context.Context, port string) error {
	// First attempt directly (succeeds if already running as Administrator).
	_, _ = runHiddenCmd(ctx, "netsh", "advfirewall", "firewall", "delete", "rule", "name="+firewallRuleName)
	out, err := runHiddenCmd(ctx,
		"netsh", "advfirewall", "firewall", "add", "rule",
		"name="+firewallRuleName,
		"dir=in",
		"action=allow",
		"protocol=TCP",
		"localport="+port,
		"profile=private,domain",
	)
	if err == nil {
		return nil
	}
	if !strings.Contains(strings.ToLower(string(out)), "elevation") &&
		!strings.Contains(string(out), "权限") &&
		!strings.Contains(string(out), "管理员") {
		// Fall back to UAC elevation anyway on access errors.
	}
	return runElevatedNetsh(port)
}

func runElevatedNetsh(port string) error {
	shell32 := windows.NewLazySystemDLL("shell32.dll")
	proc := shell32.NewProc("ShellExecuteW")
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString("netsh.exe")
	paramsStr := fmt.Sprintf(`advfirewall firewall add rule name="%s" dir=in action=allow protocol=TCP localport=%s profile=private,domain`, firewallRuleName, port)
	params, _ := windows.UTF16PtrFromString(paramsStr)
	r1, _, err := proc.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		uintptr(unsafe.Pointer(params)),
		0,
		0, // SW_HIDE
	)
	if r1 <= 32 {
		return fmt.Errorf("UAC 提权配置防火墙失败: %v", err)
	}
	return nil
}

// FriendlyError converts raw OS/engine errors into user-friendly Chinese hints.
type FriendlyError struct {
	Title  string
	Detail string
	Action string
}

func TranslateError(err error) FriendlyError {
	if err == nil {
		return FriendlyError{}
	}
	msg := err.Error()
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "requires mlx") || strings.Contains(low, "mlx runtime"):
		return FriendlyError{
			Title:  "当前 Ollama 缺少 MLX-CUDA 运行时",
			Detail: "该模型需要 Ollama MLX-CUDA 扩展组件 (mlx_cuda_v13)。你本机可能把 MLX 安装在了系统盘 Ollama 目录，而 Tide Node 启动的是数据盘便携版 Ollama。",
			Action: "请前往「引擎」页点击 Ollama 的「更新引擎」，自动补装匹配版本的 MLX-CUDA 扩展包",
		}
	case strings.Contains(low, "manifest unknown") || strings.Contains(low, "pull model manifest: file does not exist"):
		return FriendlyError{
			Title:  "模型或标签不存在",
			Detail: "Ollama 官方仓库未找到该模型 Tag：" + msg,
			Action: "请检查模型名称拼写，或从搜索结果中选择可用规格",
		}
	case strings.Contains(low, "connection refused") || strings.Contains(low, "connectex"):
		return FriendlyError{
			Title:  "无法连接本地推理引擎",
			Detail: "目标服务未响应，请确认对应引擎已在“引擎”页启动。",
			Action: "前往“引擎”页检查运行状态",
		}
	case strings.Contains(low, "address already in use") || strings.Contains(low, "only one usage of each socket address"):
		return FriendlyError{
			Title:  "监听端口被占用",
			Detail: "目标端口已被其他程序占用：" + msg,
			Action: "请在“设置”页修改网关监听端口（如 9001）后重试",
		}
	case strings.Contains(low, "cuda") && (strings.Contains(low, "dll") || strings.Contains(low, "cudnn") || strings.Contains(low, "cublas")):
		return FriendlyError{
			Title:  "缺少 CUDA 运行时组件",
			Detail: "Immich ML 的 CUDA 模式依赖 NVIDIA CUDA/cuDNN 动态库。",
			Action: "可安装 CUDA Toolkit，或在“设置”页将 Immich ML 加速后端切换为 directml（免装 CUDA）后重新同步",
		}
	case strings.Contains(low, "uv") && (strings.Contains(low, "sync") || strings.Contains(low, "download") || strings.Contains(low, "network")):
		return FriendlyError{
			Title:  "原生 Python 环境拉取失败",
			Detail: msg,
			Action: "请检查网络或确认镜像源已切换为 cn（清华 PyPI + 国内代理）后重试",
		}
	case strings.Contains(low, "out of memory") || strings.Contains(low, "cuda") && strings.Contains(low, "memory"):
		return FriendlyError{
			Title:  "显卡显存不足 (12GB)",
			Detail: "当前模型或并发任务超出 RTX 4070 Ti 可用显存。",
			Action: "请点击“一键清空显存”或保持 GPU 并发上限为 1",
		}
	case strings.Contains(low, "access is denied") || strings.Contains(low, "elevation"):
		return FriendlyError{
			Title:  "需要管理员权限",
			Detail: "修改 Windows 防火墙规则需要 UAC 管理员确认。",
			Action: "请在弹出的系统授权框中点击“是”",
		}
	default:
		return FriendlyError{
			Title:  "操作失败",
			Detail: msg,
			Action: "可查看实时日志了解详细信息",
		}
	}
}
