# tkube Hyper-V lab. Run from an Administrator PowerShell.
#
#   cd test
#   Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass
#   .\lab.ps1 up
#   .\lab.ps1 destroy
#   .\lab.ps1 builder            # separate VM (192.168.50.100) used to build the offline ISO
#   .\lab.ps1 builder-destroy    # builder and the tkube-node* VMs
#   .\lab.ps1 internet-off       # cut internet from tkube-node* VMs (offline test)
#   .\lab.ps1 internet-on
#
# VMs show up in Hyper-V Manager as tkube-node1, tkube-node2, tkube-node3.
# SSH from this folder: vagrant ssh node1

param(
    [Parameter(Position = 0, Mandatory = $true)]
    [ValidateSet('up', 'finish', 'destroy', 'network', 'builder', 'builder-destroy', 'internet-on', 'internet-off')]
    [string] $Action,

    [int] $N = 3,
    # For finish only, resume provisioning at this node without recreating earlier VMs.
    [ValidateRange(1, 24)]
    [int] $FirstNode = 1,
    [string] $Image = 'jtarpley/ubuntu2604_base',
    [int] $Memory = 4096,
    [int] $Node2Memory = 0,
    [int] $Node1Memory = 0,
    [ValidateRange(0,2048)]
    [int] $SystemDiskGiB = 0,
    [ValidateRange(0,512)]
    [int] $LonghornDiskGiB = 0,
    [int] $Cpus = 2
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

foreach ($binDir in @(
        "${env:ProgramFiles}\Vagrant\bin",
        "${env:ProgramFiles}\HashiCorp\Vagrant\bin",
        'C:\HashiCorp\Vagrant\bin'
    )) {
    if ((Test-Path -LiteralPath $binDir) -and ($env:Path -notlike "*$binDir*")) {
        $env:Path = "$binDir;$env:Path"
    }
}

if (-not (Get-Command vagrant -ErrorAction SilentlyContinue)) {
    Write-Error 'vagrant is not on PATH. Install Vagrant and open a new PowerShell.'
}

$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($identity)
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Write-Error 'Open PowerShell as Administrator, then run this script.'
}

$testDir = $PSScriptRoot
$labSwitch = 'tkube-lab'
$defaultSwitch = 'Default Switch'

function Assert-HyperV {
    $feature = Get-WindowsOptionalFeature -Online -FeatureName Microsoft-Hyper-V-All
    if ($feature.State -ne 'Enabled') {
        Write-Error 'Hyper-V is not enabled. Run: Enable-WindowsOptionalFeature -Online -FeatureName Microsoft-Hyper-V -All'
    }
}

# Internal switch + NAT: static 192.168.50.0/24 with internet via host. VMs keep eth0 (Default Switch) for Vagrant SSH.
function Initialize-LabNetwork {
    if (-not (Get-VMSwitch -Name $labSwitch -ErrorAction SilentlyContinue)) {
        New-VMSwitch -Name $labSwitch -SwitchType Internal | Out-Null
    }
    $hostIf = "vEthernet ($labSwitch)"
    if (-not (Get-NetIPAddress -InterfaceAlias $hostIf -IPAddress '192.168.50.1' -ErrorAction SilentlyContinue)) {
        New-NetIPAddress -InterfaceAlias $hostIf -IPAddress '192.168.50.1' -PrefixLength 24 | Out-Null
    }
    if (-not (Get-NetNat | Where-Object InternalIPInterfaceAddressPrefix -eq '192.168.50.0/24')) {
        New-NetNat -Name $labSwitch -InternalIPInterfaceAddressPrefix '192.168.50.0/24' | Out-Null
    }
}

