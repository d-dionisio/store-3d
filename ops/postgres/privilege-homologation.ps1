[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [ValidateSet('Plan', 'CreateEnvironment', 'ValidateCreated', 'Validate', 'ValidateOwned', 'ProvisionRoles', 'Destroy')]
    [string]$Action,
    [string]$RunId,
    [switch]$ConfirmDisposableEnvironment
)

$ErrorActionPreference = 'Stop'
$script:RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
$script:ComposeFile = Join-Path $script:RepoRoot 'compose.privilege-homologation.yaml'
$script:StateRoot = Join-Path $env:LOCALAPPDATA 'Formo3D\privilege-homologation'
$script:AuthorizedDockerContext = 'desktop-linux'
$script:AuthorizedDockerEndpoint = 'npipe:////./pipe/dockerDesktopLinuxEngine'
$script:PlanAuthorizationRunVariable = 'PRIVILEGE_HOMOLOGATION_AUTHORIZED_PLAN_RUN_ID'
$script:PlanAuthorizationDigestVariable = 'PRIVILEGE_HOMOLOGATION_AUTHORIZED_PLAN_SHA256'
$script:ProvisioningSecurityModule = Join-Path $PSScriptRoot 'PrivilegeHomologationProvisioning.psm1'
if (-not (Test-Path -LiteralPath $script:ProvisioningSecurityModule -PathType Leaf)) { throw 'Provisioning security module is unavailable.' }
Import-Module -Name $script:ProvisioningSecurityModule -Force -ErrorAction Stop
$script:RoleSecrets = [ordered]@{
    formo3d_migrator = 'PRIVILEGE_HOMOLOGATION_MIGRATOR_PASSWORD_FILE'
    formo3d_api = 'PRIVILEGE_HOMOLOGATION_API_PASSWORD_FILE'
    formo3d_payment_api = 'PRIVILEGE_HOMOLOGATION_PAYMENT_API_PASSWORD_FILE'
    formo3d_webhook_ingress = 'PRIVILEGE_HOMOLOGATION_WEBHOOK_INGRESS_PASSWORD_FILE'
    formo3d_payment_worker = 'PRIVILEGE_HOMOLOGATION_PAYMENT_WORKER_PASSWORD_FILE'
    formo3d_email_worker = 'PRIVILEGE_HOMOLOGATION_EMAIL_WORKER_PASSWORD_FILE'
    formo3d_integration_test = 'PRIVILEGE_HOMOLOGATION_INTEGRATION_PASSWORD_FILE'
}

function Invoke-DockerProcess {
    param([string[]]$Arguments, [string]$InputText)
    $start = [System.Diagnostics.ProcessStartInfo]::new()
    $start.FileName = 'docker'
    $start.UseShellExecute = $false
    $start.RedirectStandardOutput = $true
    $start.RedirectStandardError = $true
    $start.RedirectStandardInput = $true
    foreach ($argument in $Arguments) { [void]$start.ArgumentList.Add($argument) }
    $process = [System.Diagnostics.Process]::new()
    $process.StartInfo = $start
    if (-not $process.Start()) { throw 'Docker command could not be started.' }
    $stdoutTask = $process.StandardOutput.ReadToEndAsync()
    $stderrTask = $process.StandardError.ReadToEndAsync()
    if ($null -ne $InputText) { $process.StandardInput.Write($InputText) }
    $process.StandardInput.Close()
    $process.WaitForExit()
    $stdout = $stdoutTask.GetAwaiter().GetResult()
    $null = $stderrTask.GetAwaiter().GetResult()
    if ($process.ExitCode -ne 0) { throw 'Docker operation failed; output suppressed to avoid leaking operational data.' }
    return $stdout.Trim()
}

function Get-AuthorizedDockerEndpoint {
    $environment = [Environment]::GetEnvironmentVariables('Process')
    Assert-PrivilegeHomologationDockerEnvironment -EnvironmentTable $environment
    $prefix = @(Get-PrivilegeHomologationDockerPrefix)
    $inspect = Invoke-DockerProcess ($prefix + @('context', 'inspect', '--format', '{{.Endpoints.docker.Host}}', $script:AuthorizedDockerContext)) $null
    Assert-PrivilegeHomologationDockerEndpoint -Endpoint $inspect
    return $inspect
}

function Invoke-Docker {
    param([string[]]$Arguments, [string]$InputText)
    $null = Get-AuthorizedDockerEndpoint
    return Invoke-DockerProcess (@(Get-PrivilegeHomologationDockerPrefix) + $Arguments) $InputText
}

function Assert-LocalDockerContext {
    $environment = [Environment]::GetEnvironmentVariables('Process')
    Assert-PrivilegeHomologationDockerEnvironment -EnvironmentTable $environment
    $prefix = @(Get-PrivilegeHomologationDockerPrefix)
    $context = Invoke-DockerProcess ($prefix + @('context', 'show')) $null
    if ($context -ne $script:AuthorizedDockerContext) { throw 'Docker context must be desktop-linux.' }
    $null = Get-AuthorizedDockerEndpoint
}

function Set-ComposeEnvironment {
    param($Plan, [string]$BootstrapFile)
    $env:PRIVILEGE_HOMOLOGATION_RUN_ID = $Plan.RunId
    $env:PRIVILEGE_HOMOLOGATION_CONTAINER_NAME = $Plan.Container
    $env:PRIVILEGE_HOMOLOGATION_VOLUME_NAME = $Plan.Volume
    $env:PRIVILEGE_HOMOLOGATION_NETWORK_NAME = $Plan.Network
    $env:PRIVILEGE_HOMOLOGATION_PORT = [string]$Plan.Port
    $env:PRIVILEGE_HOMOLOGATION_BOOTSTRAP_PASSWORD_FILE = $BootstrapFile
}

function Invoke-Compose {
    param($Plan, [string]$BootstrapFile, [string[]]$Arguments, [string]$InputText, [AllowNull()][string]$PsqlPassword)
    $names = @('PRIVILEGE_HOMOLOGATION_RUN_ID','PRIVILEGE_HOMOLOGATION_CONTAINER_NAME','PRIVILEGE_HOMOLOGATION_VOLUME_NAME',
        'PRIVILEGE_HOMOLOGATION_NETWORK_NAME','PRIVILEGE_HOMOLOGATION_PORT','PRIVILEGE_HOMOLOGATION_BOOTSTRAP_PASSWORD_FILE')
    $previous = @{}
    foreach ($name in $names) { $previous[$name] = [Environment]::GetEnvironmentVariable($name, 'Process') }
    $previousPGPassword = [Environment]::GetEnvironmentVariable('PGPASSWORD', 'Process')
    try {
        Set-ComposeEnvironment $Plan $BootstrapFile
        $composeArguments = @($Arguments)
        $psqlIndex = [Array]::IndexOf([string[]]$composeArguments, 'psql')
        if ($psqlIndex -ge 0) {
            # Do not inherit libpq routing/service/password settings from the container.
            $execIndex = [Array]::IndexOf([string[]]$composeArguments, 'exec')
            if ($execIndex -lt 0) { throw 'psql is permitted only through docker compose exec.' }
            $psqlIsolationDefaults = @(Assert-PrivilegeHomologationPsqlIsolation ([Environment]::GetEnvironmentVariables('Process')))
            $composeArguments = @($composeArguments[0..($execIndex + 1)]) + $psqlIsolationDefaults + @($composeArguments[($execIndex + 2)..($composeArguments.Count - 1)])
            if ($null -eq $PsqlPassword) { [Environment]::SetEnvironmentVariable('PGPASSWORD', '', 'Process') }
            else { [Environment]::SetEnvironmentVariable('PGPASSWORD', $PsqlPassword, 'Process') }
            $psqlIndex = [Array]::IndexOf([string[]]$composeArguments, 'psql')
            $psqlArgs = @($composeArguments[($psqlIndex + 1)..($composeArguments.Count - 1)])
            $hasHost = $psqlArgs -contains '-h' -or $psqlArgs -contains '--host' -or @($psqlArgs | Where-Object { $_ -like '--host=*' }).Count -gt 0
            $defaults = @('-u','PGSERVICE','-u','PGHOSTADDR','psql')
            if (-not $hasHost) { $defaults += @('-h','/var/run/postgresql') }
            if ($psqlArgs -notcontains '-p' -and $psqlArgs -notcontains '--port' -and @($psqlArgs | Where-Object { $_ -like '--port=*' }).Count -eq 0) { $defaults += @('-p','5432') }
            if ($psqlArgs -notcontains '-w' -and $psqlArgs -notcontains '--no-password') { $defaults += '-w' }
            $composeArguments = @($composeArguments[0..($psqlIndex - 1)]) + $defaults + $psqlArgs
        }
        $all = @('compose', '--project-name', ('f3dpriv-' + $Plan.RunId.Replace('-', '')), '--file', $script:ComposeFile) + $composeArguments
        return Invoke-Docker $all $InputText
    } finally {
        foreach ($name in $names) { [Environment]::SetEnvironmentVariable($name, $previous[$name], 'Process') }
        [Environment]::SetEnvironmentVariable('PGPASSWORD', $previousPGPassword, 'Process')
    }
}

