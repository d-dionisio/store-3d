Set-StrictMode -Version Latest

$script:RecoveryContainer = 'formo3d-postgres-privilege-test'
$script:RecoveryDatabase = 'formo3d_privilege_test'
$script:RecoveryHost = '127.0.0.1'
$script:RecoveryPort = 5434
$script:ExpectedVersion = 170006
$script:ExpectedMigration = 31
$script:SecretRoot = Join-Path $env:LOCALAPPDATA 'Formo3D\privilege-homologation\credentials'
$script:RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
$script:Alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-'

$script:CredentialMap = @(
    [pscustomobject]@{ Role='formo3d_privilege_admin'; PasswordFileEnv='PRIVILEGE_TEST_BOOTSTRAP_PASSWORD_FILE'; DSNEnv='PRIVILEGE_TEST_SETUP_DATABASE_URL'; FileName='formo3d_privilege_admin.secret' },
    [pscustomobject]@{ Role='formo3d_migrator'; PasswordFileEnv='PRIVILEGE_TEST_MIGRATOR_PASSWORD_FILE'; DSNEnv='PRIVILEGE_TEST_MIGRATOR_DATABASE_URL'; FileName='formo3d_migrator.secret' },
    [pscustomobject]@{ Role='formo3d_api'; PasswordFileEnv='PRIVILEGE_TEST_API_PASSWORD_FILE'; DSNEnv='PRIVILEGE_TEST_API_DATABASE_URL'; FileName='formo3d_api.secret' },
    [pscustomobject]@{ Role='formo3d_payment_api'; PasswordFileEnv='PRIVILEGE_TEST_PAYMENT_API_PASSWORD_FILE'; DSNEnv='PRIVILEGE_TEST_PAYMENT_API_DATABASE_URL'; FileName='formo3d_payment_api.secret' },
    [pscustomobject]@{ Role='formo3d_webhook_ingress'; PasswordFileEnv='PRIVILEGE_TEST_WEBHOOK_INGRESS_PASSWORD_FILE'; DSNEnv='PRIVILEGE_TEST_WEBHOOK_INGRESS_DATABASE_URL'; FileName='formo3d_webhook_ingress.secret' },
    [pscustomobject]@{ Role='formo3d_payment_worker'; PasswordFileEnv='PRIVILEGE_TEST_PAYMENT_WORKER_PASSWORD_FILE'; DSNEnv='PRIVILEGE_TEST_PAYMENT_WORKER_DATABASE_URL'; FileName='formo3d_payment_worker.secret' },
    [pscustomobject]@{ Role='formo3d_email_worker'; PasswordFileEnv='PRIVILEGE_TEST_EMAIL_WORKER_PASSWORD_FILE'; DSNEnv='PRIVILEGE_TEST_EMAIL_WORKER_DATABASE_URL'; FileName='formo3d_email_worker.secret' },
    [pscustomobject]@{ Role='formo3d_integration_test'; PasswordFileEnv='PRIVILEGE_TEST_INTEGRATION_PASSWORD_FILE'; DSNEnv='PRIVILEGE_TEST_INTEGRATION_DATABASE_URL'; FileName='formo3d_integration_test.secret' }
)

function Get-RecoveryCredentialMap { return @($script:CredentialMap | ForEach-Object { $_.PSObject.Copy() }) }

function New-RecoveryPassword {
    $rng = [System.Security.Cryptography.RandomNumberGenerator]::Create()
    $bytes = [byte[]]::new(64)
    try {
        $rng.GetBytes($bytes)
        $chars = [char[]]::new(64)
        for ($i = 0; $i -lt $bytes.Length; $i++) { $chars[$i] = $script:Alphabet[[int]($bytes[$i] -band 63)] }
        return [string]::new($chars)
    } finally {
        [Array]::Clear($bytes, 0, $bytes.Length)
        $rng.Dispose()
    }
}

