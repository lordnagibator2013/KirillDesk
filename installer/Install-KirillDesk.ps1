<#
.SYNOPSIS
    Установщик KirillDesk (Go native, без Python).
.DESCRIPTION
    Если рядом нет KirillDesk.exe, автоматически собирает его через Go и запускает установку (--install).
#>
param(
    [string]$InstallDir = "$env:LOCALAPPDATA\KirillDesk"
)

$ErrorActionPreference = "Stop"
$RepoDir = Split-Path -Parent $PSScriptRoot
$ExePath = Join-Path $RepoDir "KirillDesk.exe"

if (-not (Test-Path $ExePath)) {
    Write-Host "KirillDesk.exe не найден — собираю из исходников Go..." -ForegroundColor Cyan
    & (Join-Path $RepoDir "build.ps1")
}

Write-Host "Устанавливаю KirillDesk в $InstallDir ..." -ForegroundColor Cyan
& $ExePath --install --install-dir $InstallDir
