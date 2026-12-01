$ErrorActionPreference = 'Stop'
$module = Join-Path $PSScriptRoot 'PrivilegeHomologationBootstrapCredential.psm1'
Import-Module -Name $module -Force
try {
    $result = Invoke-PrivilegeHomologationBootstrapCredentialSelfTest
    if ($result.Result -ne 'PASS' -or $result.CSPRNGValuesChecked -ne 128 -or $result.ACLPoliciesChecked -ne 2 -or -not $result.InvalidUUIDRejected -or -not $result.ValidManifestAccepted -or -not $result.ValidPortBoundariesAccepted -or $result.InvalidManifestCasesRejected -lt 6 -or -not $result.ManifestEndpointContract -or -not $result.ProcessDigestBinding -or -not $result.ComposeContractsIsolated -or -not $result.ProcessScopeContract -or $result.FilesCreated -ne 0 -or $result.ProcessPointersChanged -ne 0 -or $result.DockerCalls -ne 0 -or $result.DatabaseConnections -ne 0 -or $result.ValuesDisplayed) {
        throw 'Bootstrap credential local self-test did not satisfy its no-side-effect contract.'
    }
    'PASS: CSPRNG policy, ACL construction, UUID and manifest endpoint guards; no credential file, environment pointer, Docker, or PostgreSQL operation.'
} finally {
    Remove-Module -Name PrivilegeHomologationBootstrapCredential -Force -ErrorAction SilentlyContinue
}
