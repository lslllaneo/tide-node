//go:build windows

package core

import (
	"bytes"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"unsafe"
)

// GPUSnapshot holds on-demand hardware telemetry read from nvml.dll without cgo.
type GPUSnapshot struct {
	Available   bool   `json:"available"`
	Name        string `json:"name,omitempty"`
	VRAMTotalMB uint64 `json:"vram_total_mb"`
	VRAMUsedMB  uint64 `json:"vram_used_mb"`
	VRAMFreeMB  uint64 `json:"vram_free_mb"`
	TempC       uint32 `json:"temp_c"`
	UtilGPU     uint32 `json:"util_gpu"`
	Error       string `json:"error,omitempty"`
}

type nvmlMemory struct {
	Total uint64
	Free  uint64
	Used  uint64
}

type nvmlUtilization struct {
	GPU    uint32
	Memory uint32
}

const (
	nvmlSuccess            = 0
	nvmlTemperatureGPU     = 0
	nvmlDeviceNameBufBytes = 96
)

// GPUMonitor samples NVIDIA GPU metrics via syscall.NewLazyDLL("nvml.dll").
// If no NVIDIA driver is installed, it smoothly degrades to CPU-only mode.
type GPUMonitor struct {
	mu          sync.Mutex
	tried       bool
	available   bool
	initErr     string
	dll         *syscall.LazyDLL
	device      uintptr
	deviceName  string
	pShutdown   *syscall.LazyProc
	pMemoryInfo *syscall.LazyProc
	pTemp       *syscall.LazyProc
	pUtil       *syscall.LazyProc
}

func NewGPUMonitor() *GPUMonitor {
	return &GPUMonitor{}
}

func findNVMLPath() string {
	candidates := []string{
		"nvml.dll",
		filepath.Join(os.Getenv("SystemRoot"), "System32", "nvml.dll"),
		filepath.Join(os.Getenv("ProgramFiles"), "NVIDIA Corporation", "NVSMI", "nvml.dll"),
	}
	for _, p := range candidates {
		if p == "nvml.dll" {
			continue
		}
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "nvml.dll"
}

func (m *GPUMonitor) initLocked() {
	if m.tried {
		return
	}
	m.tried = true

	dll := syscall.NewLazyDLL(findNVMLPath())
	if err := dll.Load(); err != nil {
		m.available = false
		m.initErr = "未检测到 NVIDIA 驱动 (nvml.dll)，已降级为仅 CPU 模式"
		return
	}

	pInit := dll.NewProc("nvmlInit_v2")
	if err := pInit.Find(); err != nil {
		pInit = dll.NewProc("nvmlInit")
	}
	r1, _, _ := pInit.Call()
	if r1 != nvmlSuccess {
		m.available = false
		m.initErr = "NVML 初始化失败，已降级为仅 CPU 模式"
		return
	}

	pHandle := dll.NewProc("nvmlDeviceGetHandleByIndex_v2")
	if err := pHandle.Find(); err != nil {
		pHandle = dll.NewProc("nvmlDeviceGetHandleByIndex")
	}
	var dev uintptr
	r1, _, _ = pHandle.Call(0, uintptr(unsafe.Pointer(&dev)))
	if r1 != nvmlSuccess || dev == 0 {
		m.available = false
		m.initErr = "未发现可用的 NVIDIA GPU 设备"
		return
	}

	name := "NVIDIA GPU"
	pName := dll.NewProc("nvmlDeviceGetName")
	if pName.Find() == nil {
		buf := make([]byte, nvmlDeviceNameBufBytes)
		if r, _, _ := pName.Call(dev, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); r == nvmlSuccess {
			if idx := bytes.IndexByte(buf, 0); idx >= 0 {
				name = string(buf[:idx])
			} else {
				name = string(buf)
			}
		}
	}

	m.dll = dll
	m.device = dev
	m.deviceName = name
	m.pShutdown = dll.NewProc("nvmlShutdown")
	m.pMemoryInfo = dll.NewProc("nvmlDeviceGetMemoryInfo")
	m.pTemp = dll.NewProc("nvmlDeviceGetTemperature")
	m.pUtil = dll.NewProc("nvmlDeviceGetUtilizationRates")
	m.available = true
}

// Sample performs a single on-demand NVML query (zero background goroutines or timers).
func (m *GPUMonitor) Sample() GPUSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initLocked()
	if !m.available {
		return GPUSnapshot{
			Available: false,
			Error:     m.initErr,
		}
	}

	snap := GPUSnapshot{
		Available: true,
		Name:      m.deviceName,
	}

	if m.pMemoryInfo.Find() == nil {
		var mem nvmlMemory
		if r, _, _ := m.pMemoryInfo.Call(m.device, uintptr(unsafe.Pointer(&mem))); r == nvmlSuccess {
			snap.VRAMTotalMB = mem.Total / (1024 * 1024)
			snap.VRAMUsedMB = mem.Used / (1024 * 1024)
			snap.VRAMFreeMB = mem.Free / (1024 * 1024)
		}
	}

	if m.pTemp.Find() == nil {
		var temp uint32
		if r, _, _ := m.pTemp.Call(m.device, uintptr(nvmlTemperatureGPU), uintptr(unsafe.Pointer(&temp))); r == nvmlSuccess {
			snap.TempC = temp
		}
	}

	if m.pUtil.Find() == nil {
		var util nvmlUtilization
		if r, _, _ := m.pUtil.Call(m.device, uintptr(unsafe.Pointer(&util))); r == nvmlSuccess {
			snap.UtilGPU = util.GPU
		}
	}

	return snap
}

func (m *GPUMonitor) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.available && m.pShutdown != nil && m.pShutdown.Find() == nil {
		_, _, _ = m.pShutdown.Call()
	}
	m.available = false
}