function Get-Labels {
    param([ValidateSet('container', 'volume', 'network')][string]$Kind, [string]$Name)
    switch ($Kind) {
        'container' { $listArgs = @('container', 'ls', '--all', '--format', '{{.Names}}'); $inspectArgs = @('container', 'inspect', '--format', '{{json .Config.Labels}}', $Name) }
        'volume' { $listArgs = @('volume', 'ls', '--format', '{{.Name}}'); $inspectArgs = @('volume', 'inspect', '--format', '{{json .Labels}}', $Name) }
        'network' { $listArgs = @('network', 'ls', '--format', '{{.Name}}'); $inspectArgs = @('network', 'inspect', '--format', '{{json .Labels}}', $Name) }
    }
    $names = Invoke-Docker $listArgs $null
    if (($names -split "`r?`n") -notcontains $Name) { return $null }
    $json = Invoke-Docker $inspectArgs $null
    $labels = $json | ConvertFrom-Json -AsHashtable
    if ($null -eq $labels) { return @{} }
    return $labels
}

function Assert-ResourceAbsent {
    param([ValidateSet('container', 'volume', 'network')][string]$Kind, [string]$Name)
    if ($null -ne (Get-Labels $Kind $Name)) { throw "Refusing pre-existing Docker $Kind resource." }
}

function Assert-PortFree {
    param([Parameter(Mandatory)][ValidateRange(1024,65535)][int]$Port)
    $listener = [System.Net.Sockets.TcpListener]::new([System.Net.IPAddress]::Loopback, $Port)
    try { $listener.Start() } catch { throw 'The UUID-run PostgreSQL loopback port is occupied; refusing reuse.' }
    finally { $listener.Stop() }
}

function Get-AvailableRunPort {
    $rng = [System.Security.Cryptography.RandomNumberGenerator]::Create()
    try {
        $bytes = [byte[]]::new(4)
        for ($attempt = 0; $attempt -lt 128; $attempt++) {
            $rng.GetBytes($bytes)
            $port = 55000 + ([BitConverter]::ToUInt32($bytes, 0) % 10000)
            try { Assert-PortFree -Port $port; return [int]$port } catch { continue }
        }
    } finally { $rng.Dispose() }
    throw 'Could not find a free loopback port for this UUID run.'
}


