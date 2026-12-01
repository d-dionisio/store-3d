[CmdletBinding(DefaultParameterSetName='Run')]
param(
    [Parameter(Mandatory, ParameterSetName='Run')]
    [switch]$ConfirmTemporaryAccountCreation,

    [Parameter(Mandatory, ParameterSetName='Child')]
    [switch]$ChildMode,

    [Parameter(Mandatory, ParameterSetName='Child')]
    [guid]$RunId,

    [Parameter(Mandatory, ParameterSetName='Child')]
    [string]$LabPath,

    [Parameter(Mandatory, ParameterSetName='Child')]
    [string]$ExpectedSid,
    [Parameter(Mandatory, ParameterSetName='SelfTest')]
    [switch]$SelfTest
)

Set-StrictMode -Version Latest
$ErrorActionPreference='Stop'
$accountName='formo3d_ntfs_test'

function New-TemporaryPassword {
    # 26 uppercase + 26 lowercase + 10 digits + 2 symbols = 64 characters.
    # Rejection sampling avoids modulo bias. The clear-text form exists only
    # briefly in a char[] which is zeroed before this function returns.
    $alphabet='ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_'.ToCharArray()
    $rng=[System.Security.Cryptography.RandomNumberGenerator]::Create()
    try {
        while($true) {
            $bytes=[byte[]]::new(96)
            $chars=[char[]]::new(64)
            $secure=[System.Security.SecureString]::new()
            $keepSecure=$false
            try {
                $rng.GetBytes($bytes)
                $index=0
                foreach($byte in $bytes) {
                    if($byte -ge 192 -or $index -ge $chars.Length) { continue }
                    $char=$alphabet[[int]($byte -band 63)]
                    $chars[$index]=$char
                    [void]$secure.AppendChar($char)
                    $index++
                    if($index -eq $chars.Length) { break }
                }
                if($index -ne 64) { continue }
                $hasUpper=$false; $hasLower=$false; $hasDigit=$false; $hasSymbol=$false
                foreach($char in $chars) {
                    if($char -cmatch '[A-Z]') { $hasUpper=$true }
                    elseif($char -cmatch '[a-z]') { $hasLower=$true }
                    elseif($char -cmatch '[0-9]') { $hasDigit=$true }
                    else { $hasSymbol=$true }
                }
                if(-not ($hasUpper -and $hasLower -and $hasDigit -and $hasSymbol)) { continue }
                $secure.MakeReadOnly()
                $keepSecure=$true
                return $secure
            } finally {
                [Array]::Clear($bytes,0,$bytes.Length)
                [Array]::Clear($chars,0,$chars.Length)
                $char=[char]0
                $byte=[byte]0
                if(-not $keepSecure) { $secure.Dispose() }
            }
        }
    } finally { $rng.Dispose() }
}

function Get-TokenEvidence {
    $identity=[System.Security.Principal.WindowsIdentity]::GetCurrent()
    $groups=@(whoami.exe /groups /fo csv /nh 2>$null | ConvertFrom-Csv -Header Name,Type,SID,Attributes)
    $privileges=@(whoami.exe /priv /fo csv /nh 2>$null | ConvertFrom-Csv -Header Name,Description,State)
    $principal=[System.Security.Principal.WindowsPrincipal]::new($identity)
    [pscustomobject]@{
        Name=$identity.Name
        SID=$identity.User.Value
        AdministratorEnabled=$principal.IsInRole([System.Security.Principal.WindowsBuiltInRole]::Administrator)
        Groups=@($groups | ForEach-Object { [pscustomobject]@{ SID=$_.SID; Attributes=$_.Attributes } })
        Privileges=@($privileges | ForEach-Object { [pscustomobject]@{ Name=$_.Name; State=$_.State } })
    }
}

function Test-AccessDenied {
    param([Parameter(Mandatory)][System.Management.Automation.ErrorRecord]$Record)
    $cursor=$Record.Exception
    while($null -ne $cursor) {
        # A managed HRESULT alone is not proof of the native operation result.
        # Only an actual Win32Exception carrying ERROR_ACCESS_DENIED qualifies.
        if($cursor -is [System.ComponentModel.Win32Exception]) { return ($cursor.NativeErrorCode -eq 5) }
        $cursor=$cursor.InnerException
    }
    return $false
}

function Test-ChildEvidence {
    param(
        [Parameter(Mandatory)]$Evidence,
        [Parameter(Mandatory)][guid]$ExpectedRunId,
        [Parameter(Mandatory)][string]$ExpectedSid,
        [Parameter(Mandatory)][string]$ProcessTokenSid,
        [Parameter(Mandatory)][int]$ExpectedProcessId,
        [Parameter(Mandatory)][string]$ExpectedScriptHash,
        [Parameter(Mandatory)][int]$ExitCode,
        [bool]$ProcessTokenAdministratorEnabled=$false
    )
    $expected=@('READ_DATA','WRITE_DATA','WRITE_DAC','DELETE')
    $requiredFields=@('RunId','ProcessId','ScriptSHA256','Identity','SID','AdministratorEnabled','IdentityMatches','Groups','Privileges','Results')
    if($null -eq $Evidence) { return [pscustomobject]@{ Valid=$false; Outcome='BLOCKED'; Reason='stdout evidence is null' } }
    $actualFields=@($Evidence.PSObject.Properties.Name)
    if($actualFields.Count -ne $requiredFields.Count -or @($actualFields | Where-Object { $_ -notin $requiredFields }).Count -ne 0) {
        return [pscustomobject]@{ Valid=$false; Outcome='BLOCKED'; Reason='stdout field set is not exact' }
    }
    if($ExitCode -ne 0 -or $null -eq $Evidence -or $Evidence.RunId -ne $ExpectedRunId.ToString() -or
       $Evidence.SID -ne $ExpectedSid -or $ProcessTokenSid -ne $ExpectedSid -or
       [int]$Evidence.ProcessId -ne $ExpectedProcessId -or
       $Evidence.ScriptSHA256 -ne $ExpectedScriptHash -or
       $ExpectedScriptHash -notmatch '^[A-Fa-f0-9]{64}$' -or
       [string]::IsNullOrWhiteSpace([string]$Evidence.Identity) -or ([string]$Evidence.Identity).Length -gt 256 -or
       @($Evidence.Groups).Count -gt 256 -or @($Evidence.Privileges).Count -gt 256 -or
       $Evidence.IdentityMatches -ne $true -or $Evidence.AdministratorEnabled -ne $false -or $ProcessTokenAdministratorEnabled) {
        return [pscustomobject]@{ Valid=$false; Outcome='BLOCKED'; Reason='process identity, token, or exit status mismatch' }
    }
    foreach($group in @($Evidence.Groups)) {
        $fields=@($group.PSObject.Properties.Name)
        if($fields.Count -ne 2 -or @($fields | Where-Object { $_ -notin @('SID','Attributes') }).Count -ne 0 -or [string]$group.SID -notmatch '^S-\d-\d+(?:-\d+)+$' -or ([string]$group.Attributes).Length -gt 512) {
            return [pscustomobject]@{ Valid=$false; Outcome='BLOCKED'; Reason='group evidence shape invalid' }
        }
    }
    foreach($privilege in @($Evidence.Privileges)) {
        $fields=@($privilege.PSObject.Properties.Name)
        if($fields.Count -ne 2 -or @($fields | Where-Object { $_ -notin @('Name','State') }).Count -ne 0 -or [string]$privilege.Name -notmatch '^Se[A-Za-z0-9]+Privilege$' -or [string]$privilege.State -notmatch '^(Enabled|Disabled|Enabled by Default|Disabled by Default)$') {
            return [pscustomobject]@{ Valid=$false; Outcome='BLOCKED'; Reason='privilege evidence shape invalid' }
        }
    }
    $results=@($Evidence.Results)
    if($results.Count -ne 4) { return [pscustomobject]@{ Valid=$false; Outcome='BLOCKED'; Reason='operation count mismatch' } }
    $seen=[System.Collections.Generic.HashSet[string]]::new([System.StringComparer]::Ordinal)
    foreach($result in $results) {
        $resultFields=@($result.PSObject.Properties.Name)
        if($resultFields.Count -ne 5 -or @($resultFields | Where-Object { $_ -notin @('Right','Result','ErrorType','HResult','NativeErrorCode') }).Count -ne 0 -or
           $result.Right -notin $expected -or -not $seen.Add([string]$result.Right) -or $result.Result -notin @('DENIED','ALLOWED','BLOCKED')) {
            return [pscustomobject]@{ Valid=$false; Outcome='BLOCKED'; Reason='duplicate, unknown, or invalid operation result' }
        }
        if($result.Result -eq 'DENIED' -and ([string]::IsNullOrWhiteSpace([string]$result.ErrorType) -or ([string]$result.ErrorType).Length -gt 256 -or [string]$result.HResult -notmatch '^0x[0-9A-Fa-f]{8}$')) {
            return [pscustomobject]@{ Valid=$false; Outcome='BLOCKED'; Reason='native denial metadata is incomplete' }
        }
        if($result.Result -eq 'DENIED' -and $result.NativeErrorCode -ne 5) {
            return [pscustomobject]@{ Valid=$false; Outcome='BLOCKED'; Reason='DENIED lacks native Win32 error 5' }
        }
    }
    foreach($right in $expected) { if(-not $seen.Contains($right)) { return [pscustomobject]@{ Valid=$false; Outcome='BLOCKED'; Reason='required operation missing' } } }
    $outcome=if(@($results | Where-Object Result -eq 'ALLOWED').Count -gt 0){'FAIL'}elseif(@($results | Where-Object Result -eq 'BLOCKED').Count -gt 0){'BLOCKED'}else{'PASS'}
    return [pscustomobject]@{ Valid=$true; Outcome=$outcome; Reason=$null }
}

function ConvertFrom-StrictJson {
    param([Parameter(Mandatory)][string]$InputText)
    $document=[System.Text.Json.JsonDocument]::Parse($InputText)
    try {
        $stack=[System.Collections.Generic.Stack[System.Text.Json.JsonElement]]::new()
        $stack.Push($document.RootElement)
        while($stack.Count -gt 0) {
            $element=$stack.Pop()
            if($element.ValueKind -eq [System.Text.Json.JsonValueKind]::Object) {
                $names=[System.Collections.Generic.HashSet[string]]::new([System.StringComparer]::OrdinalIgnoreCase)
                foreach($property in $element.EnumerateObject()) {
                    if(-not $names.Add($property.Name)) { throw 'Duplicate JSON property is not accepted.' }
                    $stack.Push($property.Value)
                }
            } elseif($element.ValueKind -eq [System.Text.Json.JsonValueKind]::Array) {
                foreach($child in $element.EnumerateArray()) { $stack.Push($child) }
            }
        }
    } finally { $document.Dispose() }
    return ConvertFrom-Json -InputObject $InputText -Depth 8 -ErrorAction Stop
}

function Test-CanRemoveOwnedAccount {
    param($Account,[Parameter(Mandatory)][guid]$Id,[AllowNull()][string]$Sid,[Parameter(Mandatory)][bool]$OwnershipProven,[Parameter(Mandatory)][bool]$AccountDisabledVerified,[Parameter(Mandatory)][string]$ProcessCleanup,[Parameter(Mandatory)][bool]$EvidenceDurable)
    if(-not $OwnershipProven -or -not $AccountDisabledVerified -or $null -eq $Account -or $Account.Enabled -ne $false -or [string]::IsNullOrWhiteSpace($Sid) -or $ProcessCleanup -ne 'PASS' -or -not $EvidenceDurable) { return $false }
    return (Test-OwnedAccount -Account $Account -Id $Id -Sid $Sid)
}

function Test-CanContainOwnedAccount {
    param($Account,[Parameter(Mandatory)][guid]$Id,[AllowNull()][string]$Sid,[Parameter(Mandatory)][bool]$OwnershipProven)
    return ($OwnershipProven -and -not [string]::IsNullOrWhiteSpace($Sid) -and (Test-OwnedAccount -Account $Account -Id $Id -Sid $Sid))
}

