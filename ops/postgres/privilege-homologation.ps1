[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [ValidateSet('Plan', 'Validate', 'ValidateOwned', 'Prepare', 'Destroy')]
    [string]$Action,
    [string]$RunId,
    [switch]$ConfirmDisposableEnvironment
)

$ErrorActionPreference = 'Stop'
$script:RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
$script:ComposeFile = Join-Path $script:RepoRoot 'compose.privilege-homologation.yaml'
$script:StateRoot = Join-Path $env:LOCALAPPDATA 'Formo3D\privilege-homologation'
$script:RoleSecrets = [ordered]@{
    formo3d_migrator = 'PRIVILEGE_TEST_MIGRATOR_PASSWORD_FILE'
    formo3d_api = 'PRIVILEGE_TEST_API_PASSWORD_FILE'
    formo3d_payment_api = 'PRIVILEGE_TEST_PAYMENT_API_PASSWORD_FILE'
    formo3d_webhook_ingress = 'PRIVILEGE_TEST_WEBHOOK_INGRESS_PASSWORD_FILE'
    formo3d_payment_worker = 'PRIVILEGE_TEST_PAYMENT_WORKER_PASSWORD_FILE'
    formo3d_email_worker = 'PRIVILEGE_TEST_EMAIL_WORKER_PASSWORD_FILE'
    formo3d_integration_test = 'PRIVILEGE_TEST_INTEGRATION_PASSWORD_FILE'
}