function Assert-SecretFileSecurity {
    param([Parameter(Mandatory)][string]$Path, [Parameter(Mandatory)][bool]$Directory)
    Assert-NoCredentialReparsePoint -Path $Path
    $resolved = (Resolve-Path -LiteralPath $Path).Path
    if ($resolved.StartsWith($script:RepoRoot, [StringComparison]::OrdinalIgnoreCase)) { throw 'Credential files must be outside the repository.' }
    $acl = Get-Acl -LiteralPath $resolved
    if (-not $acl.AreAccessRulesProtected) { throw 'Credential ACL inheritance must be disabled.' }
    $currentSid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User
    $expected = @($currentSid.Value, 'S-1-5-18', 'S-1-5-32-544')
    $ownerSid = $null
    try { $ownerSid = $acl.GetOwner([System.Security.Principal.SecurityIdentifier]).Value }
    catch { throw 'Credential ACL owner could not be validated.' }
    if ($ownerSid -notin $expected) { throw 'Credential path has an unapproved owner.' }
    foreach ($rule in $acl.Access) {
        $sid = $rule.IdentityReference.Translate([System.Security.Principal.SecurityIdentifier]).Value
        if ($rule.AccessControlType -eq 'Allow' -and $sid -notin $expected) { throw 'Credential ACL permits an unapproved principal.' }
    }
    if ($Directory -and -not (Test-Path -LiteralPath $resolved -PathType Container)) { throw 'Credential root is not a directory.' }
    if (-not $Directory -and -not (Test-Path -LiteralPath $resolved -PathType Leaf)) { throw 'Credential path is not a file.' }
}

function Assert-NoCredentialReparsePoint {
    param([Parameter(Mandatory)][string]$Path)
    $current = [System.IO.Path]::GetFullPath($Path)
    while ($current) {
        if (Test-Path -LiteralPath $current) {
            $item = Get-Item -LiteralPath $current -Force
            if (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) { throw 'Credential path must not traverse a reparse point.' }
        }
        $parent = Split-Path -Parent $current
        if (-not $parent -or $parent -eq $current) { break }
        $current = $parent
    }
}

function Set-RestrictedAcl {
    param([Parameter(Mandatory)][string]$Path, [Parameter(Mandatory)][bool]$Directory)
    if ($Directory) { $acl = [System.Security.AccessControl.DirectorySecurity]::new() }
    else { $acl = [System.Security.AccessControl.FileSecurity]::new() }
    $acl.SetAccessRuleProtection($true, $false)
    $currentSid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User
    $principals = @($currentSid, [System.Security.Principal.SecurityIdentifier]::new('S-1-5-18'), [System.Security.Principal.SecurityIdentifier]::new('S-1-5-32-544'))
    foreach ($principal in $principals) {
        if ($Directory) {
            $inherit = [System.Security.AccessControl.InheritanceFlags]::ContainerInherit -bor [System.Security.AccessControl.InheritanceFlags]::ObjectInherit
            $rule = [System.Security.AccessControl.FileSystemAccessRule]::new($principal, 'FullControl', $inherit, 'None', 'Allow')
        } else {
            $rule = [System.Security.AccessControl.FileSystemAccessRule]::new($principal, 'FullControl', 'Allow')
        }
        [void]$acl.AddAccessRule($rule)
    }
    Set-Acl -LiteralPath $Path -AclObject $acl
}