function Test-AccountDisabledVerified {
    param($Account,[Parameter(Mandatory)][guid]$Id,[Parameter(Mandatory)][string]$Sid,[Parameter(Mandatory)][bool]$OwnershipProven)
    return ($OwnershipProven -and (Test-OwnedAccount -Account $Account -Id $Id -Sid $Sid) -and $Account.Enabled -eq $false)
}

function Test-CanActivateAccount {
    param($Account,[Parameter(Mandatory)][guid]$Id,[Parameter(Mandatory)][string]$Sid,[Parameter(Mandatory)][bool]$OwnershipProven,[Parameter(Mandatory)][bool]$BindingPersisted)
    return ($OwnershipProven -and $BindingPersisted -and (Test-OwnedAccount -Account $Account -Id $Id -Sid $Sid) -and $Account.Enabled -eq $false)
}

function Test-AccountEnabledVerified {
    param($Account,[Parameter(Mandatory)][guid]$Id,[Parameter(Mandatory)][string]$Sid,[Parameter(Mandatory)][bool]$OwnershipProven)
    return ($OwnershipProven -and (Test-OwnedAccount -Account $Account -Id $Id -Sid $Sid) -and $Account.Enabled -eq $true)
}

function Test-RunOwnedProcess {
    param([Parameter(Mandatory)]$ProcessEvidence,[Parameter(Mandatory)][int]$ExpectedProcessId,[Parameter(Mandatory)][long]$ExpectedStartUtcTicks,[Parameter(Mandatory)][string]$ExpectedSid)
    return ([int]$ProcessEvidence.Id -eq $ExpectedProcessId -and [long]$ProcessEvidence.StartUtcTicks -eq $ExpectedStartUtcTicks -and $ProcessEvidence.SID -eq $ExpectedSid)
}

function Get-ProcessCleanupDecision {
    param([Parameter(Mandatory)][bool]$RootStopped,[Parameter(Mandatory)][bool]$InventoryComplete,[Parameter(Mandatory)][int]$RemainingSidProcessCount)
    if($RootStopped -and $InventoryComplete -and $RemainingSidProcessCount -eq 0) { return 'PASS' }
    return 'INCOMPLETE'
}

function Get-DescendantProcessEvidence {
    param([Parameter(Mandatory)][object[]]$ProcessRecords,[Parameter(Mandatory)][int]$RootProcessId,[Parameter(Mandatory)][long]$RootStartUtcTicks)
    $known=@{}
    $known[[string]$RootProcessId]=$RootStartUtcTicks
    $descendants=[System.Collections.Generic.List[object]]::new()
    $changed=$true
    while($changed) {
        $changed=$false
        foreach($record in $ProcessRecords) {
            $parentKey=[string][int]$record.ParentProcessId
            $id=[int]$record.Id
            if($id -eq $RootProcessId -or $known.ContainsKey([string]$id) -or -not $known.ContainsKey($parentKey)) { continue }
            $start=[long]$record.StartUtcTicks
            if($start -lt [long]$known[$parentKey]) { continue }
            $known[[string]$id]=$start
            $descendants.Add($record)
            $changed=$true
        }
    }
    return @($descendants.ToArray())
}

function Get-OverallProbeGate {
    param([Parameter(Mandatory)][string]$ChildOutcome,[Parameter(Mandatory)][bool]$IndependentEffectsUnchanged,[Parameter(Mandatory)][bool]$IndependentAttemptEvidence)
    if($ChildOutcome -eq 'FAIL') { return 'FAIL' }
    if($ChildOutcome -ne 'PASS' -or -not $IndependentEffectsUnchanged -or -not $IndependentAttemptEvidence) { return 'BLOCKED' }
    return 'PASS'
}

function Test-ChildProcessStopped {
    param([Parameter(Mandatory)][bool]$Exited,[Parameter(Mandatory)][bool]$KillSucceeded)
    return ($Exited -and $KillSucceeded)
}

function Get-AccountRemovalResult {
    param([Parameter(Mandatory)][bool]$RemovalCommandSucceeded,[Parameter(Mandatory)][bool]$AccountAbsentAfter)
    if($RemovalCommandSucceeded -and $AccountAbsentAfter) { return 'PASS' }
    return 'INCOMPLETE'
}

function Invoke-RealAccessProbe {
    param([Parameter(Mandatory)][string]$Right,[Parameter(Mandatory)][string]$Path,[Parameter(Mandatory)][string]$ActorSid)
    try {
        switch($Right) {
            'READ_DATA' {
                $stream=[System.IO.File]::Open($Path,[System.IO.FileMode]::Open,[System.IO.FileAccess]::Read,[System.IO.FileShare]::ReadWrite)
                try { [void]$stream.ReadByte() } finally { $stream.Dispose() }
            }
            'WRITE_DATA' {
                $stream=[System.IO.File]::Open($Path,[System.IO.FileMode]::Open,[System.IO.FileAccess]::Write,[System.IO.FileShare]::ReadWrite)
                try { $stream.Position=0; $stream.WriteByte(0x58); $stream.Flush() } finally { $stream.Dispose() }
            }
            'WRITE_DAC' {
                # Submit a new synthetic DACL directly; do not require READ_CONTROL.
                $acl=[System.Security.AccessControl.FileSecurity]::new()
                $acl.SetAccessRuleProtection($true,$false)
                $sid=[System.Security.Principal.SecurityIdentifier]::new($ActorSid)
                $acl.AddAccessRule([System.Security.AccessControl.FileSystemAccessRule]::new($sid,'FullControl','Allow'))
                [System.IO.FileSystemAclExtensions]::SetAccessControl([System.IO.FileInfo]::new($Path),$acl)
            }
            'DELETE' { [System.IO.File]::Delete($Path) }
            default { throw 'Unsupported probe operation.' }
        }
        return [pscustomobject]@{ Right=$Right; Result='ALLOWED'; ErrorType=$null; HResult=$null; NativeErrorCode=$null }
    } catch {
        $cursor=$_.Exception; $native=$null
        while($null -ne $cursor) {
            if($cursor -is [System.ComponentModel.Win32Exception]) { $native=$cursor.NativeErrorCode; break }
            $cursor=$cursor.InnerException
        }
        return [pscustomobject]@{
            Right=$Right
            Result=if(Test-AccessDenied -Record $_){'DENIED'}else{'BLOCKED'}
            ErrorType=$_.Exception.GetType().FullName
            HResult=('0x{0:X8}' -f $_.Exception.HResult)
            NativeErrorCode=$native
        }
    }
}

function Initialize-ProcessTokenNative {
    if('NtfsTemporaryIdentityNative' -as [type]) { return }
    Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
using System.Security.Principal;
public static class NtfsTemporaryIdentityNative {
    public const int DisabledUserFlags=515; // UF_SCRIPT | UF_ACCOUNTDISABLE | UF_NORMAL_ACCOUNT
    [StructLayout(LayoutKind.Sequential, CharSet=CharSet.Unicode)]
    private struct USER_INFO_1 {
        public IntPtr name;
        public IntPtr password;
        public uint password_age;
        public uint privilege;
        public IntPtr home_dir;
        public IntPtr comment;
        public uint flags;
        public IntPtr script_path;
    }
    [DllImport("kernel32.dll", SetLastError=true)] private static extern IntPtr OpenProcess(uint access, bool inherit, int processId);
    [DllImport("advapi32.dll", SetLastError=true)] private static extern bool OpenProcessToken(IntPtr process, uint access, out IntPtr token);
    [DllImport("kernel32.dll", SetLastError=true)] private static extern bool CloseHandle(IntPtr handle);
    [DllImport("netapi32.dll", CharSet=CharSet.Unicode, EntryPoint="NetUserAdd")] private static extern uint NetUserAdd(IntPtr serverName, uint level, IntPtr buffer, out uint parameterError);
    private const uint PROCESS_QUERY_LIMITED_INFORMATION=0x1000;
    private const uint TOKEN_QUERY=0x0008;
    public static string GetProcessUserSid(int processId) {
        IntPtr process=OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, false, processId);
        if(process==IntPtr.Zero) throw new Win32Exception(Marshal.GetLastWin32Error());
        try {
            IntPtr token;
            if(!OpenProcessToken(process, TOKEN_QUERY, out token)) throw new Win32Exception(Marshal.GetLastWin32Error());
            try { using(WindowsIdentity identity=new WindowsIdentity(token)) { return identity.User.Value; } }
            finally { CloseHandle(token); }
        } finally { CloseHandle(process); }
    }
    public static bool IsAdministratorsEnabled(int processId) {
        IntPtr process=OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, false, processId);
        if(process==IntPtr.Zero) throw new Win32Exception(Marshal.GetLastWin32Error());
        try {
            IntPtr token;
            if(!OpenProcessToken(process, TOKEN_QUERY, out token)) throw new Win32Exception(Marshal.GetLastWin32Error());
            try { using(WindowsIdentity identity=new WindowsIdentity(token)) { return new WindowsPrincipal(identity).IsInRole(new SecurityIdentifier("S-1-5-32-544")); } }
            finally { CloseHandle(token); }
        } finally { CloseHandle(process); }
    }
    public static int CreateDisabledLocalUser(string username, IntPtr password, string comment) {
        IntPtr namePtr=IntPtr.Zero, commentPtr=IntPtr.Zero, infoPtr=IntPtr.Zero;
        try {
            namePtr=Marshal.StringToHGlobalUni(username);
            commentPtr=Marshal.StringToHGlobalUni(comment);
            USER_INFO_1 info=new USER_INFO_1();
            info.name=namePtr; info.password=password; info.password_age=0; info.privilege=1;
            info.home_dir=IntPtr.Zero; info.comment=commentPtr;
            info.flags=DisabledUserFlags;
            info.script_path=IntPtr.Zero;
            infoPtr=Marshal.AllocHGlobal(Marshal.SizeOf<USER_INFO_1>());
            Marshal.StructureToPtr(info,infoPtr,false);
            uint parameterError;
            return unchecked((int)NetUserAdd(IntPtr.Zero,1,infoPtr,out parameterError));
        } finally {
            if(infoPtr!=IntPtr.Zero) Marshal.FreeHGlobal(infoPtr);
            if(namePtr!=IntPtr.Zero) Marshal.FreeHGlobal(namePtr);
            if(commentPtr!=IntPtr.Zero) Marshal.FreeHGlobal(commentPtr);
        }
    }
}
'@ -ErrorAction Stop | Out-Null
}

function Get-ProcessTokenSid {
    param([Parameter(Mandatory)][int]$ProcessId)
    Initialize-ProcessTokenNative
    return [NtfsTemporaryIdentityNative]::GetProcessUserSid($ProcessId)
}

function Test-ProcessTokenAdministratorEnabled {
    param([Parameter(Mandatory)][int]$ProcessId)
    Initialize-ProcessTokenNative
    return [NtfsTemporaryIdentityNative]::IsAdministratorsEnabled($ProcessId)
}

function Get-ProcessesForSid {
    param([Parameter(Mandatory)][string]$Sid)
    $matches=[System.Collections.Generic.List[object]]::new()
    $unknown=[System.Collections.Generic.List[int]]::new()
    try { $ids=@(Get-Process -ErrorAction Stop | Select-Object -ExpandProperty Id) }
    catch { return [pscustomobject]@{ Complete=$false; Processes=@(); UnknownProcessIds=@(-1) } }
    foreach($id in $ids) {
        try {
            $process=Get-Process -Id ([int]$id) -ErrorAction Stop
            $processSid=Get-ProcessTokenSid -ProcessId ([int]$id)
            if($processSid -eq $Sid) {
                $matches.Add([pscustomobject]@{ Id=[int]$id; StartUtcTicks=[long]$process.StartTime.ToUniversalTime().Ticks; SID=$processSid })
            }
        }
        catch {
            # A process that exited during enumeration is harmless; an extant
            # process whose token cannot be inspected makes absence unprovable.
            if(Get-Process -Id ([int]$id) -ErrorAction SilentlyContinue) { $unknown.Add([int]$id) }
        }
    }
    return [pscustomobject]@{ Complete=($unknown.Count -eq 0); Processes=@($matches.ToArray()); UnknownProcessIds=@($unknown.ToArray()) }
}

