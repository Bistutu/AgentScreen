param(
    [Parameter(Mandatory = $true)][string]$AgentScreen,
    [Parameter(Mandatory = $true)][string]$Output,
    [ValidateSet('800x600', '1920x1080', '3840x2160')][string]$Size = '3840x2160'
)

$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $false
$packages = @{
    X64 = @{
        File = 'VirtualDisplayDriver-x86.Driver.Only.zip'
        SHA256 = 'e24210692b442b39af763536330ce78b423f19342b7a7792c26de3944e418b3a'
    }
    ARM64 = @{
        File = 'VirtualDisplayDriver-ARM64.Driver.Only.zip'
        SHA256 = 'dcd487161469c726bab60f174a7e7f70ee02afd437cad0d5c0e6755953de5a25'
    }
}
if ($env:GITHUB_ACTIONS -ne 'true' -or $env:RUNNER_ENVIRONMENT -ne 'github-hosted' -or
    $env:RUNNER_OS -ne 'Windows' -or -not $env:RUNNER_ARCH -or -not $packages.ContainsKey($env:RUNNER_ARCH)) {
    throw 'Run this test in an ephemeral GitHub-hosted Windows x64 or ARM64 job.'
}
$release = $packages[$env:RUNNER_ARCH]

Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
using System.Text;

public static class AgentScreenTestOutput {
    [StructLayout(LayoutKind.Sequential)]
    private struct DeviceInfo {
        public uint Size;
        public Guid ClassGuid;
        public uint DeviceInstance;
        public IntPtr Reserved;
    }

    [DllImport("Setupapi.dll", SetLastError = true)]
    private static extern IntPtr SetupDiCreateDeviceInfoList(ref Guid classGuid, IntPtr hwnd);

