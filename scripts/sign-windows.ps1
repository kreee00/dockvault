<#
.SYNOPSIS
  Authenticode-sign a DockVault Windows build so it shows "Akram Faisal" as
  its verified publisher.

.DESCRIPTION
  Signs with a code-signing certificate from the Windows certificate store
  (CurrentUser\My, then LocalMachine\My), selected by -Thumbprint or, by
  default, by subject "CN=Akram Faisal". The signature is SHA-256 and
  RFC 3161 timestamped, so it stays valid after the certificate expires.

  Smart App Control only accepts certificates that chain to a CA in
  Microsoft's trusted root program (a commercial OV/EV certificate, or
  Microsoft's Artifact Signing service, formerly Trusted Signing). A
  self-signed certificate signs fine here but Smart App Control still
  blocks the file.

.EXAMPLE
  go build -o bin\dockvault.exe .\cmd\dockvault
  .\scripts\sign-windows.ps1 -Path bin\dockvault.exe
#>
param(
    [Parameter(Mandatory = $true)][string]$Path,
    [string]$Thumbprint,
    [string]$Subject = "CN=Akram Faisal",
    [string]$TimestampServer = "http://timestamp.digicert.com"
)

$ErrorActionPreference = "Stop"

if (-not (Test-Path $Path)) { throw "No file at $Path - build it first." }

$stores = "Cert:\CurrentUser\My", "Cert:\LocalMachine\My"
$cert = $null
foreach ($store in $stores) {
    $candidates = Get-ChildItem $store -CodeSigningCert -ErrorAction SilentlyContinue |
        Where-Object { $_.NotAfter -gt (Get-Date) -and $_.HasPrivateKey }
    if ($Thumbprint) {
        $cert = $candidates | Where-Object { $_.Thumbprint -eq $Thumbprint } | Select-Object -First 1
    } else {
        $cert = $candidates | Where-Object { $_.Subject -like "$Subject*" } |
            Sort-Object NotAfter -Descending | Select-Object -First 1
    }
    if ($cert) { break }
}
if (-not $cert) {
    throw "No valid code-signing certificate found for $(if ($Thumbprint) { "thumbprint $Thumbprint" } else { $Subject }) in $($stores -join ', ')."
}

Write-Host "Signing $Path with $($cert.Subject) (issued by $($cert.Issuer), expires $($cert.NotAfter.ToString('yyyy-MM-dd')))"
$result = Set-AuthenticodeSignature -FilePath $Path -Certificate $cert -HashAlgorithm SHA256 -TimestampServer $TimestampServer

if ($result.Status -ne "Valid") {
    # UnknownError with a self-signed cert means "signed, but not trusted
    # by this machine" - the signature is present, Windows just won't vouch
    # for it.
    Write-Warning "Signature status: $($result.Status) - $($result.StatusMessage)"
    exit 1
}
Write-Host "Signed. Publisher: $($result.SignerCertificate.Subject)"
