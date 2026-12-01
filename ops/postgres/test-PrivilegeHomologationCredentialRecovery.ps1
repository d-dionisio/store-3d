$ErrorActionPreference = 'Stop'
$roleModulePath = Join-Path $PSScriptRoot 'PrivilegeHomologationRoleCredentials.psm1'
$bootstrapModulePath = Join-Path $PSScriptRoot 'PrivilegeHomologationBootstrapCredential.psm1'
$originalLocalAppData = [Environment]::GetEnvironmentVariable('LOCALAPPDATA', 'Process')
$pointerNames = @(
    'PRIVILEGE_HOMOLOGATION_BOOTSTRAP_PASSWORD_FILE',
    'PRIVILEGE_HOMOLOGATION_MIGRATOR_PASSWORD_FILE',
    'PRIVILEGE_HOMOLOGATION_API_PASSWORD_FILE',
    'PRIVILEGE_HOMOLOGATION_PAYMENT_API_PASSWORD_FILE',
    'PRIVILEGE_HOMOLOGATION_WEBHOOK_INGRESS_PASSWORD_FILE',
    'PRIVILEGE_HOMOLOGATION_PAYMENT_WORKER_PASSWORD_FILE',
    'PRIVILEGE_HOMOLOGATION_EMAIL_WORKER_PASSWORD_FILE',
    'PRIVILEGE_HOMOLOGATION_INTEGRATION_PASSWORD_FILE'
)
$originalPointers = @{}
foreach ($name in $pointerNames) { $originalPointers[$name] = [Environment]::GetEnvironmentVariable($name, 'Process') }
$tempRoot = Join-Path ([System.IO.Path]::GetTempPath()) ('formo3d-role-credential-test-' + [Guid]::NewGuid().ToString('N'))
$roleModuleWasLoaded = [bool](Get-Module -Name 'PrivilegeHomologationRoleCredentials')
$bootstrapModuleWasLoaded = [bool](Get-Module -Name 'PrivilegeHomologationBootstrapCredential')

function Set-ModuleFaultHook {
    param([AllowNull()][scriptblock]$Hook)
    $module = Get-Module -Name 'PrivilegeHomologationRoleCredentials'
    $module.SessionState.PSVariable.Set('RoleCredentialTestHook', $Hook)
    $actual = $module.SessionState.PSVariable.GetValue('RoleCredentialTestHook')
    if (-not [object]::ReferenceEquals($actual, $Hook)) { throw 'Could not configure local fault-injection hook.' }
}

function New-TestAuthorizedRun {
    $runId = [Guid]::NewGuid().ToString().ToLowerInvariant()
    $base = Join-Path $env:LOCALAPPDATA 'Formo3D\privilege-homologation'
    $stateRoot = $base
    $credentialRoot = Join-Path $base 'run-scoped-credentials'
    $runDirectory = Join-Path $credentialRoot $runId
    foreach ($directory in @($base, $credentialRoot, $runDirectory)) {
        if (-not (Test-Path -LiteralPath $directory)) { [void][System.IO.Directory]::CreateDirectory($directory) }
    }

    $manifest = [pscustomobject]@{
        manifest_type='authorized-run-plan'; run_id=$runId
        container="formo3d-privilege-run-$runId"; volume="formo3d-privilege-volume-$runId"; network="formo3d-privilege-network-$runId"
        database='formo3d_privilege_test'; other_database='formo3d_privilege_other_test'; host='127.0.0.1'; port=58765
        image='postgres:17.6'; migration=31; server_version_num=170006
        project='site-store-3d'; purpose='postgres-privilege-homologation'; owner='privilege-test-harness'; created_by='Plan'
    }
    $manifestPath = Join-Path $stateRoot ($runId + '.plan.json')
    [System.IO.File]::WriteAllText($manifestPath, ($manifest | ConvertTo-Json), [System.Text.UTF8Encoding]::new($false))

    $bootstrapPath = Join-Path $runDirectory 'bootstrap.password'
    $bootstrapValue = 'B' * 64
    [System.IO.File]::WriteAllText($bootstrapPath, $bootstrapValue, [System.Text.UTF8Encoding]::new($false))
    [Environment]::SetEnvironmentVariable('PRIVILEGE_HOMOLOGATION_BOOTSTRAP_PASSWORD_FILE', $bootstrapPath, 'Process')
    return [pscustomobject]@{ RunId=$runId; RunDirectory=$runDirectory; BootstrapPath=$bootstrapPath; BootstrapValue=$bootstrapValue }
}