    [DllImport("Setupapi.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern bool SetupDiCreateDeviceInfo(IntPtr set, string name, ref Guid classGuid,
        string description, IntPtr hwnd, uint flags, ref DeviceInfo info);

    [DllImport("Setupapi.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern bool SetupDiSetDeviceRegistryProperty(IntPtr set, ref DeviceInfo info,
        uint property, byte[] value, uint length);

    [DllImport("Setupapi.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern bool SetupDiGetDeviceInstanceId(IntPtr set, ref DeviceInfo info,
        StringBuilder instanceId, uint size, IntPtr requiredSize);

    [DllImport("Setupapi.dll", SetLastError = true)]
    private static extern bool SetupDiCallClassInstaller(uint request, IntPtr set, ref DeviceInfo info);

    [DllImport("Setupapi.dll", SetLastError = true)]
    private static extern bool SetupDiDestroyDeviceInfoList(IntPtr set);

    private static void Check(bool ok, string operation) {
        if (!ok) throw new Win32Exception(Marshal.GetLastWin32Error(), operation);
    }

    public static string Register() {
        const uint GenerateID = 1, HardwareID = 1, RegisterDevice = 0x19;
        var display = new Guid("4d36e968-e325-11ce-bfc1-08002be10318");
        IntPtr set = SetupDiCreateDeviceInfoList(ref display, IntPtr.Zero);
        Check(set != new IntPtr(-1), "Open device registration");
        try {
            var info = new DeviceInfo { Size = (uint)Marshal.SizeOf<DeviceInfo>() };
            Check(SetupDiCreateDeviceInfo(set, "AgentScreenTestDisplay", ref display, "AgentScreen QA display",
                IntPtr.Zero, GenerateID, ref info), "Create root display device");
            byte[] hardwareID = Encoding.Unicode.GetBytes(@"Root\MttVDD" + "\0\0");
            Check(SetupDiSetDeviceRegistryProperty(set, ref info, HardwareID, hardwareID,
                (uint)hardwareID.Length), "Set the signed driver's hardware ID");
            var instance = new StringBuilder(256);
            Check(SetupDiGetDeviceInstanceId(set, ref info, instance, (uint)instance.Capacity, IntPtr.Zero),
                "Read the test device instance ID");
            Check(SetupDiCallClassInstaller(RegisterDevice, set, ref info), "Register the test device");
            return instance.ToString();
        } finally {
            SetupDiDestroyDeviceInfoList(set);
        }
    }
}
'@

$scratch = Join-Path $env:RUNNER_TEMP ("agentscreen-driver-" + [Guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $scratch
$configuration = Join-Path $env:SystemDrive '\VirtualDisplayDriver'
$ownsConfiguration = $false
$instance = $null
$publisherStore = $null
$addedPublisher = $false
try {
    $archive = Join-Path $scratch 'vdd.zip'
    $uri = "https://github.com/VirtualDrivers/Virtual-Display-Driver/releases/download/25.7.23/$($release.File)"
    Invoke-WebRequest -Uri $uri -OutFile $archive -TimeoutSec 60
    if ((Get-FileHash -LiteralPath $archive -Algorithm SHA256).Hash -ne $release.SHA256) {
        throw 'The driver archive differs from the pinned release.'
    }
    Expand-Archive -LiteralPath $archive -DestinationPath $scratch
    $package = Join-Path $scratch 'VirtualDisplayDriver'
    $signature = Get-AuthenticodeSignature -LiteralPath (Join-Path $package 'mttvdd.cat')
    Write-Host "Catalog signature $($signature.Status), $($signature.SignerCertificate.Subject)"
    if ($signature.Status -ne 'Valid' -or $signature.SignerCertificate.Subject -notmatch '(^|, )CN=SignPath Foundation(,|$)') {
        throw 'Windows did not verify the pinned driver catalog and its expected publisher.'
    }
    # PnP may request consent for an unfamiliar publisher, even with a valid catalog.
    # This store belongs to the disposable runner and only the verified leaf is added.
    $publisherStore = [System.Security.Cryptography.X509Certificates.X509Store]::new('TrustedPublisher', 'LocalMachine')
    $publisherStore.Open('ReadWrite')
    $known = $publisherStore.Certificates.Find('FindByThumbprint', $signature.SignerCertificate.Thumbprint, $false)
    if ($known.Count -eq 0) {
        $publisherStore.Add($signature.SignerCertificate)
        $addedPublisher = $true
    }
    $inf = Join-Path $package 'MttVDD.inf'
    $pnputil = "$env:SystemRoot\System32\pnputil.exe"
    $null = New-Item -ItemType Directory -Path $configuration -ErrorAction Stop
    $ownsConfiguration = $true
    $width, $height = $Size -split 'x' | ForEach-Object { [int]$_ }
    [xml]$settings = Get-Content -LiteralPath (Join-Path $package 'vdd_settings.xml') -Raw
    $modes = $settings.vdd_settings.resolutions
    $preferred = $modes.resolution | Where-Object {
        [int]$_.width -eq $width -and [int]$_.height -eq $height
    } | Select-Object -First 1
    if (-not $preferred) { throw "The pinned driver configuration has no $Size mode." }
    $mode = $preferred.CloneNode($true)
    $modes.RemoveAll()
    $null = $modes.AppendChild($mode)
    $settings.Save((Join-Path $configuration 'vdd_settings.xml'))
    $before = (& $AgentScreen list --json | ConvertFrom-Json).sessions
    if ($LASTEXITCODE -ne 0) { throw 'Could not read the baseline display topology.' }
    $instance = [AgentScreenTestOutput]::Register()
    Write-Host "Created test device instance $instance"
    $staging = Start-Process -FilePath $pnputil -ArgumentList @('/add-driver', ('"{0}"' -f $inf), '/install') -NoNewWindow -PassThru
    try {
        if (-not $staging.WaitForExit(45000)) {
            $staging.Kill($true)
            throw 'Windows Plug and Play did not finish staging the driver within 45 seconds.'
        }
        if ($staging.ExitCode -ne 0) { throw "Driver staging exited with code $($staging.ExitCode)." }
    } catch {
        Get-Content -LiteralPath "$env:SystemRoot\INF\setupapi.dev.log" -Tail 100 | Write-Host
        throw
    } finally {
        $staging.Dispose()
    }

    $deadline = [DateTime]::UtcNow.AddSeconds(22)
    do {
        $inventory = & $AgentScreen list --json | ConvertFrom-Json
        $attached = @($inventory.sessions | Where-Object {
            $_.recognizedVirtual -and -not $_.primary -and $_.device -notin $before.device
        })
        if ($attached.Count -eq 1) { break }
        Start-Sleep -Milliseconds 400
    } while ([DateTime]::UtcNow -lt $deadline)
    if ($attached.Count -ne 1) {
        & $pnputil /enum-devices /instanceid $instance /drivers | Out-Host
        throw 'The test driver did not add one extended virtual display.'
    }
    $bounds = $attached[0].bounds
    $activeSize = "$($bounds.right - $bounds.left)x$($bounds.bottom - $bounds.top)"
    if ($activeSize -ne $Size) { throw "Windows activated $activeSize for the requested $Size output." }
    Write-Host "Test display active at $activeSize"
    & "$PSScriptRoot\verify-windows.ps1" -AgentScreen $AgentScreen -Display $attached[0].device -Output $Output
    if ($LASTEXITCODE -ne 0) { throw 'The Windows virtual display test failed.' }
} finally {
    if ($instance) { & $pnputil /remove-device $instance | Out-Host }
    if ($publisherStore) {
        if ($addedPublisher) { $publisherStore.Remove($signature.SignerCertificate) }
        $publisherStore.Dispose()
    }
    if ($ownsConfiguration) { Remove-Item -Recurse -Force -LiteralPath $configuration }
    Remove-Item -Recurse -Force -LiteralPath $scratch
}

if ($attached.Count -eq 1) {
    $deadline = [DateTime]::UtcNow.AddSeconds(8)
    do {
        $inventory = & $AgentScreen list --json | ConvertFrom-Json
        if ($LASTEXITCODE -eq 0 -and $attached[0].device -notin $inventory.sessions.device) { exit 0 }
        Start-Sleep -Milliseconds 200
    } while ([DateTime]::UtcNow -lt $deadline)
    throw 'The test display survived closing its software device.'
}