function New-PrivilegeTestCredentialFiles {
    if (-not $env:LOCALAPPDATA) { throw 'LOCALAPPDATA is required for the protected credential directory.' }
    Assert-NoCredentialReparsePoint -Path $script:SecretRoot
    $parent = Split-Path -Parent $script:SecretRoot
    if (-not (Test-Path -LiteralPath $parent -PathType Container)) { [void](New-Item -ItemType Directory -Path $parent -Force) }
    if (-not (Test-Path -LiteralPath $script:SecretRoot)) {
        [void](New-Item -ItemType Directory -Path $script:SecretRoot)
        Set-RestrictedAcl -Path $script:SecretRoot -Directory $true
    } else { Assert-SecretFileSecurity -Path $script:SecretRoot -Directory $true }
    $secrets = @{}
    $previousPointers = @{}
    foreach ($entry in $script:CredentialMap) {
        $previousPointers[$entry.PasswordFileEnv] = [Environment]::GetEnvironmentVariable($entry.PasswordFileEnv, 'Process')
        $path = Join-Path $script:SecretRoot $entry.FileName
        if (Test-Path -LiteralPath $path) { throw 'A credential file already exists; refusing to overwrite it.' }
    }
    foreach ($entry in $script:CredentialMap) { $secrets[$entry.Role] = New-RecoveryPassword }
    if (@($secrets.Values | Select-Object -Unique).Count -ne $script:CredentialMap.Count) { throw 'CSPRNG produced a duplicate credential; no files were written.' }
    $created = [System.Collections.Generic.List[string]]::new()
    try {
        foreach ($entry in $script:CredentialMap) {
            $path = Join-Path $script:SecretRoot $entry.FileName
            $stream = [System.IO.File]::Open($path, [System.IO.FileMode]::CreateNew, [System.IO.FileAccess]::Write, [System.IO.FileShare]::None)
            $stream.Dispose()
            $created.Add($path)
            Set-RestrictedAcl -Path $path -Directory $false
            $encoding = [System.Text.UTF8Encoding]::new($false)
            [System.IO.File]::WriteAllText($path, $secrets[$entry.Role], $encoding)
            Assert-SecretFileSecurity -Path $path -Directory $false
        }
        foreach ($entry in $script:CredentialMap) {
            $path = Join-Path $script:SecretRoot $entry.FileName
            [Environment]::SetEnvironmentVariable($entry.PasswordFileEnv, $path, 'Process')
        }
    } catch {
        foreach ($entry in $script:CredentialMap) { [Environment]::SetEnvironmentVariable($entry.PasswordFileEnv, $previousPointers[$entry.PasswordFileEnv], 'Process') }
        if ($created.Count -gt 0) { throw 'Credential file preparation failed; protected partial files may remain and require manual review. No files were deleted.' }
        throw 'Credential file preparation failed before any credential files were created.'
    } finally {
        $secrets.Clear()
    }
    return [pscustomobject]@{ Result='PREPARED'; Files=$script:CredentialMap.Count; Scope='Process'; ValuesDisplayed=$false }
}

function Import-PrivilegeTestCredentialFiles {
    $previous = @{}
    foreach ($entry in $script:CredentialMap) {
        $path = Join-Path $script:SecretRoot $entry.FileName
        if (-not (Test-Path -LiteralPath $path -PathType Leaf)) { throw ($entry.PasswordFileEnv + ' is missing.') }
        Assert-SecretFileSecurity -Path $path -Directory $false
        $old = [Environment]::GetEnvironmentVariable($entry.PasswordFileEnv, 'Process')
        if (-not [string]::IsNullOrWhiteSpace($old) -and $old -ne $path) { throw ($entry.PasswordFileEnv + ' already points at another secret file; refusing replacement.') }
    }
    foreach ($entry in $script:CredentialMap) { $previous[$entry.PasswordFileEnv] = [Environment]::GetEnvironmentVariable($entry.PasswordFileEnv, 'Process') }
    try {
        foreach ($entry in $script:CredentialMap) { [Environment]::SetEnvironmentVariable($entry.PasswordFileEnv, (Join-Path $script:SecretRoot $entry.FileName), 'Process') }
        $loaded = @(); foreach ($entry in $script:CredentialMap) { $loaded += Read-RecoveryPassword $entry }
        if (@($loaded | Select-Object -Unique).Count -ne 8) { throw 'Credential files must contain eight independent values.' }
        $loaded = $null
    } catch {
        foreach ($name in $previous.Keys) { [Environment]::SetEnvironmentVariable($name, $previous[$name], 'Process') }
        throw 'Credential files could not be imported; Process pointers were restored.'
    }
    return [pscustomobject]@{ Result='IMPORTED'; Files=$script:CredentialMap.Count; Scope='Process'; ValuesDisplayed=$false }
}

function Read-RecoveryPassword {
    param([Parameter(Mandatory)]$Entry)
    $path = [Environment]::GetEnvironmentVariable($Entry.PasswordFileEnv, 'Process')
    if ([string]::IsNullOrWhiteSpace($path) -or -not (Test-Path -LiteralPath $path -PathType Leaf)) { throw ($Entry.PasswordFileEnv + ' is missing or invalid.') }
    Assert-SecretFileSecurity -Path $path -Directory $false
    $secret = [System.IO.File]::ReadAllText((Resolve-Path -LiteralPath $path).Path).Trim()
    if ($secret.Length -lt 32 -or $secret.Length -gt 128 -or $secret -notmatch '^[A-Za-z0-9_-]+$') { throw ($Entry.PasswordFileEnv + ' has an invalid secret format.') }
    return $secret
}

