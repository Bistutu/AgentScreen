param(
    [Parameter(Mandatory = $true)][string]$Sideframe,
    [Parameter(Mandatory = $true)][string]$Output
)

$ErrorActionPreference = 'Stop'
if ($env:GITHUB_ACTIONS -ne 'true' -or $env:RUNNER_ENVIRONMENT -ne 'github-hosted' -or
    $env:RUNNER_OS -ne 'Windows' -or $env:RUNNER_ARCH -ne 'X64') {
    throw 'Run this test in an ephemeral GitHub-hosted Windows x64 job.'
}

Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
using System.Threading;

public sealed class SideframeTestOutput : IDisposable {
    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    private struct DeviceInfo {
        public uint Size;
        public string InstanceId;
        public IntPtr HardwareIds;
        public IntPtr CompatibleIds;
        public IntPtr ContainerId;
        public uint Capabilities;
        public string Description;
        public string Location;
        public string SecurityDescriptor;
    }

    [UnmanagedFunctionPointer(CallingConvention.Winapi, CharSet = CharSet.Unicode)]
    private delegate void Created(IntPtr device, int result, IntPtr context, string instanceId);

    [DllImport("Cfgmgr32.dll", CharSet = CharSet.Unicode, ExactSpelling = true)]
    private static extern int SwDeviceCreate(string enumerator, string parent, ref DeviceInfo info,
        uint propertyCount, IntPtr properties, Created callback, IntPtr context, out IntPtr device);

    [DllImport("Cfgmgr32.dll", ExactSpelling = true)]
    private static extern void SwDeviceClose(IntPtr device);

    private readonly ManualResetEventSlim ready = new ManualResetEventSlim();
    private readonly Created callback;
    private IntPtr device;
    private int result;
    public string InstanceId { get; private set; }

    public SideframeTestOutput() {
        callback = (_, status, context, instanceId) => {
            result = status;
            InstanceId = instanceId;
            ready.Set();
        };
        var info = new DeviceInfo {
            Size = (uint)Marshal.SizeOf<DeviceInfo>(),
            InstanceId = Guid.NewGuid().ToString("N"),
            HardwareIds = Marshal.StringToHGlobalUni("MttVDD\0"),
            // Removable, silent install and requires a matching driver package.
            Capabilities = 0x1 | 0x2 | 0x8,
            Description = "Sideframe QA display"
        };
        try {
            Marshal.ThrowExceptionForHR(SwDeviceCreate("SideframeQA", @"HTREE\ROOT\0", ref info,
                0, IntPtr.Zero, callback, IntPtr.Zero, out device));
            if (!ready.Wait(TimeSpan.FromSeconds(15)))
                throw new TimeoutException("Windows did not enumerate the test display adapter.");
            Marshal.ThrowExceptionForHR(result);
        } catch {
            Dispose();
            throw;
        } finally {
            Marshal.FreeHGlobal(info.HardwareIds);
        }
    }

    public void Dispose() {
        if (device != IntPtr.Zero) {
            SwDeviceClose(device);
            device = IntPtr.Zero;
        }
        ready.Dispose();
        GC.KeepAlive(callback);
    }
}
'@

$scratch = Join-Path $env:RUNNER_TEMP ("sideframe-driver-" + [Guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $scratch
$configuration = Join-Path $env:SystemDrive '\VirtualDisplayDriver'
$ownsConfiguration = $false
$display = $null
$publisherStore = $null
$addedPublisher = $false
try {
    $archive = Join-Path $scratch 'vdd.zip'
    $uri = 'https://github.com/VirtualDrivers/Virtual-Display-Driver/releases/download/25.7.23/VirtualDisplayDriver-x86.Driver.Only.zip'
    $sha256 = 'e24210692b442b39af763536330ce78b423f19342b7a7792c26de3944e418b3a'
    Invoke-WebRequest -Uri $uri -OutFile $archive -TimeoutSec 60
    if ((Get-FileHash -LiteralPath $archive -Algorithm SHA256).Hash -ne $sha256) {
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
    $staging = Start-Process -FilePath $pnputil -ArgumentList @('/add-driver', ('"{0}"' -f $inf)) -NoNewWindow -PassThru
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

    $null = New-Item -ItemType Directory -Path $configuration -ErrorAction Stop
    $ownsConfiguration = $true
    Copy-Item -LiteralPath (Join-Path $package 'vdd_settings.xml') -Destination $configuration
    $before = (& $Sideframe list --json | ConvertFrom-Json).sessions
    if ($LASTEXITCODE -ne 0) { throw 'Could not read the baseline display topology.' }
    $display = [SideframeTestOutput]::new()
    $deadline = [DateTime]::UtcNow.AddSeconds(22)
    do {
        $inventory = & $Sideframe list --json | ConvertFrom-Json
        $attached = @($inventory.sessions | Where-Object {
            $_.recognizedVirtual -and -not $_.primary -and $_.device -notin $before.device
        })
        if ($attached.Count -eq 1) { break }
        Start-Sleep -Milliseconds 400
    } while ([DateTime]::UtcNow -lt $deadline)
    if ($attached.Count -ne 1) {
        & "$env:SystemRoot\System32\pnputil.exe" /enum-devices /instanceid $display.InstanceId /drivers
        throw 'The test driver did not add one extended virtual display.'
    }
    & "$PSScriptRoot\verify-windows.ps1" -Sideframe $Sideframe -Display $attached[0].device -Output $Output
    if ($LASTEXITCODE -ne 0) { throw 'The Windows virtual display test failed.' }
} finally {
    if ($display) { $display.Dispose() }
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
        $inventory = & $Sideframe list --json | ConvertFrom-Json
        if ($LASTEXITCODE -eq 0 -and $attached[0].device -notin $inventory.sessions.device) { exit 0 }
        Start-Sleep -Milliseconds 200
    } while ([DateTime]::UtcNow -lt $deadline)
    throw 'The test display survived closing its software device.'
}
