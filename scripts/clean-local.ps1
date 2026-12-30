param(
    [switch]$Apply,
    [int]$LogOlderThanDays = 7
)

# Preview by default. Use -Apply to delete files. Business data is never targeted.
$ErrorActionPreference = 'Stop'
$root = [System.IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
$protectedPaths = @{}
Get-Process | ForEach-Object {
    try {
        if ($_.Path -and $_.Path.StartsWith($root, [System.StringComparison]::OrdinalIgnoreCase)) {
            $protectedPaths[$_.Path] = $true
        }
    } catch {}
}

$targets = @()
$buildDir = Join-Path $root 'build'
if (Test-Path -LiteralPath $buildDir) {
    $targets += Get-ChildItem -LiteralPath $buildDir -File | Where-Object {
        -not $protectedPaths.ContainsKey($_.FullName)
    }
}

$toolsDir = Join-Path $root 'run\tools'
if (Test-Path -LiteralPath $toolsDir) {
    $targets += Get-ChildItem -LiteralPath $toolsDir -File -Filter '*.zip'
}

$cutoff = (Get-Date).AddDays(-1 * $LogOlderThanDays)
$logsDir = Join-Path $root 'run\logs'
if (Test-Path -LiteralPath $logsDir) {
    $targets += Get-ChildItem -LiteralPath $logsDir -File | Where-Object {
        $_.LastWriteTime -lt $cutoff -or $_.Name -in @('config-test.log', 'start.err')
    }
}

$targets = $targets | Sort-Object FullName -Unique
$bytes = ($targets | Measure-Object Length -Sum).Sum
if ($null -eq $bytes) { $bytes = 0 }
if ($targets.Count -gt 0) {
    Write-Host ($targets | Select-Object FullName, Length, LastWriteTime | Format-Table -AutoSize | Out-String)
}
$mode = 'preview'
if ($Apply) { $mode = 'apply' }
Write-Host ("Cleanup candidates: {0} files, {1:N1} MB; mode={2}" -f $targets.Count, ($bytes / 1MB), $mode)
Write-Host 'Preserved: run/voice, run/media, run/pids, active process files, and secrets.'

if (-not $Apply) {
    Write-Host 'To delete the listed files: powershell -File scripts/clean-local.ps1 -Apply'
    exit 0
}

$deleted = 0
foreach ($file in $targets) {
    try {
        Remove-Item -LiteralPath $file.FullName -Force
        $deleted++
    } catch {
        Write-Warning "Skipped $($file.FullName): $($_.Exception.Message)"
    }
}
Write-Host "Deleted $deleted files."
