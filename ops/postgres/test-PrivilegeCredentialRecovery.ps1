$ErrorActionPreference = 'Stop'
$module = Join-Path $PSScriptRoot 'PrivilegeCredentialRecovery.psm1'
Import-Module -Name $module -Force
try {
    $result = Invoke-PrivilegeCredentialRecoverySelfTest
    if ($result.Result -ne 'PASS' -or $result.DatabaseConnections -ne 0 -or $result.RotationExecuted -ne $false -or $result.ValuesDisplayed -ne $false) {
        throw 'Credential recovery local self-test did not satisfy its no-side-effect contract.'
    }
    'PASS: local guards and CSPRNG generator; no files, Docker, database connections, or role changes.'
} finally {
    Remove-Module -Name PrivilegeCredentialRecovery -Force -ErrorAction SilentlyContinue
}
