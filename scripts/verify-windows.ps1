param(
    [Parameter(Mandatory = $true)][string]$AgentScreen,
    [string]$Display,
    [switch]$UseSingleVirtualDisplay,
    [switch]$AllowNoDesktop,
    [string]$Output = "$env:TEMP\agentscreen-windows-verification.png"
)

$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $false

$helpText = & $AgentScreen --help | Out-String
if ($LASTEXITCODE -ne 0 -or $helpText -notmatch 'AgentScreen for Windows') {
    throw 'The Windows executable did not start.'
}
$invalid = & $AgentScreen screenshot --display 'missing' | ConvertFrom-Json
if ($LASTEXITCODE -eq 0 -or $invalid.ok) { throw 'The CLI accepted an incomplete capture request.' }

if (-not [Environment]::UserInteractive -and $AllowNoDesktop -and -not ($Display -or $UseSingleVirtualDisplay)) {
    [PSCustomObject]@{ cli = $true; desktopVerified = $false; reason = 'No interactive Windows desktop on this runner.' } | ConvertTo-Json
    exit 0
}

$result = & $AgentScreen list --json | ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or -not $result.ok -or $result.sessions.Count -lt 1) {
    throw 'AgentScreen could not enumerate the Windows desktop.'
}
$primary = $result.sessions | Where-Object primary | Select-Object -First 1
if (-not $primary) { throw 'The Windows interactive desktop has no reported primary monitor.' }
$rejected = & $AgentScreen screenshot --display $primary.device --output $Output | ConvertFrom-Json
if ($LASTEXITCODE -eq 0 -or $rejected.ok) { throw 'The capture command accepted the primary physical desktop.' }

if ($UseSingleVirtualDisplay -and -not $Display) {
    $available = @($result.sessions | Where-Object { $_.recognizedVirtual -and -not $_.primary })
    if ($available.Count -ne 1) { throw 'Supply -Display or connect one non-primary test output.' }
    $Display = $available[0].device
}

if ($Display) {
    $target = $result.sessions | Where-Object {
        $_.device -eq $Display -and $_.recognizedVirtual -and -not $_.primary
    }
    if (-not $target) { throw 'Pick a recognized, non-primary virtual output from the list.' }
    Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;

public static class AgentScreenDesktop {
    [StructLayout(LayoutKind.Sequential)]
    public struct Rect { public int Left, Top, Right, Bottom; }

    [DllImport("user32.dll")]
    public static extern IntPtr SetThreadDpiAwarenessContext(IntPtr context);

    [DllImport("user32.dll")]
    public static extern IntPtr GetForegroundWindow();

    [DllImport("user32.dll")]
    public static extern bool GetWindowRect(IntPtr handle, out Rect rect);
}
'@
    Add-Type -AssemblyName System.Drawing
    $scratch = Join-Path ([System.IO.Path]::GetTempPath()) ("agentscreen-qa-" + [Guid]::NewGuid())
    $null = New-Item -ItemType Directory -Path $scratch
    $fixture = $null
    try {
        $ready = Join-Path $scratch 'ready.json'
        $script = Join-Path $PSScriptRoot '..\testdata\fixtures\windows-display.ps1'
        $focused = [AgentScreenDesktop]::GetForegroundWindow()
        $launch = @{
            FilePath = "$env:SystemRoot\System32\WindowsPowerShell\v1.0\powershell.exe"
            ArgumentList = @('-NoProfile', '-STA', '-File', ('"{0}"' -f $script), '-ReadyFile', ('"{0}"' -f $ready))
            WindowStyle = 'Hidden'
            PassThru = $true
        }
        $fixture = Start-Process @launch
        $deadline = [DateTime]::UtcNow.AddSeconds(15)
        while (-not (Test-Path -LiteralPath $ready) -and -not $fixture.HasExited -and [DateTime]::UtcNow -lt $deadline) {
            Start-Sleep -Milliseconds 100
        }
        if (-not (Test-Path -LiteralPath $ready)) { throw 'The Windows test window did not start.' }
        $window = Get-Content -LiteralPath $ready -Raw | ConvertFrom-Json
        if ($window.pid -ne $fixture.Id -or -not $window.handle) { throw 'Invalid test window identity.' }
        $handle = [IntPtr]::new([long]$window.handle)

        $move = & $AgentScreen move --display $Display --pid $fixture.Id --window 0 | ConvertFrom-Json
        if ($LASTEXITCODE -ne 0 -or -not $move.ok) { throw "Virtual screen window movement failed. $($move.error)" }
        $previousDPI = [AgentScreenDesktop]::SetThreadDpiAwarenessContext([IntPtr]::new(-4))
        try {
            $bounds = New-Object 'AgentScreenDesktop+Rect'
            if (-not [AgentScreenDesktop]::GetWindowRect($handle, [ref]$bounds)) {
                throw 'Could not read the moved test window bounds.'
            }
        } finally {
            if ($previousDPI -ne [IntPtr]::Zero) {
                $null = [AgentScreenDesktop]::SetThreadDpiAwarenessContext($previousDPI)
            }
        }
        if ($bounds.Left -lt $target.bounds.left -or $bounds.Right -gt $target.bounds.right -or
            $bounds.Top -lt $target.bounds.top -or $bounds.Bottom -gt $target.bounds.bottom) {
            throw 'The test window was outside the selected virtual display.'
        }
        if ([AgentScreenDesktop]::GetForegroundWindow() -ne $focused -or $focused -eq $handle) {
            throw 'The foreground window changed during the test window movement.'
        }
        Start-Sleep -Milliseconds 400
        $capture = & $AgentScreen screenshot --display $Display --output $Output | ConvertFrom-Json
        if ($LASTEXITCODE -ne 0 -or -not $capture.ok) { throw "Virtual screen capture failed. $($capture.error)" }
        $image = New-Object System.Drawing.Bitmap $Output
        try {
            if ($image.Width -ne ($target.bounds.right - $target.bounds.left) -or
                $image.Height -ne ($target.bounds.bottom - $target.bounds.top)) {
                throw 'The resulting PNG does not match the virtual display.'
            }
            $x = [int](($bounds.Left + $bounds.Right) / 2) - $target.bounds.left
            $y = [int](($bounds.Top + $bounds.Bottom) / 2) - $target.bounds.top
            $pixel = $image.GetPixel($x, $y)
            if ($pixel.G -lt 120 -or $pixel.G -lt ($pixel.R + 50) -or $pixel.G -lt ($pixel.B + 20)) {
                throw 'The captured virtual screen does not show the green test window.'
            }
        } finally {
            $image.Dispose()
        }
        if ([AgentScreenDesktop]::GetForegroundWindow() -ne $focused) {
            throw 'The foreground window changed during capture.'
        }
    } finally {
        if ($fixture) {
            if (-not $fixture.HasExited) { $fixture.Kill() }
            $null = $fixture.WaitForExit(5000)
            $fixture.Dispose()
        }
        Remove-Item -Recurse -Force -LiteralPath $scratch
    }
}
[PSCustomObject]@{
    cli = $true
    desktopVerified = $true
    rejectedPrimary = $true
    testedVirtualCapture = [bool]$Display
    testedWindowMove = [bool]$Display
    foregroundUnchangedAtChecks = [bool]$Display
} | ConvertTo-Json

# The expected rejection leaves LASTEXITCODE nonzero on hosted PowerShell runners.
exit 0
