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
    [ValidateSet('up', 'destroy', 'network', 'builder', 'builder-destroy', 'internet-on', 'internet-off')]
    [string] $Action,

    [int] $N = 3,
    [string] $Image = 'generic/ubuntu2204',
    [int] $Memory = 4096,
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
    $guest = "cat > /etc/netplan/60-tkube-lab.yaml <<'EOF'`n" +
        "network:`n  version: 2`n  ethernets:`n" +
        "    eth0:`n      dhcp4: true`n      dhcp4-overrides:`n        route-metric: 200`n" +
        "    eth1:`n      addresses: [$Ip/24]`n      routes:`n        - to: default`n          via: 192.168.50.1`n          metric: 50`n" +
        "      nameservers:`n        addresses: [8.8.8.8, 1.1.1.1]`n" +
        "EOF`n" +
        "chmod 600 /etc/netplan/*.yaml`n" +
        "nohup sh -c 'sleep 2; netplan apply' >/dev/null 2>&1 &`n"
    $b64 = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($guest))
    Write-Host "Configuring static $Ip on $VmName ..."
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    vagrant ssh $Machine -c "echo $b64 | base64 -d | sudo bash" 2>$null | Out-Null
    $ErrorActionPreference = $prevEap
    $ok = $false
    for ($t = 0; $t -lt 30; $t++) {
        if (Test-Connection -ComputerName $Ip -Count 1 -Quiet) { $ok = $true; break }
        Start-Sleep -Seconds 2
    }
    if (-not $ok) { Write-Warning "$Ip did not answer ping after netplan apply" }
}

Push-Location $testDir
try {
    $env:N = [string]$N
    $env:IMAGE_NAME = $Image
    $env:MEMORY = [string]$Memory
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
        Write-Host 'Builder ready: ssh vagrant@192.168.50.100 (password vagrant), then: cd ~/tkube/offline && make iso ...'
        exit 0
    }

    Assert-HyperV

    Write-Host "Recreating Hyper-V lab: N=$N IMAGE_NAME=$Image MEMORY=${Memory}MB ..."
    Initialize-LabNetwork

    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    vagrant destroy -f | Out-Null
    $ErrorActionPreference = $prevEap
    if (Test-Path -LiteralPath '.vagrant') {
        Remove-Item -LiteralPath '.vagrant' -Recurse -Force
    }
    vagrant up --provider hyperv
    if ($LASTEXITCODE -ne 0) {
        exit $LASTEXITCODE
    }

    for ($i = 1; $i -le $N; $i++) {
        Set-LabStaticIp "tkube-node$i" "node$i" "192.168.50.$($i * 10)"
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
