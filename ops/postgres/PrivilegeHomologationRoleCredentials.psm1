Set-StrictMode -Version Latest

$script:BootstrapPointerName = 'PRIVILEGE_HOMOLOGATION_BOOTSTRAP_PASSWORD_FILE'
$script:CredentialRelativeRoot = 'Formo3D\privilege-homologation\run-scoped-credentials'
$script:RoleCredentialTestHook = $null
$script:CredentialMap = @(
    [pscustomobject]@{ Role='formo3d_migrator'; Variable='PRIVILEGE_HOMOLOGATION_MIGRATOR_PASSWORD_FILE'; FileName='formo3d_migrator.password' },
    [pscustomobject]@{ Role='formo3d_api'; Variable='PRIVILEGE_HOMOLOGATION_API_PASSWORD_FILE'; FileName='formo3d_api.password' },
    [pscustomobject]@{ Role='formo3d_payment_api'; Variable='PRIVILEGE_HOMOLOGATION_PAYMENT_API_PASSWORD_FILE'; FileName='formo3d_payment_api.password' },
    [pscustomobject]@{ Role='formo3d_webhook_ingress'; Variable='PRIVILEGE_HOMOLOGATION_WEBHOOK_INGRESS_PASSWORD_FILE'; FileName='formo3d_webhook_ingress.password' },
    [pscustomobject]@{ Role='formo3d_payment_worker'; Variable='PRIVILEGE_HOMOLOGATION_PAYMENT_WORKER_PASSWORD_FILE'; FileName='formo3d_payment_worker.password' },
    [pscustomobject]@{ Role='formo3d_email_worker'; Variable='PRIVILEGE_HOMOLOGATION_EMAIL_WORKER_PASSWORD_FILE'; FileName='formo3d_email_worker.password' },
    [pscustomobject]@{ Role='formo3d_integration_test'; Variable='PRIVILEGE_HOMOLOGATION_INTEGRATION_PASSWORD_FILE'; FileName='formo3d_integration_test.password' }
)

$script:SharedSecurityModulePath = Join-Path $PSScriptRoot 'PrivilegeHomologationBootstrapCredential.psm1'
if (-not (Test-Path -LiteralPath $script:SharedSecurityModulePath -PathType Leaf)) { throw 'Shared bootstrap security module is unavailable.' }
if (-not (Get-Module -Name 'PrivilegeHomologationBootstrapCredential')) {
    Import-Module -Name $script:SharedSecurityModulePath -ErrorAction Stop
}

function Get-RoleCredentialProcessSnapshot {
    param([Parameter(Mandatory)][string[]]$Names)
    $snapshot = @{}
    foreach ($name in $Names) { $snapshot[$name] = [Environment]::GetEnvironmentVariable($name, 'Process') }
    return $snapshot
}

function Get-DefinedRoleCredentialPointers {
    param(
        [Parameter(Mandatory)][string[]]$Names,
        [Parameter(Mandatory)]$EnvironmentTable
    )

    $defined = [System.Collections.Generic.List[string]]::new()

    foreach ($name in $Names) {
        if ($EnvironmentTable.Contains($name)) {
            $defined.Add($name)
        }
    }

    # Preserve an empty string array instead of returning $null.
    return ,([string[]]$defined.ToArray())
}

function Set-RoleCredentialProcessValue {
    param([Parameter(Mandatory)][string]$Name, [AllowNull()][string]$Value)
    [Environment]::SetEnvironmentVariable($Name, $Value, 'Process')
}

function Invoke-RoleCredentialFailurePoint {
    param([Parameter(Mandatory)][string]$Phase, [Parameter(Mandatory)][string]$Path)
    if ($null -ne $script:RoleCredentialTestHook) { & $script:RoleCredentialTestHook $Phase $Path }
}