# eth1 on tkube-lab gets a static IP; it also becomes the default route so Kubernetes binds to it.
# Must run from the folder of the Vagrantfile that owns $Machine.
function Set-LabStaticIp([string] $VmName, [string] $Machine, [string] $Ip) {
    if (-not (Get-VMNetworkAdapter -VMName $VmName | Where-Object SwitchName -eq $labSwitch)) {
        # Gen1 VMs cannot hot-add a NIC, so power off first.
        Stop-VM -Name $VmName -Force
        Add-VMNetworkAdapter -VMName $VmName -SwitchName $labSwitch
        Start-VM -Name $VmName
        $prevEap = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        for ($t = 0; $t -lt 60; $t++) {
            vagrant ssh $Machine -c 'true' 2>$null | Out-Null
            if ($LASTEXITCODE -eq 0) { break }
            Start-Sleep -Seconds 5
        }
        $ErrorActionPreference = $prevEap
    }
    $nic = Get-VMNetworkAdapter -VMName $VmName | Where-Object SwitchName -eq $labSwitch
    if ($nic.MacAddress -notmatch '^[0-9A-Fa-f]{12}$') { throw "Missing lab MAC on $VmName" }
    $mac = ($nic.MacAddress -replace '(..)(?!$)', '$1:').ToLowerInvariant()
    $guest = "set -e`ncat > /etc/netplan/60-tkube-lab.yaml <<'EOF'`n" +
        "network:`n  version: 2`n  ethernets:`n" +
        "    tkubelab:`n      match:`n        macaddress: '$mac'`n      set-name: eth1`n      addresses: [$Ip/24]`n      routes:`n        - to: default`n          via: 192.168.50.1`n          metric: 50`n" +
        "      nameservers:`n        addresses: [8.8.8.8, 1.1.1.1]`n" +
        "EOF`n" +
        "chmod 600 /etc/netplan/60-tkube-lab.yaml`nnetplan generate`n" +
        "nohup sh -c 'sleep 2; netplan apply' >/dev/null 2>&1 &`n"
    $b64 = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($guest))
    Write-Host "Configuring static $Ip on $VmName ..."
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    vagrant ssh $Machine -c "echo $b64 | base64 -d | sudo bash" 2>$null | Out-Null
    if ($LASTEXITCODE -ne 0) { throw "Netplan configuration failed on $VmName" }
    $ErrorActionPreference = $prevEap
    $ok = $false
    for ($t = 0; $t -lt 30; $t++) {
        if (Test-Connection -ComputerName $Ip -Count 1 -Quiet) { $ok = $true; break }
        Start-Sleep -Seconds 2
    }
    if (-not $ok) { throw "$Ip did not answer ping after netplan apply" }
    vagrant ssh $Machine -c "cat /etc/os-release; ip -4 addr show eth1; free -h; df -h /"
    if ($LASTEXITCODE -ne 0) { throw "Guest validation failed on $VmName" }
}

