param([Parameter(Mandatory = $true)][string]$ReadyFile)

$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing
Add-Type -ReferencedAssemblies 'System.Windows.Forms', 'System.Drawing' -TypeDefinition @'
using System.Windows.Forms;

public sealed class AgentScreenFixture : Form {
    protected override bool ShowWithoutActivation { get { return true; } }
    protected override CreateParams CreateParams {
        get {
            CreateParams parameters = base.CreateParams;
            parameters.ExStyle |= 0x08000000;
            return parameters;
        }
    }
}
'@

$window = New-Object AgentScreenFixture
$window.Text = 'AgentScreen display test'
$window.ClientSize = New-Object System.Drawing.Size 420, 240
$window.BackColor = [System.Drawing.Color]::FromArgb(38, 142, 104)
$window.StartPosition = 'Manual'
$primary = [System.Windows.Forms.Screen]::PrimaryScreen.WorkingArea
$window.Location = New-Object System.Drawing.Point ($primary.Left + 32), ($primary.Top + 32)
$window.Add_Shown({
    @{
        handle = $window.Handle.ToInt64()
        pid = $PID
    } | ConvertTo-Json -Compress | Set-Content -LiteralPath "$ReadyFile.tmp" -Encoding UTF8
    Move-Item -LiteralPath "$ReadyFile.tmp" -Destination $ReadyFile
})
try { [System.Windows.Forms.Application]::Run($window) }
finally { $window.Dispose() }
