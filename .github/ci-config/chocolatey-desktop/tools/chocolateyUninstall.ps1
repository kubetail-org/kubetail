$ErrorActionPreference = 'Stop'

# By the product's name, not the registry entry recorded at install: an update
# in the app replaces the MSI, and with it the product code.
$keys = @(Get-UninstallRegistryKey -SoftwareName 'Kubetail')
if ($keys.Count -eq 0) {
    Write-Warning 'Kubetail is not installed: nothing to uninstall.'
    return
}

foreach ($key in $keys) {
    $packageArgs = @{
        PackageName    = $env:ChocolateyPackageName
        FileType       = 'msi'
        SilentArgs     = "$($key.PSChildName) /qn /norestart"
        File           = ''
        ValidExitCodes = @(0, 3010, 1605, 1614, 1641)
    }
    Uninstall-ChocolateyPackage @packageArgs
}