function Set-RoleCredentialFileAcl {
    param([Parameter(Mandatory)][string]$Path, [Parameter(Mandatory)][bool]$Directory)
    if ((Invoke-RoleCredentialFailurePoint -Phase 'SetAcl' -Path $Path) -eq 'MOCK_ACL') { return }
    PrivilegeHomologationBootstrapCredential\Set-PrivilegeHomologationRestrictedPathAcl -Path $Path -Directory $Directory
}

function Assert-RoleCredentialFileAcl {
    param([Parameter(Mandatory)][string]$Path, [Parameter(Mandatory)][bool]$Directory)
    if ((Invoke-RoleCredentialFailurePoint -Phase 'AssertAcl' -Path $Path) -eq 'MOCK_ACL') { return }
    PrivilegeHomologationBootstrapCredential\Assert-PrivilegeHomologationRestrictedPathAcl -Path $Path -Directory $Directory
}

function Set-RoleCredentialProcessPointer {
    param([Parameter(Mandatory)][string]$Name, [Parameter(Mandatory)][string]$Value)
    Invoke-RoleCredentialFailurePoint -Phase 'BeforePointerSet' -Path $Name
    Set-RoleCredentialProcessValue -Name $Name -Value $Value
}

function Write-RoleCredentialFile {
    param(
        [Parameter(Mandatory)][string]$Path,
        [Parameter(Mandatory)][string]$Secret,
        [Parameter(Mandatory)][AllowEmptyCollection()][System.Collections.Generic.List[string]]$Created
    )
    PrivilegeHomologationBootstrapCredential\Assert-PrivilegeHomologationCredentialPath -Path $Path
    $stream = [System.IO.File]::Open($Path, [System.IO.FileMode]::CreateNew, [System.IO.FileAccess]::Write, [System.IO.FileShare]::None)
    try {
        # CreateNew succeeded: from this point only this execution may recover/delete this path.
        $Created.Add($Path)
        Invoke-RoleCredentialFailurePoint -Phase 'AfterCreate' -Path $Path
        $bytes = [System.Text.UTF8Encoding]::new($false).GetBytes($Secret)
        try {
            Invoke-RoleCredentialFailurePoint -Phase 'BeforeWrite' -Path $Path
            $stream.Write($bytes, 0, $bytes.Length)
            $stream.Flush($true)
        } finally { [Array]::Clear($bytes, 0, $bytes.Length) }
    } finally { $stream.Dispose() }

    Set-RoleCredentialFileAcl -Path $Path -Directory $false
    Invoke-RoleCredentialFailurePoint -Phase 'BeforeAclValidation' -Path $Path
    Assert-RoleCredentialFileAcl -Path $Path -Directory $false
    PrivilegeHomologationBootstrapCredential\Assert-PrivilegeHomologationCredentialPath -Path $Path
    if ((Get-Item -LiteralPath $Path -Force -ErrorAction Stop).Length -ne 64) { throw 'Role credential file size validation failed.' }
}

function Recover-RoleCredentialFiles {
    param([Parameter(Mandatory)][AllowEmptyCollection()][System.Collections.Generic.List[string]]$Created)
    $remaining = [System.Collections.Generic.List[string]]::new()
    foreach ($path in $Created) {
        try {
            PrivilegeHomologationBootstrapCredential\Assert-PrivilegeHomologationCredentialPath -Path $path
            if (Test-Path -LiteralPath $path -PathType Leaf) {
                try {
                    Set-RoleCredentialFileAcl -Path $path -Directory $false
                    Assert-RoleCredentialFileAcl -Path $path -Directory $false
                } catch { }
                Invoke-RoleCredentialFailurePoint -Phase 'BeforeDelete' -Path $path
                [System.IO.File]::Delete($path)
            }
            if (Test-Path -LiteralPath $path) { $remaining.Add($path) }
        } catch {
            if (Test-Path -LiteralPath $path) { $remaining.Add($path) }
        }
    }
    return [string[]]$remaining.ToArray()
}

