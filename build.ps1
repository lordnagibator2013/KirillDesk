# Сборка нативного KirillDesk.exe (без окна консоли, со встроенным веб-интерфейсом)
$ErrorActionPreference = "Stop"
Set-Location $PSScriptRoot

$GoExe = if (Get-Command go -ErrorAction SilentlyContinue) { "go" } else { "C:\Program Files\Go\bin\go.exe" }
& $GoExe test ./... -v
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

& $GoExe build -trimpath -ldflags="-s -w -H=windowsgui" -o KirillDesk.exe .
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

$fi = Get-Item .\KirillDesk.exe
Write-Host ("Собран KirillDesk.exe ({0:N2} МБ)" -f ($fi.Length / 1MB)) -ForegroundColor Green