function Read-SecretFile {
    param(
        [Parameter(Mandatory)]
        [string]$EnvironmentName,

        [switch]$Bootstrap
    )

    $path = [Environment]::GetEnvironmentVariable(
        $EnvironmentName,
        'Process'
    )

    if ([string]::IsNullOrWhiteSpace($path)) {
        throw "$EnvironmentName is not configured in Process scope."
    }

    $resolved = [System.IO.Path]::GetFullPath($path)

    if (-not (Test-Path -LiteralPath $resolved -PathType Leaf)) {
        throw "$EnvironmentName does not identify an existing file."
    }

    $repoPrefix = $script:RepoRoot.TrimEnd('\') + '\'

    if ($resolved.StartsWith(
        $repoPrefix,
        [StringComparison]::OrdinalIgnoreCase
    )) {
        throw 'Secret files must remain outside the repository.'
    }

    # Reject reparse points in the entire path.
    $current = $resolved

    while ($current) {
        if (Test-Path -LiteralPath $current) {
            $item = Get-Item -LiteralPath $current -Force

            if (($item.Attributes -band
                [System.IO.FileAttributes]::ReparsePoint) -ne 0) {
                throw 'Secret path contains a reparse point.'
            }
        }

        $parent = [System.IO.Directory]::GetParent($current)

        if ($null -eq $parent) { break }

        $current = $parent.FullName
    }

    $acl = Get-Acl -LiteralPath $resolved

    if (-not $acl.AreAccessRulesProtected) {
        throw 'Secret ACL inheritance must be disabled.'
    }

    $currentSid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value

    if ($acl.GetOwner(
        [System.Security.Principal.SecurityIdentifier]
    ).Value -ne $currentSid) {
        throw 'Secret owner must be the current operator.'
    }

    $expected = @(
        $currentSid,
        'S-1-5-18',
        'S-1-5-32-544'
    )

    $rules = @(
        $acl.GetAccessRules(
            $true,
            $true,
            [System.Security.Principal.SecurityIdentifier]
        )
    )

    $seen = [System.Collections.Generic.HashSet[string]]::new(
        [StringComparer]::OrdinalIgnoreCase
    )

    foreach ($rule in $rules) {
        $sid = $rule.IdentityReference.Value

        if (
            $sid -notin $expected -or
            $rule.AccessControlType -ne
                [System.Security.AccessControl.AccessControlType]::Allow -or
            $rule.IsInherited
        ) {
            throw 'Secret ACL contains an unapproved access rule.'
        }

        $required = [System.Security.AccessControl.FileSystemRights]::FullControl

        if (($rule.FileSystemRights -band $required) -ne $required) {
            throw 'Secret ACL does not grant the required access.'
        }

        if (-not $seen.Add($sid)) {
            throw 'Secret ACL contains duplicate principal entries.'
        }
    }

    if ($seen.Count -ne 3) {
        throw 'Secret ACL must contain exactly three approved principals.'
    }

    foreach ($sid in $expected) {
        if (-not $seen.Contains($sid)) {
            throw 'Secret ACL is missing an approved principal.'
        }
    }

    $value = [System.IO.File]::ReadAllText(
        $resolved,
        [System.Text.UTF8Encoding]::new($false)
    )

    $value = $value.Trim()

    if (
        $value.Length -lt 32 -or
        $value.Length -gt 128 -or
        $value -notmatch '^[A-Za-z0-9_-]+$'
    ) {
        throw "$EnvironmentName has an invalid secret-file format."
    }

    return [pscustomobject]@{
        Path = $resolved
        Value = $value
    }
}

function New-RestrictedStateDirectory {
    if (-not (Test-Path -LiteralPath $script:StateRoot)) {
        [void](New-Item -ItemType Directory -Path $script:StateRoot -Force)
    }
    $acl = [System.Security.AccessControl.DirectorySecurity]::new()
    $acl.SetAccessRuleProtection($true, $false)
    $currentSid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User
    $inherit = [System.Security.AccessControl.InheritanceFlags]::ContainerInherit -bor [System.Security.AccessControl.InheritanceFlags]::ObjectInherit
    $rule = [System.Security.AccessControl.FileSystemAccessRule]::new($currentSid, 'FullControl', $inherit, 'None', 'Allow')
    [void]$acl.AddAccessRule($rule)
    Set-Acl -LiteralPath $script:StateRoot -AclObject $acl
}

function Set-RestrictedManifestAcl {
    param([Parameter(Mandatory)][string]$Path)
    $currentSid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User
    $acl = [System.Security.AccessControl.FileSecurity]::new()
    $acl.SetAccessRuleProtection($true, $false)
    $acl.SetOwner($currentSid)
    $rule = [System.Security.AccessControl.FileSystemAccessRule]::new($currentSid, 'FullControl', 'Allow')
    [void]$acl.AddAccessRule($rule)
    Set-Acl -LiteralPath $Path -AclObject $acl
}

function Assert-RestrictedManifestPath {
    param([Parameter(Mandatory)][string]$Path)
    $currentSid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    foreach ($candidate in @($script:StateRoot, $Path)) {
        $item = Get-Item -LiteralPath $candidate -Force -ErrorAction Stop
        if (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) { throw 'Run manifest path contains a reparse point.' }
        $acl = Get-Acl -LiteralPath $candidate
        if (-not $acl.AreAccessRulesProtected -or $acl.GetOwner([System.Security.Principal.SecurityIdentifier]).Value -ne $currentSid) {
            throw 'Run manifest path must be owned by the current operator with protected ACL inheritance.'
        }
        $rules = @($acl.GetAccessRules($true, $true, [System.Security.Principal.SecurityIdentifier]))
        foreach ($ace in $rules) {
            if ($ace.IdentityReference.Value -ne $currentSid -or $ace.AccessControlType -ne [System.Security.AccessControl.AccessControlType]::Allow) {
                throw 'Run manifest path grants access outside the current operator.'
            }
        }
    }
}

function Save-RunManifest {
    param($Plan)
    New-RestrictedStateDirectory
    $manifest = [pscustomobject]@{
        run_id = $Plan.RunId
        container = $Plan.Container
        volume = $Plan.Volume
        network = $Plan.Network
        database = $Plan.Database
        other_database = $Plan.OtherDatabase
        host = $Plan.Host
        port = $Plan.Port
        image = $Plan.Image
        migration = $Plan.Migration
        server_version_num = $Plan.ServerVersion
        project = 'site-store-3d'
        purpose = 'postgres-privilege-homologation'
        owner = 'privilege-test-harness'
        created_by = 'CreateEnvironment'
    }
    $manifestPath = Join-Path $script:StateRoot ($Plan.RunId + '.json')
    $json = $manifest | ConvertTo-Json
    $stream = [System.IO.File]::Open($manifestPath, [System.IO.FileMode]::CreateNew, [System.IO.FileAccess]::Write, [System.IO.FileShare]::None)
    try {
        $bytes = [System.Text.UTF8Encoding]::new($false).GetBytes($json)
        $stream.Write($bytes, 0, $bytes.Length)
        $stream.Flush($true)
    } finally { $stream.Dispose() }
    Set-RestrictedManifestAcl -Path $manifestPath
    Assert-RestrictedManifestPath -Path $manifestPath
    return $manifestPath
}

function Save-RunPlanManifest {
    param($Plan)
    New-RestrictedStateDirectory
    $manifest = [pscustomobject]@{
        manifest_type = 'authorized-run-plan'
        run_id = $Plan.RunId
        container = $Plan.Container
        volume = $Plan.Volume
        network = $Plan.Network
        database = $Plan.Database
        other_database = $Plan.OtherDatabase
        host = $Plan.Host
        port = $Plan.Port
        image = $Plan.Image
        migration = $Plan.Migration
        server_version_num = $Plan.ServerVersion
        project = 'site-store-3d'
        purpose = 'postgres-privilege-homologation'
        owner = 'privilege-test-harness'
        created_by = 'Plan'
    }
    $manifestPath = Join-Path $script:StateRoot ($Plan.RunId + '.plan.json')
    $json = $manifest | ConvertTo-Json
    $stream = [System.IO.File]::Open($manifestPath, [System.IO.FileMode]::CreateNew, [System.IO.FileAccess]::Write, [System.IO.FileShare]::None)
    try {
        $bytes = [System.Text.UTF8Encoding]::new($false).GetBytes($json)
        $stream.Write($bytes, 0, $bytes.Length)
        $stream.Flush($true)
    } finally { $stream.Dispose() }
    Set-RestrictedManifestAcl -Path $manifestPath
    Assert-RestrictedManifestPath -Path $manifestPath
    return $manifestPath
}

function Assert-RunId {
    if ($RunId -notmatch '^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$') {
        throw 'A UUID v4 run ID is required.'
    }
}

function New-PlanForRun {
    Assert-RunId
    return [pscustomobject]@{
        RunId = $RunId
        Container = 'formo3d-privilege-run-' + $RunId
        Volume = 'formo3d-privilege-volume-' + $RunId
        Network = 'formo3d-privilege-network-' + $RunId
        Database = 'formo3d_privilege_test'; OtherDatabase = 'formo3d_privilege_other_test'
        Host = '127.0.0.1'; Port = (Get-AvailableRunPort); Image = 'postgres:17.6'; Migration = 31; ServerVersion = 170006
    }
}

function Read-RunPlanManifest {
    if ($RunId -notmatch '^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$') { throw 'A UUID v4 run ID is required.' }
    $manifestPath = Join-Path $script:StateRoot ($RunId + '.plan.json')
    if (-not (Test-Path -LiteralPath $manifestPath -PathType Leaf)) { throw 'Authorized run plan manifest was not found.' }
    Assert-RestrictedManifestPath -Path $manifestPath
    $manifest = Get-Content -LiteralPath $manifestPath -Raw | ConvertFrom-Json
    if (@($manifest.PSObject.Properties).Count -ne 16 -or $manifest.manifest_type -cne 'authorized-run-plan' -or
        $manifest.run_id -cne $RunId -or
        $manifest.container -ne ('formo3d-privilege-run-' + $RunId) -or
        $manifest.volume -ne ('formo3d-privilege-volume-' + $RunId) -or
        $manifest.network -ne ('formo3d-privilege-network-' + $RunId) -or
        $manifest.database -ne 'formo3d_privilege_test' -or
        $manifest.other_database -ne 'formo3d_privilege_other_test' -or
        $manifest.host -ne '127.0.0.1' -or $manifest.port -lt 55000 -or $manifest.port -gt 64999 -or
        $manifest.image -ne 'postgres:17.6' -or $manifest.migration -ne 31 -or $manifest.server_version_num -ne 170006 -or
        $manifest.project -ne 'site-store-3d' -or $manifest.purpose -ne 'postgres-privilege-homologation' -or
        $manifest.owner -ne 'privilege-test-harness' -or $manifest.created_by -ne 'Plan') {
        throw 'Run plan manifest identity or endpoint mismatch.'
    }
    $authorizedRun = [Environment]::GetEnvironmentVariable($script:PlanAuthorizationRunVariable, 'Process')
    $authorizedDigest = [Environment]::GetEnvironmentVariable($script:PlanAuthorizationDigestVariable, 'Process')
    $actualDigest = (Get-FileHash -LiteralPath $manifestPath -Algorithm SHA256 -ErrorAction Stop).Hash.ToLowerInvariant()
    if ($authorizedRun -cne $RunId -or $authorizedDigest -cne $actualDigest) { throw 'Run plan manifest is not bound to the Plan action in this PowerShell process.' }
    return $manifest
}

function ConvertFrom-RunManifestPlan($manifest) {
    return [pscustomobject]@{ RunId=$manifest.run_id; Container=$manifest.container; Volume=$manifest.volume; Network=$manifest.network; Database=$manifest.database; OtherDatabase=$manifest.other_database; Host=$manifest.host; Port=[int]$manifest.port; Image=$manifest.image; Migration=[int]$manifest.migration; ServerVersion=[int]$manifest.server_version_num }
}

function Get-PlanForRun {
    Assert-RunId
    return ConvertFrom-RunManifestPlan (Read-RunManifest)
}

function Invoke-Validate {
    if (-not (Get-Command docker -ErrorAction SilentlyContinue)) { throw 'Docker CLI is unavailable.' }
    Assert-LocalDockerContext
    $null = Invoke-Docker @('info', '--format', '{{.ServerVersion}}') $null
    if ([string]::IsNullOrWhiteSpace($RunId)) { throw 'Validate requires the executor run UUID.' }
    $manifestPath = Join-Path $script:StateRoot ($RunId + '.json')
    if (-not (Test-Path -LiteralPath $manifestPath -PathType Leaf)) {
        $planManifestPath = Join-Path $script:StateRoot ($RunId + '.plan.json')
        if (Test-Path -LiteralPath $planManifestPath -PathType Leaf) {
            $plan = ConvertFrom-RunManifestPlan (Read-RunPlanManifest)
        } else {
            $plan = New-PlanForRun
        }
        Assert-ResourceAbsent container $plan.Container
        Assert-ResourceAbsent volume $plan.Volume
        Assert-ResourceAbsent network $plan.Network
        Assert-PortFree -Port $plan.Port
        Write-Output ('validated=planned;run_id=' + $RunId + ';candidate_port=' + $plan.Port)
        return
    }
    $manifest = Read-RunManifest
    $plan = [pscustomobject]@{ RunId=$manifest.run_id; Container=$manifest.container; Volume=$manifest.volume; Network=$manifest.network; Database=$manifest.database; OtherDatabase=$manifest.other_database; Host=$manifest.host; Port=$manifest.port; Image=$manifest.image; Migration=$manifest.migration; ServerVersion=$manifest.server_version_num }
    Assert-OwnedLabels $plan
    $health = Invoke-Docker @('container','inspect','--format','{{.State.Health.Status}}',$plan.Container) $null
    if ($health -ne 'healthy') { throw 'Disposable PostgreSQL is not healthy.' }
    Assert-AllOwnedResourcesExist $plan
    Assert-CreatedContainerDescriptor $plan
    $bootstrap = Read-SecretFile 'PRIVILEGE_HOMOLOGATION_BOOTSTRAP_PASSWORD_FILE' -Bootstrap
    try {
        $readySql = "SET search_path=public; SELECT current_database()||'|'||current_user||'|'||session_user||'|'||current_setting('server_version_num')||'|'||(SELECT version::text||'|'||dirty::text FROM public.schema_migrations)||'|'||current_schema()||'|'||current_setting('search_path')"
        $ready = Invoke-Compose $plan $bootstrap.Path @('exec','--no-TTY','postgres','psql','-X','-qAt','-v','ON_ERROR_STOP=1','-U','formo3d_privilege_admin','-d','formo3d_privilege_test','-c',$readySql) $null
        if ($ready -ne 'formo3d_privilege_test|formo3d_privilege_admin|formo3d_privilege_admin|170006|31|false|public|public') { throw 'Prepared PostgreSQL identity or migration state is not approved.' }
        Write-Output ('validated=prepared;run_id=' + $RunId + ';migration=31;dirty=false;postgres=17.6')
    } finally { $bootstrap.Value = $null }
}

function Invoke-ValidateCreated {
	if (-not (Get-Command docker -ErrorAction SilentlyContinue)) { throw 'Docker CLI is unavailable.' }
	Assert-LocalDockerContext
	$null = Invoke-Docker @('info','--format','{{.ServerVersion}}') $null
	$null = Read-RunManifest
	$plan = Get-PlanForRun
	Assert-AllOwnedResourcesExist $plan
	Assert-CreatedContainerDescriptor $plan
	$bootstrap = Read-SecretFile 'PRIVILEGE_HOMOLOGATION_BOOTSTRAP_PASSWORD_FILE' -Bootstrap
	try {
		$sql = 'SELECT current_database() || ''|'' || current_user || ''|'' || session_user || ''|'' || current_setting(''server_version_num'')'
		$ready = Invoke-Compose $plan $bootstrap.Path @('exec','--no-TTY','postgres','psql','-X','-qAt','-v','ON_ERROR_STOP=1','-U','formo3d_privilege_admin','-d',$plan.Database,'-c',$sql) $null
		if ($ready -ne 'formo3d_privilege_test|formo3d_privilege_admin|formo3d_privilege_admin|170006') { throw 'Created PostgreSQL database, setup identity, or version did not match the approved target.' }
		Write-Output ('validated=container-only;run_id=' + $RunId + ';migration=not_initialized;schema=not_initialized')
	} finally { $bootstrap.Value = $null }
}

function Invoke-ValidateOwned {
    if (-not (Get-Command docker -ErrorAction SilentlyContinue)) { throw 'Docker CLI is unavailable.' }
    Assert-LocalDockerContext
    $null = Invoke-Docker @('info', '--format', '{{.ServerVersion}}') $null
    $manifest = Read-RunManifest
    $plan = [pscustomobject]@{ RunId=$manifest.run_id; Container=$manifest.container; Volume=$manifest.volume; Network=$manifest.network; Database=$manifest.database; OtherDatabase=$manifest.other_database; Host=$manifest.host; Port=$manifest.port; Image=$manifest.image; Migration=$manifest.migration; ServerVersion=$manifest.server_version_num }
    Assert-AllOwnedResourcesExist $plan
    Assert-CreatedContainerDescriptor $plan
    Write-Output ('validated=owned;run_id=' + $RunId)
}

function Read-RunManifest {
    if ($RunId -notmatch '^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$') { throw 'Destroy requires a valid UUID v4 run ID.' }
    $manifestPath = Join-Path $script:StateRoot ($RunId + '.json')
    if (-not (Test-Path -LiteralPath $manifestPath -PathType Leaf)) { throw 'Owned run manifest was not found.' }
    Assert-RestrictedManifestPath -Path $manifestPath
    $manifest = Get-Content -LiteralPath $manifestPath -Raw | ConvertFrom-Json
    if (@($manifest.PSObject.Properties).Count -ne 15 -or $manifest.run_id -cne $RunId -or
        $manifest.container -ne ('formo3d-privilege-run-' + $RunId) -or
        $manifest.volume -ne ('formo3d-privilege-volume-' + $RunId) -or
        $manifest.network -ne ('formo3d-privilege-network-' + $RunId) -or
        $manifest.database -ne 'formo3d_privilege_test' -or
        $manifest.other_database -ne 'formo3d_privilege_other_test' -or
        $manifest.host -ne '127.0.0.1' -or $manifest.port -lt 55000 -or $manifest.port -gt 64999 -or
        $manifest.image -ne 'postgres:17.6' -or $manifest.migration -ne 31 -or $manifest.server_version_num -ne 170006 -or
        $manifest.project -ne 'site-store-3d' -or $manifest.purpose -ne 'postgres-privilege-homologation' -or $manifest.owner -ne 'privilege-test-harness' -or $manifest.created_by -ne 'CreateEnvironment') {
        throw 'Run manifest identity or target mismatch.'
    }
    return $manifest
}

function Assert-OwnedLabels {
    param($Plan)
    foreach ($entry in @(
        @{ Kind = 'container'; Name = $Plan.Container; LabelKind = 'postgres-container' },
        @{ Kind = 'volume'; Name = $Plan.Volume; LabelKind = 'postgres-volume' },
        @{ Kind = 'network'; Name = $Plan.Network; LabelKind = 'postgres-network' }
    )) {
        $labels = Get-Labels $entry.Kind $entry.Name
        if ($null -eq $labels) { continue }
        if ($labels['com.formo3d.privilege-test.run-id'] -ne $Plan.RunId -or
            $labels['com.formo3d.privilege-test.resource-kind'] -ne $entry.LabelKind -or
            $labels['com.formo3d.project'] -ne 'site-store-3d' -or
            $labels['com.formo3d.purpose'] -ne 'postgres-privilege-homologation' -or
            $labels['com.formo3d.owner'] -ne 'privilege-test-harness' -or
            $labels['com.formo3d.created-by'] -ne 'CreateEnvironment') {
            throw 'A named Docker resource has missing or mismatched ownership labels; refusing all cleanup.'
        }
    }
}

function Assert-AllOwnedResourcesExist {
    param($Plan)
    Assert-OwnedLabels $Plan
    foreach ($entry in @(@('container',$Plan.Container),@('volume',$Plan.Volume),@('network',$Plan.Network))) {
        if ($null -eq (Get-Labels $entry[0] $entry[1])) { throw 'A UUID-owned Docker resource is missing.' }
    }
}

function Assert-CreatedContainerDescriptor {
    param($Plan, [switch]$ForDestroy)
    $format = '{{.Config.Image}}|{{json .Config.Labels}}|{{json .NetworkSettings.Ports}}|{{json .Mounts}}|{{json .NetworkSettings.Networks}}|{{.State.Status}}|{{.State.Health.Status}}'
    $raw = Invoke-Docker @('container','inspect','--format',$format,$Plan.Container) $null
    $parts = $raw -split '\|', 7
    if ($parts.Count -ne 7 -or $parts[0] -ne $Plan.Image) { throw 'Created container image does not match the approved run.' }
    if (-not $ForDestroy -and ($parts[5] -ne 'running' -or $parts[6] -ne 'healthy')) { throw 'Created container state or health check is not approved.' }
    $labels = $parts[1] | ConvertFrom-Json -AsHashtable
    $containerLabels = $labels
    foreach ($pair in @(@('com.formo3d.privilege-test.run-id',$Plan.RunId),@('com.formo3d.privilege-test.resource-kind','postgres-container'),@('com.formo3d.project','site-store-3d'),@('com.formo3d.purpose','postgres-privilege-homologation'),@('com.formo3d.owner','privilege-test-harness'),@('com.formo3d.created-by','CreateEnvironment'),@('com.formo3d.database',$Plan.Database),@('com.formo3d.host-port',[string]$Plan.Port))) {
        if ($labels[$pair[0]] -ne $pair[1]) { throw 'Created container ownership labels do not match the run manifest.' }
    }
    $ports = $parts[2] | ConvertFrom-Json
    $allBindings = @($ports.PSObject.Properties | ForEach-Object { @($_.Value) })
    $binding = @($ports.'5432/tcp') | Where-Object { $_.HostIp -eq $Plan.Host -and $_.HostPort -eq [string]$Plan.Port }
    if ($allBindings.Count -ne 1 -or $binding.Count -ne 1) { throw 'Created container must publish only the approved loopback port.' }
    $mounts = @($parts[3] | ConvertFrom-Json)
    if (@($mounts | Where-Object { $_.Type -eq 'volume' -and $_.Name -eq $Plan.Volume -and $_.Destination -eq '/var/lib/postgresql/data' }).Count -ne 1) { throw 'Created container does not mount its UUID-owned volume.' }
    $networks = $parts[4] | ConvertFrom-Json
    $attachedNetworks = @($networks.PSObject.Properties.Name)
    if ($attachedNetworks.Count -ne 1 -or $attachedNetworks[0] -ne $Plan.Network) { throw 'Created container is not attached exclusively to its UUID-owned network.' }
    $labels = Get-Labels volume $Plan.Volume
    if ($labels['com.formo3d.privilege-test.run-id'] -ne $Plan.RunId -or $labels['com.formo3d.privilege-test.resource-kind'] -ne 'postgres-volume' -or $labels['com.formo3d.project'] -ne 'site-store-3d' -or $labels['com.formo3d.purpose'] -ne 'postgres-privilege-homologation' -or $labels['com.formo3d.owner'] -ne 'privilege-test-harness' -or $labels['com.formo3d.created-by'] -ne 'CreateEnvironment') { throw 'Created volume labels do not match the run manifest.' }
    $labels = Get-Labels network $Plan.Network
    if ($labels['com.formo3d.privilege-test.run-id'] -ne $Plan.RunId -or $labels['com.formo3d.privilege-test.resource-kind'] -ne 'postgres-network' -or $labels['com.formo3d.project'] -ne 'site-store-3d' -or $labels['com.formo3d.purpose'] -ne 'postgres-privilege-homologation' -or $labels['com.formo3d.owner'] -ne 'privilege-test-harness' -or $labels['com.formo3d.created-by'] -ne 'CreateEnvironment') { throw 'Created network labels do not match the run manifest.' }
    $networkEndpointsJson = Invoke-Docker @('network','inspect','--format','{{json .Containers}}',$Plan.Network) $null
    $networkEndpoints = $networkEndpointsJson | ConvertFrom-Json -AsHashtable
    if ($null -eq $networkEndpoints -or $networkEndpoints.Count -ne 1 -or @($networkEndpoints.Values | Where-Object { $_.Name -eq $Plan.Container }).Count -ne 1) {
        throw 'UUID-owned network is not exclusive to its provisioned PostgreSQL container.'
    }
    $allContainerIdsText = Invoke-Docker @('container','ls','--all','--quiet') $null
    $allContainerIds = @($allContainerIdsText -split "`r?`n" | Where-Object { $_ })
    foreach ($containerId in $allContainerIds) {
        $mountInfo = Invoke-Docker @('container','inspect','--format','{{.Name}}|{{json .Mounts}}',$containerId) $null
        $mountParts = $mountInfo -split '\|', 2
        if ($mountParts.Count -ne 2) { throw 'Could not validate exclusive volume ownership across local containers.' }
        $otherMounts = @($mountParts[1] | ConvertFrom-Json)
        if (@($otherMounts | Where-Object { $_.Type -eq 'volume' -and $_.Name -eq $Plan.Volume }).Count -gt 0 -and $mountParts[0].TrimStart('/') -ne $Plan.Container) {
            throw 'UUID-owned PostgreSQL volume is referenced by another container.'
        }
    }
    if (-not $ForDestroy) {
        $manifest = Read-RunManifest
        $volumeLabels = Get-Labels volume $Plan.Volume
        $networkLabels = Get-Labels network $Plan.Network
        $null = Assert-PrivilegeHomologationRunAuthorization -Plan $Plan -Manifest $manifest -ContainerLabels $containerLabels -VolumeLabels $volumeLabels -NetworkLabels $networkLabels -ContainerImage $parts[0] -ContainerState $parts[5] -Health $parts[6] -PublishedHost $binding[0].HostIp -PublishedPort ([int]$binding[0].HostPort) -PublishedDatabase $containerLabels['com.formo3d.database']
    }
}

function Invoke-CreateEnvironment {
    if (-not $ConfirmDisposableEnvironment) { throw 'CreateEnvironment requires -ConfirmDisposableEnvironment.' }
    if (-not (Get-Command docker -ErrorAction SilentlyContinue)) { throw 'Docker CLI is unavailable.' }
    Assert-LocalDockerContext
    $null = Invoke-Docker @('info','--format','{{.ServerVersion}}') $null
    $manifestPath = Join-Path $script:StateRoot ($RunId + '.json')
    if (Test-Path -LiteralPath $manifestPath) { throw 'A run manifest already exists; CreateEnvironment never reuses an earlier run.' }
    $planManifest = Read-RunPlanManifest
    $plan = ConvertFrom-RunManifestPlan $planManifest
    Assert-ResourceAbsent container $plan.Container
    Assert-ResourceAbsent volume $plan.Volume
    Assert-ResourceAbsent network $plan.Network
    Assert-PortFree -Port $plan.Port
    $bootstrap = Read-SecretFile 'PRIVILEGE_HOMOLOGATION_BOOTSTRAP_PASSWORD_FILE' -Bootstrap
    try {
        $manifestPath = Save-RunManifest $plan
        $labels = @('--label',('com.formo3d.privilege-test.run-id=' + $RunId),'--label','com.formo3d.privilege-test.resource-kind=postgres-volume','--label','com.formo3d.project=site-store-3d','--label','com.formo3d.purpose=postgres-privilege-homologation','--label','com.formo3d.owner=privilege-test-harness','--label','com.formo3d.created-by=CreateEnvironment')
        $null = Invoke-Docker (@('volume','create','--name',$plan.Volume) + $labels) $null
        $null = Invoke-Compose $plan $bootstrap.Path @('up','--detach','--no-recreate') $null
        $deadline = [DateTime]::UtcNow.AddMinutes(2)
        do {
            $health = Invoke-Docker @('container','inspect','--format','{{.State.Health.Status}}',$plan.Container) $null
            if ($health -eq 'healthy') { break }
            if ([DateTime]::UtcNow -gt $deadline) { throw 'Disposable PostgreSQL health check timed out.' }
            Start-Sleep -Seconds 2
        } while ($true)
        Assert-CreatedContainerDescriptor $plan
        $sql = 'SELECT current_database() || ''|'' || current_user || ''|'' || session_user || ''|'' || current_setting(''server_version_num'')'
        $ready = Invoke-Compose $plan $bootstrap.Path @('exec','--no-TTY','postgres','psql','-X','-qAt','-v','ON_ERROR_STOP=1','-U','formo3d_privilege_admin','-d',$plan.Database,'-c',$sql) $null
        if ($ready -ne 'formo3d_privilege_test|formo3d_privilege_admin|formo3d_privilege_admin|170006') { throw 'Created PostgreSQL database, setup identity, or version did not match the approved target.' }
        Write-Output ('created=container_and_empty_volume;run_id=' + $RunId + ';target=127.0.0.1:' + $plan.Port + '/formo3d_privilege_test;image=postgres:17.6;schema_initialized=false;migrations_applied=false')
        Write-Output ('manifest=' + $manifestPath)
        [Environment]::SetEnvironmentVariable($script:PlanAuthorizationRunVariable, $null, 'Process')
        [Environment]::SetEnvironmentVariable($script:PlanAuthorizationDigestVariable, $null, 'Process')
    } catch {
        Write-Error 'Environment creation failed. Any resources created were retained for explicit inspection; no schema or migrations were initialized.'
        throw
    } finally { if ($null -ne $bootstrap) { $bootstrap.Value = $null } }
}

function Remove-OwnedRun {
    param($Plan)
    Assert-OwnedLabels $Plan
    $containerLabels = Get-Labels container $Plan.Container
    if ($null -ne $containerLabels) { Assert-CreatedContainerDescriptor $Plan -ForDestroy }
    if ($null -ne $containerLabels) { $null = Invoke-Docker @('container', 'rm', '--force', $Plan.Container) $null }
    $networkLabels = Get-Labels network $Plan.Network
    if ($null -ne $networkLabels) { $null = Invoke-Docker @('network', 'rm', $Plan.Network) $null }
    $volumeLabels = Get-Labels volume $Plan.Volume
    if ($null -ne $volumeLabels) { $null = Invoke-Docker @('volume', 'rm', $Plan.Volume) $null }
    $manifestPath = Join-Path $script:StateRoot ($Plan.RunId + '.json')
    if (Test-Path -LiteralPath $manifestPath -PathType Leaf) { Remove-Item -LiteralPath $manifestPath }
    $planManifestPath = Join-Path $script:StateRoot ($Plan.RunId + '.plan.json')
    if (Test-Path -LiteralPath $planManifestPath -PathType Leaf) { Remove-Item -LiteralPath $planManifestPath }
    if ([Environment]::GetEnvironmentVariable($script:PlanAuthorizationRunVariable, 'Process') -ceq $Plan.RunId) {
        [Environment]::SetEnvironmentVariable($script:PlanAuthorizationRunVariable, $null, 'Process')
        [Environment]::SetEnvironmentVariable($script:PlanAuthorizationDigestVariable, $null, 'Process')
    }
}

function Get-RoleInventorySnapshot {
    param($Plan, [string]$BootstrapFile)
    $roleSql = @'
SELECT rolname, rolcanlogin::text, rolsuper::text, rolcreatedb::text,
       rolcreaterole::text, rolreplication::text, rolbypassrls::text,
       rolinherit::text, rolconnlimit::text, (rolvaliduntil IS NULL)::text, (rolconfig IS NULL)::text
  FROM pg_catalog.pg_roles
 WHERE rolname IN ('formo3d_owner','formo3d_migrator','formo3d_api','formo3d_payment_api',
                   'formo3d_webhook_ingress','formo3d_payment_worker','formo3d_email_worker','formo3d_integration_test')
 ORDER BY rolname;
'@
    $membershipSql = @'
SELECT granted.rolname, member.rolname, m.admin_option::text, m.inherit_option::text, m.set_option::text
  FROM pg_catalog.pg_auth_members AS m
  JOIN pg_catalog.pg_roles AS granted ON granted.oid = m.roleid
  JOIN pg_catalog.pg_roles AS member ON member.oid = m.member
 WHERE granted.rolname IN ('formo3d_owner','formo3d_migrator','formo3d_api','formo3d_payment_api',
                           'formo3d_webhook_ingress','formo3d_payment_worker','formo3d_email_worker','formo3d_integration_test')
    OR member.rolname IN ('formo3d_owner','formo3d_migrator','formo3d_api','formo3d_payment_api',
                          'formo3d_webhook_ingress','formo3d_payment_worker','formo3d_email_worker','formo3d_integration_test')
 ORDER BY granted.rolname, member.rolname;
'@
    $base = @('exec','--no-TTY','postgres','psql','-X','-qAt','-F','|','-v','ON_ERROR_STOP=1','-U','formo3d_privilege_admin','-d','postgres')
    $roles = Invoke-Compose $Plan $BootstrapFile ($base + @('-c',$roleSql)) $null
    $memberships = Invoke-Compose $Plan $BootstrapFile ($base + @('-c',$membershipSql)) $null
    $settingsSql = @'
SELECT count(*)::text
  FROM pg_catalog.pg_db_role_setting AS s
 WHERE (s.setrole <> 0 AND s.setrole IN (
           SELECT oid FROM pg_catalog.pg_roles
            WHERE rolname IN ('formo3d_owner','formo3d_migrator','formo3d_api','formo3d_payment_api',
                              'formo3d_webhook_ingress','formo3d_payment_worker','formo3d_email_worker','formo3d_integration_test')))
    OR (s.setrole = 0 AND (s.setdatabase = 0 OR s.setdatabase = (
           SELECT oid FROM pg_catalog.pg_database WHERE datname = 'formo3d_privilege_test')));
'@
    $roleSettings = Invoke-Compose $Plan $BootstrapFile ($base + @('-c',$settingsSql)) $null
    return [pscustomobject]@{
        RoleRows = @($roles -split "`r?`n" | Where-Object { $_ })
        MembershipRows = @($memberships -split "`r?`n" | Where-Object { $_ })
        RoleSettingsCount = $roleSettings
    }
}

function Assert-PrivilegeHomologationDatabaseIdentity {
    param($Plan, [string]$BootstrapFile)
    $clusterSql = "SELECT current_database()||'|'||session_user||'|'||current_user||'|'||current_setting('server_version_num')||'|'||(SELECT rolsuper::text FROM pg_catalog.pg_roles WHERE rolname=session_user)"
    $clusterIdentity = Invoke-Compose $Plan $BootstrapFile @('exec','--no-TTY','postgres','psql','-X','-qAt','-v','ON_ERROR_STOP=1','-U','formo3d_privilege_admin','-d','postgres','-c',$clusterSql) $null
    if ($clusterIdentity -ne 'postgres|formo3d_privilege_admin|formo3d_privilege_admin|170006|true') { throw 'Cluster setup identity or PostgreSQL version is not approved.' }

    $databaseSql = @'
SELECT current_database()||'|'||session_user||'|'||current_user||'|'||current_setting('server_version_num')||'|'||
       (pg_catalog.to_regclass('public.schema_migrations') IS NULL)::text||'|'||
       (SELECT count(*)::text FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
         WHERE n.nspname='public' AND c.relkind IN ('r','p','v','m','S','f'))||'|'||
       (SELECT count(*)::text FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname='public');
'@
    $databaseIdentity = Invoke-Compose $Plan $BootstrapFile @('exec','--no-TTY','postgres','psql','-X','-qAt','-v','ON_ERROR_STOP=1','-U','formo3d_privilege_admin','-d',$Plan.Database,'-c',$databaseSql) $null
    if ($databaseIdentity -ne 'formo3d_privilege_test|formo3d_privilege_admin|formo3d_privilege_admin|170006|true|0|0') {
        throw 'Target database identity, version, or uninitialized-schema state is not approved.'
    }
}

function Assert-RunHbaAndLoopbackAuthentication {
    param($Plan, [string]$BootstrapFile, [string]$BootstrapPassword)
    $loadedHba = Invoke-Compose $Plan $BootstrapFile @('exec','--no-TTY','postgres','psql','-X','-qAt','-v','ON_ERROR_STOP=1','-U','formo3d_privilege_admin','-d','postgres','-c','SHOW hba_file') $null
    if ($loadedHba -ne '/etc/postgresql/pg_hba.conf') { throw 'PostgreSQL is not using the UUID-run explicit HBA configuration.' }
    $hbaSql = @'
SELECT line_number::text || '|' || type || '|' || array_to_string(database, ',') || '|' ||
       array_to_string(user_name, ',') || '|' || COALESCE(address, '*') ||
       CASE WHEN netmask IS NULL THEN '' ELSE '/' || netmask END || '|' || auth_method || '|' || COALESCE(error, '')
  FROM pg_catalog.pg_hba_file_rules
 ORDER BY rule_number;
'@
    $rawRules = Invoke-Compose $Plan $BootstrapFile @('exec','--no-TTY','postgres','psql','-X','-qAt','-v','ON_ERROR_STOP=1','-U','formo3d_privilege_admin','-d','postgres','-c',$hbaSql) $null
    $ruleRows = @($rawRules -split "`r?`n" | Where-Object { $_ })
    if (-not (Test-PrivilegeHomologationHbaRules -RuleRows $ruleRows)) { throw 'HBA is not the approved local-socket/trusted-admin plus dual-stack TCP SCRAM policy.' }

    foreach ($endpoint in @(@('127.0.0.1','127.0.0.1'),@('::1','::1'))) {
        $tcpAddress = $endpoint[0]
        $expectedSource = $endpoint[1]
        $sql = "SELECT current_database()||'|'||session_user||'|'||inet_client_addr()::text"
        $actual = Invoke-Compose $Plan $BootstrapFile @('exec','--no-TTY','postgres','psql','-X','-qAt','-w','-h',$tcpAddress,'-p','5432','-U','formo3d_privilege_admin','-d','postgres','-c',$sql) $null $BootstrapPassword
        if ($actual -ne ('postgres|formo3d_privilege_admin|' + $expectedSource)) { throw 'PostgreSQL observed an unexpected loopback source for a TCP probe.' }
        $invalidPasswordRejected = $false
        try {
            $null = Invoke-Compose $Plan $BootstrapFile @('exec','--no-TTY','postgres','psql','-X','-qAt','-w','-h',$tcpAddress,'-p','5432','-U','formo3d_privilege_admin','-d','postgres','-c',$sql) $null 'deliberately-invalid-credential'
        } catch { $invalidPasswordRejected = $true }
        if (-not $invalidPasswordRejected) { throw 'A TCP connection accepted an invalid password; the selected HBA rule did not enforce SCRAM.' }
    }
}

function Get-RoleCredentialValues {
    param($Plan)
    $modulePath = Join-Path $PSScriptRoot 'PrivilegeHomologationRoleCredentials.psm1'
    if (-not (Test-Path -LiteralPath $modulePath -PathType Leaf)) { throw 'Protected role credential module is unavailable.' }
    Import-Module -Name $modulePath -Force -ErrorAction Stop

    $defined = @($script:RoleSecrets.Values | Where-Object { -not [string]::IsNullOrWhiteSpace([Environment]::GetEnvironmentVariable($_,'Process')) })
    if ($defined.Count -ne 0 -and $defined.Count -ne $script:RoleSecrets.Count) { throw 'Role credential pointers are partial; no provisioning was attempted.' }
    if ($defined.Count -eq 0) { $null = New-PrivilegeHomologationRoleCredentials -RunId $Plan.RunId }

    $bootstrap = Read-SecretFile 'PRIVILEGE_HOMOLOGATION_BOOTSTRAP_PASSWORD_FILE' -Bootstrap
    $expectedDirectory = Join-Path (Join-Path $env:LOCALAPPDATA 'Formo3D\privilege-homologation\run-scoped-credentials') $Plan.RunId
    try {
        $bootstrapDirectory = [System.IO.Path]::GetDirectoryName($bootstrap.Path)
        if ([System.IO.Path]::GetFullPath($bootstrapDirectory) -ne [System.IO.Path]::GetFullPath($expectedDirectory) -or [System.IO.Path]::GetFileName($bootstrap.Path) -ne 'bootstrap.password') {
            throw 'Bootstrap credential is not stored in the protected directory for this UUID run.'
        }
    } finally { $bootstrap.Value = $null }

    $values = [ordered]@{}
    try {
        foreach ($entry in $script:RoleSecrets.GetEnumerator()) {
            $secret = Read-SecretFile $entry.Value
            try {
                $expectedPath = Join-Path $expectedDirectory ($entry.Key + '.password')
                if ([System.IO.Path]::GetFullPath($secret.Path) -ne [System.IO.Path]::GetFullPath($expectedPath)) { throw 'Role credential pointer does not identify its UUID-scoped role file.' }
                $values[$entry.Key] = $secret.Value
            } finally { $secret.Value = $null }
        }
        if ($values.Count -ne 7) { throw 'Protected runtime credential set is incomplete.' }
        $distinct = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
        foreach ($value in $values.Values) { if (-not $distinct.Add([string]$value)) { throw 'Role credential files are not independent.' } }
        if ($distinct.Count -ne 7) { throw 'Role credential independence validation failed.' }
        return ,$values
    } catch {
        $values.Clear()
        throw
    }
}

function Invoke-ProvisionRoles {
    if (-not $ConfirmDisposableEnvironment) { throw 'ProvisionRoles requires -ConfirmDisposableEnvironment.' }
    $provisioningModule = Join-Path $PSScriptRoot 'PrivilegeHomologationProvisioning.psm1'
    if (-not (Test-Path -LiteralPath $provisioningModule -PathType Leaf)) { throw 'Provisioning guard module is unavailable.' }
    Import-Module -Name $provisioningModule -Force -ErrorAction Stop
    if (-not (Get-Command docker -ErrorAction SilentlyContinue)) { throw 'Docker CLI is unavailable.' }
    Assert-LocalDockerContext
    $null = Invoke-Docker @('info','--format','{{.ServerVersion}}') $null
    $null = Read-RunManifest
    $plan = Get-PlanForRun
    Assert-PrivilegeHomologationProvisioningTarget $plan
    Assert-AllOwnedResourcesExist $plan
    Assert-CreatedContainerDescriptor $plan
    $health = Invoke-Docker @('container','inspect','--format','{{.State.Health.Status}}',$plan.Container) $null
    if ($health -ne 'healthy') { throw 'UUID-owned PostgreSQL container is not healthy.' }

    $bootstrap = Read-SecretFile 'PRIVILEGE_HOMOLOGATION_BOOTSTRAP_PASSWORD_FILE' -Bootstrap
    $roleValues = $null
    $passwordInput = $null
    $passwordBody = $null
    $roleAndPasswordSql = $null
    try {
        Assert-PrivilegeHomologationDatabaseIdentity $plan $bootstrap.Path
        Assert-RunHbaAndLoopbackAuthentication $plan $bootstrap.Path $bootstrap.Value
        $inventory = Get-RoleInventorySnapshot $plan $bootstrap.Path
        $roleState = Resolve-PrivilegeHomologationRoleState -RoleRows $inventory.RoleRows -MembershipRows $inventory.MembershipRows
        if ($inventory.RoleSettingsCount -ne '0') { throw 'Per-database role settings exist; manual review is required.' }
        $roleValues = Get-RoleCredentialValues $plan

        $passwordInput = New-PrivilegeHomologationPasswordInput -CredentialValues $roleValues
        if ($roleState -eq 'Fresh') {
            $runtimeScript = Get-Content -LiteralPath (Join-Path $PSScriptRoot '01-provision-runtime-roles.sql') -Raw
            $integrationScript = Get-Content -LiteralPath (Join-Path $PSScriptRoot '06-provision-integration-test-role.sql') -Raw
            $passwordBody = $passwordInput -replace '(?ms)^\\set ON_ERROR_STOP on\r?\n\\set ECHO none\r?\nBEGIN;\r?\n', '' -replace '(?m)^COMMIT;\r?\n?$', ''
            if ($passwordBody -eq $passwordInput) { throw 'Could not assemble the protected credential transaction.' }
            $roleAndPasswordSql = "\set ON_ERROR_STOP on`n\set ECHO none`nBEGIN;`n$runtimeScript`n$integrationScript`n$passwordBody`nCOMMIT;`n"
            $null = Invoke-Compose $plan $bootstrap.Path @('exec','--no-TTY','postgres','psql','-X','-q','-v','ON_ERROR_STOP=1','-U','formo3d_privilege_admin','-d','postgres') $roleAndPasswordSql
            $passwordInput = $null
            $roleAndPasswordSql = $null
            $passwordBody = $null
        } else {
            $null = Invoke-Compose $plan $bootstrap.Path @('exec','--no-TTY','postgres','psql','-X','-q','-v','ON_ERROR_STOP=1','-U','formo3d_privilege_admin','-d','postgres') $passwordInput
            $passwordInput = $null
        }
        $passwordInput = $null

        $runtimeGrant = Get-Content -LiteralPath (Join-Path $PSScriptRoot '03-grant-runtime-connect.psql') -Raw
        $integrationGrant = Get-Content -LiteralPath (Join-Path $PSScriptRoot '07-grant-run-integration-connect.psql') -Raw
        $grantSql = "\set ON_ERROR_STOP on`nBEGIN;`n$runtimeGrant`n$integrationGrant`nCOMMIT;`n"
        $null = Invoke-Compose $plan $bootstrap.Path @('exec','--no-TTY','postgres','psql','-X','-q','-v','ON_ERROR_STOP=1','-v','expected_database=formo3d_privilege_test','-U','formo3d_privilege_admin','-d',$plan.Database) $grantSql

        $verifiedInventory = Get-RoleInventorySnapshot $plan $bootstrap.Path
        $verifiedState = Resolve-PrivilegeHomologationRoleState -RoleRows $verifiedInventory.RoleRows -MembershipRows $verifiedInventory.MembershipRows
        if ($verifiedState -ne 'Complete' -or $verifiedInventory.RoleSettingsCount -ne '0') { throw 'Post-provision role attributes, memberships, or role settings did not validate.' }

        $databaseAclSql = @'
SELECT count(*)::text
  FROM (VALUES ('formo3d_migrator'),('formo3d_api'),('formo3d_payment_api'),('formo3d_webhook_ingress'),
               ('formo3d_payment_worker'),('formo3d_email_worker'),('formo3d_integration_test')) AS expected(role_name)
 WHERE pg_catalog.has_database_privilege(expected.role_name, current_database(), 'CONNECT')
   AND ((expected.role_name = 'formo3d_integration_test' AND pg_catalog.has_database_privilege(expected.role_name, current_database(), 'CREATE'))
        OR (expected.role_name <> 'formo3d_integration_test' AND NOT pg_catalog.has_database_privilege(expected.role_name, current_database(), 'CREATE')))
   AND NOT pg_catalog.has_database_privilege(expected.role_name, current_database(), 'TEMP');
'@
        $aclCount = Invoke-Compose $plan $bootstrap.Path @('exec','--no-TTY','postgres','psql','-X','-qAt','-v','ON_ERROR_STOP=1','-U','formo3d_privilege_admin','-d',$plan.Database,'-c',$databaseAclSql) $null
        if ($aclCount -ne '7') { throw 'Database CONNECT/schema-creation ACLs did not match the approved disposable-test contract.' }

        $schemaAclSql = @'
SELECT count(*)::text
  FROM (VALUES ('formo3d_migrator'),('formo3d_api'),('formo3d_payment_api'),('formo3d_webhook_ingress'),
               ('formo3d_payment_worker'),('formo3d_email_worker'),('formo3d_integration_test')) AS r(role_name)
 WHERE pg_catalog.has_schema_privilege(r.role_name, 'public', 'CREATE')
    OR EXISTS (
         SELECT 1 FROM pg_catalog.pg_namespace AS n
         CROSS JOIN LATERAL pg_catalog.aclexplode(COALESCE(n.nspacl, pg_catalog.acldefault('n', n.nspowner))) AS a
          WHERE n.nspname = 'public' AND a.grantee = 0 AND a.privilege_type = 'CREATE');
'@
        $schemaCreateCount = Invoke-Compose $plan $bootstrap.Path @('exec','--no-TTY','postgres','psql','-X','-qAt','-v','ON_ERROR_STOP=1','-U','formo3d_privilege_admin','-d',$plan.Database,'-c',$schemaAclSql) $null
        if ($schemaCreateCount -ne '0') { throw 'A runtime or PUBLIC retains CREATE on the public schema.' }

        $publicConnectSql = @'
SELECT count(*)::text
  FROM pg_catalog.pg_database AS d
  CROSS JOIN LATERAL pg_catalog.aclexplode(COALESCE(d.datacl, pg_catalog.acldefault('d', d.datdba))) AS a
 WHERE a.grantee = 0 AND a.privilege_type = 'CONNECT';
'@
        $publicConnectCount = Invoke-Compose $plan $bootstrap.Path @('exec','--no-TTY','postgres','psql','-X','-qAt','-v','ON_ERROR_STOP=1','-U','formo3d_privilege_admin','-d',$plan.Database,'-c',$publicConnectSql) $null
        if ($publicConnectCount -ne '0') { throw 'PUBLIC CONNECT remains granted in the disposable cluster.' }

        $publicTempSql = @'
SELECT count(*)::text
  FROM pg_catalog.pg_database AS d
  CROSS JOIN LATERAL pg_catalog.aclexplode(COALESCE(d.datacl, pg_catalog.acldefault('d', d.datdba))) AS a
 WHERE a.grantee = 0 AND a.privilege_type = 'TEMPORARY';
'@
        $publicTempCount = Invoke-Compose $plan $bootstrap.Path @('exec','--no-TTY','postgres','psql','-X','-qAt','-v','ON_ERROR_STOP=1','-U','formo3d_privilege_admin','-d',$plan.Database,'-c',$publicTempSql) $null
        if ($publicTempCount -ne '0') { throw 'PUBLIC TEMPORARY remains granted in the disposable cluster.' }

        $otherConnectSql = @'
SELECT count(*)::text
  FROM (VALUES ('formo3d_migrator'),('formo3d_api'),('formo3d_payment_api'),('formo3d_webhook_ingress'),
               ('formo3d_payment_worker'),('formo3d_email_worker'),('formo3d_integration_test')) AS r(role_name)
  JOIN pg_catalog.pg_database AS d ON d.datname <> 'formo3d_privilege_test' AND d.datallowconn
 WHERE pg_catalog.has_database_privilege(r.role_name, d.oid, 'CONNECT');
'@
        $otherConnectCount = Invoke-Compose $plan $bootstrap.Path @('exec','--no-TTY','postgres','psql','-X','-qAt','-v','ON_ERROR_STOP=1','-U','formo3d_privilege_admin','-d',$plan.Database,'-c',$otherConnectSql) $null
        if ($otherConnectCount -ne '0') { throw 'A runtime role can connect to a database other than the approved UUID-run database.' }

        $verifierSql = @'
SELECT count(*)::text FROM pg_catalog.pg_authid
 WHERE rolname IN ('formo3d_migrator','formo3d_api','formo3d_payment_api','formo3d_webhook_ingress','formo3d_payment_worker','formo3d_email_worker','formo3d_integration_test')
   AND rolpassword LIKE 'SCRAM-SHA-256$%';
'@
        $verifierCount = Invoke-Compose $plan $bootstrap.Path @('exec','--no-TTY','postgres','psql','-X','-qAt','-v','ON_ERROR_STOP=1','-U','formo3d_privilege_admin','-d','postgres','-c',$verifierSql) $null
        if ($verifierCount -ne '7') { throw 'Not all runtime LOGIN roles have SCRAM password verifiers.' }

        foreach ($role in @('formo3d_migrator','formo3d_api','formo3d_payment_api','formo3d_webhook_ingress','formo3d_payment_worker','formo3d_email_worker','formo3d_integration_test')) {
            $identitySql = "SELECT current_database()||'|'||session_user||'|'||current_user||'|'||inet_client_addr()::text"
            foreach ($endpoint in @(@('127.0.0.1','127.0.0.1'),@('::1','::1'))) {
                $tcpHost = $endpoint[0]
                $observedSource = $endpoint[1]
                $badPasswordRejected = $false
                try {
                    $null = Invoke-Compose $plan $bootstrap.Path @('exec','--no-TTY','postgres','psql','-X','-qAt','-w','-h',$tcpHost,'-p','5432','-v','ON_ERROR_STOP=1','-U',$role,'-d',$plan.Database,'-c',$identitySql) $null 'deliberately-invalid-credential'
                } catch { $badPasswordRejected = $true }
                if (-not $badPasswordRejected) { throw 'A LOGIN identity accepted an invalid TCP password.' }
                $identity = Invoke-Compose $plan $bootstrap.Path @('exec','--no-TTY','postgres','psql','-X','-qAt','-w','-h',$tcpHost,'-p','5432','-v','ON_ERROR_STOP=1','-U',$role,'-d',$plan.Database,'-c',$identitySql) $null ([string]$roleValues[$role])
                if ($identity -ne ($plan.Database + '|' + $role + '|' + $role + '|' + $observedSource)) { throw 'A provisioned LOGIN identity failed isolated dual-stack TCP authentication.' }
            }
            $otherDatabaseRejected = $false
            try {
                $null = Invoke-Compose $plan $bootstrap.Path @('exec','--no-TTY','postgres','psql','-X','-qAt','-w','-h','127.0.0.1','-p','5432','-v','ON_ERROR_STOP=1','-U',$role,'-d','postgres','-c',$identitySql) $null ([string]$roleValues[$role])
            } catch { $otherDatabaseRejected = $true }
            if (-not $otherDatabaseRejected) { throw 'A runtime LOGIN identity connected to the disallowed postgres database.' }
        }
        $setRoleSql = 'BEGIN; SET ROLE formo3d_owner; SELECT session_user||''|''||current_user; ROLLBACK;'
        $setRole = Invoke-Compose $plan $bootstrap.Path @('exec','--no-TTY','postgres','psql','-X','-qAt','-v','ON_ERROR_STOP=1','-U','formo3d_migrator','-d',$plan.Database,'-c',$setRoleSql) $null
        if ($setRole -ne 'formo3d_migrator|formo3d_owner') { throw 'Migrator SET ROLE verification failed.' }

        Assert-PrivilegeHomologationDatabaseIdentity $plan $bootstrap.Path
        Write-Output ('provisioned=PASS;run_id=' + $RunId + ';database=formo3d_privilege_test;postgres=17.6;roles=8;login_roles=7;owner=formo3d_owner;credentials=protected;connect=verified;migrations=not-run')
    } catch {
        Write-Error 'Role provisioning did not reach its complete verification gate. No success state was emitted; inspect this UUID-owned disposable run before retrying.'
        throw
    } finally {
        if ($null -ne $passwordInput) { $passwordInput = $null }
        if ($null -ne $passwordBody) { $passwordBody = $null }
        if ($null -ne $roleAndPasswordSql) { $roleAndPasswordSql = $null }
        if ($null -ne $roleValues) { $roleValues.Clear() }
        if ($null -ne $bootstrap) { $bootstrap.Value = $null }
    }
}

function Invoke-Destroy {
    if (-not $ConfirmDisposableEnvironment) { throw 'Destroy requires -ConfirmDisposableEnvironment.' }
    Assert-LocalDockerContext
    $null = Invoke-Docker @('info', '--format', '{{.ServerVersion}}') $null
    $manifest = Read-RunManifest
    $plan = [pscustomobject]@{ RunId = $manifest.run_id; Container = $manifest.container; Volume = $manifest.volume; Network = $manifest.network; Database = $manifest.database; OtherDatabase = $manifest.other_database; Host = $manifest.host; Port = $manifest.port; Image = $manifest.image; Migration = $manifest.migration; ServerVersion = $manifest.server_version_num }
    Remove-OwnedRun $plan
    Write-Output ("Destroyed only resources carrying this run's ownership labels: " + $RunId)
}

if ($Action -eq 'Plan') {
	$planId = $RunId
	if ([string]::IsNullOrWhiteSpace($planId)) { $planId = [Guid]::NewGuid().ToString().ToLowerInvariant() }
	$RunId = $planId
	Assert-RunId
	if (-not [string]::IsNullOrWhiteSpace([Environment]::GetEnvironmentVariable($script:PlanAuthorizationRunVariable, 'Process')) -or
	    -not [string]::IsNullOrWhiteSpace([Environment]::GetEnvironmentVariable($script:PlanAuthorizationDigestVariable, 'Process'))) {
	    throw 'A UUID run plan is already authorized in this PowerShell process; use a fresh process for another run.'
	}
    $existingPlanPath = Join-Path $script:StateRoot ($planId + '.plan.json')
    $existingManifestPath = Join-Path $script:StateRoot ($planId + '.json')
    if ((Test-Path -LiteralPath $existingPlanPath) -or (Test-Path -LiteralPath $existingManifestPath)) { throw 'A plan or run manifest already exists for this UUID.' }
    $plan = New-PlanForRun
    $planManifestPath = Save-RunPlanManifest $plan
    $planDigest = (Get-FileHash -LiteralPath $planManifestPath -Algorithm SHA256 -ErrorAction Stop).Hash.ToLowerInvariant()
    [Environment]::SetEnvironmentVariable($script:PlanAuthorizationRunVariable, $planId, 'Process')
    [Environment]::SetEnvironmentVariable($script:PlanAuthorizationDigestVariable, $planDigest, 'Process')
    Write-Output "run_id=$planId"
    Write-Output "container=formo3d-privilege-run-$planId"
    Write-Output "volume=formo3d-privilege-volume-$planId"
    Write-Output "network=formo3d-privilege-network-$planId"
	Write-Output ("target=127.0.0.1:$($plan.Port)/formo3d_privilege_test")
	Write-Output ("plan_manifest=$planManifestPath")
    Write-Output 'image=postgres:17.6; migration=31; server_version_num=170006'
    exit 0
}
if ($Action -eq 'CreateEnvironment') { Invoke-CreateEnvironment; exit 0 }
if ($Action -eq 'ValidateCreated') { Invoke-ValidateCreated; exit 0 }
if ($Action -eq 'Validate') { Invoke-Validate; exit 0 }
if ($Action -eq 'ValidateOwned') { Invoke-ValidateOwned; exit 0 }
if ($Action -eq 'ProvisionRoles') { Invoke-ProvisionRoles; exit 0 }
if ($Action -eq 'Destroy') { Invoke-Destroy; exit 0 }