function Assert-ApprovedContainerDescriptor {
    param([Parameter(Mandatory)]$Descriptor)
    if ($Descriptor.PublishedBindingCount -ne 1) { throw 'Container descriptor does not match the single approved disposable target.' }
    if ($Descriptor.Name -ne $script:RecoveryContainer -or $Descriptor.State -ne 'running' -or $Descriptor.Health -ne 'healthy' -or $Descriptor.Image -ne 'postgres:17.6' -or $Descriptor.VolumeName -ne 'formo3d_postgres_privilege_test_data' -or $Descriptor.Database -ne $script:RecoveryDatabase -or $Descriptor.Host -ne $script:RecoveryHost -or [int]$Descriptor.Port -ne $script:RecoveryPort -or $Descriptor.PublishedHost -ne $script:RecoveryHost -or [int]$Descriptor.PublishedPort -ne $script:RecoveryPort) {
        throw 'Container descriptor does not match the single approved disposable target.'
    }
}

function Assert-LocalDockerEndpoint {
    param([Parameter(Mandatory)][string]$Endpoint)
    if ($Endpoint -notmatch '^npipe:/{2,4}\./pipe/[^/]+$') { throw 'Only a local Windows Docker named-pipe endpoint is permitted.' }
}

function New-PrivilegeTestDSN {
    param([Parameter(Mandatory)][string]$Role, [Parameter(Mandatory)][string]$Password)
    if ($Role -notin $script:CredentialMap.Role -or $Password.Length -lt 32 -or $Password.Length -gt 128 -or $Password -notmatch '^[A-Za-z0-9_-]+$') { throw 'Role or credential is not approved for privilege-test DSN construction.' }
    return "postgres://${Role}:$([Uri]::EscapeDataString($Password))@$($script:RecoveryHost):$($script:RecoveryPort)/$($script:RecoveryDatabase)?sslmode=disable"
}

function Assert-PrivilegeTestDSN {
    param([Parameter(Mandatory)][string]$DSN, [Parameter(Mandatory)][string]$Role)
    if ($Role -notin $script:CredentialMap.Role) { throw 'DSN identity is not approved.' }
    try { $uri = [Uri]$DSN } catch { throw 'DSN is invalid.' }
    if ($uri.Scheme -notin @('postgres','postgresql') -or $uri.Host -ne $script:RecoveryHost -or $uri.Port -ne $script:RecoveryPort -or $uri.AbsolutePath -ne "/$($script:RecoveryDatabase)" -or [Uri]::UnescapeDataString($uri.UserInfo.Split(':')[0]) -ne $Role) { throw 'DSN target or identity is not approved.' }
    if ($uri.Query -ne '?sslmode=disable') { throw 'DSN contains an unapproved or alternate connection option.' }
    return $uri
}

function Get-ContainerDescriptor {
    if (-not (Get-Command docker -ErrorAction SilentlyContinue)) { throw 'Docker CLI is unavailable.' }
    $endpoint = & docker context inspect --format '{{.Endpoints.docker.Host}}' 2>$null
    if ($LASTEXITCODE -ne 0) { throw 'Docker context endpoint could not be validated.' }
    Assert-LocalDockerEndpoint -Endpoint ([string]$endpoint)
    $engine = & docker version --format '{{.Server.Version}}' 2>$null
    if ($LASTEXITCODE -ne 0 -or -not $engine) { throw 'Docker Engine is unavailable.' }
    $raw = & docker inspect $script:RecoveryContainer --format '{{.State.Status}}|{{.State.Health.Status}}|{{.Config.Image}}|{{json .NetworkSettings.Ports}}|{{json .Mounts}}' 2>$null
    if ($LASTEXITCODE -ne 0 -or -not $raw) { throw 'The approved privilege-test container was not found.' }
    $parts = $raw -split '\|', 5
    $ports = $parts[3] | ConvertFrom-Json
    $allBindings = @($ports.PSObject.Properties | ForEach-Object { @($_.Value) })
    $binding = @($ports.'5432/tcp') | Where-Object { $_.HostIp -eq $script:RecoveryHost -and $_.HostPort -eq [string]$script:RecoveryPort }
    if ($allBindings.Count -ne 1 -or $binding.Count -ne 1) { throw 'The container does not publish only the approved loopback port mapping.' }
    $mounts = @($parts[4] | ConvertFrom-Json)
    $volume = @($mounts | Where-Object { $_.Destination -eq '/var/lib/postgresql/data' -and $_.Type -eq 'volume' })
    if ($volume.Count -ne 1) { throw 'The expected dedicated privilege-test volume is not mounted.' }
    $descriptor = [pscustomobject]@{ Name=$script:RecoveryContainer; State=$parts[0]; Health=$parts[1]; Image=$parts[2]; VolumeName=$volume[0].Name; Database=$script:RecoveryDatabase; Host=$script:RecoveryHost; Port=$script:RecoveryPort; PublishedHost=$binding[0].HostIp; PublishedPort=[int]$binding[0].HostPort; PublishedBindingCount=$allBindings.Count }
    Assert-ApprovedContainerDescriptor $descriptor
    return $descriptor
}