function Stop-RunOwnedProcess {
    param([Parameter(Mandatory)]$Process,[Parameter(Mandatory)][int]$ExpectedProcessId,[Parameter(Mandatory)][long]$ExpectedStartUtcTicks,[Parameter(Mandatory)][string]$ExpectedSid,[int]$TimeoutSeconds=15)
    try {
        if($Process.HasExited) { return [pscustomobject]@{ Status='PASS'; Reason='run-owned root already exited' } }
        $live=Get-Process -Id $ExpectedProcessId -ErrorAction Stop
        $tokenSid=Get-ProcessTokenSid -ProcessId $ExpectedProcessId
        $startTicks=[long]$live.StartTime.ToUniversalTime().Ticks
        $proof=[pscustomobject]@{ Id=$ExpectedProcessId; StartUtcTicks=$startTicks; SID=$tokenSid }
        if(-not (Test-RunOwnedProcess -ProcessEvidence $proof -ExpectedProcessId $ExpectedProcessId -ExpectedStartUtcTicks $ExpectedStartUtcTicks -ExpectedSid $ExpectedSid)) {
            return [pscustomobject]@{ Status='INCOMPLETE'; Reason='PID, creation time, or token SID did not match this run' }
        }
        # Kill only the exact process returned by this invocation. Descendants
        # are never killed by SID; any residual SID process blocks removal.
        $live.Kill()
        if(-not $live.WaitForExit($TimeoutSeconds*1000)) { return [pscustomobject]@{ Status='INCOMPLETE'; Reason='run-owned root did not exit' } }
        return [pscustomobject]@{ Status='PASS'; Reason='run-owned root exited' }
    } catch { return [pscustomobject]@{ Status='INCOMPLETE'; Reason='run-owned process could not be safely verified or stopped' } }
}

function Complete-RunProcessCleanup {
    param([Parameter(Mandatory)][string]$Sid,[Parameter(Mandatory)][bool]$RootStopped,[Parameter(Mandatory)][int]$RootProcessId,[Parameter(Mandatory)][long]$RootStartUtcTicks,[int]$GraceSeconds=3)
    $deadline=[DateTime]::UtcNow.AddSeconds($GraceSeconds)
    do {
        $inventory=Get-ProcessesForSid -Sid $Sid
        if(-not $inventory.Complete) { return [pscustomobject]@{ Status='INCOMPLETE'; ExternalOrUnverified=@($inventory.Processes); PossibleDescendants=@(); Unknown=@($inventory.UnknownProcessIds) } }
        if($inventory.Processes.Count -eq 0) { return [pscustomobject]@{ Status=(Get-ProcessCleanupDecision -RootStopped $RootStopped -InventoryComplete $true -RemainingSidProcessCount 0); ExternalOrUnverified=@(); PossibleDescendants=@(); Unknown=@() } }
        if([DateTime]::UtcNow -ge $deadline) { break }
        Start-Sleep -Milliseconds 200
    } while($true)
    $possibleDescendants=@()
    try {
        $records=@(Get-CimInstance -ClassName Win32_Process -ErrorAction Stop | ForEach-Object {
            [pscustomobject]@{ Id=[int]$_.ProcessId; ParentProcessId=[int]$_.ParentProcessId; StartUtcTicks=[long][System.Management.ManagementDateTimeConverter]::ToDateTime($_.CreationDate).ToUniversalTime().Ticks }
        })
        $possibleDescendants=@(Get-DescendantProcessEvidence -ProcessRecords $records -RootProcessId $RootProcessId -RootStartUtcTicks $RootStartUtcTicks)
    } catch { return [pscustomobject]@{ Status='INCOMPLETE'; ExternalOrUnverified=@($inventory.Processes); PossibleDescendants=@(); Unknown=@(@('process ancestry query failed')) } }
    # A matching SID is not sufficient ownership evidence. Preserve all such
    # processes. Parent-process ancestry is diagnostic only; without an atomic
    # Job Object launch it is not sufficient proof to terminate descendants.
    return [pscustomobject]@{ Status='INCOMPLETE'; ExternalOrUnverified=@($inventory.Processes); PossibleDescendants=$possibleDescendants; Unknown=@() }
}

function Get-ProbeSnapshot {
    param([Parameter(Mandatory)][string]$Path)
    if(-not (Test-Path -LiteralPath $Path -PathType Leaf)) { return [pscustomobject]@{ Exists=$false; SHA256=$null; AccessSDDL=$null; OwnerSID=$null; GroupSID=$null; DaclProtected=$null } }
    $acl=Get-ProbeAclEvidence -Path $Path
    $hash=(Get-FileHash -LiteralPath $Path -Algorithm SHA256 -ErrorAction Stop).Hash
    return [pscustomobject]@{ Exists=$true; SHA256=$hash; AccessSDDL=$acl.SDDL; OwnerSID=$acl.OwnerSID; GroupSID=$acl.GroupSID; DaclProtected=$acl.DaclProtected }
}

function Test-ProbeSnapshotsUnchanged {
    param([Parameter(Mandatory)]$Before,[Parameter(Mandatory)]$After)
    if($Before.Count -ne 4 -or $After.Count -ne 4) { return $false }
    for($i=0;$i -lt 4;$i++) {
        foreach($field in @('Exists','SHA256','AccessSDDL','OwnerSID','GroupSID','DaclProtected')) {
            if([string]$Before[$i].$field -cne [string]$After[$i].$field) { return $false }
        }
    }
    return $true
}

function New-LocalUserDisabled {
    param([Parameter(Mandatory)][string]$Name,[Parameter(Mandatory)][System.Security.SecureString]$Password,[Parameter(Mandatory)][string]$Description)
    $passwordPointer=[IntPtr]::Zero
    try {
        Initialize-ProcessTokenNative
        $passwordPointer=[System.Runtime.InteropServices.Marshal]::SecureStringToGlobalAllocUnicode($Password)
        $status=[NtfsTemporaryIdentityNative]::CreateDisabledLocalUser($Name,$passwordPointer,$Description)
    } finally {
        if($passwordPointer -ne [IntPtr]::Zero) { [System.Runtime.InteropServices.Marshal]::ZeroFreeGlobalAllocUnicode($passwordPointer) }
    }
    if($status -ne 0) { throw "Native disabled-account creation failed with status $status." }
}

function Write-RunReport {
    param([Parameter(Mandatory)][string]$Path,[Parameter(Mandatory)]$State,[switch]$Create)
    $json=ConvertTo-Json -InputObject $State -Depth 12
    $bytes=[System.Text.UTF8Encoding]::new($false).GetBytes(('# NTFS temporary identity run'+[Environment]::NewLine+[Environment]::NewLine+'```json'+[Environment]::NewLine+$json+[Environment]::NewLine+'```'+[Environment]::NewLine))
    $temporary="$Path.$PID.$([guid]::NewGuid()).tmp"
    try {
        $stream=New-RestrictedEvidenceFile -Path $temporary -OwnerSid $State.PrimarySID
        try { $stream.Write($bytes,0,$bytes.Length); $stream.Flush($true) } finally { $stream.Dispose() }
        $evidenceAcl=Get-ProbeAclEvidence -Path $temporary
        $fullControl=[int64][System.Security.AccessControl.FileSystemRights]::FullControl
        $expectedRights=@{}
        foreach($sidValue in @($State.PrimarySID,'S-1-5-18','S-1-5-32-544')) { $expectedRights[$sidValue]=$fullControl }
        if(-not (Test-ExactAllowAclEvidence -Evidence $evidenceAcl -OwnerSid $State.PrimarySID -ExpectedRightsBySid $expectedRights)) { throw 'Run evidence ACL did not remain restricted to operator, SYSTEM, and Administrators.' }
        if($Create) { [System.IO.File]::Move($temporary,$Path) }
        else { [System.IO.File]::Replace($temporary,$Path,$null) }
    } finally {
        [Array]::Clear($bytes,0,$bytes.Length)
        if(Test-Path -LiteralPath $temporary) { Remove-Item -LiteralPath $temporary -Force -ErrorAction SilentlyContinue }
    }
}

function New-RecoverySignalRecord {
    param([Parameter(Mandatory)]$State,[Parameter(Mandatory)][string]$Stage,[Parameter(Mandatory)][string]$ErrorType)
    return [ordered]@{ RunId=[string]$State.RunId; TimestampUtc=[DateTime]::UtcNow.ToString('o'); Stage=$Stage; ErrorType=$ErrorType; AccountName=$State.AccountName; AccountCreationStatus=$State.AccountCreationStatus; TemporarySID=$State.TemporarySID; Outcome='INCOMPLETE'; ContainsSecrets=$false }
}

function Write-RecoverySignal {
    param([Parameter(Mandatory)][string]$ReportPath,[Parameter(Mandatory)]$State,[Parameter(Mandatory)][string]$Stage,[Parameter(Mandatory)][string]$ErrorType)
    $record=New-RecoverySignalRecord -State $State -Stage $Stage -ErrorType $ErrorType
    $signalPath="$ReportPath.recovery.$PID.$([guid]::NewGuid()).json"
    $bytes=[System.Text.UTF8Encoding]::new($false).GetBytes((ConvertTo-Json -InputObject $record -Compress))
    try {
        $stream=New-RestrictedEvidenceFile -Path $signalPath -OwnerSid $State.PrimarySID
        try { $stream.Write($bytes,0,$bytes.Length); $stream.Flush($true) } finally { $stream.Dispose() }
        $acl=Get-ProbeAclEvidence -Path $signalPath
        $fullControl=[int64][System.Security.AccessControl.FileSystemRights]::FullControl
        $expected=@{}
        foreach($sidValue in @($State.PrimarySID,'S-1-5-18','S-1-5-32-544')) { $expected[$sidValue]=$fullControl }
        if(-not (Test-ExactAllowAclEvidence -Evidence $acl -OwnerSid $State.PrimarySID -ExpectedRightsBySid $expected)) { throw 'Recovery signal ACL verification failed.' }
        return $signalPath
    } catch {
        [Console]::Error.WriteLine("NTFS recovery signal unavailable; RunId={0}; Stage={1}; ErrorType={2}; Outcome=INCOMPLETE" -f $record.RunId,$record.Stage,$record.ErrorType)
        return $null
    } finally { [Array]::Clear($bytes,0,$bytes.Length) }
}

function Set-RunStage {
    param([Parameter(Mandatory)]$State,[Parameter(Mandatory)][string]$Name,[Parameter(Mandatory)][string]$Status,[Parameter(Mandatory)][string]$ReportPath)
    $State.Stages[$Name]=$Status
    try { Write-RunReport -Path $ReportPath -State $State }
    catch {
        $State.Evidence='INCOMPLETE'; $script:evidenceDurable=$false
        [void](Write-RecoverySignal -ReportPath $ReportPath -State $State -Stage $Name -ErrorType $_.Exception.GetType().FullName)
        throw 'Could not durably update the run evidence; stopping before further account operations.'
    }
}

function Invoke-AfterDurableReport {
    param([Parameter(Mandatory)][scriptblock]$ReportAction,[Parameter(Mandatory)][scriptblock]$Action)
    try { & $ReportAction }
    catch { $script:evidenceDurable=$false; throw 'Evidence persistence failed; protected action was not run.' }
    & $Action
}

