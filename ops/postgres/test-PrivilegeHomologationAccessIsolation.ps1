[CmdletBinding()]
param(
    [Parameter(Mandatory, ParameterSetName='Parent')]
    [string]$SecondIdentity,

    [Parameter(Mandatory, ParameterSetName='Child')]
    [switch]$ChildMode,

    [Parameter(Mandatory, ParameterSetName='Child')]
    [guid]$RunId,

    [Parameter(Mandatory, ParameterSetName='Child')]
    [string]$LabPath,

    [Parameter(Mandatory, ParameterSetName='Child')]
    [string]$ExpectedSid
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

function Get-CurrentTokenEvidence {
    $identity = [System.Security.Principal.WindowsIdentity]::GetCurrent()
    $groups = @(whoami.exe /groups /fo csv /nh 2>$null | ConvertFrom-Csv -Header Name,Type,SID,Attributes)
    $privileges = @(whoami.exe /priv /fo csv /nh 2>$null | ConvertFrom-Csv -Header Name,Description,State)
    [pscustomobject]@{
        Name = $identity.Name
        SID = $identity.User.Value
        Groups = @($groups | ForEach-Object { [pscustomobject]@{ SID=$_.SID; Attributes=$_.Attributes } })
        Privileges = @($privileges | ForEach-Object { [pscustomobject]@{ Name=$_.Name; State=$_.State } })
    }
}

function Get-AccessDeniedEvidence {
    param([Parameter(Mandatory)][System.Management.Automation.ErrorRecord]$Record)
    $cursor = $Record.Exception
    while ($null -ne $cursor) {
        if ($cursor -is [System.ComponentModel.Win32Exception]) {
            return ($cursor.NativeErrorCode -eq 5)
        }
        if ($cursor.HResult -eq [int]0x80070005) { return $true }
        $cursor = $cursor.InnerException
    }
    return $false
}

function Invoke-Probe {
    param(
        [Parameter(Mandatory)][string]$Name,
        [Parameter(Mandatory)][string]$Path,
        [Parameter(Mandatory)][string]$ActorSid
    )
    try {
        switch ($Name) {
            'READ_DATA' {
                $stream = [System.IO.File]::Open($Path, [System.IO.FileMode]::Open, [System.IO.FileAccess]::Read, [System.IO.FileShare]::ReadWrite)
                try { [void]$stream.ReadByte() } finally { $stream.Dispose() }
            }
            'WRITE_DATA' {
                $stream = [System.IO.File]::Open($Path, [System.IO.FileMode]::Open, [System.IO.FileAccess]::Write, [System.IO.FileShare]::ReadWrite)
                try { $stream.Position=0; $stream.WriteByte(0x58); $stream.Flush() } finally { $stream.Dispose() }
            }
            'DELETE' { [System.IO.File]::Delete($Path) }
            'WRITE_DAC' {
                # Submit a synthetic DACL directly so the probe does not need
                # READ_CONTROL before it can test WRITE_DAC.
                $acl = [System.Security.AccessControl.FileSecurity]::new()
                $acl.SetAccessRuleProtection($true,$false)
                $sid = [System.Security.Principal.SecurityIdentifier]::new($ActorSid)
                $rule = [System.Security.AccessControl.FileSystemAccessRule]::new($sid, 'FullControl', 'Allow')
                [void]$acl.AddAccessRule($rule)
                [System.IO.FileSystemAclExtensions]::SetAccessControl([System.IO.FileInfo]::new($Path),$acl)
            }
            default { throw 'Unsupported access probe.' }
        }
        return [pscustomobject]@{ Right=$Name; Result='GRANTED'; ErrorType=$null; HResult=$null; NativeErrorCode=$null }
    } catch {
        $denied = Get-AccessDeniedEvidence -Record $_
        $nativeCode = $null
        $cursor = $_.Exception
        while ($null -ne $cursor) {
            if ($cursor -is [System.ComponentModel.Win32Exception]) { $nativeCode=$cursor.NativeErrorCode; break }
            $cursor=$cursor.InnerException
        }
        return [pscustomobject]@{
            Right=$Name
            Result=if ($denied) { 'DENIED' } else { 'BLOCKED' }
            ErrorType=$_.Exception.GetType().FullName
            HResult=('0x{0:X8}' -f $_.Exception.HResult)
            NativeErrorCode=$nativeCode
        }
    }
}

function Get-FileAclEvidence {
    param([Parameter(Mandatory)][string]$Path)
    $acl = Get-Acl -LiteralPath $Path -ErrorAction Stop
    [pscustomobject]@{
        OwnerSID=$acl.GetOwner([System.Security.Principal.SecurityIdentifier]).Value
        GroupSID=$acl.GetGroup([System.Security.Principal.SecurityIdentifier]).Value
        DaclProtected=[bool]$acl.AreAccessRulesProtected
        SDDL=$acl.GetSecurityDescriptorSddlForm([System.Security.AccessControl.AccessControlSections]::Access)
        ACEs=@($acl.GetAccessRules($true,$true,[System.Security.Principal.SecurityIdentifier]) | ForEach-Object {
            [pscustomobject]@{
                SID=$_.IdentityReference.Value
                Type=$_.AccessControlType.ToString()
                Rights=$_.FileSystemRights.ToString()
                Inherited=[bool]$_.IsInherited
                Inheritance=$_.InheritanceFlags.ToString()
                Propagation=$_.PropagationFlags.ToString()
            }
        })
    }
}

if (-not [System.OperatingSystem]::IsWindows()) { throw 'Windows is required.' }

if ($ChildMode) {
    $expectedRoot = [System.IO.Path]::GetFullPath([System.IO.Path]::GetTempPath()).TrimEnd('\') + '\'
    $resolvedLab = [System.IO.Path]::GetFullPath($LabPath)
    $expectedLeaf = "site-store-3d-access-isolation-$RunId"
    if (-not $resolvedLab.StartsWith($expectedRoot,[System.StringComparison]::OrdinalIgnoreCase) -or
        (Split-Path -Leaf $resolvedLab) -ne $expectedLeaf -or
        $ExpectedSid -notmatch '^S-\d-\d+(?:-\d+)+$') {
        exit 3
    }
    $actor = Get-CurrentTokenEvidence
    $payload = [ordered]@{
        RunId=$RunId.ToString()
        Identity=$actor.Name
        SID=$actor.SID
        ExpectedSID=$ExpectedSid
        IdentityMatches=($actor.SID -eq $ExpectedSid)
        TokenGroups=$actor.Groups
        TokenPrivileges=$actor.Privileges
        FileAcl=$null
        Results=@()
    }
    $childPrincipal=[System.Security.Principal.WindowsPrincipal]::new([System.Security.Principal.WindowsIdentity]::GetCurrent())
    $payload.IsAdministratorEnabled=$childPrincipal.IsInRole([System.Security.Principal.WindowsBuiltInRole]::Administrator)
    if (-not $payload.IdentityMatches) {
        $payload.Results=@([pscustomobject]@{ Right='ALL'; Result='BLOCKED'; Reason='Authenticated token SID did not match the requested second identity.' })
    } elseif ($payload.IsAdministratorEnabled) {
        $payload.Results=@([pscustomobject]@{ Right='ALL'; Result='BLOCKED'; Reason='Second identity has an enabled administrator token; a non-administrative identity is required.' })
    } else {
        foreach ($right in @('READ_DATA','WRITE_DATA','WRITE_DAC','DELETE')) {
            $path=Join-Path $resolvedLab "$($right.ToLowerInvariant()).probe"
            if (Test-Path -LiteralPath $path -PathType Leaf) {
                if ($null -eq $payload.FileAcl) { $payload.FileAcl=Get-FileAclEvidence -Path $path }
                $payload.Results += Invoke-Probe -Name $right -Path $path -ActorSid $actor.SID
            } else {
                $payload.Results += [pscustomobject]@{ Right=$right; Result='BLOCKED'; Reason='Probe file unavailable; no denial inferred.' }
            }
        }
    }
    $resultPath=Join-Path $resolvedLab 'child-result.json'
    $json=ConvertTo-Json -InputObject $payload -Depth 8
    [System.IO.File]::WriteAllText($resultPath,$json,[System.Text.UTF8Encoding]::new($false))
    exit 0
}

$runId = [guid]::NewGuid()
$tempRoot = [System.IO.Path]::GetFullPath([System.IO.Path]::GetTempPath())
$labPath = Join-Path $tempRoot "site-store-3d-access-isolation-$runId"
$reportDirectory = [System.IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..\..\docs\evidence'))
$reportPath = Join-Path $reportDirectory "ntfs-access-isolation-$runId.md"
$createdLab = $false
$cleanup = 'NOT_STARTED'
$childEvidence = $null
$probeAclEvidence = $null
$launchResult = 'BLOCKED'
$primary = Get-CurrentTokenEvidence
$outcome = 'BLOCKED'
$fatalType = $null

try {
    $identitySyntax='^(?:[A-Za-z0-9._-]+\\[A-Za-z0-9.$_-]+|[A-Za-z0-9._-]+@[A-Za-z0-9.-]+)$'
    if ([string]::IsNullOrWhiteSpace($SecondIdentity) -or $SecondIdentity -notmatch $identitySyntax) { throw 'Use an existing identity in DOMAIN\user or user@domain form.' }
    $secondSid = ([System.Security.Principal.NTAccount]::new($SecondIdentity)).Translate([System.Security.Principal.SecurityIdentifier]).Value
    if ($secondSid -eq $primary.SID) { throw 'The second identity must differ from the current identity.' }
    if (Test-Path -LiteralPath $labPath) { throw 'UUID laboratory path already exists; refusing reuse.' }

    # The second identity receives directory traversal only (not inherited by
    # files). The probe files themselves have protected DACLs that exclude it.
    $directoryAcl=[System.Security.AccessControl.DirectorySecurity]::new()
    $directoryAcl.SetAccessRuleProtection($true,$false)
    $directoryAcl.SetOwner([System.Security.Principal.SecurityIdentifier]::new($primary.SID))
    $inherit=[System.Security.AccessControl.InheritanceFlags]::ContainerInherit -bor [System.Security.AccessControl.InheritanceFlags]::ObjectInherit
    foreach($sidValue in @($primary.SID,'S-1-5-18','S-1-5-32-544')) {
        $sid=[System.Security.Principal.SecurityIdentifier]::new($sidValue)
        $directoryAcl.AddAccessRule([System.Security.AccessControl.FileSystemAccessRule]::new($sid,'FullControl',$inherit,'None','Allow'))
    }
    $secondSidObject=[System.Security.Principal.SecurityIdentifier]::new($secondSid)
    $directoryAcl.AddAccessRule([System.Security.AccessControl.FileSystemAccessRule]::new($secondSidObject,[System.Security.AccessControl.FileSystemRights]::Traverse,[System.Security.AccessControl.AccessControlType]::Allow))
    [void][System.IO.FileSystemAclExtensions]::CreateDirectory($directoryAcl,$labPath)
    $createdLab=$true

    foreach($right in @('READ_DATA','WRITE_DATA','WRITE_DAC','DELETE')) {
        $path=Join-Path $labPath "$($right.ToLowerInvariant()).probe"
        [System.IO.File]::WriteAllText($path,'synthetic probe',[System.Text.UTF8Encoding]::new($false))
        $acl=[System.Security.AccessControl.FileSecurity]::new($path)
        $acl.SetAccessRuleProtection($true,$false)
        foreach($sidValue in @($primary.SID,'S-1-5-18','S-1-5-32-544')) {
            $sid=[System.Security.Principal.SecurityIdentifier]::new($sidValue)
            $acl.AddAccessRule([System.Security.AccessControl.FileSystemAccessRule]::new($sid,'FullControl','Allow'))
        }
        Set-Acl -LiteralPath $path -AclObject $acl -ErrorAction Stop
    }
    $probeAclEvidence=Get-FileAclEvidence -Path (Join-Path $labPath 'read_data.probe')

    $resultPath=Join-Path $labPath 'child-result.json'
    [System.IO.File]::WriteAllText($resultPath,'{}',[System.Text.UTF8Encoding]::new($false))
    $resultAcl=[System.Security.AccessControl.FileSecurity]::new($resultPath)
    $resultAcl.SetAccessRuleProtection($true,$false)
    foreach($sidValue in @($primary.SID,'S-1-5-18','S-1-5-32-544')) {
        $sid=[System.Security.Principal.SecurityIdentifier]::new($sidValue)
        $resultAcl.AddAccessRule([System.Security.AccessControl.FileSystemAccessRule]::new($sid,'FullControl','Allow'))
    }
    $resultAcl.AddAccessRule([System.Security.AccessControl.FileSystemAccessRule]::new($secondSidObject,'Modify','Allow'))
    Set-Acl -LiteralPath $resultPath -AclObject $resultAcl -ErrorAction Stop

    # runas prompts interactively for authentication. No password is accepted
    # by this script, placed in arguments, or written to disk.
    $scriptPath=[System.IO.Path]::GetFullPath($PSCommandPath)
    $pwshPath=(Get-Command pwsh.exe -ErrorAction Stop).Source
    $childCommand='"{0}" -NoProfile -File "{1}" -ChildMode -RunId "{2}" -LabPath "{3}" -ExpectedSid "{4}"' -f $pwshPath,$scriptPath,$runId,$labPath,$secondSid
    $runas=(Get-Command runas.exe -ErrorAction Stop).Source
    & $runas "/user:$SecondIdentity" $childCommand
    $deadline=[DateTime]::UtcNow.AddMinutes(3)
    while([DateTime]::UtcNow -lt $deadline) {
        try {
            $candidate=Get-Content -LiteralPath $resultPath -Raw | ConvertFrom-Json -Depth 8 -ErrorAction Stop
            if ($candidate.RunId -eq $runId.ToString() -and $candidate.SID) { $childEvidence=$candidate; break }
        } catch { }
        Start-Sleep -Milliseconds 500
    }
    if ($null -ne $childEvidence) {
        $launchResult=if ($childEvidence.IdentityMatches -and $childEvidence.RunId -eq $runId.ToString()) { 'AUTHENTICATED' } else { 'BLOCKED' }
        if ($launchResult -eq 'AUTHENTICATED') {
            $results=@($childEvidence.Results)
            if ($results.Count -eq 4 -and @($results | Where-Object Result -eq 'DENIED').Count -eq 4) { $outcome='PASS' }
            elseif (@($results | Where-Object Result -eq 'GRANTED').Count -gt 0) { $outcome='FAIL' }
            else { $outcome='BLOCKED' }
        }
    }
} catch {
    $fatalType=$_.Exception.GetType().FullName
    $outcome='BLOCKED'
} finally {
    if ($createdLab -and (Test-Path -LiteralPath $labPath -PathType Container)) {
        try {
            $expectedParent=$tempRoot.TrimEnd('\')+'\'
            $resolved=[System.IO.Path]::GetFullPath($labPath)
            if (-not $resolved.StartsWith($expectedParent,[System.StringComparison]::OrdinalIgnoreCase) -or (Split-Path -Leaf $resolved) -ne "site-store-3d-access-isolation-$runId") { throw 'Refusing cleanup outside exact UUID directory.' }
            $item=Get-Item -LiteralPath $resolved -Force
            if (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) { throw 'Refusing cleanup of reparse point.' }
            [System.IO.Directory]::Delete($resolved,$true)
            $cleanup=if (Test-Path -LiteralPath $resolved) { 'INCOMPLETE' } else { 'PASS' }
            if ($cleanup -ne 'PASS') { $outcome='FAIL' }
        } catch { $cleanup='INCOMPLETE'; $outcome='FAIL' }
    } else { $cleanup='PASS — no run-owned lab remained' }
}

$report=[System.Collections.Generic.List[string]]::new()
$report.Add('# NTFS access isolation — Site Store 3D')
$report.Add('')
$report.Add("- Run ID: ``$runId``")
$report.Add("- UTC: ``$([DateTime]::UtcNow.ToString('o'))``")
$report.Add("- Primary identity/SID: ``$($primary.Name)`` / ``$($primary.SID)``")
$report.Add("- Requested second identity: ``$SecondIdentity``")
$report.Add("- Second identity authentication: **$launchResult** (authenticated token SID must match the resolved account SID)")
$report.Add("- Outcome: **$outcome**")
$report.Add("- Cleanup: **$cleanup**")
if ($fatalType) { $report.Add("- Setup/launch error type: ``$fatalType`` (details omitted)") }
$report.Add('')
if ($null -ne $childEvidence) {
    $report.Add('## Authenticated second token')
    $report.Add('')
    $report.Add("- Identity/SID: ``$($childEvidence.Identity)`` / ``$($childEvidence.SID)``")
    $report.Add("- SID matched requested account: $($childEvidence.IdentityMatches)")
    $report.Add('Groups (SID and attributes):')
    foreach($group in @($childEvidence.TokenGroups)) { $report.Add("- ``$($group.SID)`` — $($group.Attributes)") }
    $report.Add('Token privileges:')
    foreach($privilege in @($childEvidence.TokenPrivileges)) { $report.Add("- ``$($privilege.Name)`` — $($privilege.State)") }
    if ($probeAclEvidence) {
        $report.Add('')
        $report.Add('## Probe file permissions (Access section only)')
        $report.Add('')
        $report.Add("- Owner SID: ``$($probeAclEvidence.OwnerSID)``; Group SID: ``$($probeAclEvidence.GroupSID)``; DACL protected: $($probeAclEvidence.DaclProtected)")
        $report.Add("- SDDL: ``$($probeAclEvidence.SDDL)``")
        foreach($ace in @($probeAclEvidence.ACEs)) { $report.Add("- ACE SID=``$($ace.SID)`` type=$($ace.Type) rights=$($ace.Rights) inherited=$($ace.Inherited) inheritance=$($ace.Inheritance) propagation=$($ace.Propagation)") }
    }
    $report.Add('')
    $report.Add('## Real filesystem operation results under the second identity')
    $report.Add('')
    $report.Add('| Right | Result | Error type | HRESULT | Win32 |')
    $report.Add('|---|---|---|---|---:|')
    foreach($result in @($childEvidence.Results)) { $report.Add("| $($result.Right) | **$($result.Result)** | $($result.ErrorType) | $($result.HResult) | $($result.NativeErrorCode) |") }
} else {
    $report.Add('No authenticated child result was received. No access denial is inferred; the run remains BLOCKED.')
}
$report.Add('')
$report.Add('DENIED is recorded only when the actual OS operation returns access-denied evidence (Win32 error 5 or HRESULT 0x80070005). BLOCKED is not a denial. PASS requires all four real operations to be denied under the authenticated second SID.')
$bytes=[System.Text.UTF8Encoding]::new($false).GetBytes(($report -join [Environment]::NewLine)+[Environment]::NewLine)
try {
    $stream=[System.IO.File]::Open($reportPath,[System.IO.FileMode]::CreateNew,[System.IO.FileAccess]::Write,[System.IO.FileShare]::None)
    try { $stream.Write($bytes,0,$bytes.Length); $stream.Flush($true) } finally { $stream.Dispose() }
} finally { [Array]::Clear($bytes,0,$bytes.Length) }

[pscustomobject]@{ RunId=$runId.ToString(); SecondIdentityAuthenticated=$launchResult; Results=if($childEvidence){@($childEvidence.Results)}else{@()}; Cleanup=$cleanup; ReportPath=$reportPath; Outcome=$outcome } | Format-List
if ($outcome -eq 'FAIL') { exit 1 }
if ($outcome -eq 'BLOCKED') { exit 3 }
exit 0
