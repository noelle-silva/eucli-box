Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

function Get-FullPath {
    param([Parameter(Mandatory = $true)][string]$Path)
    return [System.IO.Path]::GetFullPath($Path)
}

function Get-RepositoryRoot {
    $candidate = Get-FullPath (Join-Path $PSScriptRoot "..\..")
    if (-not (Test-Path -LiteralPath (Join-Path $candidate "go.mod") -PathType Leaf)) {
        throw "Cannot locate the repository root."
    }
    return $candidate
}

function Copy-RequiredFile {
    param(
        [Parameter(Mandatory = $true)][string]$Source,
        [Parameter(Mandatory = $true)][string]$Target
    )
    if (-not (Test-Path -LiteralPath $Source -PathType Leaf)) {
        throw "Required staging file not found: $Source"
    }
    New-Item -ItemType Directory -Path (Split-Path -Parent $Target) -Force | Out-Null
    Copy-Item -LiteralPath $Source -Destination $Target -Force
}

$repositoryRoot = Get-RepositoryRoot
$boxRoot = Get-FullPath (Join-Path $repositoryRoot ".dev-workspace\.dev-runtime\eucli-box")
$boxExe = Join-Path $boxRoot "eucli-box.exe"

# 开发装配直接从当前源码编译本体成品，并按散装形态把程序、清单与图标落到实例根；
# 只建立实例根本身，运行期已有的 data\ 与 programs\ 原样保留，宿主可直接以该可执行文件注册。
Write-Host "Staging current source eucli-box -> $boxRoot"
New-Item -ItemType Directory -Path $boxRoot -Force | Out-Null

$env:CGO_ENABLED = "0"
Push-Location $repositoryRoot
try {
    & go build -trimpath -ldflags "-s -w" -o $boxExe ./cmd/eucli-box
    if ($LASTEXITCODE -ne 0) {
        throw "eucli-box build failed, exit code: $LASTEXITCODE"
    }
}
finally {
    Pop-Location
}

if (-not (Test-Path -LiteralPath $boxExe -PathType Leaf)) {
    throw "eucli-box.exe not found after build: $boxExe"
}

Copy-RequiredFile -Source (Join-Path $repositoryRoot "fw-app.json") -Target (Join-Path $boxRoot "fw-app.json")
Copy-RequiredFile -Source (Join-Path $repositoryRoot "assets\icon.svg") -Target (Join-Path $boxRoot "assets\icon.svg")

# 启动配置只进开发运行目录：有 launch\launch.local.json 就复制到程序旁边，没有则清掉旧副本。
$launchSrc = Join-Path $repositoryRoot "launch\launch.local.json"
$launchDest = Join-Path $boxRoot "launch.local.json"
if (Test-Path -LiteralPath $launchSrc -PathType Leaf) {
    Copy-Item -LiteralPath $launchSrc -Destination $launchDest -Force
} elseif (Test-Path -LiteralPath $launchDest -PathType Leaf) {
    [System.IO.File]::Delete($launchDest)
}

Write-Host "Stage finished: $boxExe"