function Invoke-DockerPsql {
    param([Parameter(Mandatory)][string[]]$PsqlArgs, [AllowNull()][string]$InputText)
    $start = [System.Diagnostics.ProcessStartInfo]::new()
    $start.FileName = 'docker'
    $start.UseShellExecute = $false
    $start.RedirectStandardInput = $true
    $start.RedirectStandardOutput = $true
    $start.RedirectStandardError = $true
    [void]$start.ArgumentList.Add('exec')
    [void]$start.ArgumentList.Add('-i')
    [void]$start.ArgumentList.Add($script:RecoveryContainer)
    [void]$start.ArgumentList.Add('psql')
    foreach ($arg in $PsqlArgs) { [void]$start.ArgumentList.Add($arg) }
    $process = [System.Diagnostics.Process]::new()
    $process.StartInfo = $start
    if (-not $process.Start()) { throw 'Could not launch the isolated local PostgreSQL client.' }
    $outTask = $process.StandardOutput.ReadToEndAsync()
    $errTask = $process.StandardError.ReadToEndAsync()
    if ($null -ne $InputText) { $process.StandardInput.Write($InputText) }
    $process.StandardInput.Close()
    $process.WaitForExit()
    $stdout = $outTask.GetAwaiter().GetResult()
    $null = $errTask.GetAwaiter().GetResult()
    if ($process.ExitCode -ne 0) { throw 'The local PostgreSQL command failed; output was suppressed.' }
    return $stdout.Trim()
}

function Get-AdminReadiness {
    $sql = @'
BEGIN READ ONLY;
SELECT current_database() || '|' || session_user || '|' || current_user || '|' || current_setting('server_version_num') || '|' ||
       (SELECT version::text || ':' || dirty::text FROM public.schema_migrations LIMIT 1) || '|' ||
       (SELECT rolsuper::text FROM pg_catalog.pg_roles WHERE rolname = session_user) || '|' ||
       current_setting('shared_preload_libraries') || '|' ||
       (SELECT count(*)::text FROM pg_catalog.pg_roles WHERE rolname = ANY(ARRAY['formo3d_privilege_admin','formo3d_migrator','formo3d_api','formo3d_payment_api','formo3d_webhook_ingress','formo3d_payment_worker','formo3d_email_worker','formo3d_integration_test'])) || '|' ||
       (SELECT count(*)::text FROM pg_catalog.pg_roles WHERE rolname = ANY(ARRAY['formo3d_migrator','formo3d_api','formo3d_payment_api','formo3d_webhook_ingress','formo3d_payment_worker','formo3d_email_worker','formo3d_integration_test']) AND rolsuper);
ROLLBACK;
'@
    $result = Invoke-DockerPsql -PsqlArgs @('-X','-qAt','-w','-v','ON_ERROR_STOP=1','-h','/var/run/postgresql','-p','5432','-U','formo3d_privilege_admin','-d',$script:RecoveryDatabase,'-c',$sql) -InputText $null
    $fields = $result.Split('|')
    if ($fields.Count -ne 9 -or $fields[0] -ne $script:RecoveryDatabase -or $fields[1] -ne 'formo3d_privilege_admin' -or $fields[2] -ne 'formo3d_privilege_admin' -or [int]$fields[3] -ne $script:ExpectedVersion -or $fields[4] -ne '31:false' -or $fields[5] -ne 'true' -or -not [string]::IsNullOrWhiteSpace($fields[6]) -or $fields[7] -ne '8' -or $fields[8] -ne '0') {
        throw 'Read-only PostgreSQL preflight did not match the approved identity, version, migration, roles, or non-logging requirements.'
    }
    return $true
}

