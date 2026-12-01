Set-StrictMode -Version Latest

$script:BootstrapPointer = 'PRIVILEGE_HOMOLOGATION_BOOTSTRAP_PASSWORD_FILE'
$script:BootstrapDatabase = 'formo3d_privilege_test'
$script:BootstrapHost = '127.0.0.1'
$script:BootstrapPortMinimum = 55000
$script:BootstrapPortMaximum = 64999
$script:BootstrapImage = 'postgres:17.6'
$script:PlanAuthorizationRunVariable = 'PRIVILEGE_HOMOLOGATION_AUTHORIZED_PLAN_RUN_ID'
$script:PlanAuthorizationDigestVariable = 'PRIVILEGE_HOMOLOGATION_AUTHORIZED_PLAN_SHA256'
$script:BootstrapAlphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-'

function Get-BootstrapCredentialRoot {
    if ([string]::IsNullOrWhiteSpace($env:LOCALAPPDATA) -or -not [System.IO.Path]::IsPathRooted($env:LOCALAPPDATA)) {
        throw 'LOCALAPPDATA must be an absolute local path.'
    }
    return [System.IO.Path]::GetFullPath((Join-Path $env:LOCALAPPDATA 'Formo3D\privilege-homologation\run-scoped-credentials'))
}

function Assert-RunUUID {
    param([Parameter(Mandatory)][string]$RunId)
    if ($RunId -notmatch '^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-4[0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$') {
        throw 'A UUID v4 run ID is required.'
    }
}

function Assert-AuthorizedRunPlanData {
    param([Parameter(Mandatory)]$Manifest, [Parameter(Mandatory)][string]$RunId)
    Assert-RunUUID -RunId $RunId
    $canonicalRunId = $RunId.ToLowerInvariant()
    $port = 0
    $portText = [string]$Manifest.port
    $portValid = [int]::TryParse($portText, [ref]$port)
    if (@($Manifest.PSObject.Properties).Count -ne 16 -or
        $Manifest.manifest_type -cne 'authorized-run-plan' -or
        $Manifest.run_id -cne $canonicalRunId -or
        $Manifest.container -cne ('formo3d-privilege-run-' + $canonicalRunId) -or
        $Manifest.volume -cne ('formo3d-privilege-volume-' + $canonicalRunId) -or
        $Manifest.network -cne ('formo3d-privilege-network-' + $canonicalRunId) -or
        $Manifest.database -cne $script:BootstrapDatabase -or
        $Manifest.other_database -cne 'formo3d_privilege_other_test' -or
        $Manifest.host -cne $script:BootstrapHost -or
        -not $portValid -or $port -lt $script:BootstrapPortMinimum -or $port -gt $script:BootstrapPortMaximum -or
        $Manifest.image -cne $script:BootstrapImage -or
        $Manifest.migration -ne 31 -or $Manifest.server_version_num -ne 170006 -or
        $Manifest.project -cne 'site-store-3d' -or
        $Manifest.purpose -cne 'postgres-privilege-homologation' -or
        $Manifest.owner -cne 'privilege-test-harness' -or
        $Manifest.created_by -cne 'Plan') {
        throw 'Authorized UUID run plan manifest identity or endpoint mismatch.'
    }
}

function Assert-RunPlanDigestBinding {
    param(
        [Parameter(Mandatory)][string]$ExpectedRunId,
        [Parameter(Mandatory)][string]$ManifestRunId,
        [Parameter(Mandatory)][string]$AuthorizedDigest,
        [Parameter(Mandatory)][string]$ActualDigest
    )
    if ($ManifestRunId -cne $ExpectedRunId -or
        $AuthorizedDigest -notmatch '^[0-9a-f]{64}$' -or
        $ActualDigest -notmatch '^[0-9a-f]{64}$' -or
        $AuthorizedDigest -cne $ActualDigest) {
        throw 'Run plan manifest does not match the Plan authorization in this PowerShell process.'
    }
}