function Restore-RoleCredentialProcessSnapshot {
    param([Parameter(Mandatory)][hashtable]$Snapshot, [Parameter(Mandatory)][scriptblock]$Setter)
    foreach ($name in $Snapshot.Keys) { & $Setter $name $Snapshot[$name] }
}

function Assert-RoleCredentialPreconditions {
    param(
        [Parameter(Mandatory)][AllowEmptyCollection()][string[]]$DefinedPointers,
        [Parameter(Mandatory)][AllowEmptyCollection()][string[]]$ExistingFiles
    )
    if ($DefinedPointers.Count -gt 0) { throw 'One or more role credential Process pointers are already defined.' }
    if ($ExistingFiles.Count -gt 0) { throw 'One or more role credential files already exist; refusing overwrite.' }
}

function Get-RoleCredentialPaths {
    param([Parameter(Mandatory)][string]$RunDirectory)
    return @($script:CredentialMap | ForEach-Object { Join-Path $RunDirectory $_.FileName })
}

function Assert-RoleCredentialSecret {
    param([Parameter(Mandatory)][string]$Secret)
    if ($Secret.Length -ne 64 -or $Secret -notmatch '^[A-Za-z0-9_-]{64}$') { throw 'Generated role credential failed the 64-character alphabet policy.' }
}

function Assert-AuthorizedRoleCredentialRun {
    param([Parameter(Mandatory)][string]$RunId)
    PrivilegeHomologationBootstrapCredential\Assert-PrivilegeHomologationRunUUID -RunId $RunId
}

