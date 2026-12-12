"""Tide Node Windows-safe launcher for LookAtMyQuant (lamq serve).

Responsibilities:
1. Ensure Windows compatibility shims (CUDA DLL search paths & POSIX os.pread polyfill
   backed by Win32 ReadFile + OVERLAPPED for parallel lock-free cold-expert streaming).
2. Inspect `lamq serve --help` so only supported CLI flags are passed across upstream updates.
3. Launch `lamq serve` bound to 127.0.0.1:<port> using the local downloaded model directory.
"""

from __future__ import annotations

import os
import subprocess
import sys
from pathlib import Path


def _install_win_pread_polyfill() -> None:
    if sys.platform != "win32" or hasattr(os, "pread"):
        return

    import ctypes
    import msvcrt
    from ctypes import wintypes

    kernel32 = ctypes.WinDLL("kernel32", use_last_error=True)

    class _OFFSET(ctypes.Structure):
        _fields_ = [("Offset", wintypes.DWORD), ("OffsetHigh", wintypes.DWORD)]

    class _DUMMYUNION(ctypes.Union):
        _fields_ = [("s", _OFFSET), ("Pointer", wintypes.LPVOID)]

    class OVERLAPPED(ctypes.Structure):
        _anonymous_ = ("u",)
        _fields_ = [
            ("Internal", ctypes.c_void_p),
            ("InternalHigh", ctypes.c_void_p),
            ("u", _DUMMYUNION),
            ("hEvent", wintypes.HANDLE),
        ]

    ReadFile = kernel32.ReadFile
    ReadFile.argtypes = [
        wintypes.HANDLE,
        wintypes.LPVOID,
        wintypes.DWORD,
        ctypes.POINTER(wintypes.DWORD),
        ctypes.POINTER(OVERLAPPED),
    ]
    ReadFile.restype = wintypes.BOOL

    ERROR_HANDLE_EOF = 38

    def _win_pread(fd: int, n: int, offset: int) -> bytes:
        if n <= 0:
            return b""
        if offset < 0:
            raise OSError("Invalid negative offset")
        handle = msvcrt.get_osfhandle(fd)
        buf = ctypes.create_string_buffer(n)
        ov = OVERLAPPED()
        ov.Offset = offset & 0xFFFFFFFF
        ov.OffsetHigh = (offset >> 32) & 0xFFFFFFFF
        read_bytes = wintypes.DWORD(0)
        ok = ReadFile(handle, buf, n, ctypes.byref(read_bytes), ctypes.byref(ov))
        if not ok:
            err = ctypes.get_last_error()
            if err == ERROR_HANDLE_EOF:
                return buf.raw[: read_bytes.value]
            raise ctypes.WinError(err)
        return buf.raw[: read_bytes.value]

    os.pread = _win_pread  # type: ignore[attr-defined]


def _find_lamq_base_cmd() -> list[str]:
    scripts_dir = Path(sys.executable).resolve().parent
    lamq_exe = scripts_dir / ("lamq.exe" if sys.platform == "win32" else "lamq")
    if lamq_exe.is_file():
        return [str(lamq_exe)]
    return [sys.executable, "-m", "runtime_mlx.cli"]


def _build_child_env() -> dict[str, str]:
    env = os.environ.copy()
    src_dir = Path(__file__).resolve().parent / "src"
    if src_dir.is_dir():
        cur_pp = env.get("PYTHONPATH", "")
        parts = [str(src_dir)]
        if cur_pp:
            parts.append(cur_pp)
        env["PYTHONPATH"] = os.pathsep.join(parts)
    return env


def _probe_serve_help(base_cmd: list[str], env: dict[str, str]) -> str:
    try:
        res = subprocess.run(
            [*base_cmd, "serve", "--help"],
            capture_output=True,
            text=True,
            timeout=15,
            check=False,
            env=env,
        )
        return (res.stdout or "") + "\n" + (res.stderr or "")
    except Exception:
        return ""


def main() -> int:
    _install_win_pread_polyfill()

    model_path = os.environ.get("LAMQ_MODEL_DIR", "").strip()
    if not model_path:
        print("LAMQ_MODEL_DIR is not set", file=sys.stderr, flush=True)
        return 2

    host = os.environ.get("LAMQ_HOST", "127.0.0.1").strip() or "127.0.0.1"
    port = os.environ.get("LAMQ_PORT", "3007").strip() or "3007"
    device = os.environ.get("LAMQ_DEVICE", "cuda").strip() or "cuda"
    router_mode = os.environ.get("LAMQ_ROUTER_MODE", "stock").strip()

    child_env = _build_child_env()
    base_cmd = _find_lamq_base_cmd()
    help_text = _probe_serve_help(base_cmd, child_env)

    cmd = [*base_cmd, "serve", model_path, "--port", port]
    if "--host" in help_text:
        cmd.extend(["--host", host])
    if device and "--device" in help_text:
        cmd.extend(["--device", device])
    if router_mode and "--router-mode" in help_text:
        cmd.extend(["--router-mode", router_mode])

    print(f"[lamq-runner] launching: {' '.join(cmd)}", flush=True)
    proc = subprocess.Popen(cmd, env=child_env)
    try:
        return proc.wait()
    except KeyboardInterrupt:
        proc.terminate()
        return proc.wait()


if __name__ == "__main__":
    raise SystemExit(main())
