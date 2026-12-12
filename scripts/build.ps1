param(
    [string]$Version = "",
    [string]$Output = "tide-node.exe",
    [switch]$RegenIcon
)

$ErrorActionPreference = "Stop"

$repoRoot = Split-Path -Parent $PSScriptRoot
Push-Location $repoRoot
try {
    if ([string]::IsNullOrWhiteSpace($Version)) {
        $verFile = Join-Path $repoRoot "internal\version\version.go"
        if ((Test-Path $verFile) -and ((Get-Content -Raw $verFile) -match 'Version\s*=\s*"([^"]+)"')) {
            $Version = $Matches[1].Trim()
        } else {
            $Version = "0.5.0"
        }
    }
    if ($RegenIcon) {
        go run ./scripts/gen_icon_syso.go
    }

    $commit = "dev"
    if (Get-Command git -ErrorAction SilentlyContinue) {
        $gitHash = (git rev-parse --short HEAD 2>$null)
        if ($LASTEXITCODE -eq 0 -and $gitHash) {
            $commit = $gitHash.Trim()
        }
    }
    $buildDate = (Get-Date).ToString("yyyy-MM-dd")

    $ldflags = @(
        "-s", "-w", "-H=windowsgui",
        "-X", "tide-node/internal/version.Version=$Version",
        "-X", "tide-node/internal/version.Commit=$commit",
        "-X", "tide-node/internal/version.BuildDate=$buildDate"
    ) -join " "

    Write-Host "Building $Output ($Version / $commit / $buildDate)..."
    go build -trimpath -ldflags="$ldflags" -o $Output ./cmd/app
    $sizeMB = [math]::Round((Get-Item $Output).Length / 1MB, 2)
    Write-Host "Done: $Output ($sizeMB MB)"
} finally {
    Pop-Location
}