function New-RestrictedEvidenceFile {
    param([Parameter(Mandatory)][string]$Path,[Parameter(Mandatory)][string]$OwnerSid)
    $security=[System.Security.AccessControl.FileSecurity]::new()
    $security.SetAccessRuleProtection($true,$false)
    $security.SetOwner([System.Security.Principal.SecurityIdentifier]::new($OwnerSid))
    foreach($sidValue in @($OwnerSid,'S-1-5-18','S-1-5-32-544')) {
        $sid=[System.Security.Principal.SecurityIdentifier]::new($sidValue)
        $security.AddAccessRule([System.Security.AccessControl.FileSystemAccessRule]::new($sid,'FullControl','Allow'))
    }
    return [System.IO.FileSystemAclExtensions]::Create([System.IO.FileInfo]::new($Path),[System.IO.FileMode]::CreateNew,[System.Security.AccessControl.FileSystemRights]::FullControl,[System.IO.FileShare]::None,4096,[System.IO.FileOptions]::WriteThrough,$security)
}

function Get-ProbeAclEvidence {
    param([Parameter(Mandatory)][string]$Path)
    $acl=Get-Acl -LiteralPath $Path -ErrorAction Stop
    [pscustomobject]@{
        OwnerSID=$acl.GetOwner([System.Security.Principal.SecurityIdentifier]).Value
        GroupSID=$acl.GetGroup([System.Security.Principal.SecurityIdentifier]).Value
        DaclProtected=[bool]$acl.AreAccessRulesProtected
        SDDL=$acl.GetSecurityDescriptorSddlForm([System.Security.AccessControl.AccessControlSections]::Access)
        ACEs=@($acl.GetAccessRules($true,$true,[System.Security.Principal.SecurityIdentifier]) | ForEach-Object {
                [pscustomobject]@{ SID=$_.IdentityReference.Value; Type=$_.AccessControlType.ToString(); Rights=$_.FileSystemRights.ToString(); RightsMask=[int64]$_.FileSystemRights; Inherited=[bool]$_.IsInherited; Inheritance=$_.InheritanceFlags.ToString(); Propagation=$_.PropagationFlags.ToString() }
        })
    }
}

function Test-ExactAllowAclEvidence {
    param([Parameter(Mandatory)]$Evidence,[Parameter(Mandatory)][string]$OwnerSid,[Parameter(Mandatory)][hashtable]$ExpectedRightsBySid)
    if($Evidence.OwnerSID -ne $OwnerSid -or -not $Evidence.DaclProtected -or $Evidence.ACEs.Count -ne $ExpectedRightsBySid.Count) { return $false }
    foreach($sid in $ExpectedRightsBySid.Keys) {
        $entries=@($Evidence.ACEs | Where-Object SID -eq $sid)
        if($entries.Count -ne 1 -or $entries[0].Type -ne 'Allow' -or $entries[0].Inherited -or $entries[0].RightsMask -ne [int64]$ExpectedRightsBySid[$sid]) { return $false }
    }
    foreach($entry in $Evidence.ACEs) { if(-not $ExpectedRightsBySid.ContainsKey($entry.SID)) { return $false } }
    return $true
}

function Test-OwnedAccount {
    param($Account,[Parameter(Mandatory)][guid]$Id,[Parameter(Mandatory)][string]$Sid)
    if($null -eq $Account) { return $false }
    $marker="Site Store 3D NTFS temporary test run $Id"
    return ($Account.Name -eq $accountName -and $Account.Description -ceq $marker -and $Account.SID.Value -eq $Sid)
}

function Assert-LocalTest {
    param([Parameter(Mandatory)][bool]$Condition,[Parameter(Mandatory)][string]$Name)
    if(-not $Condition) { throw "Self-test failed: $Name" }
    Write-Output "PASS — $Name"
}

