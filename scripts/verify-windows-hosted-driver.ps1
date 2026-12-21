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
    try {
        & "$PSScriptRoot\verify-windows.ps1" -AgentScreen $AgentScreen -Display $attached[0].device -Output $Output
        if ($LASTEXITCODE -ne 0) { throw 'The Windows virtual display test failed.' }
    } catch {
        Write-Host '=== Read-only virtual display capture diagnostics ==='
        try {
            $diagDevice = $attached[0].device
            $diagBounds = $attached[0].bounds
            $diagW = $diagBounds.right - $diagBounds.left
            $diagH = $diagBounds.bottom - $diagBounds.top
            Write-Host "Target: $diagDevice bounds=($($diagBounds.left),$($diagBounds.top))-($($diagBounds.right),$($diagBounds.bottom)) ${diagW}x${diagH} arch=$env:RUNNER_ARCH"

            if (Test-Path -LiteralPath $Output) {
                Add-Type -AssemblyName System.Drawing
                $bmp = New-Object System.Drawing.Bitmap $Output
                try {
                    $center = $bmp.GetPixel([int]($bmp.Width / 2), [int]($bmp.Height / 2))
                    $minR = 255; $maxR = 0; $minG = 255; $maxG = 0; $minB = 255; $maxB = 0; $minA = 255; $maxA = 0
                    $samples = New-Object System.Collections.Generic.HashSet[string]
                    for ($gy = 0; $gy -lt 8; $gy++) {
                        for ($gx = 0; $gx -lt 8; $gx++) {
                            $sx = [int](($gx + 0.5) * $bmp.Width / 8)
                            $sy = [int](($gy + 0.5) * $bmp.Height / 8)
                            $p = $bmp.GetPixel($sx, $sy)
                            $null = $samples.Add(('{0},{1},{2},{3}' -f $p.R, $p.G, $p.B, $p.A))
                            if ($p.R -lt $minR) { $minR = $p.R }; if ($p.R -gt $maxR) { $maxR = $p.R }
                            if ($p.G -lt $minG) { $minG = $p.G }; if ($p.G -gt $maxG) { $maxG = $p.G }
                            if ($p.B -lt $minB) { $minB = $p.B }; if ($p.B -gt $maxB) { $maxB = $p.B }
                            if ($p.A -lt $minA) { $minA = $p.A }; if ($p.A -gt $maxA) { $maxA = $p.A }
                        }
                    }
                    Write-Host ("PNG $($bmp.Width)x$($bmp.Height) fmt=$($bmp.PixelFormat) center=RGBA($($center.R),$($center.G),$($center.B),$($center.A)) " +
                        "sampledUnique=$($samples.Count) R=[$minR..$maxR] G=[$minG..$maxG] B=[$minB..$maxB] A=[$minA..$maxA]")
                } finally {
                    $bmp.Dispose()
                }
            } else {
                Write-Host "Output PNG not found: $Output"
            }

            Get-CimInstance Win32_VideoController -ErrorAction SilentlyContinue | ForEach-Object {
                Write-Host "VideoController: Name='$($_.Name)' Compat='$($_.AdapterCompatibility)' Driver='$($_.DriverVersion)' Status='$($_.Status)'"
            }

            Add-Type -ReferencedAssemblies 'System.Windows.Forms', 'System.Drawing' -TypeDefinition @'
using System;
using System.Drawing;
using System.Runtime.InteropServices;
using System.Text;
using System.Threading;
using System.Windows.Forms;

public static class AgentScreenDiag {
    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    private struct DisplayDevice {
        public uint Size;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 32)] public string Name;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 128)] public string Description;
        public uint Flags;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 128)] public string ID;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 128)] public string Key;
    }
    [StructLayout(LayoutKind.Sequential)]
    private struct BitmapInfoHeader {
        public uint Size; public int Width; public int Height; public ushort Planes; public ushort BitCount;
        public uint Compression; public uint SizeImage; public int XPels; public int YPels; public uint ClrUsed; public uint ClrImportant;
    }
    private sealed class GreenProbeForm : Form {
        protected override bool ShowWithoutActivation { get { return true; } }
        protected override CreateParams CreateParams {
            get { var p = base.CreateParams; p.ExStyle |= 0x08000000; return p; }
        }
    }

    [DllImport("user32.dll", CharSet = CharSet.Unicode)] private static extern bool EnumDisplayDevicesW(string dev, uint idx, ref DisplayDevice dd, uint flags);
    [DllImport("user32.dll")] private static extern IntPtr GetDC(IntPtr hwnd);
    [DllImport("user32.dll")] private static extern int ReleaseDC(IntPtr hwnd, IntPtr hdc);
    [DllImport("user32.dll")] private static extern bool PrintWindow(IntPtr hwnd, IntPtr hdcBlt, uint flags);
    [DllImport("gdi32.dll", CharSet = CharSet.Unicode)] private static extern IntPtr CreateDCW(string driver, string device, string port, IntPtr dm);
    [DllImport("gdi32.dll")] private static extern int GetDeviceCaps(IntPtr hdc, int index);
    [DllImport("gdi32.dll")] private static extern uint GetPixel(IntPtr hdc, int x, int y);
    [DllImport("gdi32.dll")] private static extern IntPtr CreateCompatibleDC(IntPtr hdc);
    [DllImport("gdi32.dll")] private static extern IntPtr CreateDIBSection(IntPtr hdc, ref BitmapInfoHeader bmi, uint usage, out IntPtr bits, IntPtr section, uint offset);
    [DllImport("gdi32.dll")] private static extern IntPtr SelectObject(IntPtr hdc, IntPtr obj);
    [DllImport("gdi32.dll")] private static extern bool DeleteDC(IntPtr hdc);
    [DllImport("gdi32.dll")] private static extern bool DeleteObject(IntPtr obj);
    [DllImport("gdi32.dll", SetLastError = true)] private static extern bool BitBlt(IntPtr dst, int x, int y, int cx, int cy, IntPtr src, int x1, int y1, uint rop);
    [DllImport("gdi32.dll")] private static extern bool GdiFlush();
    [DllImport("dwmapi.dll")] private static extern int DwmFlush();

    private static string HexBGRA(IntPtr bits, int offset) {
        byte b = Marshal.ReadByte(bits, offset);
        byte g = Marshal.ReadByte(bits, offset + 1);
        byte r = Marshal.ReadByte(bits, offset + 2);
        byte a = Marshal.ReadByte(bits, offset + 3);
        return string.Format("BGRA({0:X2},{1:X2},{2:X2},{3:X2})", b, g, r, a);
    }

    private static string SentinelBitBlt(IntPtr srcDC, int sx, int sy, uint rop, string label) {
        if (srcDC == IntPtr.Zero) return label + ": srcDC=0";
        IntPtr mem = CreateCompatibleDC(srcDC);
        if (mem == IntPtr.Zero) return label + ": memDC=0";
        try {
            var bmi = new BitmapInfoHeader { Size = 40, Width = 4, Height = -4, Planes = 1, BitCount = 32 };
            IntPtr bits;
            IntPtr bmp = CreateDIBSection(srcDC, ref bmi, 0, out bits, IntPtr.Zero, 0);
            if (bmp == IntPtr.Zero || bits == IntPtr.Zero) return label + ": CreateDIBSection failed";
            try {
                for (int i = 0; i < 16; i++) Marshal.WriteInt32(bits, i * 4, unchecked((int)0xDEADBEEF));
                IntPtr old = SelectObject(mem, bmp);
                bool ok = BitBlt(mem, 0, 0, 4, 4, srcDC, sx, sy, rop);
                int err = Marshal.GetLastWin32Error();
                GdiFlush();
                uint gp = GetPixel(srcDC, sx, sy);
                SelectObject(mem, old);
                return string.Format("{0}: ok={1} err={2} p0={3} getPixel=0x{4:X8}", label, ok, err, HexBGRA(bits, 0), gp);
            } finally {
                DeleteObject(bmp);
            }
        } finally {
            DeleteDC(mem);
        }
    }

    public static string Run(string device, int left, int top, int width, int height) {
        var sb = new StringBuilder();
        for (uint i = 0; i < 16; i++) {
            var dd = new DisplayDevice { Size = (uint)Marshal.SizeOf<DisplayDevice>() };
            if (!EnumDisplayDevicesW(null, i, ref dd, 0)) break;
            sb.AppendLine(string.Format("Adapter[{0}]: Name='{1}' Desc='{2}' ID='{3}' Flags=0x{4:X}", i, dd.Name, dd.Description, dd.ID, dd.Flags));
        }
        int cx = left + width / 2, cy = top + height / 2;
        using (var form = new GreenProbeForm()) {
            form.StartPosition = FormStartPosition.Manual;
            form.Location = new Point(cx - 100, cy - 60);
            form.ClientSize = new Size(200, 120);
            form.BackColor = Color.FromArgb(38, 142, 104);
            form.Show();
            Application.DoEvents();
            Thread.Sleep(500);
            sb.AppendLine(string.Format("DwmFlush hr=0x{0:X8}", DwmFlush()));

            IntPtr screenDC = GetDC(IntPtr.Zero);
            try {
                sb.AppendLine(SentinelBitBlt(screenDC, cx, cy, 0x00CC0020, "GetDC(0) SRCCOPY"));
                sb.AppendLine(SentinelBitBlt(screenDC, cx, cy, 0x40CC0020, "GetDC(0) SRCCOPY|CAPTUREBLT"));
                IntPtr mem = CreateCompatibleDC(screenDC);
                if (mem != IntPtr.Zero) {
                    var bmi = new BitmapInfoHeader { Size = 40, Width = 200, Height = -120, Planes = 1, BitCount = 32 };
                    IntPtr bits;
                    IntPtr bmp = CreateDIBSection(screenDC, ref bmi, 0, out bits, IntPtr.Zero, 0);
                    if (bmp != IntPtr.Zero && bits != IntPtr.Zero) {
                        for (int i = 0; i < 200 * 120; i++) Marshal.WriteInt32(bits, i * 4, unchecked((int)0xDEADBEEF));
                        IntPtr old = SelectObject(mem, bmp);
                        bool pwOk = PrintWindow(form.Handle, mem, 2);
                        GdiFlush();
                        sb.AppendLine(string.Format("PrintWindow(PW_RENDERFULLCONTENT): ok={0} center={1}", pwOk, HexBGRA(bits, (60 * 200 + 100) * 4)));
                        SelectObject(mem, old);
                        DeleteObject(bmp);
                    }
                    DeleteDC(mem);
                }
            } finally {
                if (screenDC != IntPtr.Zero) ReleaseDC(IntPtr.Zero, screenDC);
            }

            IntPtr devDC = CreateDCW(device, device, null, IntPtr.Zero);
            if (devDC != IntPtr.Zero) {
                try {
                    sb.AppendLine(string.Format("CreateDCW({0}): HORZRES={1} VERTRES={2} BITSPIXEL={3}",
                        device, GetDeviceCaps(devDC, 8), GetDeviceCaps(devDC, 10), GetDeviceCaps(devDC, 12)));
                    sb.AppendLine(SentinelBitBlt(devDC, width / 2, height / 2, 0x40CC0020, "CreateDCW SRCCOPY|CAPTUREBLT"));
                } finally {
                    DeleteDC(devDC);
                }
            } else {
                sb.AppendLine("CreateDCW returned NULL");
            }
            form.Close();
        }
        return sb.ToString();
    }
}
'@
            Write-Host ([AgentScreenDiag]::Run($diagDevice, $diagBounds.left, $diagBounds.top, $diagW, $diagH))

            $setupLog = "$env:SystemRoot\INF\setupapi.dev.log"
            if (Test-Path -LiteralPath $setupLog) {
                $matches = Select-String -LiteralPath $setupLog -Pattern 'MttVDD|AgentScreen|Sideframe' -ErrorAction SilentlyContinue | Select-Object -Last 20
                foreach ($m in $matches) { Write-Host "setupapi: $($m.Line)" }
            }
        } catch {
            Write-Host "Diagnostic probe failed: $_"
        }
        Write-Host '=== End diagnostics ==='
        throw
    }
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
