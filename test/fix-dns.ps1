# Disables DNSSEC and sets DNS on all lab VMs (systemd-resolved DNSSEC validation breaks apt on the Hyper-V Default Switch).
param([int] $N = 3)

$ErrorActionPreference = 'Continue'
$env:VAGRANT_DEFAULT_PROVIDER = 'hyperv'
$env:N = [string]$N

$remote = "mkdir -p /etc/systemd/resolved.conf.d`n" +
    "printf '[Resolve]\nDNSSEC=no\nDNS=8.8.8.8 1.1.1.1\n' > /etc/systemd/resolved.conf.d/dns.conf`n" +
    "systemctl restart systemd-resolved`n" +
    "sleep 2`n" +
    "getent hosts mirrors.edge.kernel.org && echo DNS_OK || echo DNS_FAIL`n"
$b64 = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($remote))

Push-Location $PSScriptRoot
try {
    for ($i = 1; $i -le $N; $i++) {
        Write-Host "== node$i"
        vagrant ssh "node$i" -c "echo $b64 | base64 -d | sudo bash"
    }
}
finally {
    Pop-Location
}