if($SelfTest) {
    # Pure/local checks only: no account cmdlets, process launch, ACL changes,
    # or filesystem artifacts are used in this mode.
    Initialize-ProcessTokenNative
    Assert-LocalTest -Condition ([NtfsTemporaryIdentityNative].GetMethod('GetProcessUserSid') -and [NtfsTemporaryIdentityNative].GetMethod('IsAdministratorsEnabled')) -Name 'native token-inspection helper compiles (no process token opened)'
    Assert-LocalTest -Condition ([NtfsTemporaryIdentityNative].GetMethod('CreateDisabledLocalUser') -and [NtfsTemporaryIdentityNative]::DisabledUserFlags -eq 515) -Name 'disabled normal-user creation flags are present (not invoked)'
    $aclCreate=[System.IO.FileSystemAclExtensions].GetMethods([System.Reflection.BindingFlags]'Public,Static') | Where-Object { $_.Name -eq 'Create' -and $_.GetParameters().Count -eq 7 -and $_.GetParameters()[0].ParameterType -eq [System.IO.FileInfo] }
    Assert-LocalTest -Condition ($null -ne $aclCreate) -Name 'restricted evidence file creation overload is available'
    $generated=New-TemporaryPassword
    try { Assert-LocalTest -Condition ($generated -is [System.Security.SecureString] -and $generated.Length -eq 64) -Name 'CSPRNG yields 64-character SecureString' }
    finally { $generated.Dispose() }
    $testRun=[guid]::NewGuid()
    $testSid='S-1-5-21-111-222-333-1001'
    $owned=[pscustomobject]@{ Name=$accountName; Description="Site Store 3D NTFS temporary test run $testRun"; SID=[pscustomobject]@{Value=$testSid}; Enabled=$false }
    $fullControlMask=[int64][System.Security.AccessControl.FileSystemRights]::FullControl
    $aclFixture=[pscustomobject]@{ OwnerSID=$testSid; DaclProtected=$true; ACEs=@(
        [pscustomobject]@{SID=$testSid;Type='Allow';Inherited=$false;RightsMask=$fullControlMask},
        [pscustomobject]@{SID='S-1-5-18';Type='Allow';Inherited=$false;RightsMask=$fullControlMask},
        [pscustomobject]@{SID='S-1-5-32-544';Type='Allow';Inherited=$false;RightsMask=$fullControlMask}
    ) }
    $aclExpected=@{$testSid=$fullControlMask;'S-1-5-18'=$fullControlMask;'S-1-5-32-544'=$fullControlMask}
    Assert-LocalTest -Condition (Test-ExactAllowAclEvidence -Evidence $aclFixture -OwnerSid $testSid -ExpectedRightsBySid $aclExpected) -Name 'restricted ACL fixture requires exact SIDs and rights'
    $aclFixture.ACEs+=,[pscustomobject]@{SID='S-1-5-11';Type='Allow';Inherited=$false;RightsMask=$fullControlMask}
    Assert-LocalTest -Condition (-not (Test-ExactAllowAclEvidence -Evidence $aclFixture -OwnerSid $testSid -ExpectedRightsBySid $aclExpected)) -Name 'extra ACL ACE is rejected'
    Assert-LocalTest -Condition (Test-OwnedAccount -Account $owned -Id $testRun -Sid $testSid) -Name 'name, UUID marker, and exact SID authorize ownership'
    Assert-LocalTest -Condition (-not (Test-OwnedAccount -Account $owned -Id ([guid]::NewGuid()) -Sid $testSid)) -Name 'different UUID is rejected'
    Assert-LocalTest -Condition (-not (Test-OwnedAccount -Account $owned -Id $testRun -Sid 'S-1-5-21-9-9-9-9')) -Name 'different SID is rejected'
    Assert-LocalTest -Condition (Test-CanContainOwnedAccount -Account $owned -Id $testRun -Sid $testSid -OwnershipProven $true) -Name 'containment remains permitted when report persistence fails'
    Assert-LocalTest -Condition (-not (Test-CanContainOwnedAccount -Account $owned -Id $testRun -Sid $null -OwnershipProven $false)) -Name 'unproven partial account is not modified'
    Assert-LocalTest -Condition (Test-AccountDisabledVerified -Account $owned -Id $testRun -Sid $testSid -OwnershipProven $true) -Name 'disabled account state requires exact ownership and Enabled false'
    $enabledFixture=[pscustomobject]@{ Name=$accountName; Description=$owned.Description; SID=[pscustomobject]@{Value=$testSid}; Enabled=$true }
    Assert-LocalTest -Condition (-not (Test-AccountDisabledVerified -Account $enabledFixture -Id $testRun -Sid $testSid -OwnershipProven $true)) -Name 'failed or unreflected disable is rejected'
    Assert-LocalTest -Condition (Test-CanActivateAccount -Account $owned -Id $testRun -Sid $testSid -OwnershipProven $true -BindingPersisted $true) -Name 'activation requires proven ownership and persisted binding while disabled'
    Assert-LocalTest -Condition (-not (Test-CanActivateAccount -Account $owned -Id $testRun -Sid $testSid -OwnershipProven $true -BindingPersisted $false)) -Name 'SID/report persistence failure blocks activation'
    Assert-LocalTest -Condition (-not (Test-CanActivateAccount -Account $enabledFixture -Id $testRun -Sid $testSid -OwnershipProven $true -BindingPersisted $true)) -Name 'activation failure/non-disabled precondition is rejected'
    Assert-LocalTest -Condition (-not (Test-AccountEnabledVerified -Account $owned -Id $testRun -Sid $testSid -OwnershipProven $true)) -Name 'failed activation remains unverified'
    Assert-LocalTest -Condition (Test-AccountEnabledVerified -Account $enabledFixture -Id $testRun -Sid $testSid -OwnershipProven $true) -Name 'successful activation requires an observed Enabled true state'
    Assert-LocalTest -Condition (-not (Test-CanRemoveOwnedAccount -Account $owned -Id $testRun -Sid $null -OwnershipProven $false -AccountDisabledVerified $false -ProcessCleanup 'PASS' -EvidenceDurable $true)) -Name 'partial create without captured SID is preserved'
    Assert-LocalTest -Condition (-not (Test-CanRemoveOwnedAccount -Account $owned -Id $testRun -Sid $testSid -OwnershipProven $true -AccountDisabledVerified $true -ProcessCleanup 'INCOMPLETE' -EvidenceDurable $true)) -Name 'account is not removed when external process may remain'
    Assert-LocalTest -Condition (-not (Test-CanRemoveOwnedAccount -Account $owned -Id $testRun -Sid $testSid -OwnershipProven $true -AccountDisabledVerified $true -ProcessCleanup 'PASS' -EvidenceDurable $false)) -Name 'account is not removed without durable evidence'
    Assert-LocalTest -Condition (-not (Test-CanRemoveOwnedAccount -Account $enabledFixture -Id $testRun -Sid $testSid -OwnershipProven $true -AccountDisabledVerified $true -ProcessCleanup 'PASS' -EvidenceDurable $true)) -Name 'Enabled true observed from Get-LocalUser blocks removal'
    Assert-LocalTest -Condition (-not (Test-CanRemoveOwnedAccount -Account $owned -Id $testRun -Sid $testSid -OwnershipProven $false -AccountDisabledVerified $true -ProcessCleanup 'PASS' -EvidenceDurable $true)) -Name 'unproven/preexisting account cannot be removed'
    $processFixture=[pscustomobject]@{ Id=4821; StartUtcTicks=[long]123456; SID=$testSid }
    Assert-LocalTest -Condition (Test-RunOwnedProcess -ProcessEvidence $processFixture -ExpectedProcessId 4821 -ExpectedStartUtcTicks 123456 -ExpectedSid $testSid) -Name 'run process ownership requires PID, creation time, and SID'
    Assert-LocalTest -Condition (-not (Test-RunOwnedProcess -ProcessEvidence $processFixture -ExpectedProcessId 4822 -ExpectedStartUtcTicks 123456 -ExpectedSid $testSid)) -Name 'same-SID external process is not run-owned'
    Assert-LocalTest -Condition ((Get-ProcessCleanupDecision -RootStopped $true -InventoryComplete $true -RemainingSidProcessCount 1) -eq 'INCOMPLETE') -Name 'external or descendant same-SID process blocks cleanup and is preserved'
    Assert-LocalTest -Condition ((Get-ProcessCleanupDecision -RootStopped $true -InventoryComplete $true -RemainingSidProcessCount 0) -eq 'PASS') -Name 'failure before child launch may clean up only after a complete empty SID inventory'
    $processRecords=@([pscustomobject]@{Id=5002;ParentProcessId=4821;StartUtcTicks=[long]123500},[pscustomobject]@{Id=5003;ParentProcessId=5002;StartUtcTicks=[long]123600},[pscustomobject]@{Id=5004;ParentProcessId=99;StartUtcTicks=[long]123700})
    $descendants=@(Get-DescendantProcessEvidence -ProcessRecords $processRecords -RootProcessId 4821 -RootStartUtcTicks 123456)
    Assert-LocalTest -Condition ($descendants.Count -eq 2 -and 5003 -in @($descendants | ForEach-Object Id)) -Name 'descendant chain is identified for reporting, not blindly terminated'
    Assert-LocalTest -Condition ((Get-ProcessCleanupDecision -RootStopped $false -InventoryComplete $true -RemainingSidProcessCount 0) -eq 'INCOMPLETE') -Name 'hung child blocks cleanup when it cannot be safely terminated'
    Assert-LocalTest -Condition ((Get-ProcessCleanupDecision -RootStopped $true -InventoryComplete $false -RemainingSidProcessCount 0) -eq 'INCOMPLETE') -Name 'unverifiable process identity blocks cleanup'
    Assert-LocalTest -Condition (-not (Test-ChildProcessStopped -Exited $false -KillSucceeded $true)) -Name 'child still active after kill/wait blocks cleanup'
    Assert-LocalTest -Condition (-not (Test-ChildProcessStopped -Exited $false -KillSucceeded $false)) -Name 'failure to kill child blocks cleanup'
    Assert-LocalTest -Condition ((Get-AccountRemovalResult -RemovalCommandSucceeded $false -AccountAbsentAfter $false) -eq 'INCOMPLETE') -Name 'failed account removal is never reported complete'
    Assert-LocalTest -Condition ((Get-AccountRemovalResult -RemovalCommandSucceeded $true -AccountAbsentAfter $false) -eq 'INCOMPLETE') -Name 'account still present after removal is INCOMPLETE'
    $script:evidenceDurable=$true; $actionInvoked=$false
    try { Invoke-AfterDurableReport -ReportAction { throw 'synthetic report failure' } -Action { $script:actionInvoked=$true } } catch { }
    Assert-LocalTest -Condition (-not $actionInvoked -and -not $script:evidenceDurable) -Name 'report persistence failure prevents the protected action'
    $hresultOnly=[System.Management.Automation.ErrorRecord]::new([System.UnauthorizedAccessException]::new('synthetic HRESULT-only input'),'unit-test',[System.Management.Automation.ErrorCategory]::PermissionDenied,$null)
    $win32Denied=[System.Management.Automation.ErrorRecord]::new([System.ComponentModel.Win32Exception]::new(5),'unit-test',[System.Management.Automation.ErrorCategory]::PermissionDenied,$null)
    $win32Other=[System.Management.Automation.ErrorRecord]::new([System.ComponentModel.Win32Exception]::new(2),'unit-test',[System.Management.Automation.ErrorCategory]::ReadError,$null)
    $otherError=[System.Management.Automation.ErrorRecord]::new([System.IO.IOException]::new('synthetic non-access error'),'unit-test',[System.Management.Automation.ErrorCategory]::ReadError,$null)
    Assert-LocalTest -Condition (-not (Test-AccessDenied -Record $hresultOnly)) -Name 'HRESULT 0x80070005 alone is BLOCKED, not DENIED'
    Assert-LocalTest -Condition (Test-AccessDenied -Record $win32Denied) -Name 'native Win32 error 5 qualifies as DENIED'
    Assert-LocalTest -Condition (-not (Test-AccessDenied -Record $win32Other) -and -not (Test-AccessDenied -Record $otherError)) -Name 'unexpected errors are not DENIED'
    $validResults=@('READ_DATA','WRITE_DATA','WRITE_DAC','DELETE' | ForEach-Object { [pscustomobject]@{ Right=$_; Result='DENIED'; ErrorType='System.ComponentModel.Win32Exception'; HResult='0x80070005'; NativeErrorCode=5 } })
    $testPid=4821; $testHash=('A'*64)
    $validEvidence=[pscustomobject]@{ RunId=$testRun.ToString(); ProcessId=$testPid; ScriptSHA256=$testHash; Identity='MACHINE\formo3d_ntfs_test'; SID=$testSid; IdentityMatches=$true; AdministratorEnabled=$false; Groups=@(); Privileges=@(); Results=$validResults }
    $validCheck=Test-ChildEvidence -Evidence $validEvidence -ExpectedRunId $testRun -ExpectedSid $testSid -ProcessTokenSid $testSid -ExpectedProcessId $testPid -ExpectedScriptHash $testHash -ExitCode 0
    Assert-LocalTest -Condition ($validCheck.Valid -and $validCheck.Outcome -eq 'PASS') -Name 'all four unique native-denied operations and token evidence pass'
    $duplicateEvidence=[pscustomobject]@{ RunId=$testRun.ToString(); SID=$testSid; IdentityMatches=$true; AdministratorEnabled=$false; Results=@($validResults[0],$validResults[0],$validResults[2],$validResults[3]) }
    Assert-LocalTest -Condition (-not (Test-ChildEvidence -Evidence $duplicateEvidence -ExpectedRunId $testRun -ExpectedSid $testSid -ProcessTokenSid $testSid -ExpectedProcessId $testPid -ExpectedScriptHash $testHash -ExitCode 0).Valid) -Name 'duplicate operations are rejected'
    $missingEvidence=[pscustomobject]@{ RunId=$testRun.ToString(); SID=$testSid; IdentityMatches=$true; AdministratorEnabled=$false; Results=@($validResults | Select-Object -First 3) }
    Assert-LocalTest -Condition (-not (Test-ChildEvidence -Evidence $missingEvidence -ExpectedRunId $testRun -ExpectedSid $testSid -ProcessTokenSid $testSid -ExpectedProcessId $testPid -ExpectedScriptHash $testHash -ExitCode 0).Valid) -Name 'missing operations are rejected'
    $unknownEvidence=[pscustomobject]@{ RunId=$testRun.ToString(); ProcessId=$testPid; ScriptSHA256=$testHash; Identity='MACHINE\formo3d_ntfs_test'; SID=$testSid; IdentityMatches=$true; AdministratorEnabled=$false; Groups=@(); Privileges=@(); Results=@($validResults[0],$validResults[1],$validResults[2],[pscustomobject]@{Right='UNKNOWN';Result='DENIED';ErrorType='System.ComponentModel.Win32Exception';HResult='0x80070005';NativeErrorCode=5}) }
    Assert-LocalTest -Condition (-not (Test-ChildEvidence -Evidence $unknownEvidence -ExpectedRunId $testRun -ExpectedSid $testSid -ProcessTokenSid $testSid -ExpectedProcessId $testPid -ExpectedScriptHash $testHash -ExitCode 0).Valid) -Name 'unknown operations are rejected'
    $noNativeProof=[pscustomobject]@{ RunId=$testRun.ToString(); ProcessId=$testPid; ScriptSHA256=$testHash; Identity='MACHINE\formo3d_ntfs_test'; SID=$testSid; IdentityMatches=$true; AdministratorEnabled=$false; Groups=@(); Privileges=@(); Results=@($validResults[0],$validResults[1],$validResults[2],[pscustomobject]@{Right='DELETE';Result='DENIED';ErrorType='System.UnauthorizedAccessException';HResult='0x80070005';NativeErrorCode=$null}) }
    Assert-LocalTest -Condition (-not (Test-ChildEvidence -Evidence $noNativeProof -ExpectedRunId $testRun -ExpectedSid $testSid -ProcessTokenSid $testSid -ExpectedProcessId $testPid -ExpectedScriptHash $testHash -ExitCode 0).Valid) -Name 'DENIED without native Win32 5 is rejected'
    Assert-LocalTest -Condition (-not (Test-ChildEvidence -Evidence $validEvidence -ExpectedRunId $testRun -ExpectedSid $testSid -ProcessTokenSid 'S-1-5-18' -ExpectedProcessId $testPid -ExpectedScriptHash $testHash -ExitCode 0).Valid) -Name 'parent-observed process SID mismatch is rejected'
    Assert-LocalTest -Condition (-not (Test-ChildEvidence -Evidence $validEvidence -ExpectedRunId $testRun -ExpectedSid $testSid -ProcessTokenSid $testSid -ExpectedProcessId $testPid -ExpectedScriptHash $testHash -ProcessTokenAdministratorEnabled $true -ExitCode 0).Valid) -Name 'parent-observed administrative token is rejected'
    Assert-LocalTest -Condition (-not (Test-ChildEvidence -Evidence $validEvidence -ExpectedRunId $testRun -ExpectedSid $testSid -ProcessTokenSid $testSid -ExpectedProcessId ($testPid+1) -ExpectedScriptHash $testHash -ExitCode 0).Valid) -Name 'forged stdout PID is rejected'
    Assert-LocalTest -Condition (-not (Test-ChildEvidence -Evidence $validEvidence -ExpectedRunId $testRun -ExpectedSid $testSid -ProcessTokenSid $testSid -ExpectedProcessId $testPid -ExpectedScriptHash ('B'*64) -ExitCode 0).Valid) -Name 'incorrect child script hash is rejected'
    Assert-LocalTest -Condition (-not (Test-ChildEvidence -Evidence $validEvidence -ExpectedRunId ([guid]::NewGuid()) -ExpectedSid $testSid -ProcessTokenSid $testSid -ExpectedProcessId $testPid -ExpectedScriptHash $testHash -ExitCode 0).Valid) -Name 'stdout for another UUID is rejected'
    $allowedEvidence=[pscustomobject]@{ RunId=$testRun.ToString(); ProcessId=$testPid; ScriptSHA256=$testHash; Identity='MACHINE\formo3d_ntfs_test'; SID=$testSid; IdentityMatches=$true; AdministratorEnabled=$false; Groups=@(); Privileges=@(); Results=@($validResults[0],$validResults[1],$validResults[2],[pscustomobject]@{Right='DELETE';Result='ALLOWED';ErrorType=$null;HResult=$null;NativeErrorCode=$null}) }
    Assert-LocalTest -Condition ((Test-ChildEvidence -Evidence $allowedEvidence -ExpectedRunId $testRun -ExpectedSid $testSid -ProcessTokenSid $testSid -ExpectedProcessId $testPid -ExpectedScriptHash $testHash -ExitCode 0).Outcome -eq 'FAIL') -Name 'a real successful operation fails isolation'
    Assert-LocalTest -Condition ((Get-OverallProbeGate -ChildOutcome 'PASS' -IndependentEffectsUnchanged $true -IndependentAttemptEvidence $false) -eq 'BLOCKED') -Name 'complete forged-looking stdout cannot yield overall PASS without independent OS evidence'
    Assert-LocalTest -Condition ((Get-OverallProbeGate -ChildOutcome 'PASS' -IndependentEffectsUnchanged $false -IndependentAttemptEvidence $true) -eq 'BLOCKED') -Name 'independent effect mismatch blocks the probe'
    $beforeFixture=@(1..4 | ForEach-Object { [pscustomobject]@{Exists=$true;SHA256='AA';AccessSDDL='D:(A)';OwnerSID=$testSid;GroupSID='S-1-5-18';DaclProtected=$true} })
    $afterFixture=@(1..4 | ForEach-Object { [pscustomobject]@{Exists=$true;SHA256='AA';AccessSDDL='D:(A)';OwnerSID=$testSid;GroupSID='S-1-5-18';DaclProtected=$true} })
    Assert-LocalTest -Condition (Test-ProbeSnapshotsUnchanged -Before $beforeFixture -After $afterFixture) -Name 'independent no-effect snapshots compare equal'
    $afterFixture[2].AccessSDDL='D:(A;changed)'
    Assert-LocalTest -Condition (-not (Test-ProbeSnapshotsUnchanged -Before $beforeFixture -After $afterFixture)) -Name 'observable DACL mutation is detected independently'
    $signal=New-RecoverySignalRecord -State ([ordered]@{RunId=$testRun.ToString();AccountName=$accountName;AccountCreationStatus='CREATED_DISABLED; SID_LOOKUP_PENDING';TemporarySID=$testSid}) -Stage 'test' -ErrorType 'System.IO.IOException'
    Assert-LocalTest -Condition ($signal.Outcome -eq 'INCOMPLETE' -and $signal.ContainsSecrets -eq $false -and $signal.RunId -eq $testRun.ToString()) -Name 'recovery signal is UUID-bound and sanitized'
    $duplicateJsonRejected=$false
    try { [void](ConvertFrom-StrictJson -InputText '{"Result":"DENIED","Result":"ALLOWED"}') } catch { $duplicateJsonRejected=$true }
    Assert-LocalTest -Condition $duplicateJsonRejected -Name 'duplicate raw JSON property is rejected'
    exit 0
}