function Invoke-Docker {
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

function Set-ComposeEnvironment {
    param($Plan, [string]$BootstrapFile)
    $env:PRIVILEGE_TEST_RUN_ID = $Plan.RunId
    $env:PRIVILEGE_TEST_CONTAINER_NAME = $Plan.Container
    $env:PRIVILEGE_TEST_VOLUME_NAME = $Plan.Volume
    $env:PRIVILEGE_TEST_NETWORK_NAME = $Plan.Network
    $env:PRIVILEGE_TEST_PORT = [string]$Plan.Port
    $env:PRIVILEGE_TEST_BOOTSTRAP_PASSWORD_FILE = $BootstrapFile
}

function Invoke-Compose {
    param($Plan, [string]$BootstrapFile, [string[]]$Arguments, [string]$InputText)
    $names = @('PRIVILEGE_TEST_RUN_ID','PRIVILEGE_TEST_CONTAINER_NAME','PRIVILEGE_TEST_VOLUME_NAME',
        'PRIVILEGE_TEST_NETWORK_NAME','PRIVILEGE_TEST_PORT','PRIVILEGE_TEST_BOOTSTRAP_PASSWORD_FILE')
    $previous = @{}
    foreach ($name in $names) { $previous[$name] = [Environment]::GetEnvironmentVariable($name, 'Process') }
    try {
        Set-ComposeEnvironment $Plan $BootstrapFile
        $all = @('compose', '--project-name', ('f3dpriv-' + $Plan.RunId.Replace('-', '')), '--file', $script:ComposeFile) + $Arguments
        return Invoke-Docker $all $InputText
    } finally {
        foreach ($name in $names) { [Environment]::SetEnvironmentVariable($name, $previous[$name], 'Process') }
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
    return ($json | ConvertFrom-Json -AsHashtable)
}

function Assert-ResourceAbsent {
    param([ValidateSet('container', 'volume', 'network')][string]$Kind, [string]$Name)
    if ($null -ne (Get-Labels $Kind $Name)) { throw "Refusing pre-existing Docker $Kind resource." }
}

function Assert-PortFree {
    $listener = [System.Net.Sockets.TcpListener]::new([System.Net.IPAddress]::Loopback, 5434)
    try { $listener.Start() } catch { throw 'Dedicated PostgreSQL port 5434 is occupied; no alternative or reuse is allowed.' }
    finally { $listener.Stop() }
}

function Read-SecretFile {
    param([string]$EnvironmentName, [switch]$Bootstrap)
    $path = [Environment]::GetEnvironmentVariable($EnvironmentName)
    if ([string]::IsNullOrWhiteSpace($path) -or -not (Test-Path -LiteralPath $path -PathType Leaf)) {
        throw "$EnvironmentName must identify a secret file outside the repository."
    }
    $resolved = (Resolve-Path -LiteralPath $path).Path
    if ($resolved.StartsWith($script:RepoRoot, [StringComparison]::OrdinalIgnoreCase)) {
        throw 'Secret files must remain outside the repository.'
    }
    $acl = Get-Acl -LiteralPath $resolved
    if (-not $acl.AreAccessRulesProtected) { throw "$EnvironmentName must have inheritance disabled and a private ACL." }
    $currentSid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    $allowedSids = @($currentSid, 'S-1-5-18', 'S-1-5-32-544')
    foreach ($rule in $acl.Access) {
        $sid = $rule.IdentityReference.Translate([System.Security.Principal.SecurityIdentifier]).Value
        if ($sid -notin $allowedSids -and $rule.AccessControlType -eq 'Allow') {
            throw "$EnvironmentName grants access beyond the current operator/system administrators."
        }
    }
    $value = (Get-Content -LiteralPath $resolved -Raw).Trim()
    if ($value.Length -lt 32 -or $value.Length -gt 128 -or $value -notmatch '^[A-Za-z0-9_-]+$') {
        throw "$EnvironmentName has an invalid secret-file format."
    }
    return [pscustomobject]@{ Path = $resolved; Value = $value }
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
    }
    $manifestPath = Join-Path $script:StateRoot ($Plan.RunId + '.json')
    $json = $manifest | ConvertTo-Json
    $stream = [System.IO.File]::Open($manifestPath, [System.IO.FileMode]::CreateNew, [System.IO.FileAccess]::Write, [System.IO.FileShare]::None)
    try {
        $bytes = [System.Text.UTF8Encoding]::new($false).GetBytes($json)
        $stream.Write($bytes, 0, $bytes.Length)
        $stream.Flush($true)
    } finally { $stream.Dispose() }
    return $manifestPath
}

function Assert-RunId {
    if ($RunId -notmatch '^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$') {
        throw 'A UUID v4 run ID is required.'
    }
}

function Get-PlanForRun {
    Assert-RunId
    return [pscustomobject]@{
        RunId = $RunId
        Container = 'formo3d-privilege-run-' + $RunId
        Volume = 'formo3d-privilege-volume-' + $RunId
        Network = 'formo3d-privilege-network-' + $RunId
        Database = 'formo3d_privilege_test'; OtherDatabase = 'formo3d_privilege_other_test'
        Host = '127.0.0.1'; Port = 5434; Image = 'postgres:17.6'; Migration = 31; ServerVersion = 170006
    }
}

function Invoke-Validate {
    if (-not (Get-Command docker -ErrorAction SilentlyContinue)) { throw 'Docker CLI is unavailable.' }
    $null = Invoke-Docker @('info', '--format', '{{.ServerVersion}}') $null
    if ([string]::IsNullOrWhiteSpace($RunId)) { throw 'Validate requires the executor run UUID.' }
    $plan = Get-PlanForRun
    $manifestPath = Join-Path $script:StateRoot ($RunId + '.json')
    if (-not (Test-Path -LiteralPath $manifestPath -PathType Leaf)) {
        Assert-ResourceAbsent container $plan.Container
        Assert-ResourceAbsent volume $plan.Volume
        Assert-ResourceAbsent network $plan.Network
        Assert-PortFree
        Write-Output ('validated=planned;run_id=' + $RunId)
        return
    }
    $manifest = Read-RunManifest
    $plan = [pscustomobject]@{ RunId=$manifest.run_id; Container=$manifest.container; Volume=$manifest.volume; Network=$manifest.network; Database=$manifest.database; OtherDatabase=$manifest.other_database; Host=$manifest.host; Port=$manifest.port; Image=$manifest.image; Migration=$manifest.migration; ServerVersion=$manifest.server_version_num }
    Assert-OwnedLabels $plan
    $health = Invoke-Docker @('container','inspect','--format','{{.State.Health.Status}}',$plan.Container) $null
    if ($health -ne 'healthy') { throw 'Disposable PostgreSQL is not healthy.' }
    $bootstrap = Read-SecretFile 'PRIVILEGE_TEST_BOOTSTRAP_PASSWORD_FILE' -Bootstrap
    try {
        $readySql = "SET search_path=public; SELECT current_database()||'|'||current_user||'|'||session_user||'|'||current_setting('server_version_num')||'|'||(SELECT version::text||'|'||dirty::text FROM public.schema_migrations)||'|'||current_schema()||'|'||current_setting('search_path')"
        $ready = Invoke-Compose $plan $bootstrap.Path @('exec','--no-TTY','postgres','psql','-X','-qAt','-v','ON_ERROR_STOP=1','-U','formo3d_privilege_admin','-d','formo3d_privilege_test','-c',$readySql) $null
        if ($ready -ne 'formo3d_privilege_test|formo3d_privilege_admin|formo3d_privilege_admin|170006|31|false|public|public') { throw 'Prepared PostgreSQL identity or migration state is not approved.' }
        Write-Output ('validated=prepared;run_id=' + $RunId + ';migration=31;dirty=false;postgres=17.6')
    } finally { $bootstrap.Value = $null }
}

function Invoke-ValidateOwned {
    if (-not (Get-Command docker -ErrorAction SilentlyContinue)) { throw 'Docker CLI is unavailable.' }
    $null = Invoke-Docker @('info', '--format', '{{.ServerVersion}}') $null
    $manifest = Read-RunManifest
    $plan = [pscustomobject]@{ RunId=$manifest.run_id; Container=$manifest.container; Volume=$manifest.volume; Network=$manifest.network; Database=$manifest.database; OtherDatabase=$manifest.other_database; Host=$manifest.host; Port=$manifest.port; Image=$manifest.image; Migration=$manifest.migration; ServerVersion=$manifest.server_version_num }
    Assert-OwnedLabels $plan
    Write-Output ('validated=owned;run_id=' + $RunId)
}

function Read-RunManifest {
    if ($RunId -notmatch '^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$') { throw 'Destroy requires a valid UUID v4 run ID.' }
    $manifestPath = Join-Path $script:StateRoot ($RunId + '.json')
    if (-not (Test-Path -LiteralPath $manifestPath -PathType Leaf)) { throw 'Owned run manifest was not found.' }
    $manifest = Get-Content -LiteralPath $manifestPath -Raw | ConvertFrom-Json
    if ($manifest.run_id -ne $RunId -or
        $manifest.container -ne ('formo3d-privilege-run-' + $RunId) -or
        $manifest.volume -ne ('formo3d-privilege-volume-' + $RunId) -or
        $manifest.network -ne ('formo3d-privilege-network-' + $RunId) -or
        $manifest.database -ne 'formo3d_privilege_test' -or
        $manifest.other_database -ne 'formo3d_privilege_other_test' -or
        $manifest.host -ne '127.0.0.1' -or $manifest.port -ne 5434 -or
        $manifest.image -ne 'postgres:17.6' -or $manifest.migration -ne 31 -or $manifest.server_version_num -ne 170006) {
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
        if ($null -ne $labels -and ($labels['com.formo3d.privilege-test.run-id'] -ne $Plan.RunId -or $labels['com.formo3d.privilege-test.resource-kind'] -ne $entry.LabelKind)) {
            throw 'A named Docker resource has missing or mismatched ownership labels; refusing all cleanup.'
        }
    }
}

function Remove-OwnedRun {
    param($Plan)
    Assert-OwnedLabels $Plan
    $containerLabels = Get-Labels container $Plan.Container
    if ($null -ne $containerLabels) { $null = Invoke-Docker @('container', 'rm', '--force', $Plan.Container) $null }
    $networkLabels = Get-Labels network $Plan.Network
    if ($null -ne $networkLabels) { $null = Invoke-Docker @('network', 'rm', $Plan.Network) $null }
    $volumeLabels = Get-Labels volume $Plan.Volume
    if ($null -ne $volumeLabels) { $null = Invoke-Docker @('volume', 'rm', $Plan.Volume) $null }
    $manifestPath = Join-Path $script:StateRoot ($Plan.RunId + '.json')
    if (Test-Path -LiteralPath $manifestPath -PathType Leaf) { Remove-Item -LiteralPath $manifestPath }
}

function Invoke-Prepare {
    if (-not $ConfirmDisposableEnvironment) { throw 'Prepare requires -ConfirmDisposableEnvironment.' }
    if (-not (Get-Command docker -ErrorAction SilentlyContinue)) { throw 'Docker CLI is unavailable.' }
    $null = Invoke-Docker @('info', '--format', '{{.ServerVersion}}') $null
    $bootstrap = Read-SecretFile 'PRIVILEGE_TEST_BOOTSTRAP_PASSWORD_FILE' -Bootstrap
    $roleValues = [ordered]@{}
    foreach ($role in $script:RoleSecrets.Keys) {
        $secret = Read-SecretFile $script:RoleSecrets[$role]
        $roleValues[$role] = $secret.Value
    }
    Assert-PortFree

    if ($null -eq $RunId) { throw 'Prepare requires the executor run UUID; call Plan first.' }
    $plan = Get-PlanForRun
    $volumeCreated = $false
    try {
        $null = Get-PlanForRun
        Assert-ResourceAbsent container $plan.Container
        Assert-ResourceAbsent volume $plan.Volume
        Assert-ResourceAbsent network $plan.Network
        $manifestPath = Save-RunManifest $plan
        $null = Invoke-Docker @('volume', 'create', '--name', $plan.Volume, '--label', ('com.formo3d.privilege-test.run-id=' + $run), '--label', 'com.formo3d.privilege-test.resource-kind=postgres-volume') $null
        $volumeCreated = $true
        $volumeLabels = Get-Labels volume $plan.Volume
        if ($volumeLabels['com.formo3d.privilege-test.run-id'] -ne $run -or $volumeLabels['com.formo3d.privilege-test.resource-kind'] -ne 'postgres-volume') {
            throw 'Docker returned a volume not owned by this run.'
        }
        $null = Invoke-Compose $plan $bootstrap.Path @('up', '--detach', '--no-recreate') $null
        $containerLabels = Get-Labels container $plan.Container
        $networkLabels = Get-Labels network $plan.Network
        if ($containerLabels['com.formo3d.privilege-test.run-id'] -ne $run -or $containerLabels['com.formo3d.privilege-test.resource-kind'] -ne 'postgres-container' -or
            $networkLabels['com.formo3d.privilege-test.run-id'] -ne $run -or $networkLabels['com.formo3d.privilege-test.resource-kind'] -ne 'postgres-network') {
            throw 'Docker created a resource without the expected run ownership labels.'
        }
        $deadline = [DateTime]::UtcNow.AddMinutes(2)
        do {
            $health = Invoke-Docker @('container', 'inspect', '--format', '{{.State.Health.Status}}', $plan.Container) $null
            if ($health -eq 'healthy') { break }
            if ([DateTime]::UtcNow -gt $deadline) { throw 'Disposable PostgreSQL health check timed out.' }
            Start-Sleep -Seconds 2
        } while ($true)

        $provision = Get-Content -LiteralPath (Join-Path $PSScriptRoot '01-provision-runtime-roles.sql') -Raw
        $null = Invoke-Compose $plan $bootstrap.Path @('exec', '--no-TTY', 'postgres', 'psql', '-X', '-v', 'ON_ERROR_STOP=1', '-U', 'formo3d_privilege_admin', '-d', 'postgres') $provision
        $integrationRole = Get-Content -LiteralPath (Join-Path $PSScriptRoot '06-provision-integration-test-role.sql') -Raw
        $null = Invoke-Compose $plan $bootstrap.Path @('exec', '--no-TTY', 'postgres', 'psql', '-X', '-v', 'ON_ERROR_STOP=1', '-U', 'formo3d_privilege_admin', '-d', 'postgres') $integrationRole
        $passwordSql = ($roleValues.GetEnumerator() | ForEach-Object { "ALTER ROLE $($_.Key) PASSWORD '$($_.Value)';" }) -join "`n"
        $null = Invoke-Compose $plan $bootstrap.Path @('exec', '--no-TTY', 'postgres', 'psql', '-X', '-v', 'ON_ERROR_STOP=1', '-U', 'formo3d_privilege_admin', '-d', 'postgres') $passwordSql
        $databaseSql = @'
ALTER DATABASE formo3d_privilege_test OWNER TO formo3d_owner;
CREATE DATABASE formo3d_privilege_other_test OWNER formo3d_owner;
REVOKE CONNECT ON DATABASE postgres FROM PUBLIC;
REVOKE CONNECT ON DATABASE formo3d_privilege_test FROM PUBLIC;
REVOKE CONNECT ON DATABASE formo3d_privilege_other_test FROM PUBLIC;
GRANT CONNECT ON DATABASE formo3d_privilege_test TO formo3d_migrator,formo3d_api,formo3d_payment_api,formo3d_webhook_ingress,formo3d_payment_worker,formo3d_email_worker,formo3d_integration_test;
GRANT CREATE ON DATABASE formo3d_privilege_test TO formo3d_integration_test;
'@
        $null = Invoke-Compose $plan $bootstrap.Path @('exec', '--no-TTY', 'postgres', 'psql', '-X', '-v', 'ON_ERROR_STOP=1', '-U', 'formo3d_privilege_admin', '-d', 'postgres') $databaseSql
        $schemaSql = 'ALTER SCHEMA public OWNER TO formo3d_owner; GRANT USAGE, CREATE ON SCHEMA public TO formo3d_owner;'
        $null = Invoke-Compose $plan $bootstrap.Path @('exec', '--no-TTY', 'postgres', 'psql', '-X', '-v', 'ON_ERROR_STOP=1', '-U', 'formo3d_privilege_admin', '-d', 'formo3d_privilege_test') $schemaSql

        $oldEnv = @{}
        foreach ($key in @('APP_ENV', 'MIGRATOR_DATABASE_URL')) { $oldEnv[$key] = [Environment]::GetEnvironmentVariable($key, 'Process') }
        try {
            $migratorPassword = [Uri]::EscapeDataString($roleValues['formo3d_migrator'])
            $env:APP_ENV = 'privilege-test'
            $env:MIGRATOR_DATABASE_URL = "postgres://formo3d_migrator:$migratorPassword@127.0.0.1:5434/formo3d_privilege_test?sslmode=disable"
            Push-Location (Join-Path $script:RepoRoot 'backend')
            try {
                & go run ./cmd/migrate up *> $null
                if ($LASTEXITCODE -ne 0) { throw 'Official migrations failed; detailed output was suppressed.' }
            } finally { Pop-Location }
        } finally {
            foreach ($key in $oldEnv.Keys) { [Environment]::SetEnvironmentVariable($key, $oldEnv[$key], 'Process') }
        }

        $readySql = "SET search_path=public; SELECT current_database()||'|'||current_user||'|'||session_user||'|'||current_setting('server_version_num')||'|'||(SELECT version::text||'|'||dirty::text FROM public.schema_migrations)||'|'||current_schema()||'|'||current_setting('search_path')"
        $ready = Invoke-Compose $plan $bootstrap.Path @('exec', '--no-TTY', 'postgres', 'psql', '-X', '-qAt', '-v', 'ON_ERROR_STOP=1', '-U', 'formo3d_privilege_admin', '-d', 'formo3d_privilege_test', '-c', $readySql) $null
        if ($ready -ne 'formo3d_privilege_test|formo3d_privilege_admin|formo3d_privilege_admin|170006|31|false|public|public') {
            throw 'Disposable PostgreSQL identity/version/migration verification failed.'
        }
        $roleSql = @'
SELECT count(*) FROM pg_catalog.pg_roles
 WHERE rolname IN ('formo3d_migrator','formo3d_api','formo3d_payment_api','formo3d_webhook_ingress','formo3d_payment_worker','formo3d_email_worker','formo3d_integration_test')
   AND rolcanlogin AND NOT rolsuper AND NOT rolcreatedb AND NOT rolcreaterole AND NOT rolreplication AND NOT rolbypassrls;
'@
        $safeLoginCount = Invoke-Compose $plan $bootstrap.Path @('exec', '--no-TTY', 'postgres', 'psql', '-X', '-qAt', '-v', 'ON_ERROR_STOP=1', '-U', 'formo3d_privilege_admin', '-d', 'postgres', '-c', $roleSql) $null
        if ($safeLoginCount -ne '7') { throw 'Disposable login-role attributes did not match the least-privilege set.' }
        Write-Output ("Prepared disposable PostgreSQL run " + $RunId + '. No tests were run.')
        Write-Output ("State manifest: " + $manifestPath)
    } catch {
        Write-Error 'Preparation failed. Resources and manifest were retained for inspection; explicit Destroy authorization is required.'
        throw
    } finally {
        $roleValues.Clear()
        if ($null -ne $bootstrap) { $bootstrap.Value = $null }
    }
}

function Invoke-Destroy {
    if (-not $ConfirmDisposableEnvironment) { throw 'Destroy requires -ConfirmDisposableEnvironment.' }
    $null = Invoke-Docker @('info', '--format', '{{.ServerVersion}}') $null
    $manifest = Read-RunManifest
    $plan = [pscustomobject]@{ RunId = $manifest.run_id; Container = $manifest.container; Volume = $manifest.volume; Network = $manifest.network; Database = $manifest.database; OtherDatabase = $manifest.other_database; Host = $manifest.host; Port = $manifest.port; Image = $manifest.image; Migration = $manifest.migration; ServerVersion = $manifest.server_version_num }
    Remove-OwnedRun $plan
    Write-Output ("Destroyed only resources carrying this run's ownership labels: " + $RunId)
}

if ($Action -eq 'Plan') {
	$planId = $RunId
	if ([string]::IsNullOrWhiteSpace($planId)) { $planId = [Guid]::NewGuid().ToString().ToLowerInvariant() }
    Write-Output "run_id=$planId"
    Write-Output "container=formo3d-privilege-run-$planId"
    Write-Output "volume=formo3d-privilege-volume-$planId"
    Write-Output "network=formo3d-privilege-network-$planId"
    Write-Output 'target=127.0.0.1:5434/formo3d_privilege_test'
    Write-Output 'image=postgres:17.6; migration=31; server_version_num=170006'
    exit 0
}
if ($Action -eq 'Validate') { Invoke-Validate; exit 0 }
if ($Action -eq 'ValidateOwned') { Invoke-ValidateOwned; exit 0 }
if ($Action -eq 'Prepare') { Invoke-Prepare; exit 0 }
if ($Action -eq 'Destroy') { Invoke-Destroy; exit 0 }