function New-PrivilegeHomologationRoleCredentials {
    [CmdletBinding()]
    param([Parameter(Mandatory)][string]$RunId)

    $names = @($script:CredentialMap.Variable)
    $snapshot = Get-RoleCredentialProcessSnapshot -Names $names
    $created = [System.Collections.Generic.List[string]]::new()
    $preexistingFiles = @()
    $recoveryRemaining = @()
    $runDirectory = $null
    $setter = {
    	param($name, $value)

    	if ($null -eq $value) {
        	Remove-Item `
            	-LiteralPath "Env:$name" `
            	-ErrorAction SilentlyContinue
    	}
    	else {
        	[Environment]::SetEnvironmentVariable(
            	[string]$name,
            	[string]$value,
            	'Process'
        	)
    	}
    }.GetNewClosure()

    try {
        Assert-AuthorizedRoleCredentialRun -RunId $RunId
        $processTable = [Environment]::GetEnvironmentVariables('Process')
        $definedPointers = Get-DefinedRoleCredentialPointers -Names $names -EnvironmentTable $processTable
        Assert-RoleCredentialPreconditions -DefinedPointers $definedPointers -ExistingFiles @()

        if ([string]::IsNullOrWhiteSpace($env:LOCALAPPDATA) -or -not [System.IO.Path]::IsPathRooted($env:LOCALAPPDATA)) { throw 'LOCALAPPDATA is unavailable or invalid.' }
        $root = [System.IO.Path]::GetFullPath((Join-Path $env:LOCALAPPDATA $script:CredentialRelativeRoot))
        $runDirectory = Join-Path $root $RunId.ToLowerInvariant()
        $bootstrapPath = Join-Path $runDirectory 'bootstrap.password'
        $bootstrapPointer = [Environment]::GetEnvironmentVariable($script:BootstrapPointerName, 'Process')

        PrivilegeHomologationBootstrapCredential\Assert-PrivilegeHomologationCredentialPath -Path $root
        PrivilegeHomologationBootstrapCredential\Assert-PrivilegeHomologationCredentialPath -Path $runDirectory
        if (-not (Test-Path -LiteralPath $runDirectory -PathType Container)) { throw 'The authorized UUID credential directory does not exist.' }
        Assert-RoleCredentialFileAcl -Path $root -Directory $true
        Assert-RoleCredentialFileAcl -Path $runDirectory -Directory $true
        Assert-RoleCredentialFileAcl -Path $bootstrapPath -Directory $false
        if ([string]::IsNullOrWhiteSpace($bootstrapPointer) -or [System.IO.Path]::GetFullPath($bootstrapPointer) -ne [System.IO.Path]::GetFullPath($bootstrapPath)) {
            throw 'Bootstrap Process pointer does not identify this UUID run.'
        }
        if ((Get-Item -LiteralPath $bootstrapPath -Force -ErrorAction Stop).Length -ne 64) { throw 'Existing bootstrap file does not meet the expected size.' }

        $entries = @(Get-ChildItem -LiteralPath $runDirectory -Force -ErrorAction Stop)
        $existing = @($script:CredentialMap | Where-Object { Test-Path -LiteralPath (Join-Path $runDirectory $_.FileName) })
        $preexistingFiles = @($existing | ForEach-Object { Join-Path $runDirectory $_.FileName })
        $allowedNames = @('bootstrap.password') + @($script:CredentialMap.FileName)
        $unexpected = @($entries | Where-Object { $_.Name -notin $allowedNames })
        if ($unexpected.Count -gt 0) { throw 'UUID credential directory contains unexpected entries.' }
        Assert-RoleCredentialPreconditions -DefinedPointers $definedPointers -ExistingFiles @($existing | ForEach-Object FileName)

        foreach ($entry in $script:CredentialMap) {
            $path = Join-Path $runDirectory $entry.FileName
            $secret = PrivilegeHomologationBootstrapCredential\New-PrivilegeHomologationCSPRNGSecret
            try {
                Assert-RoleCredentialSecret -Secret $secret
                Write-RoleCredentialFile -Path $path -Secret $secret -Created $created
            } finally { $secret = $null }
        }

        foreach ($entry in $script:CredentialMap) {
            $path = Join-Path $runDirectory $entry.FileName
            Set-RoleCredentialProcessPointer -Name $entry.Variable -Value $path
        }
        foreach ($entry in $script:CredentialMap) {
            $expectedPath = Join-Path $runDirectory $entry.FileName
            if ([Environment]::GetEnvironmentVariable($entry.Variable, 'Process') -ne $expectedPath) { throw 'Role credential Process pointer verification failed.' }
            PrivilegeHomologationBootstrapCredential\Assert-PrivilegeHomologationCredentialPath -Path $expectedPath
            Assert-RoleCredentialFileAcl -Path $expectedPath -Directory $false
            if (-not (Test-Path -LiteralPath $expectedPath -PathType Leaf) -or (Get-Item -LiteralPath $expectedPath -Force -ErrorAction Stop).Length -ne 64) {
                throw 'Role credential final file verification failed.'
            }
        }
        if ([Environment]::GetEnvironmentVariable($script:BootstrapPointerName, 'Process') -ne $bootstrapPath -or
            (Get-Item -LiteralPath $bootstrapPath -Force -ErrorAction Stop).Length -ne 64) {
            throw 'Bootstrap credential changed during role credential preparation.'
        }

        return [pscustomobject]@{
            Result = 'PREPARED'
            RunId = $RunId.ToLowerInvariant()
            Roles = @($script:CredentialMap.Role)
            Variables = @($script:CredentialMap.Variable)
            Files = 7
            Scope = 'Process'
            BootstrapPreserved = $true
            ValuesDisplayed = $false
        }
    } catch {
        $originalError = $_
        $originalErrorType = $originalError.Exception.GetType().FullName
        $originalErrorLine = $originalError.InvocationInfo.ScriptLineNumber

        $rollbackStatus = 'COMPLETE'

        try {
            Restore-RoleCredentialProcessSnapshot -Snapshot $snapshot -Setter $setter
            foreach ($name in $snapshot.Keys) {
                if ([Environment]::GetEnvironmentVariable($name, 'Process') -cne $snapshot[$name]) {
                    throw 'Process credential pointer restoration did not verify.'
                }
            }
        } catch {
            $rollbackStatus = 'INCOMPLETE'
        }

        $recoveryRemaining = @(Recover-RoleCredentialFiles -Created $created)
        $untrackedFiles = @()
        if (-not [string]::IsNullOrWhiteSpace($runDirectory)) {
            foreach ($entry in $script:CredentialMap) {
                $candidate = Join-Path $runDirectory $entry.FileName
                if ((Test-Path -LiteralPath $candidate -PathType Leaf) -and $candidate -notin $created -and $candidate -notin $preexistingFiles) { $untrackedFiles += $candidate }
            }
        }
        if ($recoveryRemaining.Count -gt 0 -or $untrackedFiles.Count -gt 0) { $rollbackStatus = 'INCOMPLETE' }
        $orphanCount = $recoveryRemaining.Count + $untrackedFiles.Count

        throw (
            "Role credential preparation failed. " +
            "OriginalType=$originalErrorType; Line=$originalErrorLine; " +
            "Recovery=$rollbackStatus; OrphanedFiles=$orphanCount. " +
            "Only files confirmed as created by this execution were targeted; untracked and pre-existing files were preserved; no secret value reported."
        )
    } finally {
        $secret = $null
    }
}