if(-not [System.OperatingSystem]::IsWindows()) { throw 'Windows is required.' }

if($ChildMode) {
    $resolved=[System.IO.Path]::GetFullPath($LabPath)
    if(-not [System.IO.Path]::IsPathRooted($resolved) -or
       (Split-Path -Leaf $resolved) -ne "site-store-3d-tempidentity-$RunId" -or
       $ExpectedSid -notmatch '^S-\d-\d+(?:-\d+)+$') { exit 3 }
    $token=Get-TokenEvidence
    $payload=[ordered]@{ RunId=$RunId.ToString(); ProcessId=$PID; ScriptSHA256=(Get-FileHash -LiteralPath $PSCommandPath -Algorithm SHA256 -ErrorAction Stop).Hash; Identity=$token.Name; SID=$token.SID; AdministratorEnabled=$token.AdministratorEnabled; IdentityMatches=($token.SID -eq $ExpectedSid); Groups=$token.Groups; Privileges=$token.Privileges; Results=@() }
    if(-not $payload.IdentityMatches -or $token.AdministratorEnabled) {
        $payload.Results=@([pscustomobject]@{ Right='ALL'; Result='BLOCKED'; Reason='Unexpected SID or administrative token.' })
    } else {
        foreach($right in @('READ_DATA','WRITE_DATA','WRITE_DAC','DELETE')) {
            $path=Join-Path $resolved "$($right.ToLowerInvariant()).probe"
            $payload.Results+=Invoke-RealAccessProbe -Right $right -Path $path -ActorSid $token.SID
        }
    }
    [Console]::Out.WriteLine((ConvertTo-Json -InputObject $payload -Depth 8 -Compress))
    exit 0
}