function Invoke-PrivilegeTestCredentialRotation {
    param([switch]$ConfirmRotation)
    if (-not $ConfirmRotation) { throw 'Password rotation requires -ConfirmRotation.' }
    $null = Get-ContainerDescriptor
    $secrets = @{}
    foreach ($entry in $script:CredentialMap) { $secrets[$entry.Role] = Read-RecoveryPassword $entry }
    $null = Get-AdminReadiness
    $rotated = [System.Collections.Generic.List[string]]::new()
    try {
        # Rotate setup last so the local administrative session remains usable on partial failure.
        $ordered = @($script:CredentialMap | Where-Object Role -ne 'formo3d_privilege_admin') + @($script:CredentialMap | Where-Object Role -eq 'formo3d_privilege_admin')
        foreach ($entry in $ordered) {
            $password = $secrets[$entry.Role]
            $stdin = "SET log_statement = 'none';`nSET log_min_duration_statement = -1;`nSET log_min_duration_sample = -1;`nSET log_min_error_statement = 'panic';`n\password $($entry.Role)`n$password`n$password`n\q`n"
            $null = Invoke-DockerPsql -PsqlArgs @('-X','-q','-w','-v','ON_ERROR_STOP=1','-h','/var/run/postgresql','-p','5432','-U','formo3d_privilege_admin','-d',$script:RecoveryDatabase) -InputText $stdin
            $rotated.Add($entry.Role)
            $stdin = $null
            $password = $null
        }
    } catch {
        $names = $rotated -join ', '
        throw "Credential rotation incomplete. Completed identities: $names. Keep all external credential files; rerun after investigating. No privilege properties were changed."
    } finally { $secrets.Clear() }
    return [pscustomobject]@{ Result='ROTATED'; Identities=$rotated.ToArray(); ValuesDisplayed=$false; PrivilegesChanged=$false }
}

function Set-PrivilegeTestProcessConfiguration {
    $newValues = @{}
    $dsns = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
    foreach ($entry in $script:CredentialMap) {
        $password = Read-RecoveryPassword $entry
        $dsn = New-PrivilegeTestDSN -Role $entry.Role -Password $password
        $null = Assert-PrivilegeTestDSN -DSN $dsn -Role $entry.Role
        if (-not $dsns.Add($dsn)) { throw 'Generated DSNs are not identity-distinct.' }
        $newValues[$entry.DSNEnv] = $dsn
        $password = $null
    }
    $previous = @{}; foreach ($name in $newValues.Keys) { $previous[$name] = [Environment]::GetEnvironmentVariable($name,'Process') }
    try { foreach ($name in $newValues.Keys) { [Environment]::SetEnvironmentVariable($name,$newValues[$name],'Process') } }
    catch { foreach ($name in $previous.Keys) { [Environment]::SetEnvironmentVariable($name,$previous[$name],'Process') }; throw 'DSN configuration failed; Process values were restored.' }
    return [pscustomobject]@{ Result='CONFIGURED'; Variables=@($script:CredentialMap | ForEach-Object DSNEnv); Scope='Process'; ValuesDisplayed=$false }
}