function Assert-RoleFailureRecovery {
    param([string]$Label, [scriptblock]$Hook, [string]$ExpectedRecovery = 'COMPLETE')
    $run = New-TestAuthorizedRun
    try {
        Set-ModuleFaultHook -Hook $Hook
        $message = $null
        try { New-PrivilegeHomologationRoleCredentials -RunId $run.RunId | Out-Null } catch { $message = $_.Exception.Message }
        if ([string]::IsNullOrWhiteSpace($message) -or $message -notmatch "Recovery=$ExpectedRecovery") { throw "$Label did not report the expected recovery state. $message" }
        if ($message.Contains($run.BootstrapValue)) { throw "$Label exposed a secret in its error." }
        foreach ($name in $pointerNames | Where-Object { $_ -ne 'PRIVILEGE_HOMOLOGATION_BOOTSTRAP_PASSWORD_FILE' }) {
            if (-not [string]::IsNullOrWhiteSpace([Environment]::GetEnvironmentVariable($name, 'Process'))) { throw "$Label failed to restore an initially absent Process pointer." }
        }
        if ([System.IO.File]::ReadAllText($run.BootstrapPath) -cne $run.BootstrapValue) { throw "$Label modified the bootstrap credential." }
        $roleFiles = @(Get-ChildItem -LiteralPath $run.RunDirectory -Filter 'formo3d_*.password' -File -ErrorAction SilentlyContinue)
        if ($ExpectedRecovery -eq 'COMPLETE' -and $roleFiles.Count -ne 0) { throw "$Label left a role credential file after complete recovery." }
        if ($ExpectedRecovery -eq 'INCOMPLETE' -and $roleFiles.Count -eq 0) { throw "$Label did not retain the intentionally failed recovery artifact." }
        return $roleFiles
    } finally { Set-ModuleFaultHook -Hook $null }
}