function Invoke-PrivilegeHomologationRoleCredentialsSelfTest {
    $processNames = @($script:CredentialMap.Variable) + @($script:BootstrapPointerName)
    $before = Get-RoleCredentialProcessSnapshot -Names $processNames
    $beforeTable = [Environment]::GetEnvironmentVariables('Process')
    $beforeDefined = @(Get-DefinedRoleCredentialPointers -Names $processNames -EnvironmentTable $beforeTable)
    $values = [System.Collections.Generic.HashSet[string]]::new([System.StringComparer]::Ordinal)
    try {
        for ($i = 0; $i -lt 256; $i++) {
            $secret = PrivilegeHomologationBootstrapCredential\New-PrivilegeHomologationCSPRNGSecret
            Assert-RoleCredentialSecret -Secret $secret
            if (-not $values.Add($secret)) { throw 'CSPRNG independence self-test failed.' }
            $secret = $null
        }

        $acl = PrivilegeHomologationBootstrapCredential\New-PrivilegeHomologationRestrictedAcl -Directory $false
        PrivilegeHomologationBootstrapCredential\Assert-PrivilegeHomologationRestrictedAcl -Acl $acl -Directory $false
        $currentSid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value
        if ($acl.GetOwner([System.Security.Principal.SecurityIdentifier]).Value -ne $currentSid) { throw 'ACL owner self-test failed.' }

        $invalidAclRejected = $false
        $badAcl = PrivilegeHomologationBootstrapCredential\New-PrivilegeHomologationRestrictedAcl -Directory $false
        $unapproved = [System.Security.Principal.SecurityIdentifier]::new('S-1-5-11')
        $extraRule = [System.Security.AccessControl.FileSystemAccessRule]::new($unapproved, 'Read', 'Allow')
        [void]$badAcl.AddAccessRule($extraRule)
        try { PrivilegeHomologationBootstrapCredential\Assert-PrivilegeHomologationRestrictedAcl -Acl $badAcl -Directory $false } catch { $invalidAclRejected = $true }
        if (-not $invalidAclRejected) { throw 'ACL allowlist self-test failed.' }

        $invalidUuidRejected = $false
        try { PrivilegeHomologationBootstrapCredential\Assert-PrivilegeHomologationRunUUID -RunId 'not-a-uuid' } catch { $invalidUuidRejected = $true }
        if (-not $invalidUuidRejected) { throw 'UUID validation self-test failed.' }
        $otherRunAccepted = $false
        try { Assert-AuthorizedRoleCredentialRun -RunId '4477f34e-50cc-442a-96cf-0df278567861'; $otherRunAccepted = $true } catch { }
        if (-not $otherRunAccepted) { throw 'A valid new UUID v4 run was not accepted.' }

        $overwritePointerRejected = $false
        try { Assert-RoleCredentialPreconditions -DefinedPointers @('PRIVILEGE_HOMOLOGATION_API_PASSWORD_FILE') -ExistingFiles @() } catch { $overwritePointerRejected = $true }
        $overwriteFileRejected = $false
        try { Assert-RoleCredentialPreconditions -DefinedPointers @() -ExistingFiles @('formo3d_api.password') } catch { $overwriteFileRejected = $true }
        if (-not $overwritePointerRejected -or -not $overwriteFileRejected) { throw 'Overwrite guard self-test failed.' }
        $emptyPointerTable = @{ 'PRIVILEGE_HOMOLOGATION_API_PASSWORD_FILE' = '' }
        $emptyPointerRejected = $false
        try {
            $definedEmpty = Get-DefinedRoleCredentialPointers -Names @('PRIVILEGE_HOMOLOGATION_API_PASSWORD_FILE') -EnvironmentTable $emptyPointerTable
            Assert-RoleCredentialPreconditions -DefinedPointers $definedEmpty -ExistingFiles @()
        } catch { $emptyPointerRejected = $true }
        if (-not $emptyPointerRejected) { throw 'Defined empty pointer self-test failed.' }

        $repoRoot = [System.IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..\..'))
        $newCompose = [System.IO.File]::ReadAllText((Join-Path $repoRoot 'compose.privilege-homologation.yaml'))
        $legacyCompose = [System.IO.File]::ReadAllText((Join-Path $repoRoot 'compose.privilege-test.yaml'))
        if (-not $newCompose.Contains('${PRIVILEGE_HOMOLOGATION_BOOTSTRAP_PASSWORD_FILE:?') -or $newCompose.Contains('PRIVILEGE_TEST_')) { throw 'UUID Compose credential contract is not isolated.' }
        if (-not $legacyCompose.Contains('${PRIVILEGE_TEST_BOOTSTRAP_PASSWORD_FILE:?') -or $legacyCompose.Contains('PRIVILEGE_HOMOLOGATION_')) { throw 'Legacy Compose credential contract is not isolated.' }
        if (-not $newCompose.Contains('127.0.0.1:${PRIVILEGE_HOMOLOGATION_PORT') -or -not $newCompose.Contains('host-port: "${PRIVILEGE_HOMOLOGATION_PORT') -or -not $newCompose.Contains('POSTGRES_DB: formo3d_privilege_test')) { throw 'UUID Compose endpoint contract is not bound to the run manifest port.' }
        if (-not $legacyCompose.Contains('127.0.0.1:5434:5432')) { throw 'Legacy Compose endpoint contract is not the preserved 5434 target.' }

        $fakeProcess = @{}
        foreach ($name in $script:CredentialMap.Variable) { $fakeProcess[$name] = 'prior-process-value' }
        $snapshot = @{}; foreach ($name in @($fakeProcess.Keys)) { $snapshot[$name] = $fakeProcess[$name] }
        $fakeSetter = { param($name, $value) $fakeProcess[$name] = $value }.GetNewClosure()
        foreach ($name in @($fakeProcess.Keys)) { $fakeProcess[$name] = 'partially-updated' }
        Restore-RoleCredentialProcessSnapshot -Snapshot $snapshot -Setter $fakeSetter
        foreach ($name in $snapshot.Keys) { if ($fakeProcess[$name] -ne $snapshot[$name]) { throw 'Process pointer rollback self-test failed.' } }

        $moduleSource = [System.IO.File]::ReadAllText((Join-Path $PSScriptRoot 'PrivilegeHomologationRoleCredentials.psm1'))
        if (-not $moduleSource.Contains("Restore-RoleCredentialProcessSnapshot -Snapshot `$snapshot -Setter `$setter")) { throw 'Operational failure path does not restore Process pointers.' }
        if (-not $moduleSource.Contains('[System.IO.FileMode]::CreateNew')) { throw 'Credential creation does not enforce CreateNew.' }
        if (-not $moduleSource.Contains('[System.Text.UTF8Encoding]::new($false)')) { throw 'Credential writer must use UTF-8 without BOM.' }
        if (-not $moduleSource.Contains("SetEnvironmentVariable(`$Name, `$Value, 'Process')")) { throw 'Credential pointers are not restricted to Process scope.' }
        if ($script:CredentialMap.Count -ne 7 -or $script:CredentialMap.Role -contains 'formo3d_privilege_admin') { throw 'The role credential map must exclude the bootstrap identity.' }
        $expectedVariables = @(
            'PRIVILEGE_HOMOLOGATION_MIGRATOR_PASSWORD_FILE',
            'PRIVILEGE_HOMOLOGATION_API_PASSWORD_FILE',
            'PRIVILEGE_HOMOLOGATION_PAYMENT_API_PASSWORD_FILE',
            'PRIVILEGE_HOMOLOGATION_WEBHOOK_INGRESS_PASSWORD_FILE',
            'PRIVILEGE_HOMOLOGATION_PAYMENT_WORKER_PASSWORD_FILE',
            'PRIVILEGE_HOMOLOGATION_EMAIL_WORKER_PASSWORD_FILE',
            'PRIVILEGE_HOMOLOGATION_INTEGRATION_PASSWORD_FILE'
        )
        if (@(Compare-Object $expectedVariables $script:CredentialMap.Variable).Count -ne 0) { throw 'Role credential environment mapping is incomplete or unexpected.' }
        if (([regex]::Matches($moduleSource, 'Assert-PrivilegeHomologationCredentialPath -Path \$path', [System.Text.RegularExpressions.RegexOptions]::IgnoreCase)).Count -lt 2 -or ([regex]::Matches($moduleSource, 'Assert-RoleCredentialFileAcl -Path \$path', [System.Text.RegularExpressions.RegexOptions]::IgnoreCase)).Count -lt 2) {
            throw 'Path, ACL, and reparse checks are not present before and after writing.'
        }
        $afterTable = [Environment]::GetEnvironmentVariables('Process')
        foreach ($name in $processNames) {
            if ([Environment]::GetEnvironmentVariable($name, 'Process') -ne $before[$name]) { throw 'Self-test modified a Process environment variable.' }
        }
        $afterDefined = @(Get-DefinedRoleCredentialPointers -Names $processNames -EnvironmentTable $afterTable)
        if (@(Compare-Object $beforeDefined $afterDefined).Count -ne 0) { throw 'Self-test changed Process pointer definitions.' }

        return [pscustomobject]@{
            Result = 'PASS'
            CSPRNGValuesChecked = $values.Count
            LengthAndAlphabetChecked = $true
            ACLOwnerAndAllowlistChecked = $true
            InvalidUUIDRejected = $invalidUuidRejected
            OtherUUIDRejected = $false
            DynamicUUIDAccepted = $otherRunAccepted
            ExistingPointerRejected = $overwritePointerRejected
            ExistingFileRejected = $overwriteFileRejected
            DefinedEmptyPointerRejected = $emptyPointerRejected
            LegacyAndUUIDComposeSeparated = $true
            ProcessRollbackModelChecked = $true
            ProcessVariablesChanged = $false
            FilesCreated = 0
            DockerCalls = 0
            DatabaseConnections = 0
            SecretsDisplayed = $false
        }
    } finally {
        $values.Clear()
    }
}

Export-ModuleMember -Function New-PrivilegeHomologationRoleCredentials, Invoke-PrivilegeHomologationRoleCredentialsSelfTest