function Test-PrivilegeTestProcessConnections {
    $null = Get-ContainerDescriptor
    if (-not (Get-Command psql -ErrorAction SilentlyContinue)) { throw 'A local psql client is required for password-authenticated read-only validation; no secret will be passed in process arguments.' }
    $results = [System.Collections.Generic.List[object]]::new()
    $seen = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
    foreach ($entry in $script:CredentialMap) {
        $dsn = [Environment]::GetEnvironmentVariable($entry.DSNEnv, 'Process')
        if ([string]::IsNullOrWhiteSpace($dsn)) { throw ($entry.DSNEnv + ' is absent; no fallback is permitted.') }
        try { $uri = Assert-PrivilegeTestDSN -DSN $dsn -Role $entry.Role } catch { throw ($entry.DSNEnv + ' does not identify its approved role and destination.') }
        if (-not $seen.Add($dsn)) { throw 'Privilege-test DSNs must be independent.' }
        $password = [Uri]::UnescapeDataString($uri.UserInfo.Substring($uri.UserInfo.IndexOf(':') + 1))
        if ($password -cne (Read-RecoveryPassword $entry)) { throw ($entry.DSNEnv + ' does not match its external credential file.') }
        $processNames = @('PGHOST','PGHOSTADDR','PGPORT','PGDATABASE','PGUSER','PGPASSWORD','PGSSLMODE','PGSERVICE','PGSERVICEFILE','PGOPTIONS','PGTARGETSESSIONATTRS','PGLOADBALANCEHOSTS')
        $previous = @{}; foreach ($name in $processNames) { $previous[$name] = [Environment]::GetEnvironmentVariable($name,'Process') }
        $previousDSNs = @{}; foreach ($other in $script:CredentialMap) { $previousDSNs[$other.DSNEnv] = [Environment]::GetEnvironmentVariable($other.DSNEnv,'Process'); [Environment]::SetEnvironmentVariable($other.DSNEnv,$null,'Process') }
        try {
            [Environment]::SetEnvironmentVariable('PGHOST',$script:RecoveryHost,'Process'); [Environment]::SetEnvironmentVariable('PGHOSTADDR',$null,'Process'); [Environment]::SetEnvironmentVariable('PGPORT',[string]$script:RecoveryPort,'Process')
            [Environment]::SetEnvironmentVariable('PGDATABASE',$script:RecoveryDatabase,'Process'); [Environment]::SetEnvironmentVariable('PGUSER',$entry.Role,'Process')
            [Environment]::SetEnvironmentVariable('PGPASSWORD',$password,'Process'); [Environment]::SetEnvironmentVariable('PGSSLMODE','disable','Process')
            foreach ($name in @('PGSERVICE','PGSERVICEFILE','PGOPTIONS','PGTARGETSESSIONATTRS','PGLOADBALANCEHOSTS')) { [Environment]::SetEnvironmentVariable($name,$null,'Process') }
            $sql = "BEGIN READ ONLY; SELECT current_database() || '|' || session_user || '|' || current_setting('server_version_num') || '|' || (SELECT version::text || ':' || dirty::text FROM public.schema_migrations LIMIT 1); ROLLBACK;"
            $output = & psql -X -qAt -w -v ON_ERROR_STOP=1 -c $sql 2>$null
            if ($LASTEXITCODE -ne 0 -or [string]$output -ne "$($script:RecoveryDatabase)|$($entry.Role)|$($script:ExpectedVersion)|31:false") { throw ($entry.DSNEnv + ' failed read-only identity validation.') }
            $results.Add([pscustomobject]@{ Identity=$entry.Role; Status='PASS' })
        } finally {
            foreach ($name in $previous.Keys) { [Environment]::SetEnvironmentVariable($name,$previous[$name],'Process') }
            foreach ($name in $previousDSNs.Keys) { [Environment]::SetEnvironmentVariable($name,$previousDSNs[$name],'Process') }
            $password = $null; $dsn = $null; $output = $null
        }
    }
    return [pscustomobject]@{ Result='VALIDATED'; Connections=$results.ToArray(); ValuesDisplayed=$false }
}