Import-Module -Name $bootstrapModulePath -Force
Import-Module -Name $roleModulePath -Force
try {
    # Filesystem ACL writes are not permitted in this managed test process.
    # Stub only those operations; ACL policy is independently tested in-memory.
    if (Test-Path -LiteralPath $tempRoot) { throw 'Test temporary root unexpectedly exists.' }
    [void][System.IO.Directory]::CreateDirectory($tempRoot)
    [Environment]::SetEnvironmentVariable('LOCALAPPDATA', $tempRoot, 'Process')
    foreach ($name in $pointerNames) { Remove-Item -LiteralPath "Env:$name" -ErrorAction SilentlyContinue }

    $creationCounter = @{ Value=0 }
    $afterFourthCreate = { param($phase,$path) if ($phase -in @('SetAcl','AssertAcl')) { return 'MOCK_ACL' }; if ($phase -eq 'AfterCreate') { $creationCounter.Value++; if ($creationCounter.Value -eq 4) { throw 'synthetic create-phase failure' } } }.GetNewClosure()
    Assert-RoleFailureRecovery -Label 'failure after creating a subset of seven files' -Hook $afterFourthCreate | Out-Null

    $writeFailure = { param($phase,$path) if ($phase -in @('SetAcl','AssertAcl')) { return 'MOCK_ACL' }; if ($phase -eq 'BeforeWrite') { throw 'synthetic write failure' } }.GetNewClosure()
    Assert-RoleFailureRecovery -Label 'write failure' -Hook $writeFailure | Out-Null

    $aclFailure = { param($phase,$path) if ($phase -eq 'SetAcl') { return 'MOCK_ACL' }; if ($phase -eq 'BeforeAclValidation') { throw 'synthetic ACL validation failure' } }.GetNewClosure()
    Assert-RoleFailureRecovery -Label 'ACL validation failure' -Hook $aclFailure | Out-Null

    $pointerCounter = @{ Value=0 }
    $pointerFailure = { param($phase,$path) if ($phase -in @('SetAcl','AssertAcl')) { return 'MOCK_ACL' }; if ($phase -eq 'BeforePointerSet') { $pointerCounter.Value++; if ($pointerCounter.Value -eq 3) { throw 'synthetic pointer update failure' } } }.GetNewClosure()
    Assert-RoleFailureRecovery -Label 'partial Process pointer update' -Hook $pointerFailure | Out-Null

    $deleteFaultState = @{ Phases=[System.Collections.Generic.List[string]]::new() }
    $deleteFailure = { param($phase,$path) $deleteFaultState.Phases.Add($phase); if ($phase -in @('SetAcl','AssertAcl')) { return 'MOCK_ACL' }; if ($phase -eq 'AfterCreate') { throw 'synthetic create failure' }; if ($phase -eq 'BeforeDelete') { throw 'synthetic recovery failure' } }.GetNewClosure()
    try { $retained = @(Assert-RoleFailureRecovery -Label 'cleanup failure' -Hook $deleteFailure -ExpectedRecovery 'INCOMPLETE') }
    catch { throw ($_.Exception.Message + ' TestFaultPhases=' + ($deleteFaultState.Phases -join ',')) }
    if (@($retained | Where-Object { $_.Length -ne 0 }).Count -ne 0) { throw 'Recovery-failure artifacts were not restricted to protected-test files.' }

    $preexisting = New-TestAuthorizedRun
    $preexistingPath = Join-Path $preexisting.RunDirectory 'formo3d_api.password'
    $preexistingValue = 'preexisting-synthetic-file'
    [System.IO.File]::WriteAllText($preexistingPath, $preexistingValue, [System.Text.UTF8Encoding]::new($false))
    $mockAclOnly = { param($phase,$path) if ($phase -in @('SetAcl','AssertAcl')) { return 'MOCK_ACL' } }.GetNewClosure()
    Set-ModuleFaultHook -Hook $mockAclOnly
    $preexistingMessage = $null
    try { New-PrivilegeHomologationRoleCredentials -RunId $preexisting.RunId | Out-Null } catch { $preexistingMessage = $_.Exception.Message }
    if ($null -eq $preexistingMessage -or $preexistingMessage -notmatch 'Recovery=COMPLETE') { throw 'Pre-existing file conflict did not fail safely.' }
    if ([System.IO.File]::ReadAllText($preexistingPath) -cne $preexistingValue) { throw 'A pre-existing application credential was modified.' }

    $success = New-TestAuthorizedRun
    Set-ModuleFaultHook -Hook $mockAclOnly
    $result = New-PrivilegeHomologationRoleCredentials -RunId $success.RunId
    if ($result.Result -ne 'PREPARED' -or $result.Files -ne 7 -or -not $result.BootstrapPreserved) { throw 'Successful local file preparation result was invalid.' }
    $successFiles = @(Get-ChildItem -LiteralPath $success.RunDirectory -Filter 'formo3d_*.password' -File)
    if ($successFiles.Count -ne 7) { throw 'Successful preparation did not create exactly seven application credential files.' }
    if ($successFiles.FullName -contains $success.BootstrapPath) { throw 'Bootstrap credential was included in the application credential set.' }
    if ([System.IO.File]::ReadAllText($success.BootstrapPath) -cne $success.BootstrapValue) { throw 'Application credential preparation changed the bootstrap secret.' }
    foreach ($name in @(
        'PRIVILEGE_HOMOLOGATION_MIGRATOR_PASSWORD_FILE','PRIVILEGE_HOMOLOGATION_API_PASSWORD_FILE',
        'PRIVILEGE_HOMOLOGATION_PAYMENT_API_PASSWORD_FILE','PRIVILEGE_HOMOLOGATION_WEBHOOK_INGRESS_PASSWORD_FILE',
        'PRIVILEGE_HOMOLOGATION_PAYMENT_WORKER_PASSWORD_FILE','PRIVILEGE_HOMOLOGATION_EMAIL_WORKER_PASSWORD_FILE',
        'PRIVILEGE_HOMOLOGATION_INTEGRATION_PASSWORD_FILE'
    )) {
        $pointerValue = [Environment]::GetEnvironmentVariable($name, 'Process')
        if ([string]::IsNullOrWhiteSpace($pointerValue) -or $pointerValue -eq $success.BootstrapPath) { throw 'Application Process pointer did not remain distinct from the bootstrap credential.' }
    }
    foreach ($file in $successFiles) {
        if ($file.Length -ne 64) { throw 'Application credential file did not contain 64 bytes.' }
    }
    'PASS: local fault-injection recovery, pointer restoration, pre-existing/bootstrap preservation, and no-overwrite behavior; filesystem ACL calls were mocked because this process cannot Set-Acl.'
} finally {
    Set-ModuleFaultHook -Hook $null
    foreach ($name in $pointerNames) { [Environment]::SetEnvironmentVariable($name, $originalPointers[$name], 'Process') }
    [Environment]::SetEnvironmentVariable('LOCALAPPDATA', $originalLocalAppData, 'Process')
    if (Test-Path -LiteralPath $tempRoot) {
        try { [System.IO.Directory]::Delete($tempRoot, $true) } catch { Write-Warning 'Synthetic test temp cleanup was incomplete; inspect the uniquely named temp test directory.' }
    }
    Remove-Module -Name PrivilegeHomologationRoleCredentials -Force -ErrorAction SilentlyContinue
    if (-not $bootstrapModuleWasLoaded) { Remove-Module -Name PrivilegeHomologationBootstrapCredential -Force -ErrorAction SilentlyContinue }
}
