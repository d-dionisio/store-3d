[CmdletBinding()]
param()

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$runId = [guid]::NewGuid().ToString()
$tempRoot = [System.IO.Path]::GetFullPath([System.IO.Path]::GetTempPath())
$labPath = Join-Path $tempRoot "site-store-3d-writedac-$runId"
$filePath = Join-Path $labPath 'synthetic-probe.txt'
$reportDirectory = [System.IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..\..\docs\evidence'))
$reportPath = Join-Path $reportDirectory "ntfs-writedac-$runId.md"
$createdLab = $false
$originalDacl = $null
$setAclResult = 'NOT_RUN'
$restoreResult = 'NOT_REQUIRED'
$restoreError = $null
$setAclError = $null
$accessChecks = [System.Collections.Generic.List[object]]::new()
$facts = [ordered]@{
    RunId=$runId; TimestampUtc=[DateTime]::UtcNow.ToString('o'); Windows=[Environment]::OSVersion.VersionString
    PowerShell=$PSVersionTable.PSVersion.ToString(); Identity='UNAVAILABLE'; IdentitySID='UNAVAILABLE'
    IsAdministratorEnabled=$null; TokenElevated=$null; TokenElevationQueryError=$null
    IntegrityGroupSID=@(); TokenGroups=@(); TokenPrivileges=@(); LabPath=$labPath; FilePath=$filePath
    DirectoryBefore=$null; FileBefore=$null; FileAfterRestrictiveAcl=$null; FileAfterRestore=$null
    AccessCheck=@(); SetAcl=$null; Restore=$null; Cleanup='NOT_STARTED'
}
$outcome = 'BLOCKED'

$nativeCode = @'
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;

namespace SiteStore3D.NtfsDiagnostic {
    [StructLayout(LayoutKind.Sequential)]
    public struct GenericMapping {
        public uint GenericRead;
        public uint GenericWrite;
        public uint GenericExecute;
        public uint GenericAll;
    }

    public sealed class AccessCheckResult {
        public bool ApiSucceeded { get; set; }
        public bool AccessAllowed { get; set; }
        public uint GrantedAccess { get; set; }
        public uint ErrorCode { get; set; }
    }

    public static class Native {
        const uint TOKEN_QUERY = 0x0008;
        const uint TOKEN_DUPLICATE = 0x0002;
        const uint TOKEN_IMPERSONATE = 0x0004;
        const uint TOKEN_ELEVATION_CLASS = 20;
        const int SecurityImpersonation = 2;
        const int TokenImpersonation = 2;

        [DllImport("kernel32.dll")] static extern IntPtr GetCurrentProcess();
        [DllImport("kernel32.dll", SetLastError=true)] static extern bool CloseHandle(IntPtr hObject);
        [DllImport("advapi32.dll", SetLastError=true)] static extern bool OpenProcessToken(IntPtr process, uint access, out IntPtr token);
        [DllImport("advapi32.dll", SetLastError=true)] static extern bool DuplicateTokenEx(IntPtr existing, uint access, IntPtr attrs, int level, int type, out IntPtr token);
        [DllImport("advapi32.dll", SetLastError=true)] static extern bool GetTokenInformation(IntPtr token, uint infoClass, out uint info, uint length, out uint returned);
        [DllImport("advapi32.dll", SetLastError=true)] static extern bool AccessCheck(IntPtr sd, IntPtr token, uint desired, ref GenericMapping mapping, IntPtr privileges, ref uint privilegeLength, out uint granted, [MarshalAs(UnmanagedType.Bool)] out bool status);

        public static bool IsElevated(out uint errorCode) {
            errorCode = 0;
            IntPtr token;
            if (!OpenProcessToken(GetCurrentProcess(), TOKEN_QUERY, out token)) { errorCode=(uint)Marshal.GetLastWin32Error(); return false; }
            try {
                uint elevation, returned;
                if (!GetTokenInformation(token, TOKEN_ELEVATION_CLASS, out elevation, sizeof(uint), out returned)) { errorCode=(uint)Marshal.GetLastWin32Error(); return false; }
                return elevation != 0;
            } finally { CloseHandle(token); }
        }

        public static AccessCheckResult Check(byte[] descriptor, uint desiredAccess) {
            var result = new AccessCheckResult();
            IntPtr processToken=IntPtr.Zero, impersonationToken=IntPtr.Zero, sd=IntPtr.Zero, privilegeSet=IntPtr.Zero;
            try {
                if (!OpenProcessToken(GetCurrentProcess(), TOKEN_QUERY | TOKEN_DUPLICATE, out processToken)) throw new Win32Exception(Marshal.GetLastWin32Error());
                if (!DuplicateTokenEx(processToken, TOKEN_QUERY | TOKEN_IMPERSONATE, IntPtr.Zero, SecurityImpersonation, TokenImpersonation, out impersonationToken)) throw new Win32Exception(Marshal.GetLastWin32Error());
                sd=Marshal.AllocHGlobal(descriptor.Length);
                Marshal.Copy(descriptor, 0, sd, descriptor.Length);
                privilegeSet=Marshal.AllocHGlobal(4096);
                uint privilegeLength=4096, granted;
                bool allowed;
                var mapping = new GenericMapping { GenericRead=0x00120089, GenericWrite=0x00120116, GenericExecute=0x001200A0, GenericAll=0x001F01FF };
                bool ok=AccessCheck(sd, impersonationToken, desiredAccess, ref mapping, privilegeSet, ref privilegeLength, out granted, out allowed);
                result.ApiSucceeded=ok;
                if (!ok) result.ErrorCode=(uint)Marshal.GetLastWin32Error();
                result.AccessAllowed=ok && allowed;
                result.GrantedAccess=granted;
                return result;
            } finally {
                if (privilegeSet!=IntPtr.Zero) Marshal.FreeHGlobal(privilegeSet);
                if (sd!=IntPtr.Zero) Marshal.FreeHGlobal(sd);
                if (impersonationToken!=IntPtr.Zero) CloseHandle(impersonationToken);
                if (processToken!=IntPtr.Zero) CloseHandle(processToken);
            }
        }
    }
}
'@

function ConvertTo-SafeError {
    param([Parameter(Mandatory)][System.Management.Automation.ErrorRecord]$Record)
    $exception = $Record.Exception
    $native = $null
    $cursor = $exception
    while ($null -ne $cursor) {
        if ($cursor -is [System.ComponentModel.Win32Exception]) { $native = $cursor.NativeErrorCode; break }
        $cursor = $cursor.InnerException
    }
    $message = $exception.Message.Replace($labPath, '<LAB>').Replace($filePath, '<LAB_FILE>')
    return [pscustomobject]@{
        Type = $exception.GetType().FullName
        HResult = '0x{0:X8}' -f $exception.HResult
        NativeErrorCode = $native
        Category = $Record.CategoryInfo.Category.ToString()
        Message = $message
    }
}

function Get-DescriptorEvidence {
    param([Parameter(Mandatory)][string]$Path)
    $security = Get-Acl -LiteralPath $Path -ErrorAction Stop
    if ($security -isnot [System.Security.AccessControl.FileSystemSecurity]) {
        throw "Unexpected ACL object type for filesystem path: $($security.GetType().FullName)."
    }
    # Get-Acl returns FileSecurity for files and DirectorySecurity for
    # directories. Neither type exposes an OwnerSID property; obtain the owner
    # through the FileSystemSecurity API and keep the SID as a plain string in
    # the evidence object returned by this function.
    $ownerSid = $security.GetOwner([System.Security.Principal.SecurityIdentifier]).Value
    $groupSid = $security.GetGroup([System.Security.Principal.SecurityIdentifier]).Value
    $entries = @($security.GetAccessRules($true, $true, [System.Security.Principal.SecurityIdentifier]) | ForEach-Object {
        [pscustomobject]@{
            SID = $_.IdentityReference.Value
            Type = $_.AccessControlType.ToString()
            Rights = $_.FileSystemRights.ToString()
            RightsMask = [int64]$_.FileSystemRights
            Inherited = [bool]$_.IsInherited
            Inheritance = $_.InheritanceFlags.ToString()
            InheritanceMask = [int]$_.InheritanceFlags
            Propagation = $_.PropagationFlags.ToString()
            PropagationMask = [int]$_.PropagationFlags
        }
    })
    return [pscustomobject]@{
        Security = $security
        SecurityObjectType = $security.GetType().FullName
        OwnerSID = $ownerSid
        GroupSID = $groupSid
        # Capture only the DACL. The SACL is outside this diagnostic and may
        # require SeSecurityPrivilege to read or write.
        DaclSDDL = $security.GetSecurityDescriptorSddlForm([System.Security.AccessControl.AccessControlSections]::Access)
        DACLProtected = [bool]$security.AreAccessRulesProtected
        DACL = $entries
    }
}

function Compare-DaclSemantically {
    param(
        [Parameter(Mandatory)]$Original,
        [Parameter(Mandatory)]$Restored
    )
    $differences = [System.Collections.Generic.List[string]]::new()
    $protectedMatches = [bool]$Original.DACLProtected -eq [bool]$Restored.DACLProtected
    if (-not $protectedMatches) { $differences.Add('DACL inheritance-protection state differs.') }

    $originalAces = @($Original.DACL)
    $restoredAces = @($Restored.DACL)
    if ($originalAces.Count -ne $restoredAces.Count) {
        $differences.Add("ACE count differs: original=$($originalAces.Count), restored=$($restoredAces.Count).")
    }
    $aceFields = @('SID','Type','RightsMask','Inherited','InheritanceMask','PropagationMask')
    $sharedCount = [Math]::Min($originalAces.Count, $restoredAces.Count)
    for ($index = 0; $index -lt $sharedCount; $index++) {
        foreach ($field in $aceFields) {
            if ($originalAces[$index].$field -ne $restoredAces[$index].$field) {
                $differences.Add("ACE[$index] field '$field' differs: original='$($originalAces[$index].$field)', restored='$($restoredAces[$index].$field)'.")
            }
        }
    }
    $ownerMatches = $Original.OwnerSID -eq $Restored.OwnerSID
    $groupMatches = $Original.GroupSID -eq $Restored.GroupSID
    $daclEquivalent = $differences.Count -eq 0
    return [pscustomobject]@{
        Equivalent = $daclEquivalent
        # Restore is successful only when the DACL and the untouched identity
        # fields all match their original values.
        RestorationValid = ($daclEquivalent -and $ownerMatches -and $groupMatches)
        ProtectionMatches = $protectedMatches
        OriginalProtected = [bool]$Original.DACLProtected
        RestoredProtected = [bool]$Restored.DACLProtected
        OriginalAceCount = $originalAces.Count
        RestoredAceCount = $restoredAces.Count
        OwnerMatches = $ownerMatches
        OriginalOwnerSID = $Original.OwnerSID
        RestoredOwnerSID = $Restored.OwnerSID
        GroupMatches = $groupMatches
        OriginalGroupSID = $Original.GroupSID
        RestoredGroupSID = $Restored.GroupSID
        Differences = @($differences)
    }
}

function New-RestrictedFileSecurity {
    param([Parameter(Mandatory)][System.Security.AccessControl.FileSecurity]$CurrentAcl)
    $restricted = $CurrentAcl
    $restricted.SetAccessRuleProtection($true, $false)
    foreach ($entry in @($restricted.GetAccessRules($true, $true, [System.Security.Principal.SecurityIdentifier]))) {
        [void]$restricted.RemoveAccessRuleAll($entry)
    }
    $principals = @(
        [System.Security.Principal.WindowsIdentity]::GetCurrent().User,
        [System.Security.Principal.SecurityIdentifier]::new('S-1-5-18'),
        [System.Security.Principal.SecurityIdentifier]::new('S-1-5-32-544')
    )
    foreach ($principal in $principals) {
        $rule = [System.Security.AccessControl.FileSystemAccessRule]::new($principal, 'FullControl', 'Allow')
        [void]$restricted.AddAccessRule($rule)
    }
    return $restricted
}

function New-RestrictedDirectorySecurity {
    $restricted = [System.Security.AccessControl.DirectorySecurity]::new()
    $restricted.SetAccessRuleProtection($true, $false)
    $currentSid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User
    $restricted.SetOwner($currentSid)
    $principals = @(
        $currentSid,
        [System.Security.Principal.SecurityIdentifier]::new('S-1-5-18'),
        [System.Security.Principal.SecurityIdentifier]::new('S-1-5-32-544')
    )
    $inheritance = [System.Security.AccessControl.InheritanceFlags]::ContainerInherit -bor [System.Security.AccessControl.InheritanceFlags]::ObjectInherit
    foreach ($principal in $principals) {
        $rule = [System.Security.AccessControl.FileSystemAccessRule]::new($principal, 'FullControl', $inheritance, 'None', 'Allow')
        [void]$restricted.AddAccessRule($rule)
    }
    return $restricted
}

try {
    if (-not [System.OperatingSystem]::IsWindows()) { throw 'Windows is required for this diagnostic.' }
    if (Test-Path -LiteralPath $labPath) { throw 'UUID laboratory path already exists; refusing reuse.' }
    if (-not ('SiteStore3D.NtfsDiagnostic.Native' -as [type])) { Add-Type -TypeDefinition $nativeCode -ErrorAction Stop }

    $identity = [System.Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = [System.Security.Principal.WindowsPrincipal]::new($identity)
    $elevationError = 0
    $elevated = [SiteStore3D.NtfsDiagnostic.Native]::IsElevated([ref]$elevationError)
    $groupRows = @(whoami.exe /groups /fo csv /nh 2>$null | ConvertFrom-Csv -Header Name,Type,SID,Attributes)
    $privilegeRows = @(whoami.exe /priv /fo csv /nh 2>$null | ConvertFrom-Csv -Header Name,Description,State)
    $facts = [ordered]@{
        RunId = $runId
        TimestampUtc = [DateTime]::UtcNow.ToString('o')
        Windows = [Environment]::OSVersion.VersionString
        PowerShell = $PSVersionTable.PSVersion.ToString()
        Identity = $identity.Name
        IdentitySID = $identity.User.Value
        IsAdministratorEnabled = $principal.IsInRole([System.Security.Principal.WindowsBuiltInRole]::Administrator)
        TokenElevated = $elevated
        TokenElevationQueryError = if ($elevationError -eq 0) { $null } else { $elevationError }
        IntegrityGroupSID = @($groupRows | Where-Object SID -like 'S-1-16-*' | ForEach-Object SID)
        TokenGroups = @($groupRows | ForEach-Object { [pscustomobject]@{ SID=$_.SID; Attributes=$_.Attributes } })
        TokenPrivileges = @($privilegeRows | ForEach-Object { [pscustomobject]@{ Name=$_.Name; State=$_.State } })
        LabPath = $labPath
        FilePath = $filePath
        DirectoryBefore = $null
        FileBefore = $null
        FileAfterRestrictiveAcl = $null
        FileAfterRestore = $null
        AccessCheck = @()
        SetAcl = $null
        Restore = $null
        Cleanup = 'NOT_STARTED'
    }

    # DirectoryInfo.Create(DirectorySecurity) is not an instance overload in
    # the .NET 10 runtime used by PowerShell 7.6.10. The equivalent public ACL
    # extension is available as FileSystemAclExtensions.CreateDirectory and
    # applies the descriptor as part of creation (no inherited-ACL window).
    $directorySecurity = New-RestrictedDirectorySecurity
    [void][System.IO.FileSystemAclExtensions]::CreateDirectory($directorySecurity, $labPath)
    $createdLab = $true
    $directoryEvidence = Get-DescriptorEvidence -Path $labPath
    $expectedDirectorySids = @($identity.User.Value,'S-1-5-18','S-1-5-32-544')
    $actualDirectorySids = @($directoryEvidence.DACL | ForEach-Object SID | Sort-Object -Unique)
    $directorySidDifferences = @(Compare-Object $expectedDirectorySids $actualDirectorySids)
    if ($directoryEvidence.OwnerSID -ne $identity.User.Value -or -not $directoryEvidence.DACLProtected -or
        $directorySidDifferences.Count -ne 0 -or
        @($directoryEvidence.DACL | Where-Object { $_.SID -notin $expectedDirectorySids -or $_.Type -ne 'Allow' -or $_.Inherited -or $_.Rights -ne 'FullControl' }).Count -gt 0) {
        throw 'Temporary lab directory was not created with the restrictive DACL.'
    }
    [System.IO.File]::WriteAllText($filePath, 'synthetic-only', [System.Text.UTF8Encoding]::new($false))
    $fileEvidence = Get-DescriptorEvidence -Path $filePath
    # Snapshot only ACCESS/DACL for restoration; owner, group and SACL are
    # deliberately excluded from the object that will be persisted.
    $originalDacl = [System.Security.AccessControl.FileSecurity]::new($filePath, [System.Security.AccessControl.AccessControlSections]::Access)
    $originalDaclSddl = $originalDacl.GetSecurityDescriptorSddlForm([System.Security.AccessControl.AccessControlSections]::Access)
    $originalDaclProtected = [bool]$originalDacl.AreAccessRulesProtected
    if ($originalDaclProtected -ne $fileEvidence.DACLProtected) {
        throw 'DACL-only snapshot protection state did not match the on-disk baseline.'
    }
    # The restriction builder mutates its input; use an independent DACL-only
    # instance so the restoration snapshot remains unchanged.
    $restrictionSource = [System.Security.AccessControl.FileSecurity]::new($filePath, [System.Security.AccessControl.AccessControlSections]::Access)
    $facts.DirectoryBefore = [pscustomobject]@{ SecurityObjectType=$directoryEvidence.SecurityObjectType; OwnerSID=$directoryEvidence.OwnerSID; GroupSID=$directoryEvidence.GroupSID; DaclSDDL=$directoryEvidence.DaclSDDL; DACLProtected=$directoryEvidence.DACLProtected; DACL=$directoryEvidence.DACL }
    $facts.FileBefore = [pscustomobject]@{ SecurityObjectType=$fileEvidence.SecurityObjectType; OwnerSID=$fileEvidence.OwnerSID; GroupSID=$fileEvidence.GroupSID; DaclSDDL=$fileEvidence.DaclSDDL; DACLProtected=$fileEvidence.DACLProtected; DACL=$fileEvidence.DACL }

    $requested = @(
        [pscustomobject]@{ Name='READ_DATA'; Mask=[uint32]0x00000001 },
        [pscustomobject]@{ Name='WRITE_DATA'; Mask=[uint32]0x00000002 },
        [pscustomobject]@{ Name='DELETE'; Mask=[uint32]0x00010000 },
        [pscustomobject]@{ Name='WRITE_DAC'; Mask=[uint32]0x00040000 }
    )
    foreach ($right in $requested) {
        try {
            $binary = $fileEvidence.Security.GetSecurityDescriptorBinaryForm()
            $checked = [SiteStore3D.NtfsDiagnostic.Native]::Check($binary, $right.Mask)
            $entry = [pscustomobject]@{
                Right=$right.Name
                Requested=('0x{0:X8}' -f $right.Mask)
                ApiSucceeded=[bool]$checked.ApiSucceeded
                AccessAllowed=[bool]$checked.AccessAllowed
                Granted=('0x{0:X8}' -f $checked.GrantedAccess)
                ErrorCode=if ($checked.ErrorCode -eq 0) { $null } else { $checked.ErrorCode }
            }
        } catch {
            $entry = [pscustomobject]@{ Right=$right.Name; Requested=('0x{0:X8}' -f $right.Mask); ApiSucceeded=$false; AccessAllowed=$false; Granted='UNAVAILABLE'; ErrorCode=(ConvertTo-SafeError -Record $_) }
        }
        $accessChecks.Add($entry)
    }
    $facts.AccessCheck = @($accessChecks)
    if (@($accessChecks | Where-Object { -not $_.ApiSucceeded }).Count -gt 0) {
        $outcome = 'BLOCKED'
    }

    try {
        $restrictiveAcl = New-RestrictedFileSecurity -CurrentAcl $restrictionSource
        Set-Acl -LiteralPath $filePath -AclObject $restrictiveAcl -ErrorAction Stop
        $after = Get-DescriptorEvidence -Path $filePath
        $facts.FileAfterRestrictiveAcl = [pscustomobject]@{ SecurityObjectType=$after.SecurityObjectType; OwnerSID=$after.OwnerSID; GroupSID=$after.GroupSID; DaclSDDL=$after.DaclSDDL; DACLProtected=$after.DACLProtected; DACL=$after.DACL }
        $expectedSids = @($identity.User.Value,'S-1-5-18','S-1-5-32-544')
        $actualSids = @($after.DACL | ForEach-Object SID | Sort-Object -Unique)
        $fileSidDifferences = @(Compare-Object $expectedSids $actualSids)
        if (-not $after.DACLProtected -or $after.OwnerSID -ne $fileEvidence.OwnerSID -or $after.GroupSID -ne $fileEvidence.GroupSID -or $fileSidDifferences.Count -ne 0 -or @($after.DACL | Where-Object { $_.Type -ne 'Allow' -or $_.Inherited -or $_.Rights -ne 'FullControl' }).Count -gt 0) {
            throw 'Set-Acl returned success but the on-disk descriptor did not match the restricted policy.'
        }
        $setAclResult = 'PASS — applied and re-read from NTFS'
        if ($outcome -ne 'BLOCKED') { $outcome = 'DIAGNOSTIC-PASS; full NTFS remains NO-GO pending a separate-identity test' }
    } catch {
        $setAclError = ConvertTo-SafeError -Record $_
        $setAclResult = 'FAIL — ' + $setAclError.Type + ' ' + $setAclError.HResult
        $outcome = 'NO-GO'
    } finally {
        try {
            $current = Get-DescriptorEvidence -Path $filePath
            $currentComparison = Compare-DaclSemantically -Original $fileEvidence -Restored $current
            if (-not $currentComparison.Equivalent) {
                # Persist only the DACL section. Avoid Set-Acl's full-descriptor
                # copy path, which can request SACL/audit privileges.
                # SetAccessRuleProtection also marks the DACL as modified, so
                # SetAccessControl persists its protected/unprotected control
                # flag even when the snapshot's rules themselves are unchanged.
                # When the original was inheriting, false re-enables inheritance
                # from the unchanged parent directory; true restores protection.
                $originalDacl.SetAccessRuleProtection($originalDaclProtected, $true)
                [System.IO.FileSystemAclExtensions]::SetAccessControl([System.IO.FileInfo]::new($filePath), $originalDacl)
            }
            $restored = Get-DescriptorEvidence -Path $filePath
            $facts.FileAfterRestore = [pscustomobject]@{ SecurityObjectType=$restored.SecurityObjectType; OwnerSID=$restored.OwnerSID; GroupSID=$restored.GroupSID; DaclSDDL=$restored.DaclSDDL; DACLProtected=$restored.DACLProtected; DACL=$restored.DACL }
            $restoreComparison = Compare-DaclSemantically -Original $fileEvidence -Restored $restored
            $facts.RestoreComparison = $restoreComparison
            if (-not $restoreComparison.RestorationValid) {
                if (-not $restoreComparison.Equivalent) { throw 'Restored DACL is not semantically equivalent to the original DACL.' }
                throw 'Owner or group changed during the DACL-only operation.'
            }
            $restoreResult = 'PASS — semantic DACL comparison, inheritance, owner and group verified; SACL not requested'
        } catch {
            $restoreError = ConvertTo-SafeError -Record $_
            $restoreResult = 'FAIL — ' + $restoreError.Type + ' ' + $restoreError.HResult
            $outcome = 'NO-GO'
        }
    }
    $facts.SetAcl = [pscustomobject]@{ Result=$setAclResult; Error=$setAclError }
    $facts.Restore = [pscustomobject]@{ Result=$restoreResult; Error=$restoreError }
} catch {
    if ($outcome -ne 'NO-GO') { $outcome = 'BLOCKED' }
    if (-not $facts.Contains('FatalError')) { $facts.FatalError = ConvertTo-SafeError -Record $_ }
} finally {
    if ($createdLab -and (Test-Path -LiteralPath $labPath -PathType Container)) {
        try {
            $expectedParent = [System.IO.Path]::GetFullPath($tempRoot).TrimEnd('\') + '\'
            $resolvedLab = [System.IO.Path]::GetFullPath($labPath)
            if (-not $resolvedLab.StartsWith($expectedParent,[System.StringComparison]::OrdinalIgnoreCase) -or (Split-Path -Leaf $resolvedLab) -ne "site-store-3d-writedac-$runId") {
                throw 'Refusing cleanup outside the exact run-owned temporary directory.'
            }
            $labItem = Get-Item -LiteralPath $resolvedLab -Force -ErrorAction Stop
            if (($labItem.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) { throw 'Run directory became a reparse point; refusing recursive cleanup.' }
            [System.IO.Directory]::Delete($resolvedLab, $true)
            if (Test-Path -LiteralPath $resolvedLab) { throw 'Temporary lab still exists after cleanup.' }
            $facts.Cleanup = 'PASS — exact UUID directory removed'
        } catch {
            $facts.Cleanup = 'INCOMPLETE — ' + (ConvertTo-SafeError -Record $_).Type
            $outcome = 'NO-GO'
        }
    } else {
        $facts.Cleanup = 'PASS — no lab resource remained'
    }
}

if (-not (Test-Path -LiteralPath $reportDirectory -PathType Container)) { throw 'Repository evidence directory is unavailable; refusing to create directories.' }
$report = [System.Collections.Generic.List[string]]::new()
$report.Add('# Diagnóstico NTFS / WRITE_DAC — Site Store 3D')
$report.Add('')
$report.Add("- Run ID: ``$runId``")
$report.Add("- Timestamp UTC: ``$($facts.TimestampUtc)``")
$report.Add("- Windows / PowerShell: ``$($facts.Windows)`` / ``$($facts.PowerShell)``")
$report.Add("- Identity / SID: ``$($facts.Identity)`` / ``$($facts.IdentitySID)``")
$report.Add("- Administrator enabled / token elevated: ``$($facts.IsAdministratorEnabled)`` / ``$($facts.TokenElevated)``")
$report.Add("- Integrity SID: ``$($facts.IntegrityGroupSID -join ', ')``")
$report.Add("- Temp run directory: ``$labPath``")
$report.Add('')
$report.Add('## Token')
$report.Add('')
$report.Add('Groups (SID and attributes only):')
$report.Add('')
foreach ($group in $facts.TokenGroups) { $report.Add("- ``$($group.SID)`` — $($group.Attributes)") }
$report.Add('')
$report.Add('Privileges:')
$report.Add('')
foreach ($privilege in $facts.TokenPrivileges) { $report.Add("- ``$($privilege.Name)`` — $($privilege.State)") }
$report.Add('')
$report.Add('## AccessCheck')
$report.Add('')
$report.Add('| Right | Requested mask | API succeeded | Allowed | Granted mask | Error |')
$report.Add('|---|---:|---:|---:|---:|---|')
foreach ($entry in $facts.AccessCheck) { $report.Add("| $($entry.Right) | ``$($entry.Requested)`` | $($entry.ApiSucceeded) | $($entry.AccessAllowed) | ``$($entry.Granted)`` | $($entry.ErrorCode) |") }
$report.Add('')
$report.Add('## Security descriptor')
$report.Add('')
$report.Add('Directory before:')
$report.Add('')
if ($null -eq $facts.DirectoryBefore) {
    $report.Add('- UNAVAILABLE — descriptor capture did not complete.')
} else {
    $report.Add("- Object type: ``$($facts.DirectoryBefore.SecurityObjectType)``; owner SID: ``$($facts.DirectoryBefore.OwnerSID)``; protected: ``$($facts.DirectoryBefore.DACLProtected)``")
    $report.Add("- Group SID: ``$($facts.DirectoryBefore.GroupSID)``; DACL SDDL: ``$($facts.DirectoryBefore.DaclSDDL)``")
    foreach ($ace in $facts.DirectoryBefore.DACL) { $report.Add("- ACE ``$($ace.SID)`` / $($ace.Type) / $($ace.Rights) / inherited=$($ace.Inherited)") }
}
$report.Add('')
$report.Add('File before / after restrictive ACL / after restore:')
$report.Add('')
foreach ($label in @('FileBefore','FileAfterRestrictiveAcl','FileAfterRestore')) {
    $record = $facts[$label]
    if ($null -eq $record) { $report.Add("- $label`: UNAVAILABLE") }
    else {
        $report.Add("- $label type=``$($record.SecurityObjectType)`` owner SID=``$($record.OwnerSID)`` group SID=``$($record.GroupSID)`` protected=``$($record.DACLProtected)`` DACL SDDL=``$($record.DaclSDDL)``")
        foreach ($ace in $record.DACL) { $report.Add("  - ACE ``$($ace.SID)`` / $($ace.Type) / $($ace.Rights) / inherited=$($ace.Inherited)") }
    }
}
$report.Add('')
$report.Add("- Set-Acl: **$setAclResult**")
if ($setAclError) { $report.Add("- Set-Acl error (sanitized): ``$($setAclError | ConvertTo-Json -Compress -Depth 4)``") }
$report.Add("- Restore: **$restoreResult**")
if ($restoreError) { $report.Add("- Restore error (sanitized): ``$($restoreError | ConvertTo-Json -Compress -Depth 4)``") }
if ($facts.Contains('RestoreComparison') -and $facts.RestoreComparison) {
    $comparison = $facts.RestoreComparison
    $report.Add("- Semantic DACL comparison: equivalent=$($comparison.Equivalent); restore valid=$($comparison.RestorationValid); protection original/restored=$($comparison.OriginalProtected)/$($comparison.RestoredProtected); ACE count original/restored=$($comparison.OriginalAceCount)/$($comparison.RestoredAceCount)")
    $report.Add("- Owner original/restored: ``$($comparison.OriginalOwnerSID)`` / ``$($comparison.RestoredOwnerSID)``; equal=$($comparison.OwnerMatches)")
    $report.Add("- Group original/restored: ``$($comparison.OriginalGroupSID)`` / ``$($comparison.RestoredGroupSID)``; equal=$($comparison.GroupMatches)")
    foreach ($difference in $comparison.Differences) { $report.Add("- DACL difference: $difference") }
}
$report.Add("- Cleanup: **$($facts.Cleanup)**")
if ($facts.Contains('FatalError') -and $facts.FatalError) { $report.Add("- Diagnostic error (sanitized): ``$($facts.FatalError | ConvertTo-Json -Compress -Depth 4)``") }
$report.Add('')
$report.Add("**Outcome: $outcome.** This diagnostic does not establish complete NTFS homologation without successful on-disk ACL application and a separate-identity denial test.")

$reportTempPath = $reportPath + '.tmp-' + $runId
try {
    $bytes = [System.Text.UTF8Encoding]::new($false).GetBytes(($report -join [Environment]::NewLine) + [Environment]::NewLine)
    try {
        $stream = [System.IO.File]::Open($reportTempPath, [System.IO.FileMode]::CreateNew, [System.IO.FileAccess]::Write, [System.IO.FileShare]::None)
        try { $stream.Write($bytes,0,$bytes.Length); $stream.Flush($true) } finally { $stream.Dispose() }
        [System.IO.File]::Move($reportTempPath,$reportPath)
    } finally { [Array]::Clear($bytes,0,$bytes.Length) }
} catch {
    if (Test-Path -LiteralPath $reportTempPath) { Write-Warning "Sanitized report temp file remains for manual review: $reportTempPath" }
    throw 'Unable to create the unique sanitized WRITE_DAC report.'
}

[pscustomobject]@{
    RunId=$runId
    AccessCheckWriteDac=($facts.AccessCheck | Where-Object Right -eq 'WRITE_DAC' | Select-Object -First 1)
    SetAcl=$setAclResult
    Restore=$restoreResult
    Cleanup=$facts.Cleanup
    ReportPath=$reportPath
    Outcome=$outcome
} | Format-List

if ($outcome -eq 'NO-GO') { exit 1 }
if ($outcome -eq 'BLOCKED') { exit 3 }
exit 0
