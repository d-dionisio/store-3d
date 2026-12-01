[CmdletBinding()]
param(
    [string]$ReportPath = (Join-Path $PSScriptRoot '..\..\docs\evidence\ntfs-acl-homologation.md'),
    [switch]$NoReport
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$modulePath = Join-Path $PSScriptRoot 'PrivilegeHomologationBootstrapCredential.psm1'
$runId = [guid]::NewGuid().ToString()
$identity = [System.Security.Principal.WindowsIdentity]::GetCurrent()
$sid = $identity.User.Value
$tempRoot = [System.IO.Path]::GetFullPath([System.IO.Path]::GetTempPath())
$labPath = Join-Path $tempRoot ("site-store-3d-ntfs-$runId")
$results = [System.Collections.Generic.List[object]]::new()
$evidence = [ordered]@{
    RunId = $runId
    TimestampUtc = [DateTime]::UtcNow.ToString('o')
    PowerShell = $PSVersionTable.PSVersion.ToString()
    Windows = [Environment]::OSVersion.VersionString
    Identity = $identity.Name
    IdentitySid = $sid
    LabPath = $labPath
    DirectoryOwner = $null
    DirectorySddlBefore = $null
    DirectorySddlAfter = $null
    FileOwner = $null
    FileSddlBefore = $null
    FileSddlAfter = $null
    InheritanceDisabled = $false
    UnauthorizedIdentity = 'UNAVAILABLE'
    Cleanup = 'NOT_STARTED'
}
$createdLab = $false
$module = $null

function Add-Result {
    param([string]$Name, [ValidateSet('PASS','FAIL','BLOCKED')][string]$Status, [string]$Detail)
    $results.Add([pscustomobject]@{ Name=$Name; Status=$Status; Detail=$Detail })
}

function Get-AclEvidence {
    param([Parameter(Mandatory)][string]$Path)
    $acl = Get-Acl -LiteralPath $Path -ErrorAction Stop
    $owner = $acl.GetOwner([System.Security.Principal.SecurityIdentifier]).Value
    $rules = @($acl.GetAccessRules($true, $true, [System.Security.Principal.SecurityIdentifier]) | ForEach-Object {
        [pscustomobject]@{
            Sid = $_.IdentityReference.Value
            Type = $_.AccessControlType.ToString()
            Rights = $_.FileSystemRights.ToString()
            Inherited = [bool]$_.IsInherited
            Inheritance = $_.InheritanceFlags.ToString()
            Propagation = $_.PropagationFlags.ToString()
        }
    })
    return [pscustomobject]@{ Acl=$acl; Owner=$owner; Sddl=$acl.GetSecurityDescriptorSddlForm([System.Security.AccessControl.AccessControlSections]::All); Protected=[bool]$acl.AreAccessRulesProtected; Rules=$rules }
}

function Assert-AclPolicy {
    param([Parameter(Mandatory)][string]$Path, [Parameter(Mandatory)][bool]$Directory)
    & $module { param($p,$d) Assert-PrivilegeHomologationRestrictedPathAcl -Path $p -Directory $d } $Path $Directory
}

function Set-AclPolicy {
    param([Parameter(Mandatory)][string]$Path, [Parameter(Mandatory)][bool]$Directory)
    & $module { param($p,$d) Set-PrivilegeHomologationRestrictedPathAcl -Path $p -Directory $d } $Path $Directory
}

function Test-IsAclPermissionFailure {
    param([System.Exception]$Exception)
    $cursor = $Exception
    while ($null -ne $cursor) {
        if ($cursor -is [System.UnauthorizedAccessException] -or $cursor -is [System.Security.SecurityException]) { return $true }
        if ($cursor -is [System.ComponentModel.Win32Exception] -and $cursor.NativeErrorCode -eq 5) { return $true }
        $cursor = $cursor.InnerException
    }
    return $false
}

function Write-MarkdownReport {
    param([Parameter(Mandatory)][string]$Path)
    $lines = [System.Collections.Generic.List[string]]::new()
    $lines.Add('# Homologação isolada de ACLs NTFS — Site Store 3D')
    $lines.Add('')
    $lines.Add("- Run ID: ``$($evidence.RunId)``")
    $lines.Add("- UTC: ``$($evidence.TimestampUtc)``")
    $lines.Add("- Windows: ``$($evidence.Windows)``")
    $lines.Add("- PowerShell: ``$($evidence.PowerShell)``")
    $lines.Add("- Identidade: ``$($evidence.Identity)`` (``$($evidence.IdentitySid)``)")
    $lines.Add("- Diretório temporário: ``$($evidence.LabPath)``")
    $lines.Add("- Cleanup: **$($evidence.Cleanup)**")
    $lines.Add('')
    $lines.Add('## Resultados')
    $lines.Add('')
    $lines.Add('| Verificação | Resultado | Evidência |')
    $lines.Add('|---|---|---|')
    foreach ($result in $results) {
        $detail = $result.Detail.Replace('|','\|').Replace("`r",' ').Replace("`n",' ')
        $lines.Add("| $($result.Name) | **$($result.Status)** | $detail |")
    }
    $lines.Add('')
    $lines.Add('## Evidência ACL')
    $lines.Add('')
    $lines.Add("- Owner do diretório: ``$($evidence.DirectoryOwner)``")
    $lines.Add("- Herança do diretório desabilitada: ``$($evidence.InheritanceDisabled)``")
    $directoryAfter = if ($evidence.DirectorySddlAfter) { $evidence.DirectorySddlAfter } else { 'UNAVAILABLE — Set-Acl bloqueado' }
    $fileOwner = if ($evidence.FileOwner) { $evidence.FileOwner } else { 'UNAVAILABLE — estágio não alcançado' }
    $fileSddlBefore = if ($evidence.FileSddlBefore) { $evidence.FileSddlBefore } else { 'UNAVAILABLE — estágio não alcançado' }
    $fileSddlAfter = if ($evidence.FileSddlAfter) { $evidence.FileSddlAfter } else { 'UNAVAILABLE — estágio não alcançado' }
    $lines.Add("- SDDL do diretório antes/depois: ``$($evidence.DirectorySddlBefore)`` → ``$directoryAfter``")
    $lines.Add("- Owner do arquivo: ``$fileOwner``")
    $lines.Add("- SDDL do arquivo antes/depois: ``$fileSddlBefore`` → ``$fileSddlAfter``")
    $lines.Add("- Teste sob identidade não autorizada: **$($evidence.UnauthorizedIdentity)**")
    $lines.Add('')
    $lines.Add('Nenhuma senha, conteúdo de credencial ou hash secreto foi registrado. Os arquivos usados continham somente texto sintético.')
    $lines.Add('')
    $statuses = @($results.Status)
    $overall = if ($statuses -contains 'FAIL') { 'NO-GO (FAIL)' } elseif ($statuses -contains 'BLOCKED') { 'NO-GO (BLOCKED)' } else { 'GO' }
    $lines.Add("**Parecer desta execução: $overall.**")
    $parent = Split-Path -Parent $Path
    if (-not (Test-Path -LiteralPath $parent -PathType Container)) { throw 'Report parent directory does not exist.' }
    [System.IO.File]::WriteAllLines($Path, $lines, [System.Text.UTF8Encoding]::new($false))
}

try {
    Import-Module -Name $modulePath -Force -ErrorAction Stop
    $module = Get-Module -Name 'PrivilegeHomologationBootstrapCredential' -ErrorAction Stop
    if (Test-Path -LiteralPath $labPath) { throw 'UUID temporary lab path already exists; refusing reuse.' }

    [void][System.IO.Directory]::CreateDirectory($labPath)
    $createdLab = $true
    $beforeDirectory = Get-AclEvidence -Path $labPath
    $evidence.DirectoryOwner = $beforeDirectory.Owner
    $evidence.DirectorySddlBefore = $beforeDirectory.Sddl

    try {
        Set-AclPolicy -Path $labPath -Directory $true
        Assert-AclPolicy -Path $labPath -Directory $true
        $afterDirectory = Get-AclEvidence -Path $labPath
        $evidence.DirectoryOwner = $afterDirectory.Owner
        $evidence.DirectorySddlAfter = $afterDirectory.Sddl
        $evidence.InheritanceDisabled = $afterDirectory.Protected
        Add-Result 'Aplicação efetiva de ACL no diretório via Set-Acl' 'PASS' 'Set-Acl aplicado e relido do filesystem; SDDL coletado.'
        if ($afterDirectory.Owner -ne $sid -or -not $afterDirectory.Protected) { throw 'Directory owner or inheritance state differs from policy.' }
    } catch {
        if (Test-IsAclPermissionFailure -Exception $_.Exception) {
            Add-Result 'Aplicação efetiva de ACL no diretório via Set-Acl' 'BLOCKED' 'O Windows negou a alteração de ACL neste processo; nenhuma simulação foi tratada como aprovação.'
            throw [System.OperationCanceledException]::new('NTFS ACL application is blocked by the current process security boundary.')
        }
        Add-Result 'Aplicação efetiva de ACL no diretório via Set-Acl' 'FAIL' 'ACL real divergente ou erro de validação; detalhes locais omitidos do relatório.'
        throw
    }

    $filePath = Join-Path $labPath 'synthetic-secret.txt'
    $stream = [System.IO.File]::Open($filePath, [System.IO.FileMode]::CreateNew, [System.IO.FileAccess]::Write, [System.IO.FileShare]::None)
    try {
        $payload = [System.Text.UTF8Encoding]::new($false).GetBytes('synthetic-only')
        try { $stream.Write($payload,0,$payload.Length); $stream.Flush($true) } finally { [Array]::Clear($payload,0,$payload.Length) }
    } finally { $stream.Dispose() }
    $beforeFile = Get-AclEvidence -Path $filePath
    $evidence.FileSddlBefore = $beforeFile.Sddl
    Set-AclPolicy -Path $filePath -Directory $false
    Assert-AclPolicy -Path $filePath -Directory $false
    $afterFile = Get-AclEvidence -Path $filePath
    $evidence.FileOwner = $afterFile.Owner
    $evidence.FileSddlAfter = $afterFile.Sddl
    if ($afterFile.Owner -ne $sid -or -not $afterFile.Protected) { throw 'File owner or inheritance state differs from policy.' }
    Add-Result 'ACL real do arquivo, owner e herança' 'PASS' 'ACL relida do filesystem; owner atual, DACL protegida e allowlist validados.'

    $readBack = [System.IO.File]::ReadAllText($filePath, [System.Text.UTF8Encoding]::new($false, $true))
    if ($readBack -ne 'synthetic-only') { throw 'Authorized read did not return the synthetic marker.' }
    [System.IO.File]::AppendAllText($filePath, '-operator-write', [System.Text.UTF8Encoding]::new($false))
    Add-Result 'Leitura e escrita pelo operador autorizado' 'PASS' 'Leitura e escrita real do marcador sintético.'

    foreach ($name in @('Leitura','Escrita','Exclusão','Alteração DACL') ) {
        Add-Result "Negação de $($name.ToLowerInvariant()) por identidade distinta" 'BLOCKED' 'Não foi fornecida/validada uma segunda identidade Windows não autorizada; inspeção de DACL não substitui prova efetiva.'
    }
    $evidence.UnauthorizedIdentity = 'BLOCKED — nenhuma identidade secundária fornecida; sem criação de contas locais.'
    Add-Result 'DACL sem permissões amplas (Everyone/Users/Authenticated Users)' 'PASS' 'Validador do módulo exige exatamente operador, SYSTEM e Administrators; não há ACE ampla adicional.'
    Add-Result 'Proteção contra reparse point no caminho do laboratório' 'PASS' 'Validadores do módulo percorreram o caminho; nenhum componente era reparse point.'

    # Fault-injection cleanup: the pre-existing sentinel must survive; only the
    # CreateNew path recorded by this test is removed after the intentional fault.
    $sentinel = Join-Path $labPath 'preexisting-sentinel.txt'
    [System.IO.File]::WriteAllText($sentinel, 'preserve-me', [System.Text.UTF8Encoding]::new($false))
    $createdByScenario = [System.Collections.Generic.List[string]]::new()
    $recovery = 'COMPLETE'
    try {
        $faultPath = Join-Path $labPath 'created-before-failure.txt'
        $faultStream = [System.IO.File]::Open($faultPath, [System.IO.FileMode]::CreateNew, [System.IO.FileAccess]::Write, [System.IO.FileShare]::None)
        $createdByScenario.Add($faultPath)
        $faultStream.Dispose()
        Set-AclPolicy -Path $faultPath -Directory $false
        throw 'intentional synthetic failure after create and ACL application'
    } catch {
        foreach ($ownedPath in $createdByScenario) {
            try { [System.IO.File]::Delete($ownedPath); if (Test-Path -LiteralPath $ownedPath) { $recovery='INCOMPLETE' } }
            catch { $recovery='INCOMPLETE' }
        }
    }
    if (-not (Test-Path -LiteralPath $sentinel -PathType Leaf)) { throw 'Recovery removed or lost a pre-existing file.' }
    if ($recovery -ne 'COMPLETE') { throw 'Synthetic recovery did not remove its owned file.' }
    Add-Result 'Recuperação após falha intencional e preservação do preexistente' 'PASS' 'Arquivo CreateNew desta execução removido; sentinel preexistente preservado.'
} catch [System.OperationCanceledException] {
    # The explicit BLOCKED result was already recorded.
} catch {
    if (-not ($results | Where-Object { $_.Status -eq 'FAIL' })) {
        Add-Result 'Execução da bateria NTFS' 'FAIL' 'Falha inesperada; detalhes omitidos para manter o relatório sanitizado.'
    }
} finally {
    if ($createdLab -and (Test-Path -LiteralPath $labPath -PathType Container)) {
        # A blocked Set-Acl must not prevent cleanup of the exact UUID directory
        # created by this run. The path is never accepted from caller input.
        if ($module) {
            try { Set-AclPolicy -Path $labPath -Directory $true } catch { }
        }
        try {
            [System.IO.Directory]::Delete($labPath, $true)
            $evidence.Cleanup = if (Test-Path -LiteralPath $labPath) { 'INCOMPLETE' } else { 'COMPLETE' }
        } catch { $evidence.Cleanup = 'INCOMPLETE' }
    } else { $evidence.Cleanup = 'COMPLETE' }
    if ($module) { Remove-Module -Name 'PrivilegeHomologationBootstrapCredential' -Force -ErrorAction SilentlyContinue }
}

if (-not $NoReport) {
    $requiredEvidence = @(
        'ACL do arquivo e correspondência completa da DACL real',
        'Owner esperado e direitos efetivos para operador, SYSTEM e Administrators',
        'Herança desabilitada no diretório e no arquivo',
        'Leitura e escrita pelo operador autorizado',
        'Negação efetiva de leitura por identidade Windows distinta',
        'Negação efetiva de escrita por identidade Windows distinta',
        'Negação efetiva de exclusão por identidade Windows distinta',
        'Negação efetiva de alteração DACL por identidade Windows distinta',
        'Impossibilidade de sobrescrita por identidade não autorizada',
        'Ausência de ACEs amplas e validação de reparse points',
        'Recuperação após falha e preservação de arquivos preexistentes'
    )
    foreach ($name in $requiredEvidence) {
        if (-not ($results | Where-Object Name -eq $name)) {
            $results.Add([pscustomobject]@{ Name=$name; Status='BLOCKED'; Detail='Não executado porque Set-Acl foi negado antes deste estágio ou não havia identidade secundária comprovável.' })
        }
    }
    $cleanupStatus = if ($evidence.Cleanup -eq 'COMPLETE') { 'PASS' } else { 'FAIL' }
    $results.Add([pscustomobject]@{ Name='Limpeza exclusiva dos artefatos UUID do teste'; Status=$cleanupStatus; Detail="Cleanup=$($evidence.Cleanup); nenhum caminho externo ao diretório temporário UUID foi alvo." })
    try { Write-MarkdownReport -Path $ReportPath }
    catch { Write-Error 'Unable to write sanitized NTFS evidence report.'; exit 2 }
}

$results | Format-Table -AutoSize
$hasFailure = @($results | Where-Object Status -eq 'FAIL').Count -gt 0
$hasBlock = @($results | Where-Object Status -eq 'BLOCKED').Count -gt 0
if ($evidence.Cleanup -ne 'COMPLETE') { Write-Error 'NTFS test cleanup incomplete; inspect only the UUID-scoped temporary lab.'; exit 2 }
if ($hasFailure) { exit 1 }
if ($hasBlock) { exit 3 }
exit 0
