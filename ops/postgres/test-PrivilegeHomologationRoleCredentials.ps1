$ErrorActionPreference = 'Stop'
$module = Join-Path $PSScriptRoot 'PrivilegeHomologationRoleCredentials.psm1'
$sharedWasLoaded = [bool](Get-Module -Name 'PrivilegeHomologationBootstrapCredential')
Import-Module -Name $module -Force
try {
    $result = Invoke-PrivilegeHomologationRoleCredentialsSelfTest
    if ($result.Result -ne 'PASS' -or $result.CSPRNGValuesChecked -ne 256 -or -not $result.LengthAndAlphabetChecked -or -not $result.ACLOwnerAndAllowlistChecked -or -not $result.InvalidUUIDRejected -or -not $result.DynamicUUIDAccepted -or -not $result.ExistingPointerRejected -or -not $result.ExistingFileRejected -or -not $result.DefinedEmptyPointerRejected -or -not $result.LegacyAndUUIDComposeSeparated -or -not $result.ProcessRollbackModelChecked -or $result.ProcessVariablesChanged -or $result.FilesCreated -ne 0 -or $result.DockerCalls -ne 0 -or $result.DatabaseConnections -ne 0 -or $result.SecretsDisplayed) {
        throw 'Role credential self-test did not satisfy its no-side-effect contract.'
    }
    'PASS: role credential policy and rollback model; no files, Process changes, Docker, PostgreSQL, or secret output.'
} finally {
    Remove-Module -Name PrivilegeHomologationRoleCredentials -Force -ErrorAction SilentlyContinue
    if (-not $sharedWasLoaded) { Remove-Module -Name PrivilegeHomologationBootstrapCredential -Force -ErrorAction SilentlyContinue }
}