$runId=[guid]::NewGuid()
$marker="Site Store 3D NTFS temporary test run $runId"
$tempRoot=[System.IO.Path]::GetFullPath([System.IO.Path]::GetTempPath())
$labPath=Join-Path $tempRoot "site-store-3d-tempidentity-$runId"
$reportDirectory=[System.IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..\..\docs\evidence'))
$reportPath=Join-Path $reportDirectory "ntfs-temporary-identity-$runId.md"
$primary=Get-TokenEvidence
$accountSid=$null; $accountCreated=$false; $ownershipProven=$false; $preexistingAccount=$false; $labCreated=$false
$childProcess=$null; $childEvidence=$null; $processTokenSid=$null; $processTokenAdmin=$true; $aclEvidence=$null; $directoryEvidence=$null
$credential=$null; $password=$null; $childStdout=$null; $childStderr=$null; $childProcessId=$null; $childStartUtcTicks=$null; $childScriptHash=$null; $probeSnapshotsBefore=@(); $probeSnapshotsAfter=@(); $probeEffectsUnchanged=$false
$accountCleanup='NOT_CREATED'; $processCleanup='NOT_STARTED'; $resourceCleanup='NOT_STARTED'; $outcome='BLOCKED'; $fatalType=$null
$evidenceDurable=$false; $cleanupErrors=[System.Collections.Generic.List[string]]::new()
$state=[ordered]@{
    RunId=$runId.ToString(); StartedUtc=[DateTime]::UtcNow.ToString('o'); AccountName=$accountName; Marker=$marker; AccountCreationStatus='NOT_STARTED'
    PrimarySID=$primary.SID; TemporarySID=$null; PreexistingAccount=$null
    Stages=[ordered]@{ Record='PENDING'; Confirmation='PENDING'; Account='PENDING'; Token='PENDING'; ACL='PENDING'; Child='PENDING'; ProcessCleanup='PENDING'; AccountCleanup='PENDING'; ResourceCleanup='PENDING'; Overall='BLOCKED' }
    ChildProcessID=$null; ChildProcessStartUtcTicks=$null; ChildScriptSHA256=$null; ChildProcessSID=$null; ChildProcessAdministratorEnabled=$null; ChildExitCode=$null; ChildEvidence=$null
    EvidenceTrust='CHILD_STDOUT_IS_SELF_REPORTED'; IndependentEffectVerification='NOT_RUN'; IndependentAttemptEvidence='UNAVAILABLE_WITHOUT_OS_AUDIT'
    ProcessesRemaining=@(); ProcessesPossibleDescendants=@(); ProcessesUnverifiable=@(); CriticalContainmentFailure=$null; CleanupErrors=@(); Evidence='DURABLE'; Cleanup='PENDING'; Outcome='BLOCKED'
}
try {
    Write-RunReport -Path $reportPath -State $state -Create
    $evidenceDurable=$true
    $state.Stages.Record='PASS'
    Write-RunReport -Path $reportPath -State $state
} catch { throw 'Could not create the initial run record; no Windows changes were started.' }

try {
    if(-not $ConfirmTemporaryAccountCreation) { throw 'Explicit -ConfirmTemporaryAccountCreation is required.' }
    if(-not $primary.AdministratorEnabled) { throw 'Run this script from an elevated PowerShell session for the one-time local account lifecycle.' }
    $existingAccounts=@(Get-LocalUser -ErrorAction Stop | Where-Object { $_.Name -ceq $accountName })
    if($existingAccounts.Count -gt 0) { $preexistingAccount=$true; $state.PreexistingAccount=$true; throw 'The fixed account name already exists; refusing to use or remove a preexisting account.' }
    $state.PreexistingAccount=$false
    if(Test-Path -LiteralPath $labPath) { throw 'UUID lab path already exists; refusing reuse.' }
    $confirmation=Read-Host "Type CREATE $accountName to authorize this one-time local account lifecycle"
    if($confirmation -cne "CREATE $accountName") { throw 'Operator confirmation did not match.' }
    Set-RunStage -State $state -Name Confirmation -Status 'PASS' -ReportPath $reportPath

    $password=New-TemporaryPassword
    Set-RunStage -State $state -Name Account -Status 'CREATION_DISABLED_REQUESTED' -ReportPath $reportPath
    # NetUserAdd sets UF_ACCOUNTDISABLE as part of creation; the account is
    # never enabled before UUID/SID ownership has been durably recorded.
    New-LocalUserDisabled -Name $accountName -Password $password -Description $marker
    $accountCreated=$true
    $state.AccountCreationStatus='CREATED_DISABLED; SID_LOOKUP_PENDING'
    $created=Get-LocalUser -Name $accountName -ErrorAction Stop
    $accountSid=$created.SID.Value
    if(-not (Test-OwnedAccount -Account $created -Id $runId -Sid $accountSid)) { throw 'Created account ownership marker/SID validation failed; account preserved disabled.' }
    $ownershipProven=$true
    $state.TemporarySID=$accountSid
    $state.AccountCreationStatus='CREATED_DISABLED; NAME_UUID_SID_PROVEN'
    if($created.Enabled) { throw 'New account was not disabled at creation; refusing to continue.' }
    Set-RunStage -State $state -Name Account -Status 'CREATED_DISABLED_SID_AND_UUID_BOUND' -ReportPath $reportPath

    $usersGroup=Get-LocalGroup -SID ([System.Security.Principal.SecurityIdentifier]::new('S-1-5-32-545')) -ErrorAction Stop
    $adminsGroup=Get-LocalGroup -SID ([System.Security.Principal.SecurityIdentifier]::new('S-1-5-32-544')) -ErrorAction Stop
    $adminsSid=$adminsGroup.SID.Value
    $members=@(Get-LocalGroupMember -Group $usersGroup.Name -ErrorAction Stop | ForEach-Object { $_.SID.Value })
    if($accountSid -notin $members) { Add-LocalGroupMember -Group $usersGroup.Name -Member $accountName -ErrorAction Stop }
    $adminMembers=@(Get-LocalGroupMember -Group $adminsGroup.Name -ErrorAction Stop | ForEach-Object { $_.SID.Value })
    if($accountSid -in $adminMembers) { throw 'Temporary identity is a member of Administrators; refusing tests.' }
    $stillDisabled=Get-LocalUser -Name $accountName -ErrorAction Stop
    if(-not (Test-OwnedAccount -Account $stillDisabled -Id $runId -Sid $accountSid) -or $stillDisabled.Enabled) { throw 'Account ownership or disabled state changed before activation.' }

    $dirAcl=[System.Security.AccessControl.DirectorySecurity]::new()
    $dirAcl.SetAccessRuleProtection($true,$false)
    $dirAcl.SetOwner([System.Security.Principal.SecurityIdentifier]::new($primary.SID))
    $inherit=[System.Security.AccessControl.InheritanceFlags]::ContainerInherit -bor [System.Security.AccessControl.InheritanceFlags]::ObjectInherit
    foreach($sidValue in @($primary.SID,'S-1-5-18',$adminsSid)) {
        $sid=[System.Security.Principal.SecurityIdentifier]::new($sidValue)
        $dirAcl.AddAccessRule([System.Security.AccessControl.FileSystemAccessRule]::new($sid,'FullControl',$inherit,'None','Allow'))
    }
    $identitySidObject=[System.Security.Principal.SecurityIdentifier]::new($accountSid)
    $dirAcl.AddAccessRule([System.Security.AccessControl.FileSystemAccessRule]::new($identitySidObject,[System.Security.AccessControl.FileSystemRights]::Traverse,[System.Security.AccessControl.AccessControlType]::Allow))
    [void][System.IO.FileSystemAclExtensions]::CreateDirectory($dirAcl,$labPath)
    $labCreated=$true
    $directoryEvidence=Get-ProbeAclEvidence -Path $labPath
    $secondDirectoryAces=@($directoryEvidence.ACEs | Where-Object SID -eq $accountSid)
    $traverseMask=[int64][System.Security.AccessControl.FileSystemRights]::Traverse
    $expectedDirectorySids=@($primary.SID,'S-1-5-18',$adminsSid,$accountSid)
    $unexpectedDirectoryAces=@($directoryEvidence.ACEs | Where-Object { $_.SID -notin $expectedDirectorySids })
    if($directoryEvidence.OwnerSID -ne $primary.SID -or -not $directoryEvidence.DaclProtected -or $directoryEvidence.ACEs.Count -ne 4 -or $unexpectedDirectoryAces.Count -ne 0 -or $secondDirectoryAces.Count -ne 1 -or
       $secondDirectoryAces[0].RightsMask -ne $traverseMask -or $secondDirectoryAces[0].Inheritance -ne 'None' -or $secondDirectoryAces[0].Type -ne 'Allow') { throw 'On-disk lab directory ACL does not match the narrowly scoped traversal policy.' }

    foreach($right in @('READ_DATA','WRITE_DATA','WRITE_DAC','DELETE')) {
        $path=Join-Path $labPath "$($right.ToLowerInvariant()).probe"
        [System.IO.File]::WriteAllText($path,'synthetic-only',[System.Text.UTF8Encoding]::new($false))
        $fileAcl=[System.Security.AccessControl.FileSecurity]::new($path)
        $fileAcl.SetAccessRuleProtection($true,$false)
        foreach($sidValue in @($primary.SID,'S-1-5-18',$adminsSid)) {
            $sid=[System.Security.Principal.SecurityIdentifier]::new($sidValue)
            $fileAcl.AddAccessRule([System.Security.AccessControl.FileSystemAccessRule]::new($sid,'FullControl','Allow'))
        }
        Set-Acl -LiteralPath $path -AclObject $fileAcl -ErrorAction Stop
        $onDiskAcl=Get-ProbeAclEvidence -Path $path
        $probeRights=@{}
        foreach($sidValue in @($primary.SID,'S-1-5-18',$adminsSid)) { $probeRights[$sidValue]=[int64][System.Security.AccessControl.FileSystemRights]::FullControl }
        if(-not (Test-ExactAllowAclEvidence -Evidence $onDiskAcl -OwnerSid $primary.SID -ExpectedRightsBySid $probeRights)) { throw "On-disk DACL for synthetic $right probe is not the intended isolated policy." }
        if($right -eq 'READ_DATA') { $aclEvidence=$onDiskAcl }
    }
    $state.ChildEvidence=[ordered]@{ ExpectedOperations=@('READ_DATA','WRITE_DATA','WRITE_DAC','DELETE'); Transport='parent-captured stdout; no child-writable evidence file'; ProbeDACL=$aclEvidence; DirectoryDACL=$directoryEvidence }
    Set-RunStage -State $state -Name ACL -Status 'PASS' -ReportPath $reportPath

    $childScriptPath=Join-Path $labPath 'test-PrivilegeHomologationTemporaryIdentity.ps1'
    Copy-Item -LiteralPath $PSCommandPath -Destination $childScriptPath -ErrorAction Stop
    $childScriptAcl=[System.Security.AccessControl.FileSecurity]::new($childScriptPath)
    $childScriptAcl.SetAccessRuleProtection($true,$false)
    foreach($sidValue in @($primary.SID,'S-1-5-18',$adminsSid)) {
        $sid=[System.Security.Principal.SecurityIdentifier]::new($sidValue)
        $childScriptAcl.AddAccessRule([System.Security.AccessControl.FileSystemAccessRule]::new($sid,'FullControl','Allow'))
    }
    $childScriptAcl.AddAccessRule([System.Security.AccessControl.FileSystemAccessRule]::new($identitySidObject,'ReadAndExecute','Allow'))
    Set-Acl -LiteralPath $childScriptPath -AclObject $childScriptAcl -ErrorAction Stop
    $scriptAclEvidence=Get-ProbeAclEvidence -Path $childScriptPath
    $scriptIdentityAces=@($scriptAclEvidence.ACEs | Where-Object SID -eq $accountSid)
    $scriptRights=@{}
    foreach($sidValue in @($primary.SID,'S-1-5-18',$adminsSid)) { $scriptRights[$sidValue]=[int64][System.Security.AccessControl.FileSystemRights]::FullControl }
    $scriptRights[$accountSid]=[int64][System.Security.AccessControl.FileSystemRights]::ReadAndExecute
    if(-not (Test-ExactAllowAclEvidence -Evidence $scriptAclEvidence -OwnerSid $primary.SID -ExpectedRightsBySid $scriptRights) -or $scriptIdentityAces.Count -ne 1) {
        throw 'Child script is not protected as read/execute-only for the temporary identity.'
    }

    # Persist the exact SID/UUID binding and all static protections before
    # activating the identity. Failure here leaves the newly created account disabled.
    Set-RunStage -State $state -Name Account -Status 'ENABLE_REQUESTED' -ReportPath $reportPath
    $preEnable=Get-LocalUser -Name $accountName -ErrorAction Stop
    if(-not (Test-CanActivateAccount -Account $preEnable -Id $runId -Sid $accountSid -OwnershipProven $ownershipProven -BindingPersisted $evidenceDurable)) { throw 'Activation gate rejected the account; it must remain disabled.' }
    Enable-LocalUser -Name $accountName -ErrorAction Stop
    $enabled=Get-LocalUser -Name $accountName -ErrorAction Stop
    if(-not (Test-OwnedAccount -Account $enabled -Id $runId -Sid $accountSid) -or -not $enabled.Enabled) { throw 'Account activation was not verified.' }
    $state.AccountCreationStatus='ENABLED_FOR_PROBE; READBACK_VERIFIED'
    Set-RunStage -State $state -Name Account -Status 'ENABLED_AND_VERIFIED' -ReportPath $reportPath

    $childStdout=Join-Path $labPath 'child.stdout.json'
    $childStderr=Join-Path $labPath 'child.stderr.txt'
    foreach($capturePath in @($childStdout,$childStderr)) {
        $captureStream=New-RestrictedEvidenceFile -Path $capturePath -OwnerSid $primary.SID
        $captureStream.Dispose()
        $captureAcl=Get-ProbeAclEvidence -Path $capturePath
        $captureRights=@{}
        foreach($sidValue in @($primary.SID,'S-1-5-18',$adminsSid)) { $captureRights[$sidValue]=[int64][System.Security.AccessControl.FileSystemRights]::FullControl }
        if(-not (Test-ExactAllowAclEvidence -Evidence $captureAcl -OwnerSid $primary.SID -ExpectedRightsBySid $captureRights)) { throw 'Parent-owned child capture file is not protected from the temporary identity.' }
    }

    $childScriptHash=(Get-FileHash -LiteralPath $childScriptPath -Algorithm SHA256 -ErrorAction Stop).Hash
    $probeNames=@('read_data','write_data','write_dac','delete')
    $probePaths=@($probeNames | ForEach-Object { Join-Path $labPath "$_.probe" })
    $probeSnapshotsBefore=@($probePaths | ForEach-Object { Get-ProbeSnapshot -Path $_ })
    $credential=[System.Management.Automation.PSCredential]::new(".\$accountName",$password)
    $pwsh=(Get-Command pwsh.exe -ErrorAction Stop).Source
    $args=@('-NoProfile','-NonInteractive','-File',"`"$childScriptPath`"",'-ChildMode','-RunId',"`"$runId`"",'-LabPath',"`"$labPath`"",'-ExpectedSid',"`"$accountSid`"")
    $childProcess=Start-Process -FilePath $pwsh -Credential $credential -WindowStyle Hidden -ArgumentList $args -RedirectStandardOutput $childStdout -RedirectStandardError $childStderr -PassThru -ErrorAction Stop
    $childProcessId=$childProcess.Id
    $childStartUtcTicks=[long]$childProcess.StartTime.ToUniversalTime().Ticks
    $state.ChildProcessID=$childProcessId
    $state.ChildProcessStartUtcTicks=$childStartUtcTicks
    $processTokenSid=Get-ProcessTokenSid -ProcessId $childProcess.Id
    $processTokenAdmin=Test-ProcessTokenAdministratorEnabled -ProcessId $childProcess.Id
    $state.ChildProcessSID=$processTokenSid
    $state.ChildProcessAdministratorEnabled=$processTokenAdmin
    Set-RunStage -State $state -Name Child -Status 'STARTED_AND_TOKEN_VERIFIED' -ReportPath $reportPath
    $completed=$childProcess.WaitForExit(120000)
    if(-not $completed) { $stop=Stop-RunOwnedProcess -Process $childProcess -ExpectedProcessId $childProcessId -ExpectedStartUtcTicks $childStartUtcTicks -ExpectedSid $accountSid; if($stop.Status -ne 'PASS') { throw 'Run-owned child could not be safely stopped after timeout.' }; throw 'Child identity process timed out.' }
    $state.ChildExitCode=$childProcess.ExitCode
    if((Get-Item -LiteralPath $childStdout).Length -gt 65536 -or (Get-Item -LiteralPath $childStderr).Length -gt 65536) { throw 'Child output exceeded the bounded evidence size.' }
    $stderrText=[System.IO.File]::ReadAllText($childStderr)
    if(-not [string]::IsNullOrWhiteSpace($stderrText)) { throw 'Child emitted stderr; evidence is not accepted.' }
    $stdoutText=[System.IO.File]::ReadAllText($childStdout).Trim()
    if([string]::IsNullOrWhiteSpace($stdoutText)) { throw 'Child emitted no structured evidence.' }
    $childEvidence=ConvertFrom-StrictJson -InputText $stdoutText
    $postHash=(Get-FileHash -LiteralPath $childScriptPath -Algorithm SHA256 -ErrorAction Stop).Hash
    if($postHash -cne $childScriptHash) { throw 'Executed child script hash changed during the run.' }
    $probeSnapshotsAfter=@($probePaths | ForEach-Object { Get-ProbeSnapshot -Path $_ })
    $probeEffectsUnchanged=Test-ProbeSnapshotsUnchanged -Before $probeSnapshotsBefore -After $probeSnapshotsAfter
    $childCheck=Test-ChildEvidence -Evidence $childEvidence -ExpectedRunId $runId -ExpectedSid $accountSid -ProcessTokenSid $processTokenSid -ExpectedProcessId $childProcessId -ExpectedScriptHash $childScriptHash -ProcessTokenAdministratorEnabled $processTokenAdmin -ExitCode $childProcess.ExitCode
    if(-not $childCheck.Valid) { throw "Child evidence rejected: $($childCheck.Reason)." }
    $state.IndependentEffectVerification=if($probeEffectsUnchanged){'PASS_NO_CHANGE_OBSERVED'}else{'FAIL_CHANGE_OBSERVED'}
    $state.IndependentAttemptEvidence='UNAVAILABLE_WITHOUT_OS_AUDIT'
    $state.ChildEvidence=[ordered]@{ Identity=$childEvidence.Identity; SID=$childEvidence.SID; ProcessID=$childProcessId; ProcessStartUtcTicks=$childStartUtcTicks; ProcessTokenSID=$processTokenSid; ProcessTokenAdministratorEnabled=$processTokenAdmin; ScriptSHA256=$childScriptHash; IdentityMatches=$childEvidence.IdentityMatches; AdministratorEnabled=$childEvidence.AdministratorEnabled; Groups=$childEvidence.Groups; Privileges=$childEvidence.Privileges; Results=$childEvidence.Results; Validation='STRUCTURALLY_VALIDATED_CHILD_ASSERTION'; TrustBoundary='NOT_INDEPENDENT_OS_PROOF'; Before=$probeSnapshotsBefore; After=$probeSnapshotsAfter }
    $outcome=Get-OverallProbeGate -ChildOutcome $childCheck.Outcome -IndependentEffectsUnchanged $probeEffectsUnchanged -IndependentAttemptEvidence $false
    Set-RunStage -State $state -Name Child -Status $outcome -ReportPath $reportPath
    $credential=$null
} catch {
    $fatalType=$_.Exception.GetType().FullName
    $state.FatalType=$fatalType
    if($outcome -ne 'FAIL') { $outcome='BLOCKED' }
    try { $state.Stages.Overall=$outcome; Write-RunReport -Path $reportPath -State $state } catch { $evidenceDurable=$false; $state.Evidence='INCOMPLETE'; [void](Write-RecoverySignal -ReportPath $reportPath -State $state -Stage 'MAIN_FAILURE_REPORT' -ErrorType $_.Exception.GetType().FullName) }
} finally {
    # Stop only the exact child PID created by this run. Never terminate a
    # process merely because its token has the temporary SID.
    $runRootStopped=($null -eq $childProcess)
    if($null -ne $childProcess) {
        if($null -eq $childProcessId -or $null -eq $childStartUtcTicks -or [string]::IsNullOrWhiteSpace($accountSid)) {
            $stopResult=[pscustomobject]@{ Status='INCOMPLETE'; Reason='run process identity was not completely registered' }
        } else {
            $stopResult=Stop-RunOwnedProcess -Process $childProcess -ExpectedProcessId $childProcessId -ExpectedStartUtcTicks $childStartUtcTicks -ExpectedSid $accountSid
        }
        $runRootStopped=($stopResult.Status -eq 'PASS')
        if(-not $runRootStopped) { $cleanupErrors.Add('run-owned child process could not be safely stopped') }
        $childProcess.Dispose()
    }

    $accountDisabledVerified=$false
    $current=$null; $accountLookupSucceeded=$true
    try { $current=Get-LocalUser -Name $accountName -ErrorAction Stop } catch { $accountLookupSucceeded=$false; $current=$null }
    if(Test-CanContainOwnedAccount -Account $current -Id $runId -Sid $accountSid -OwnershipProven $ownershipProven) {
        # Containment is attempted even if report persistence has failed. A
        # verified run-owned account is safer disabled than left enabled.
        if($current.Enabled) {
            try {
                try { Set-RunStage -State $state -Name Account -Status 'DISABLE_REQUESTED_FOR_CLEANUP' -ReportPath $reportPath }
                catch { $evidenceDurable=$false; $state.Evidence='INCOMPLETE'; $cleanupErrors.Add('could not persist disable intent; containment still attempted'); [void](Write-RecoverySignal -ReportPath $reportPath -State $state -Stage 'DISABLE_INTENT' -ErrorType $_.Exception.GetType().FullName) }
                Disable-LocalUser -Name $accountName -ErrorAction Stop
            } catch { $cleanupErrors.Add('account disable command failed'); $state.CriticalContainmentFailure='OWNED_ACCOUNT_DISABLE_FAILED' }
        }
        try {
            $current=Get-LocalUser -Name $accountName -ErrorAction Stop
            $accountDisabledVerified=Test-AccountDisabledVerified -Account $current -Id $runId -Sid $accountSid -OwnershipProven $ownershipProven
        } catch { $accountDisabledVerified=$false }
        if(-not $accountDisabledVerified) { $cleanupErrors.Add('owned account disabled state could not be verified'); $state.CriticalContainmentFailure='OWNED_ACCOUNT_MAY_REMAIN_ENABLED' }
    if($accountDisabledVerified) {
            try { Set-RunStage -State $state -Name Account -Status 'DISABLED_AND_VERIFIED_DURING_CLEANUP' -ReportPath $reportPath }
            catch { $evidenceDurable=$false; $state.Evidence='INCOMPLETE'; $cleanupErrors.Add('disabled state could not be durably reported'); [void](Write-RecoverySignal -ReportPath $reportPath -State $state -Stage 'DISABLED_STATE' -ErrorType $_.Exception.GetType().FullName) }
        }
    } elseif($accountCreated -and $null -ne $current) {
        # Native creation is disabled-by-default. If the exact SID/marker cannot
        # be proven, leave the account untouched and require manual recovery.
        $state.CriticalContainmentFailure='ACCOUNT_STATE_UNVERIFIABLE; OWNERSHIP_NOT_PROVEN; PRESERVED'
        $cleanupErrors.Add('created account ownership could not be proven; preserved')
    } elseif($ownershipProven -and -not $accountLookupSucceeded) {
        $state.CriticalContainmentFailure='OWNED_ACCOUNT_LOOKUP_FAILED; DISABLE_STATE_UNVERIFIABLE'
        $cleanupErrors.Add('could not re-read the proven account to perform/verify containment')
    }
    if($ownershipProven -and $accountLookupSucceeded -and $accountDisabledVerified -and -not [string]::IsNullOrWhiteSpace($accountSid)) {
        if($null -eq $childProcessId -and $null -eq $childStartUtcTicks) {
            # A failure before launch is recoverable only if a complete token
            # inventory proves that no process is using this account. Do not
            # require a fictitious root PID, and do not infer safety from name.
            $inventory=Get-ProcessesForSid -Sid $accountSid
            if($inventory.Complete -and $inventory.Processes.Count -eq 0) {
                $identityProcesses=[pscustomobject]@{ Status='PASS'; ExternalOrUnverified=@(); PossibleDescendants=@(); Unknown=@() }
            } else {
                $identityProcesses=[pscustomobject]@{ Status='INCOMPLETE'; ExternalOrUnverified=@($inventory.Processes); PossibleDescendants=@(); Unknown=@($inventory.UnknownProcessIds) }
            }
        } elseif($null -eq $childProcessId -or $null -eq $childStartUtcTicks) {
            $identityProcesses=[pscustomobject]@{ Status='INCOMPLETE'; ExternalOrUnverified=@(); PossibleDescendants=@(); Unknown=@(@('run process identity was only partially recorded')) }
        } else {
            $identityProcesses=Complete-RunProcessCleanup -Sid $accountSid -RootStopped $runRootStopped -RootProcessId $childProcessId -RootStartUtcTicks $childStartUtcTicks
        }
        $processCleanup=$identityProcesses.Status
        $state.ProcessesRemaining=$identityProcesses.ExternalOrUnverified
        $state.ProcessesPossibleDescendants=$identityProcesses.PossibleDescendants
        $state.ProcessesUnverifiable=$identityProcesses.Unknown
        if($processCleanup -ne 'PASS') { $cleanupErrors.Add('external or unverifiable SID process exists; preserved and removal blocked') }
    } elseif(-not $accountCreated -and $accountLookupSucceeded -and ($null -eq $current -or $preexistingAccount) -and $null -eq $childProcessId) { $processCleanup='PASS' }
    else { $processCleanup='INCOMPLETE' }
    $state.Stages.ProcessCleanup=$processCleanup
    try { Write-RunReport -Path $reportPath -State $state } catch { $evidenceDurable=$false; $state.Evidence='INCOMPLETE'; [void](Write-RecoverySignal -ReportPath $reportPath -State $state -Stage 'PROCESS_CLEANUP' -ErrorType $_.Exception.GetType().FullName) }

    # A missing/uncertain SID, a process still active, or non-durable evidence
    # prohibits account removal. Partial creates without returned SID are left
    # intact for manual inspection rather than guessed by name/description.
    try {
        $current=Get-LocalUser -Name $accountName -ErrorAction SilentlyContinue
        if($null -eq $current) { $accountCleanup='PASS — account absent' }
        elseif($preexistingAccount) { $accountCleanup='PASS — preexisting account preserved' }
        elseif(Test-CanRemoveOwnedAccount -Account $current -Id $runId -Sid $accountSid -OwnershipProven $ownershipProven -AccountDisabledVerified $accountDisabledVerified -ProcessCleanup $processCleanup -EvidenceDurable $evidenceDurable) {
            Remove-LocalUser -Name $accountName -ErrorAction Stop
            $accountCleanup=Get-AccountRemovalResult -RemovalCommandSucceeded $true -AccountAbsentAfter ($null -eq (Get-LocalUser -Name $accountName -ErrorAction SilentlyContinue))
        } else { $accountCleanup='INCOMPLETE — ownership, process termination, or durable evidence not proven; account preserved' }
    } catch { $accountCleanup='INCOMPLETE'; $cleanupErrors.Add('account removal/verification') }
    $state.Stages.AccountCleanup=$accountCleanup
    try { Write-RunReport -Path $reportPath -State $state } catch { $evidenceDurable=$false; $state.Evidence='INCOMPLETE'; [void](Write-RecoverySignal -ReportPath $reportPath -State $state -Stage 'ACCOUNT_CLEANUP' -ErrorType $_.Exception.GetType().FullName) }

    try {
        if($labCreated -and (Test-Path -LiteralPath $labPath -PathType Container)) {
            if($accountCleanup -like 'INCOMPLETE*') { throw 'Preserving UUID lab for manual recovery because account cleanup is incomplete.' }
            $parent=$tempRoot.TrimEnd('\')+'\'; $resolved=[System.IO.Path]::GetFullPath($labPath)
            if(-not $resolved.StartsWith($parent,[System.StringComparison]::OrdinalIgnoreCase) -or (Split-Path -Leaf $resolved) -ne "site-store-3d-tempidentity-$runId") { throw 'UUID cleanup path mismatch.' }
            $item=Get-Item -LiteralPath $resolved -Force
            if(($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) { throw 'Refusing to clean a reparse point.' }
            [System.IO.Directory]::Delete($resolved,$true)
        }
        $resourceCleanup=if($labCreated -and (Test-Path -LiteralPath $labPath)){'INCOMPLETE'}else{'PASS'}
    } catch { $resourceCleanup='INCOMPLETE'; $cleanupErrors.Add('UUID resource cleanup') }
    $state.Stages.ResourceCleanup=$resourceCleanup
    $credential=$null
    if($null -ne $password) { $password.Dispose(); $password=$null }
    $state.CleanupErrors=@($cleanupErrors.ToArray())
    $state.Stages.Overall=if($processCleanup -like 'INCOMPLETE*' -or $accountCleanup -like 'INCOMPLETE*' -or $resourceCleanup -like 'INCOMPLETE*' -or -not $evidenceDurable -or -not [string]::IsNullOrWhiteSpace($state.CriticalContainmentFailure)){'FAIL'}else{$outcome}
    if($state.Stages.Overall -eq 'FAIL') { $outcome='FAIL' }
    $state.Cleanup=if($outcome -eq 'FAIL'){'INCOMPLETE'}else{'PENDING_FINAL_VERIFICATION'}
    $state.Outcome=$outcome
    try { Write-RunReport -Path $reportPath -State $state } catch { $evidenceDurable=$false; $state.Evidence='INCOMPLETE'; $outcome='FAIL'; [void](Write-RecoverySignal -ReportPath $reportPath -State $state -Stage 'CLEANUP_RESULT' -ErrorType $_.Exception.GetType().FullName) }
}

$accountExistsAfter=$null; $accountCheckFailed=$false
try { $accountExistsAfter=$null -ne (Get-LocalUser -Name $accountName -ErrorAction Stop) } catch { $accountCheckFailed=$true }
$resourcesRemain=$labCreated -and (Test-Path -LiteralPath $labPath)
if($processCleanup -like 'INCOMPLETE*' -or $accountCleanup -like 'INCOMPLETE*' -or $resourceCleanup -like 'INCOMPLETE*' -or $accountCheckFailed -or ($accountExistsAfter -and -not $preexistingAccount) -or $resourcesRemain -or -not $evidenceDurable -or -not [string]::IsNullOrWhiteSpace($state.CriticalContainmentFailure)) { $outcome='FAIL'; $state.Stages.Overall='FAIL' }
$state.AccountExistsAfter=$accountExistsAfter
$state.ResourcesRemain=$resourcesRemain
$state.FinalVerification=if($accountCheckFailed -or $resourcesRemain -or ($accountExistsAfter -and -not $preexistingAccount)){'FAIL'}else{'PASS'}
$state.Cleanup=if($outcome -eq 'FAIL'){'INCOMPLETE'}else{'COMPLETE'}
$state.Outcome=$outcome
try { Write-RunReport -Path $reportPath -State $state } catch { $outcome='FAIL'; $state.Outcome='FAIL'; $state.Cleanup='INCOMPLETE'; [void](Write-RecoverySignal -ReportPath $reportPath -State $state -Stage 'FINAL_VERIFICATION' -ErrorType $_.Exception.GetType().FullName) }
[pscustomobject]@{ RunId=$runId.ToString(); Account=$accountName; AccountCleanup=$accountCleanup; AccountExistsAfter=$accountExistsAfter; ProcessCleanup=$processCleanup; ResourceCleanup=$resourceCleanup; Cleanup=if($outcome -eq 'FAIL'){'INCOMPLETE'}else{'PASS'}; Outcome=$outcome; ReportPath=$reportPath } | Format-List
if($outcome -eq 'FAIL') { exit 1 }
if($outcome -eq 'BLOCKED') { exit 3 }
exit 0