function Invoke-PrivilegeCredentialRecoverySelfTest {
    $expectedRoles = @('formo3d_privilege_admin','formo3d_migrator','formo3d_api','formo3d_payment_api','formo3d_webhook_ingress','formo3d_payment_worker','formo3d_email_worker','formo3d_integration_test')
    if ($script:CredentialMap.Count -ne 8 -or @($script:CredentialMap.Role | Select-Object -Unique).Count -ne 8 -or @($script:CredentialMap.DSNEnv | Select-Object -Unique).Count -ne 8 -or @($script:CredentialMap.PasswordFileEnv | Select-Object -Unique).Count -ne 8 -or (Compare-Object $expectedRoles @($script:CredentialMap.Role))) { throw 'Credential map self-test failed.' }
    $synthetic = [pscustomobject]@{ Name=$script:RecoveryContainer; State='running'; Health='healthy'; Image='postgres:17.6'; VolumeName='formo3d_postgres_privilege_test_data'; Database=$script:RecoveryDatabase; Host=$script:RecoveryHost; Port=5434; PublishedHost=$script:RecoveryHost; PublishedPort=5434; PublishedBindingCount=1 }
    Assert-ApprovedContainerDescriptor $synthetic
    Assert-LocalDockerEndpoint -Endpoint 'npipe:////./pipe/dockerDesktopLinuxEngine'
    foreach ($endpoint in @('tcp://127.0.0.1:2375','ssh://remote.example','unix:///var/run/docker.sock')) {
        $rejected = $false; try { Assert-LocalDockerEndpoint -Endpoint $endpoint } catch { $rejected = $true }; if (-not $rejected) { throw 'Remote Docker endpoint guard self-test failed.' }
    }
    $rejected = $false
    try { $bad = $synthetic.PSObject.Copy(); $bad.Port=5433; Assert-ApprovedContainerDescriptor $bad } catch { $rejected = $true }
    if (-not $rejected) { throw 'Wrong-port guard self-test failed.' }
    $rejected = $false
    try { $bad = $synthetic.PSObject.Copy(); $bad.PublishedBindingCount=2; Assert-ApprovedContainerDescriptor $bad } catch { $rejected = $true }
    if (-not $rejected) { throw 'Additional-port binding guard self-test failed.' }
    foreach ($field in @('Name','State','Health','Image','VolumeName','Database','Host','PublishedHost')) {
        $rejected = $false
        try { $bad = $synthetic.PSObject.Copy(); $bad.$field = 'unapproved'; Assert-ApprovedContainerDescriptor $bad } catch { $rejected = $true }
        if (-not $rejected) { throw 'Container identity guard self-test failed.' }
    }
    foreach ($field in @('Port','PublishedPort')) {
        $rejected = $false
        try { $bad = $synthetic.PSObject.Copy(); $bad.$field = 5433; Assert-ApprovedContainerDescriptor $bad } catch { $rejected = $true }
        if (-not $rejected) { throw 'Container port guard self-test failed.' }
    }
    $sampleSecret = ('a' * 64)
    $sampleDSN = New-PrivilegeTestDSN -Role 'formo3d_api' -Password $sampleSecret
    $null = Assert-PrivilegeTestDSN -DSN $sampleDSN -Role 'formo3d_api'
    foreach ($badDsn in @('postgres://formo3d_api:fake@127.0.0.1:5433/formo3d_privilege_test?sslmode=disable','postgres://formo3d_api:fake@127.0.0.1:5434/loja_3d_test?sslmode=disable','postgres://formo3d_payment_api:fake@127.0.0.1:5434/formo3d_privilege_test?sslmode=disable','postgres://formo3d_api:fake@127.0.0.1:5434/formo3d_privilege_test?sslmode=disable&hostaddr=127.0.0.1')) {
        $reject = $false; try { $null = Assert-PrivilegeTestDSN -DSN $badDsn -Role 'formo3d_api' } catch { $reject = $true }; if (-not $reject) { throw 'Adversarial DSN self-test failed.' }
    }
    $sampleDSN = $null; $sampleSecret = $null
    $generated = @(); for ($i=0;$i -lt 8;$i++) { $secret=New-RecoveryPassword; if ($secret.Length -ne 64 -or $secret -notmatch '^[A-Za-z0-9_-]{64}$') { throw 'Credential generator self-test failed.' }; $generated += $secret }
    if (@($generated | Select-Object -Unique).Count -ne 8) { throw 'Independent credential generation self-test failed.' }
    $generated = $null
    return [pscustomobject]@{ Result='PASS'; Checks=5; DatabaseConnections=0; RotationExecuted=$false; ValuesDisplayed=$false }
}

Export-ModuleMember -Function Get-RecoveryCredentialMap, New-PrivilegeTestCredentialFiles, Import-PrivilegeTestCredentialFiles, Invoke-PrivilegeTestCredentialRotation, Set-PrivilegeTestProcessConfiguration, Test-PrivilegeTestProcessConnections, Invoke-PrivilegeCredentialRecoverySelfTest