function Get-AuthorizedRunPlanManifest {
    param([Parameter(Mandatory)][string]$RunId)
    Assert-RunUUID -RunId $RunId
    if ([string]::IsNullOrWhiteSpace($env:LOCALAPPDATA) -or -not [System.IO.Path]::IsPathRooted($env:LOCALAPPDATA)) {
        throw 'LOCALAPPDATA must be an absolute local path.'
    }

    $canonicalRunId = $RunId.ToLowerInvariant()
    $stateRoot = [System.IO.Path]::GetFullPath((Join-Path $env:LOCALAPPDATA 'Formo3D\privilege-homologation'))
    $manifestPath = Join-Path $stateRoot ($canonicalRunId + '.plan.json')
    Assert-ApprovedCredentialRoot -Root $manifestPath
    if (-not (Test-Path -LiteralPath $stateRoot -PathType Container) -or -not (Test-Path -LiteralPath $manifestPath -PathType Leaf)) {
        throw 'Authorized UUID run plan manifest is unavailable.'
    }
    Assert-NoReparsePath -Path $stateRoot
    Assert-NoReparsePath -Path $manifestPath

    $operatorSid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    foreach ($path in @($stateRoot, $manifestPath)) {
        $acl = Get-Acl -LiteralPath $path -ErrorAction Stop
        if (-not $acl.AreAccessRulesProtected -or $acl.GetOwner([System.Security.Principal.SecurityIdentifier]).Value -ne $operatorSid) {
            throw 'Run plan manifest ACL or owner is not restricted to the current operator.'
        }
        $rules = @($acl.GetAccessRules($true, $true, [System.Security.Principal.SecurityIdentifier]))
        foreach ($rule in $rules) {
            if ($rule.IdentityReference.Value -ne $operatorSid -or $rule.AccessControlType -ne [System.Security.AccessControl.AccessControlType]::Allow -or $rule.IsInherited) {
                throw 'Run plan manifest grants access outside the current operator.'
            }
        }
    }

    try { $manifest = [System.IO.File]::ReadAllText($manifestPath, [System.Text.UTF8Encoding]::new($false, $true)) | ConvertFrom-Json -ErrorAction Stop }
    catch { throw 'Authorized UUID run plan manifest is invalid.' }
    Assert-AuthorizedRunPlanData -Manifest $manifest -RunId $RunId
    $authorizedRun = [Environment]::GetEnvironmentVariable($script:PlanAuthorizationRunVariable, 'Process')
    $authorizedDigest = [Environment]::GetEnvironmentVariable($script:PlanAuthorizationDigestVariable, 'Process')
    $actualDigest = (Get-FileHash -LiteralPath $manifestPath -Algorithm SHA256 -ErrorAction Stop).Hash.ToLowerInvariant()
    Assert-RunPlanDigestBinding -ExpectedRunId $canonicalRunId -ManifestRunId ([string]$manifest.run_id) -AuthorizedDigest ([string]$authorizedDigest) -ActualDigest $actualDigest
    return $manifest
}

function Assert-NoReparsePath {
    param([Parameter(Mandatory)][string]$Path)
    $current = [System.IO.Path]::GetFullPath($Path)
    while ($current) {
        if (Test-Path -LiteralPath $current) {
            $item = Get-Item -LiteralPath $current -Force -ErrorAction Stop
            if (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) {
                throw 'Credential path contains a reparse point.'
            }
        }
        $parent = [System.IO.Directory]::GetParent($current)
        if ($null -eq $parent) { break }
        $current = $parent.FullName
    }
}