Push-Location $testDir
try {
    $env:N = [string]$N
    $env:IMAGE_NAME = $Image
    $env:MEMORY = [string]$Memory
    $env:NODE2_MEMORY = if ($Node2Memory -gt 0) { [string]$Node2Memory } else { [string]$Memory }
    $env:NODE1_MEMORY = if ($Node1Memory -gt 0) { [string]$Node1Memory } else { [string]$Memory }
    $env:CPUS = [string]$Cpus
    $env:VAGRANT_DEFAULT_PROVIDER = 'hyperv'

    if ($Action -eq 'destroy') {
        Write-Host "Destroying $N Hyper-V node(s) ..."
        vagrant destroy -f
        if (Test-Path -LiteralPath '.vagrant') {
            Remove-Item -LiteralPath '.vagrant' -Recurse -Force
        }
        Write-Host 'Lab destroyed.'
        exit 0
    }

    if ($Action -eq 'network') {
        Assert-HyperV
        Initialize-LabNetwork
        for ($i = 1; $i -le $N; $i++) {
            Set-LabStaticIp "tkube-node$i" "node$i" "192.168.50.$($i * 10)"
        }
        exit 0
    }

    if ($Action -eq 'internet-off') {
        foreach ($vm in Get-VM -Name 'tkube-node*') {
            Get-VMNetworkAdapter -VM $vm | Where-Object SwitchName -eq $defaultSwitch | Disconnect-VMNetworkAdapter
        }
        Get-NetNat | Where-Object InternalIPInterfaceAddressPrefix -eq '192.168.50.0/24' |
            Remove-NetNat -Confirm:$false
        Write-Host 'Internet is OFF for tkube-node* VMs. Lab network 192.168.50.0/24 still works.'
        exit 0
    }

    if ($Action -eq 'internet-on') {
        foreach ($vm in Get-VM -Name 'tkube-node*') {
            Get-VMNetworkAdapter -VM $vm | Where-Object { -not $_.SwitchName } |
                Connect-VMNetworkAdapter -SwitchName $defaultSwitch
        }
        if (-not (Get-NetNat | Where-Object InternalIPInterfaceAddressPrefix -eq '192.168.50.0/24')) {
            New-NetNat -Name $labSwitch -InternalIPInterfaceAddressPrefix '192.168.50.0/24' | Out-Null
        }
        Write-Host 'Internet is ON for tkube-node* VMs.'
        exit 0
    }

    if ($Action -eq 'builder-destroy') {
        Write-Host "Destroying $N Hyper-V node(s) ..."
        vagrant destroy -f
        if (Test-Path -LiteralPath '.vagrant') {
            Remove-Item -LiteralPath '.vagrant' -Recurse -Force
        }
        Push-Location (Join-Path $testDir 'builder')
        try {
            Write-Host 'Destroying builder ...'
            vagrant destroy -f
            if (Test-Path -LiteralPath '.vagrant') {
                Remove-Item -LiteralPath '.vagrant' -Recurse -Force
            }
        }
        finally {
            Pop-Location
        }
        Write-Host 'Builder and lab nodes destroyed.'
        exit 0
    }

    if ($Action -eq 'builder') {
        Assert-HyperV
        Initialize-LabNetwork
        Push-Location (Join-Path $testDir 'builder')
        try {
            vagrant up --provider hyperv
            if ($LASTEXITCODE -ne 0) {
                exit $LASTEXITCODE
            }
            Set-LabStaticIp 'tkube-builder' 'builder' '192.168.50.100'
            vagrant upload (Join-Path $testDir '..\offline') /home/vagrant/tkube/offline builder
            vagrant upload (Join-Path $testDir '..\VERSION') /home/vagrant/tkube/VERSION builder
        }
        finally {
            Pop-Location
        }
        Write-Host 'Builder ready. From test/builder run: vagrant ssh builder'
        exit 0
    }

    Assert-HyperV

    if ($Action -eq 'up') {
    if ($Image -eq 'jtarpley/ubuntu2604_base') {
        $boxes = vagrant box list
        if ($LASTEXITCODE -ne 0 -or -not ($boxes -match 'jtarpley/ubuntu2604_base.*hyperv.*2026\.08\.12')) {
            throw "First run: vagrant box add $Image --provider hyperv --box-version 2026.08.12"
        }
    }
    Write-Host "Recreating Hyper-V lab: N=$N IMAGE_NAME=$Image MEMORY=${Memory}MB ..."
    Initialize-LabNetwork

    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    vagrant destroy -f | Out-Null
    if ($LASTEXITCODE -ne 0) { throw "Vagrant destroy failed" }
    $ErrorActionPreference = $prevEap
    vagrant up --provider hyperv
    if ($LASTEXITCODE -ne 0) {
        exit $LASTEXITCODE
    }
    }

    if ($Action -eq 'finish' -and $FirstNode -gt $N) { throw 'FirstNode exceeds N' }
    $startNode = if ($Action -eq 'finish') { $FirstNode } else { 1 }
    for ($i = $startNode; $i -le $N; $i++) {
        if ($SystemDiskGiB -gt 0) {
            $vm = "tkube-node$i"
            $drives = @(Get-VMHardDiskDrive -VMName $vm)
            if ($drives.Count -ne 1) { throw "Expected exactly one disk on $vm" }
            $vhd = Get-VHD -Path $drives[0].Path
            if ($vhd.ParentPath) { throw "Cannot resize a differencing disk on $vm" }
            $size = [long]$SystemDiskGiB * 1GB
            if ($size -lt $vhd.Size) { throw "Cannot shrink $vm disk" }
            if ($size -gt $vhd.Size) {
                Stop-VM -Name $vm -ErrorAction Stop
                Resize-VHD -Path $vhd.Path -SizeBytes $size -ErrorAction Stop
                Start-VM -Name $vm -ErrorAction Stop
                $ready = $false
                for ($attempt=0; $attempt -lt 60; $attempt++) {
                    $ErrorActionPreference = 'Continue'
                    vagrant ssh "node$i" -c 'true' 2>$null | Out-Null
                    $code = $LASTEXITCODE
                    $ErrorActionPreference = 'Stop'
                    if ($code -eq 0) { $ready = $true; break }
                    Start-Sleep -Seconds 5
                }
                if (-not $ready) { throw "SSH unavailable on $vm after resize" }
            }
            vagrant upload (Join-Path $testDir 'expand-system-disk.sh') /home/vagrant/expand-system-disk.sh "node$i"
            if ($LASTEXITCODE) { throw "Disk helper upload failed on $vm" }
            vagrant ssh "node$i" -c 'sudo apt-get install -y cloud-guest-utils lvm2 && sudo bash /home/vagrant/expand-system-disk.sh'
            if ($LASTEXITCODE) { throw "Filesystem expansion failed on $vm" }
        }
        Set-LabStaticIp "tkube-node$i" "node$i" "192.168.50.$($i * 10)"
        if ($LonghornDiskGiB -gt 0) {
            $vm = "tkube-node$i"
            $machine = "node$i"
            $drives = @(Get-VMHardDiskDrive -VMName $vm -ErrorAction Stop)
            if ($drives.Count -ne 1 -or -not (Get-VMScsiController -VMName $vm)) {
                throw "Expected one system disk and a SCSI controller on $vm"
            }
            $disk = Join-Path (Split-Path -Parent $drives[0].Path) "$vm-longhorn.vhdx"
            if (Test-Path -LiteralPath $disk) { throw "Disk already exists: $disk" }
            vagrant upload (Join-Path $testDir 'longhorn-disk.sh') /home/vagrant/longhorn-disk.sh $machine
            if ($LASTEXITCODE) { throw "Could not upload disk helper to $vm" }
            vagrant ssh $machine -c 'sudo bash /home/vagrant/longhorn-disk.sh before'
            if ($LASTEXITCODE) { throw "Disk preflight failed on $vm" }
            $bytes = [long]$LonghornDiskGiB * 1GB
            New-VHD -Path $disk -SizeBytes $bytes -Dynamic -ErrorAction Stop | Out-Null
            Add-VMHardDiskDrive -VMName $vm -ControllerType SCSI -Path $disk -ErrorAction Stop
            vagrant ssh $machine -c "sudo bash /home/vagrant/longhorn-disk.sh mount $bytes"
            if ($LASTEXITCODE) { throw "Check $disk on $vm before continuing" }
        }
    }

    Write-Host ''
    Write-Host 'Lab is up. Open Hyper-V Manager to see tkube-node1, tkube-node2, tkube-node3.'
    Write-Host 'SSH from this folder (user vagrant):'
    for ($i = 1; $i -le $N; $i++) {
        Write-Host "  vagrant ssh node$i"
    }
    Write-Host ''
    Write-Host 'Tear down: .\lab.ps1 destroy'
}
finally {
    Pop-Location
}