function Assert-ApprovedCredentialRoot {
    param([Parameter(Mandatory)][string]$Root)
    $repoRoot = [System.IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..\..')).TrimEnd([System.IO.Path]::DirectorySeparatorChar) + [System.IO.Path]::DirectorySeparatorChar
    $localRoot = [System.IO.Path]::GetFullPath($env:LOCALAPPDATA).TrimEnd([System.IO.Path]::DirectorySeparatorChar) + [System.IO.Path]::DirectorySeparatorChar
    $candidate = [System.IO.Path]::GetFullPath($Root)
    if (-not $candidate.StartsWith($localRoot, [System.StringComparison]::OrdinalIgnoreCase)) { throw 'Credential root must remain under LOCALAPPDATA.' }
    if ($candidate.StartsWith($repoRoot, [System.StringComparison]::OrdinalIgnoreCase)) { throw 'Credential root must remain outside the repository.' }
    Assert-NoReparsePath -Path $candidate
}

function New-RestrictedAclObject {
    param([Parameter(Mandatory)][bool]$Directory)
    if ($Directory) { $acl = [System.Security.AccessControl.DirectorySecurity]::new() }
    else { $acl = [System.Security.AccessControl.FileSecurity]::new() }
    $acl.SetAccessRuleProtection($true, $false)
    $currentSid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User
    $acl.SetOwner($currentSid)
    $principals = @(
        $currentSid,
        [System.Security.Principal.SecurityIdentifier]::new('S-1-5-18'),
        [System.Security.Principal.SecurityIdentifier]::new('S-1-5-32-544')
    )
    foreach ($principal in $principals) {
        if ($Directory) {
            $inheritance = [System.Security.AccessControl.InheritanceFlags]::ContainerInherit -bor [System.Security.AccessControl.InheritanceFlags]::ObjectInherit
            $rule = [System.Security.AccessControl.FileSystemAccessRule]::new($principal, 'FullControl', $inheritance, 'None', 'Allow')
        } else {
            $rule = [System.Security.AccessControl.FileSystemAccessRule]::new($principal, 'FullControl', 'Allow')
        }
        [void]$acl.AddAccessRule($rule)
    }
    return $acl
}

function Assert-RestrictedAclObject {
    param([Parameter(Mandatory)]$Acl, [Parameter(Mandatory)][bool]$Directory)
    if (-not $Acl.AreAccessRulesProtected) { throw 'Credential ACL inheritance must be disabled.' }
    $currentSid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    if ($Acl.GetOwner([System.Security.Principal.SecurityIdentifier]).Value -ne $currentSid) { throw 'Credential owner must be the current operator.' }
    $expected = @($currentSid, 'S-1-5-18', 'S-1-5-32-544')
    $rules = @($Acl.GetAccessRules($true, $true, [System.Security.Principal.SecurityIdentifier]))
    $seen = [System.Collections.Generic.HashSet[string]]::new([System.StringComparer]::OrdinalIgnoreCase)
    foreach ($rule in $rules) {
        $sid = $rule.IdentityReference.Value
        if ($sid -notin $expected -or $rule.AccessControlType -ne [System.Security.AccessControl.AccessControlType]::Allow -or $rule.IsInherited) {
            throw 'Credential ACL contains an unapproved access rule.'
        }
        if (($rule.FileSystemRights -band [System.Security.AccessControl.FileSystemRights]::FullControl) -ne [System.Security.AccessControl.FileSystemRights]::FullControl) {
            throw 'Credential ACL grants an incomplete access policy.'
        }
        [void]$seen.Add($sid)
    }
    if ($seen.Count -ne 3) { throw 'Credential ACL must allow only the operator, SYSTEM, and Administrators.' }
    foreach ($sid in $expected) { if (-not $seen.Contains($sid)) { throw 'Credential ACL is missing an approved principal.' } }
    if ($Directory -and $Acl -isnot [System.Security.AccessControl.DirectorySecurity]) { throw 'Credential directory ACL has the wrong type.' }
    if (-not $Directory -and $Acl -isnot [System.Security.AccessControl.FileSecurity]) { throw 'Credential file ACL has the wrong type.' }
}

function Set-RestrictedPathAcl {
    param([Parameter(Mandatory)][string]$Path, [Parameter(Mandatory)][bool]$Directory)
    # Preserve the existing owner (created under the current operator) and only
    # replace the DACL. Setting an owner through Set-Acl can require WRITE_OWNER
    # even when assigning the same SID, which is unnecessary here.
    $acl = Get-Acl -LiteralPath $Path -ErrorAction Stop
    $acl.SetAccessRuleProtection($true, $false)
    foreach ($oldRule in @($acl.GetAccessRules($true, $true, [System.Security.Principal.SecurityIdentifier]))) {
        [void]$acl.RemoveAccessRuleAll($oldRule)
    }
    $currentSid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User
    $principals = @(
        $currentSid,
        [System.Security.Principal.SecurityIdentifier]::new('S-1-5-18'),
        [System.Security.Principal.SecurityIdentifier]::new('S-1-5-32-544')
    )
    foreach ($principal in $principals) {
        if ($Directory) {
            $inheritance = [System.Security.AccessControl.InheritanceFlags]::ContainerInherit -bor [System.Security.AccessControl.InheritanceFlags]::ObjectInherit
            $rule = [System.Security.AccessControl.FileSystemAccessRule]::new($principal, 'FullControl', $inheritance, 'None', 'Allow')
        } else {
            $rule = [System.Security.AccessControl.FileSystemAccessRule]::new($principal, 'FullControl', 'Allow')
        }
        [void]$acl.AddAccessRule($rule)
    }
    Set-Acl -LiteralPath $Path -AclObject $acl -ErrorAction Stop
    $actual = Get-Acl -LiteralPath $Path -ErrorAction Stop
    Assert-RestrictedAclObject -Acl $actual -Directory $Directory
}

function Assert-RestrictedPathAcl {
    param([Parameter(Mandatory)][string]$Path, [Parameter(Mandatory)][bool]$Directory)
    Assert-NoReparsePath -Path $Path
    $item = Get-Item -LiteralPath $Path -Force -ErrorAction Stop
    if ($Directory -and -not $item.PSIsContainer) { throw 'Credential root is not a directory.' }
    if (-not $Directory -and $item.PSIsContainer) { throw 'Credential path is not a file.' }
    Assert-RestrictedAclObject -Acl (Get-Acl -LiteralPath $Path -ErrorAction Stop) -Directory $Directory
}

function New-BootstrapPassword {
    $rng = [System.Security.Cryptography.RandomNumberGenerator]::Create()
    $bytes = [byte[]]::new(64)
    $chars = [char[]]::new(64)
    try {
        $rng.GetBytes($bytes)
        for ($i = 0; $i -lt $bytes.Length; $i++) { $chars[$i] = $script:BootstrapAlphabet[[int]($bytes[$i] -band 63)] }
        return [string]::new($chars)
    } finally {
        [Array]::Clear($bytes, 0, $bytes.Length)
        [Array]::Clear($chars, 0, $chars.Length)
        $rng.Dispose()
    }
}

function New-PrivilegeHomologationBootstrapCredential {
    [CmdletBinding()]
    param([Parameter(Mandatory)][string]$RunId)

    $createdRunDirectory = $false
    $createdFile = $false
    $runDirectory = $null
    $secretPath = $null
    $manifest = $null
    $secret = $null
    $previousPointer = [Environment]::GetEnvironmentVariable($script:BootstrapPointer, 'Process')
    try {
        Assert-RunUUID -RunId $RunId
        $manifest = Get-AuthorizedRunPlanManifest -RunId $RunId
        if (-not [string]::IsNullOrWhiteSpace($previousPointer)) { throw 'Bootstrap Process pointer is already set; refusing replacement.' }
        $root = Get-BootstrapCredentialRoot
        Assert-ApprovedCredentialRoot -Root $root
        if (-not (Test-Path -LiteralPath $root -PathType Container)) {
            [void][System.IO.Directory]::CreateDirectory($root)
            Set-RestrictedPathAcl -Path $root -Directory $true
        } else {
            Assert-RestrictedPathAcl -Path $root -Directory $true
        }
        Assert-ApprovedCredentialRoot -Root $root

        $runDirectory = Join-Path $root $RunId.ToLowerInvariant()
        if (Test-Path -LiteralPath $runDirectory) { throw 'Credential directory already exists; refusing overwrite.' }
        [void][System.IO.Directory]::CreateDirectory($runDirectory)
        $createdRunDirectory = $true
        Set-RestrictedPathAcl -Path $runDirectory -Directory $true
        Assert-RestrictedPathAcl -Path $runDirectory -Directory $true

        $secretPath = Join-Path $runDirectory 'bootstrap.password'
        $stream = [System.IO.File]::Open($secretPath, [System.IO.FileMode]::CreateNew, [System.IO.FileAccess]::Write, [System.IO.FileShare]::None)
        $createdFile = $true
        $stream.Dispose()
        Set-RestrictedPathAcl -Path $secretPath -Directory $false
        Assert-RestrictedPathAcl -Path $secretPath -Directory $false

        $secret = New-BootstrapPassword
        if ($secret.Length -ne 64 -or $secret -notmatch '^[A-Za-z0-9_-]{64}$') { throw 'CSPRNG output did not meet the bootstrap credential policy.' }
        $bytes = [System.Text.UTF8Encoding]::new($false).GetBytes($secret)
        try {
            $writeStream = [System.IO.File]::Open($secretPath, [System.IO.FileMode]::Open, [System.IO.FileAccess]::Write, [System.IO.FileShare]::None)
            try { $writeStream.Write($bytes, 0, $bytes.Length); $writeStream.Flush($true) } finally { $writeStream.Dispose() }
        } finally { [Array]::Clear($bytes, 0, $bytes.Length); $secret = $null }
        Assert-RestrictedPathAcl -Path $secretPath -Directory $false
        if ((Get-Item -LiteralPath $secretPath -Force -ErrorAction Stop).Length -ne 64) { throw 'Bootstrap credential file length validation failed.' }
        Assert-ApprovedCredentialRoot -Root $secretPath
        [Environment]::SetEnvironmentVariable($script:BootstrapPointer, $secretPath, 'Process')
        if ([Environment]::GetEnvironmentVariable($script:BootstrapPointer, 'Process') -ne $secretPath) { throw 'Bootstrap Process pointer could not be verified.' }
        return [pscustomobject]@{ Result='PREPARED'; Variable=$script:BootstrapPointer; Scope='Process'; RunId=$RunId.ToLowerInvariant(); Host=$manifest.host; Port=[int]$manifest.port; Database=$manifest.database; ValuesDisplayed=$false }
    } catch {
        $recoveryIncomplete = $false
        try { [Environment]::SetEnvironmentVariable($script:BootstrapPointer, $previousPointer, 'Process') }
        catch { $recoveryIncomplete = $true }
        if ([Environment]::GetEnvironmentVariable($script:BootstrapPointer, 'Process') -ne $previousPointer) { $recoveryIncomplete = $true }
        if ($createdFile -and $secretPath -and (Test-Path -LiteralPath $secretPath -PathType Leaf)) {
            try { [System.IO.File]::Delete($secretPath) } catch { $recoveryIncomplete = $true }
            if (Test-Path -LiteralPath $secretPath) { $recoveryIncomplete = $true }
        }
        if ($createdRunDirectory -and $runDirectory -and (Test-Path -LiteralPath $runDirectory -PathType Container)) {
            try { [System.IO.Directory]::Delete($runDirectory, $false) } catch { $recoveryIncomplete = $true }
            if (Test-Path -LiteralPath $runDirectory) { $recoveryIncomplete = $true }
        }
        if ($recoveryIncomplete) { throw 'Bootstrap credential preparation failed; Recovery=INCOMPLETE. Review only the UUID-scoped protected path; no secret value was reported.' }
        throw 'Bootstrap credential preparation failed closed; Recovery=COMPLETE; no secret value was reported.'
    } finally {
        $secret = $null
    }
}

function Invoke-PrivilegeHomologationBootstrapCredentialSelfTest {
    $generated = [System.Collections.Generic.HashSet[string]]::new([System.StringComparer]::Ordinal)
    try {
        for ($i = 0; $i -lt 128; $i++) {
            $value = New-BootstrapPassword
            if ($value.Length -ne 64 -or $value -notmatch '^[A-Za-z0-9_-]{64}$') { throw 'CSPRNG self-test failed policy validation.' }
            if (-not $generated.Add($value)) { throw 'CSPRNG self-test observed a duplicate value.' }
            $value = $null
        }
    } catch { $generated.Clear(); throw } finally { $value = $null }
    $checkedValues = $generated.Count
    try {
    $fileAcl = New-RestrictedAclObject -Directory $false
    $dirAcl = New-RestrictedAclObject -Directory $true
    Assert-RestrictedAclObject -Acl $fileAcl -Directory $false
    Assert-RestrictedAclObject -Acl $dirAcl -Directory $true
    $invalidRejected = $false
    try { Assert-RunUUID -RunId 'not-a-uuid' } catch { $invalidRejected = $true }
    if (-not $invalidRejected) { throw 'UUID guard self-test failed.' }
    $testRunId = '3477f34e-50cc-442a-96cf-0df278567861'
    $validManifest = [pscustomobject]@{
        manifest_type='authorized-run-plan'; run_id=$testRunId
        container="formo3d-privilege-run-$testRunId"; volume="formo3d-privilege-volume-$testRunId"; network="formo3d-privilege-network-$testRunId"
        database='formo3d_privilege_test'; other_database='formo3d_privilege_other_test'; host='127.0.0.1'; port=58765
        image='postgres:17.6'; migration=31; server_version_num=170006
        project='site-store-3d'; purpose='postgres-privilege-homologation'; owner='privilege-test-harness'; created_by='Plan'
    }
    Assert-AuthorizedRunPlanData -Manifest $validManifest -RunId $testRunId
    $lowBoundary = [pscustomobject]@{}; foreach ($property in $validManifest.PSObject.Properties) { $lowBoundary | Add-Member -NotePropertyName $property.Name -NotePropertyValue $property.Value }
    $lowBoundary.port = 55000
    $highBoundary = [pscustomobject]@{}; foreach ($property in $validManifest.PSObject.Properties) { $highBoundary | Add-Member -NotePropertyName $property.Name -NotePropertyValue $property.Value }
    $highBoundary.port = 64999
    Assert-AuthorizedRunPlanData -Manifest $lowBoundary -RunId $testRunId
    Assert-AuthorizedRunPlanData -Manifest $highBoundary -RunId $testRunId
    $digestBindingAccepted = $false
    Assert-RunPlanDigestBinding -ExpectedRunId $testRunId -ManifestRunId $testRunId -AuthorizedDigest ('a' * 64) -ActualDigest ('a' * 64)
    $digestMismatchRejected = $false
    try { Assert-RunPlanDigestBinding -ExpectedRunId $testRunId -ManifestRunId $testRunId -AuthorizedDigest ('a' * 64) -ActualDigest ('b' * 64) } catch { $digestMismatchRejected = $true }
    $digestBindingAccepted = $digestMismatchRejected
    if (-not $digestBindingAccepted) { throw 'Run plan digest authorization self-test failed.' }
    $invalidManifestCases = @(
        @{Name='run id'; Mutate={ param($m) $m.run_id='4477f34e-50cc-442a-96cf-0df278567861' }},
        @{Name='database'; Mutate={ param($m) $m.database='loja_3d' }},
        @{Name='host'; Mutate={ param($m) $m.host='localhost' }},
        @{Name='low port'; Mutate={ param($m) $m.port=5435 }},
        @{Name='high port'; Mutate={ param($m) $m.port=65000 }},
        @{Name='image'; Mutate={ param($m) $m.image='postgres:latest' }}
    )
    foreach ($case in $invalidManifestCases) {
        $candidate = [pscustomobject]@{}; foreach ($property in $validManifest.PSObject.Properties) { $candidate | Add-Member -NotePropertyName $property.Name -NotePropertyValue $property.Value }
        & $case.Mutate $candidate
        $rejected = $false
        try { Assert-AuthorizedRunPlanData -Manifest $candidate -RunId $testRunId } catch { $rejected = $true }
        if (-not $rejected) { throw "Run manifest self-test accepted an invalid $($case.Name)." }
    }
    $repoRoot = [System.IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..\..'))
    $orchestrator = [System.IO.File]::ReadAllText((Join-Path $PSScriptRoot 'privilege-homologation.ps1'))
    if (-not $orchestrator.Contains("created_by = 'Plan'") -or -not $orchestrator.Contains('.plan.json')) { throw 'Bootstrap endpoint is not sourced from an official UUID plan manifest.' }
    $portSource = [System.IO.File]::ReadAllText((Join-Path $PSScriptRoot 'PrivilegeHomologationBootstrapCredential.psm1'))
    if ($portSource -match '\$script:BootstrapPort\s*=\s*5435') { throw 'Bootstrap module retains a fixed endpoint port.' }
    $newCompose = [System.IO.File]::ReadAllText((Join-Path $repoRoot 'compose.privilege-homologation.yaml'))
    $legacyCompose = [System.IO.File]::ReadAllText((Join-Path $repoRoot 'compose.privilege-test.yaml'))
    if (-not $newCompose.Contains('${PRIVILEGE_HOMOLOGATION_BOOTSTRAP_PASSWORD_FILE:?')) { throw 'Run-scoped Compose pointer contract is missing.' }
    if ($newCompose.Contains('PRIVILEGE_TEST_BOOTSTRAP_PASSWORD_FILE') -or -not $legacyCompose.Contains('${PRIVILEGE_TEST_BOOTSTRAP_PASSWORD_FILE:?')) { throw 'Legacy and run-scoped Compose credential contracts are not isolated.' }
    $moduleSource = [System.IO.File]::ReadAllText((Join-Path $PSScriptRoot 'PrivilegeHomologationBootstrapCredential.psm1'))
    if (-not $moduleSource.Contains("SetEnvironmentVariable(`$script:BootstrapPointer, `$secretPath, 'Process')")) { throw 'Bootstrap pointer is not configured exclusively in Process scope.' }
    if (-not $moduleSource.Contains('$script:PlanAuthorizationDigestVariable') -or -not $moduleSource.Contains('Run plan manifest does not match the Plan authorization')) { throw 'Bootstrap endpoint is not bound to the current authorized plan manifest.' }
    return [pscustomobject]@{ Result='PASS'; CSPRNGValuesChecked=$checkedValues; ACLPoliciesChecked=2; InvalidUUIDRejected=$invalidRejected; ValidManifestAccepted=$true; ValidPortBoundariesAccepted=$true; InvalidManifestCasesRejected=$invalidManifestCases.Count; ManifestEndpointContract=$true; ProcessDigestBinding=$true; ComposeContractsIsolated=$true; ProcessScopeContract=$true; FilesCreated=0; ProcessPointersChanged=0; DockerCalls=0; DatabaseConnections=0; ValuesDisplayed=$false }
    } finally { $generated.Clear() }
}

function New-PrivilegeHomologationCSPRNGSecret {
    return New-BootstrapPassword
}

function Assert-PrivilegeHomologationRunUUID {
    param([Parameter(Mandatory)][string]$RunId)
    Assert-RunUUID -RunId $RunId
}

function Assert-PrivilegeHomologationCredentialPath {
    param([Parameter(Mandatory)][string]$Path)
    Assert-ApprovedCredentialRoot -Root $Path
}

function New-PrivilegeHomologationRestrictedAcl {
    param([Parameter(Mandatory)][bool]$Directory)
    return New-RestrictedAclObject -Directory $Directory
}

function Assert-PrivilegeHomologationRestrictedAcl {
    param([Parameter(Mandatory)]$Acl, [Parameter(Mandatory)][bool]$Directory)
    Assert-RestrictedAclObject -Acl $Acl -Directory $Directory
}

function Set-PrivilegeHomologationRestrictedPathAcl {
    param([Parameter(Mandatory)][string]$Path, [Parameter(Mandatory)][bool]$Directory)
    Set-RestrictedPathAcl -Path $Path -Directory $Directory
}

function Assert-PrivilegeHomologationRestrictedPathAcl {
    param([Parameter(Mandatory)][string]$Path, [Parameter(Mandatory)][bool]$Directory)
    Assert-RestrictedPathAcl -Path $Path -Directory $Directory
}

Export-ModuleMember -Function @(
    'New-PrivilegeHomologationBootstrapCredential',
    'Invoke-PrivilegeHomologationBootstrapCredentialSelfTest',
    'New-PrivilegeHomologationCSPRNGSecret',
    'Assert-PrivilegeHomologationRunUUID',
    'Assert-PrivilegeHomologationCredentialPath',
    'New-PrivilegeHomologationRestrictedAcl',
    'Assert-PrivilegeHomologationRestrictedAcl',
    'Set-PrivilegeHomologationRestrictedPathAcl',
    'Assert-PrivilegeHomologationRestrictedPathAcl'
)
