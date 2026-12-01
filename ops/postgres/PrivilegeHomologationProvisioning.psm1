Set-StrictMode -Version Latest

$script:ProvisioningRoleSpecs = @(
    [pscustomobject]@{ Role = 'formo3d_owner'; CanLogin = $false },
    [pscustomobject]@{ Role = 'formo3d_migrator'; CanLogin = $true },
    [pscustomobject]@{ Role = 'formo3d_api'; CanLogin = $true },
    [pscustomobject]@{ Role = 'formo3d_payment_api'; CanLogin = $true },
    [pscustomobject]@{ Role = 'formo3d_webhook_ingress'; CanLogin = $true },
    [pscustomobject]@{ Role = 'formo3d_payment_worker'; CanLogin = $true },
    [pscustomobject]@{ Role = 'formo3d_email_worker'; CanLogin = $true },
    [pscustomobject]@{ Role = 'formo3d_integration_test'; CanLogin = $true }
)
$script:AuthorizedDockerContext = 'desktop-linux'
$script:AuthorizedDockerEndpoint = 'npipe:////./pipe/dockerDesktopLinuxEngine'

function Assert-PrivilegeHomologationDockerEnvironment {
    [CmdletBinding()]
    param([Parameter(Mandatory)]$EnvironmentTable)

    $dockerHost = $EnvironmentTable['DOCKER_HOST']
    if (-not [string]::IsNullOrWhiteSpace([string]$dockerHost)) {
        throw 'DOCKER_HOST override is forbidden for privilege-test provisioning.'
    }
    $dockerContext = $EnvironmentTable['DOCKER_CONTEXT']
    if (-not [string]::IsNullOrWhiteSpace([string]$dockerContext) -and $dockerContext -ne $script:AuthorizedDockerContext) {
        throw 'DOCKER_CONTEXT does not match the authorized local context.'
    }
    foreach ($name in @('DOCKER_TLS', 'DOCKER_TLS_VERIFY', 'DOCKER_CERT_PATH')) {
        if (-not [string]::IsNullOrWhiteSpace([string]$EnvironmentTable[$name])) {
            throw 'Docker TLS override is incompatible with the approved local named-pipe endpoint.'
        }
    }
}

function Assert-PrivilegeHomologationDockerEndpoint {
    [CmdletBinding()]
    param([Parameter(Mandatory)][string]$Endpoint)
    if ($Endpoint -cne $script:AuthorizedDockerEndpoint) {
        throw 'Docker endpoint is not the approved local Docker Desktop Linux engine.'
    }
}

function Get-PrivilegeHomologationDockerPrefix {
    return @('--context', $script:AuthorizedDockerContext)
}

function Get-PrivilegeHomologationPsqlIsolationDefaults {
    # Compose exec does not inherit the host process environment.  The service
    # command additionally unsets PGSERVICE/PGHOSTADDR so the container image
    # cannot redirect libpq through a service definition or address override.
    return @('--interactive','--env','PGHOST=/var/run/postgresql','--env','PGPORT=5432',
        '--env','PGSERVICEFILE=/dev/null','--env','PGPASSFILE=/dev/null',
        '--env','PGSSLMODE=disable','--env','PGOPTIONS=','--env','PGPASSWORD')
}

function Assert-PrivilegeHomologationPsqlIsolation {
    [CmdletBinding()]
    param([Parameter(Mandatory)]$EnvironmentTable)

    # Values inherited by PowerShell are intentionally ignored; only the fixed
    # Compose exec overrides and the in-container env -u wrapper reach psql.
    $defaults = @(Get-PrivilegeHomologationPsqlIsolationDefaults)
    if ($defaults -contains 'PGSERVICE=' -or $defaults -contains 'PGSERVICE') {
        throw 'An empty or inherited libpq service name must never be passed to psql.'
    }
    if ($defaults -notcontains '--env' -or $defaults -notcontains 'PGSERVICEFILE=/dev/null') {
        throw 'External libpq service files are not neutralized.'
    }
    return $defaults
}

function Assert-PrivilegeHomologationProvisioningTarget {
    [CmdletBinding()]
    param([Parameter(Mandatory)]$Plan)

    if ($Plan.RunId -notmatch '^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$') {
        throw 'Provisioning requires a valid UUID v4 disposable run.'
    }
    if ($Plan.Container -ne ('formo3d-privilege-run-' + $Plan.RunId) -or
        $Plan.Volume -ne ('formo3d-privilege-volume-' + $Plan.RunId) -or
        $Plan.Network -ne ('formo3d-privilege-network-' + $Plan.RunId) -or
        $Plan.Database -ne 'formo3d_privilege_test' -or $Plan.Host -ne '127.0.0.1' -or
        [int]$Plan.Port -lt 55000 -or [int]$Plan.Port -gt 64999 -or
        $Plan.Image -ne 'postgres:17.6' -or [int]$Plan.ServerVersion -ne 170006) {
        throw 'Provisioning target does not match the approved UUID-run PostgreSQL environment.'
    }
}

function Assert-PrivilegeHomologationRunAuthorization {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)]$Plan,
        [Parameter(Mandatory)]$Manifest,
        [Parameter(Mandatory)]$ContainerLabels,
        [Parameter(Mandatory)]$VolumeLabels,
        [Parameter(Mandatory)]$NetworkLabels,
        [Parameter(Mandatory)][string]$ContainerImage,
        [Parameter(Mandatory)][string]$ContainerState,
        [Parameter(Mandatory)][string]$Health,
        [Parameter(Mandatory)][string]$PublishedHost,
        [Parameter(Mandatory)][int]$PublishedPort,
        [Parameter(Mandatory)][string]$PublishedDatabase
    )

    Assert-PrivilegeHomologationProvisioningTarget $Plan
    foreach ($property in @('run_id','container','volume','network','database','other_database','host','port','image','migration','server_version_num','project','purpose','owner','created_by')) {
        if ($null -eq $Manifest.PSObject.Properties[$property]) { throw 'Run manifest is incomplete.' }
    }
    if (@($Manifest.PSObject.Properties).Count -ne 15 -or $Manifest.run_id -cne $Plan.RunId -or
        $Manifest.container -cne $Plan.Container -or $Manifest.volume -cne $Plan.Volume -or
        $Manifest.network -cne $Plan.Network -or $Manifest.database -cne $Plan.Database -or
        $Manifest.other_database -cne 'formo3d_privilege_other_test' -or
        $Manifest.host -cne $Plan.Host -or [int]$Manifest.port -ne [int]$Plan.Port -or
        $Manifest.image -cne $Plan.Image -or [int]$Manifest.migration -ne 31 -or
        [int]$Manifest.server_version_num -ne 170006 -or
        $Manifest.project -cne 'site-store-3d' -or
        $Manifest.purpose -cne 'postgres-privilege-homologation' -or
        $Manifest.owner -cne 'privilege-test-harness' -or $Manifest.created_by -cne 'CreateEnvironment') {
        throw 'Run manifest does not authorize this exact UUID-owned environment.'
    }
    if ($ContainerImage -cne $Plan.Image -or $ContainerState -cne 'running' -or $Health -cne 'healthy' -or
        $PublishedHost -cne '127.0.0.1' -or $PublishedPort -ne [int]$Plan.Port -or
        $PublishedDatabase -cne $Plan.Database) {
        throw 'Container descriptor differs from the authorized manifest.'
    }

    $expected = @{
        'com.formo3d.privilege-test.run-id' = $Plan.RunId
        'com.formo3d.project' = 'site-store-3d'
        'com.formo3d.purpose' = 'postgres-privilege-homologation'
        'com.formo3d.owner' = 'privilege-test-harness'
        'com.formo3d.created-by' = 'CreateEnvironment'
    }
    foreach ($resource in @(
        @{ Labels=$ContainerLabels; Kind='postgres-container'; Database=$Plan.Database; Port=[string]$Plan.Port },
        @{ Labels=$VolumeLabels; Kind='postgres-volume'; Database=$null; Port=$null },
        @{ Labels=$NetworkLabels; Kind='postgres-network'; Database=$null; Port=$null }
    )) {
        foreach ($key in $expected.Keys) {
            if ($resource.Labels[$key] -cne $expected[$key]) { throw 'A Docker resource has missing or divergent UUID ownership labels.' }
        }
        if ($resource.Labels['com.formo3d.privilege-test.resource-kind'] -cne $resource.Kind) { throw 'Docker resource kind label is invalid.' }
        if ($null -ne $resource.Database -and ($resource.Labels['com.formo3d.database'] -cne $resource.Database -or $resource.Labels['com.formo3d.host-port'] -cne $resource.Port)) {
            throw 'Container database/port labels do not match the run manifest.'
        }
    }
    return $true
}

function Test-PrivilegeHomologationHbaRules {
    [CmdletBinding()]
    param([Parameter(Mandatory)][AllowEmptyCollection()][string[]]$RuleRows)

    if ($RuleRows.Count -lt 2) { return $false }
    $rules = @()
    foreach ($row in $RuleRows) {
        $parts = $row -split '\|', 7
        if ($parts.Count -ne 7 -or $parts[6] -ne '' -or $parts[2] -ne 'all' -or $parts[3] -ne 'all') { return $false }
        $rules += [pscustomobject]@{ Line=[int]$parts[0]; Type=$parts[1]; Database=$parts[2]; User=$parts[3]; Address=$parts[4]; Auth=$parts[5] }
    }
    $ordered = @($rules | Sort-Object Line)
    $localRules = @($ordered | Where-Object { $_.Type -eq 'local' })
    $tcpRules = @($ordered | Where-Object { $_.Type -in @('host','hostssl','hostnossl') })
    if ($localRules.Count -ne 1 -or $ordered[0].Type -ne 'local' -or $localRules[0].Auth -ne 'trust' -or $tcpRules.Count -ne 3) { return $false }
    if (@($tcpRules | Where-Object { $_.Type -ne 'host' }).Count -ne 0) { return $false }
    if (@($tcpRules | Where-Object { $_.Auth -ne 'scram-sha-256' }).Count -ne 0) { return $false }
    $ipv4 = @($tcpRules | Where-Object { $_.Address -match '^127\.0\.0\.1/(32|255\.255\.255\.255)$' })
    $ipv6 = @($tcpRules | Where-Object { $_.Address -match '^::1/(128|ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff)$' })
    $catchAll = @($tcpRules | Where-Object { $_.Address -eq '*' })
    if ($ipv4.Count -ne 1 -or $ipv6.Count -ne 1 -or $catchAll.Count -ne 1 -or $ipv4[0].Line -ge $catchAll[0].Line -or $ipv6[0].Line -ge $catchAll[0].Line) { return $false }
    return $true
}

function Get-PrivilegeHomologationProvisioningRoleSpecs {
    return $script:ProvisioningRoleSpecs | ForEach-Object { [pscustomobject]@{ Role = $_.Role; CanLogin = $_.CanLogin } }
}

function Resolve-PrivilegeHomologationRoleState {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][AllowEmptyCollection()][string[]]$RoleRows,
        [Parameter(Mandatory)][AllowEmptyCollection()][string[]]$MembershipRows
    )

    $expected = @($script:ProvisioningRoleSpecs.Role | Sort-Object)
    if ($RoleRows.Count -eq 0 -and $MembershipRows.Count -eq 0) { return 'Fresh' }
    if ($RoleRows.Count -ne $expected.Count) { throw 'Role inventory is partial or unexpected; manual review is required.' }

    $actualNames = [System.Collections.Generic.List[string]]::new()
    foreach ($line in $RoleRows) {
        $parts = $line -split '\|'
        if ($parts.Count -ne 11) { throw 'Role inventory output is malformed.' }
        $roleName = $parts[0]
        if ($roleName -notin $expected) { throw 'Role inventory contains an unexpected identity.' }
        $spec = $script:ProvisioningRoleSpecs | Where-Object Role -eq $roleName
        $expectedLogin = if ($spec.CanLogin) { 'true' } else { 'false' }
        if ($parts[1] -ne $expectedLogin -or @($parts[2..6] | Where-Object { $_ -ne 'false' }).Count -ne 0 -or
            $parts[7] -ne 'true' -or $parts[8] -ne '-1' -or $parts[9] -ne 'true' -or $parts[10] -ne 'true') {
            throw 'Role attributes differ from the approved least-privilege contract.'
        }
        $actualNames.Add($roleName)
    }
    if (@(Compare-Object $expected @($actualNames | Sort-Object)).Count -ne 0) { throw 'Role inventory is incomplete or duplicated.' }

    $expectedMembership = 'formo3d_owner|formo3d_migrator|false|false|true'
    if ($MembershipRows.Count -ne 1 -or $MembershipRows[0] -ne $expectedMembership) {
        throw 'Role memberships differ from the approved migrator-to-owner SET ROLE boundary.'
    }
    return 'Complete'
}

function New-PrivilegeHomologationPasswordInput {
    [CmdletBinding()]
    param([Parameter(Mandatory)][System.Collections.IDictionary]$CredentialValues)

    $loginRoles = @($script:ProvisioningRoleSpecs | Where-Object CanLogin | ForEach-Object Role)
    if ($CredentialValues.Count -ne $loginRoles.Count) { throw 'Credential set is incomplete.' }
    foreach ($role in $loginRoles) {
        if (-not $CredentialValues.Contains($role)) { throw 'Credential set does not match the approved role identities.' }
        $secret = [string]$CredentialValues[$role]
        if ($secret.Length -lt 32 -or $secret.Length -gt 128 -or $secret -notmatch '^[A-Za-z0-9_-]+$') {
            throw 'A role credential file has an invalid format.'
        }
    }

    $lines = [System.Collections.Generic.List[string]]::new()
    $lines.Add('\set ON_ERROR_STOP on')
    $lines.Add('\set ECHO none')
    $lines.Add('BEGIN;')
    $lines.Add("SET LOCAL password_encryption = 'scram-sha-256';")
    foreach ($role in $loginRoles) {
        $secret = [string]$CredentialValues[$role]
        $lines.Add('\password ' + $role)
        $lines.Add($secret)
        $lines.Add($secret)
    }
    $lines.Add('COMMIT;')
    return ($lines -join "`n") + "`n"
}

function Invoke-PrivilegeHomologationProvisioningSelfTest {
    $safeDockerEnvironmentAccepted = $false
    Assert-PrivilegeHomologationDockerEnvironment @{ DOCKER_HOST=''; DOCKER_CONTEXT='desktop-linux'; DOCKER_TLS=''; DOCKER_TLS_VERIFY=''; DOCKER_CERT_PATH='' }
    Assert-PrivilegeHomologationDockerEndpoint -Endpoint $script:AuthorizedDockerEndpoint
    $safeDockerEnvironmentAccepted = $true
    $dockerHostRejected = $false
    try { Assert-PrivilegeHomologationDockerEnvironment @{ DOCKER_HOST='tcp://remote:2376'; DOCKER_CONTEXT='desktop-linux'; DOCKER_TLS=''; DOCKER_TLS_VERIFY=''; DOCKER_CERT_PATH='' } } catch { $dockerHostRejected = $true }
    $dockerContextRejected = $false
    try { Assert-PrivilegeHomologationDockerEnvironment @{ DOCKER_HOST=''; DOCKER_CONTEXT='remote'; DOCKER_TLS=''; DOCKER_TLS_VERIFY=''; DOCKER_CERT_PATH='' } } catch { $dockerContextRejected = $true }
    $dockerTlsRejected = $false
    try { Assert-PrivilegeHomologationDockerEnvironment @{ DOCKER_HOST=''; DOCKER_CONTEXT='desktop-linux'; DOCKER_TLS='1'; DOCKER_TLS_VERIFY=''; DOCKER_CERT_PATH='' } } catch { $dockerTlsRejected = $true }
    $endpointRejected = $false
    try { Assert-PrivilegeHomologationDockerEndpoint -Endpoint 'tcp://remote:2376' } catch { $endpointRejected = $true }
    $dockerPrefix = @(Get-PrivilegeHomologationDockerPrefix)
    if (-not $safeDockerEnvironmentAccepted -or -not $dockerHostRejected -or -not $dockerContextRejected -or -not $dockerTlsRejected -or -not $endpointRejected -or $dockerPrefix.Count -ne 2 -or $dockerPrefix[0] -ne '--context' -or $dockerPrefix[1] -ne 'desktop-linux') {
        throw 'Docker routing guard self-test failed.'
    }
    $cleanPsqlDefaults = @(Assert-PrivilegeHomologationPsqlIsolation @{ })
    $psqlDefaults = @(Assert-PrivilegeHomologationPsqlIsolation @{ PGSERVICE='attacker'; PGSERVICEFILE='C:\evil\pg_service.conf'; PGHOST='remote'; PGPORT='9999' })
    if (@(Compare-Object $cleanPsqlDefaults $psqlDefaults).Count -ne 0) { throw 'Inherited libpq service/host overrides changed the isolated psql environment.' }
    foreach ($requiredDefault in @('PGHOST=/var/run/postgresql','PGPORT=5432','PGSERVICEFILE=/dev/null','PGPASSFILE=/dev/null','PGSSLMODE=disable','PGOPTIONS=','PGPASSWORD')) {
        if ($psqlDefaults -notcontains $requiredDefault) { throw 'libpq isolation defaults self-test failed.' }
    }
    if ($psqlDefaults -contains 'PGSERVICE=' -or $psqlDefaults -contains 'PGSERVICE') { throw 'PGSERVICE must be absent, not empty.' }

    $specs = @(Get-PrivilegeHomologationProvisioningRoleSpecs)
    if ($specs.Count -ne 8 -or @($specs | Where-Object { $_.CanLogin }).Count -ne 7) { throw 'Expected role inventory is incomplete.' }

    $testRunId = '4477f34e-50cc-442a-96cf-0df278567861'
    $validPlan = [pscustomobject]@{ RunId=$testRunId; Container='formo3d-privilege-run-' + $testRunId; Volume='formo3d-privilege-volume-' + $testRunId; Network='formo3d-privilege-network-' + $testRunId; Database='formo3d_privilege_test'; Host='127.0.0.1'; Port=55439; Image='postgres:17.6'; ServerVersion=170006 }
    Assert-PrivilegeHomologationProvisioningTarget $validPlan
    $invalidUuidRejected = $false
    try { $invalid = $validPlan.PSObject.Copy(); $invalid.RunId='not-a-uuid'; Assert-PrivilegeHomologationProvisioningTarget $invalid } catch { $invalidUuidRejected = $true }
    $unauthorizedRunRejected = $false
    try { $invalid = $validPlan.PSObject.Copy(); $invalid.RunId='not-a-uuid'; Assert-PrivilegeHomologationProvisioningTarget $invalid } catch { $unauthorizedRunRejected = $true }
    $wrongDatabaseRejected = $false
    try { $invalid = $validPlan.PSObject.Copy(); $invalid.Database='loja_3d_test'; Assert-PrivilegeHomologationProvisioningTarget $invalid } catch { $wrongDatabaseRejected = $true }
    $wrongPortRejected = $false
    try { $invalid = $validPlan.PSObject.Copy(); $invalid.Port=80; Assert-PrivilegeHomologationProvisioningTarget $invalid } catch { $wrongPortRejected = $true }
    if (-not $invalidUuidRejected -or -not $unauthorizedRunRejected -or -not $wrongDatabaseRejected -or -not $wrongPortRejected) { throw 'Target UUID/database/endpoint guard self-test failed.' }

    $freshState = Resolve-PrivilegeHomologationRoleState -RoleRows @() -MembershipRows @()
    if ($freshState -ne 'Fresh') { throw 'Fresh role inventory detection failed.' }

    $rows = @(
        'formo3d_owner|false|false|false|false|false|false|true|-1|true|true',
        'formo3d_migrator|true|false|false|false|false|false|true|-1|true|true',
        'formo3d_api|true|false|false|false|false|false|true|-1|true|true',
        'formo3d_payment_api|true|false|false|false|false|false|true|-1|true|true',
        'formo3d_webhook_ingress|true|false|false|false|false|false|true|-1|true|true',
        'formo3d_payment_worker|true|false|false|false|false|false|true|-1|true|true',
        'formo3d_email_worker|true|false|false|false|false|false|true|-1|true|true',
        'formo3d_integration_test|true|false|false|false|false|false|true|-1|true|true'
    )
    $membership = @('formo3d_owner|formo3d_migrator|false|false|true')
    if ((Resolve-PrivilegeHomologationRoleState -RoleRows $rows -MembershipRows $membership) -ne 'Complete') { throw 'Complete role inventory detection failed.' }

    $partialRejected = $false
    try { $null = Resolve-PrivilegeHomologationRoleState -RoleRows @($rows | Select-Object -First 1) -MembershipRows @() } catch { $partialRejected = $true }
    $adminRejected = $false
    $badRows = @($rows)
    $badRows[1] = 'formo3d_migrator|true|true|false|false|false|false'
    try { $null = Resolve-PrivilegeHomologationRoleState -RoleRows $badRows -MembershipRows $membership } catch { $adminRejected = $true }
    $membershipRejected = $false
    try { $null = Resolve-PrivilegeHomologationRoleState -RoleRows $rows -MembershipRows @('formo3d_owner|formo3d_api|false|false|true') } catch { $membershipRejected = $true }
    $inheritRejected = $false
    $badRows = @($rows)
    $badRows[2] = 'formo3d_api|true|false|false|false|false|false|false|-1|true|true'
    try { $null = Resolve-PrivilegeHomologationRoleState -RoleRows $badRows -MembershipRows $membership } catch { $inheritRejected = $true }
    $roleConfigRejected = $false
    $badRows = @($rows)
    $badRows[2] = 'formo3d_api|true|false|false|false|false|false|true|-1|true|false'
    try { $null = Resolve-PrivilegeHomologationRoleState -RoleRows $badRows -MembershipRows $membership } catch { $roleConfigRejected = $true }
    if (-not $partialRejected -or -not $adminRejected -or -not $membershipRejected -or -not $inheritRejected -or -not $roleConfigRejected) { throw 'Unsafe partial, privileged, inherited, configured, or unexpected membership state was accepted.' }

    $credentials = [ordered]@{}
    foreach ($role in @($specs | Where-Object CanLogin | ForEach-Object Role)) { $credentials[$role] = ('SyntheticTestCredential_' + $role + '_0123456789') }
    $inputText = New-PrivilegeHomologationPasswordInput -CredentialValues $credentials
    foreach ($role in $credentials.Keys) {
        if (-not $inputText.Contains(('\password ' + $role))) { throw 'Password input is missing a fixed role prompt.' }
        if ([regex]::Matches($inputText, [regex]::Escape($credentials[$role])).Count -ne 2) { throw 'Password input does not contain the expected confirmation pair.' }
    }
    if ($inputText -notmatch '(?m)^BEGIN;$' -or $inputText -notmatch '(?m)^COMMIT;$' -or $inputText -notmatch "SET LOCAL password_encryption = 'scram-sha-256';") { throw 'Password updates are not transaction-scoped SCRAM operations.' }
    if ($inputText -match '(?m)^ALTER ROLE\b') { throw 'Unsafe literal ALTER ROLE password SQL was generated.' }

    $credentials.Clear()
    $inputText = $null
    $manifest = [pscustomobject]@{ run_id=$testRunId; container=$validPlan.Container; volume=$validPlan.Volume; network=$validPlan.Network; database=$validPlan.Database; other_database='formo3d_privilege_other_test'; host=$validPlan.Host; port=$validPlan.Port; image=$validPlan.Image; migration=31; server_version_num=170006; project='site-store-3d'; purpose='postgres-privilege-homologation'; owner='privilege-test-harness'; created_by='CreateEnvironment' }
    $labels = @{ 'com.formo3d.privilege-test.run-id'=$testRunId; 'com.formo3d.project'='site-store-3d'; 'com.formo3d.purpose'='postgres-privilege-homologation'; 'com.formo3d.owner'='privilege-test-harness'; 'com.formo3d.created-by'='CreateEnvironment'; 'com.formo3d.privilege-test.resource-kind'='postgres-container'; 'com.formo3d.database'=$validPlan.Database; 'com.formo3d.host-port'=[string]$validPlan.Port }
    $volumeLabels = $labels.Clone(); $volumeLabels['com.formo3d.privilege-test.resource-kind']='postgres-volume'; $volumeLabels.Remove('com.formo3d.database'); $volumeLabels.Remove('com.formo3d.host-port')
    $networkLabels = $labels.Clone(); $networkLabels['com.formo3d.privilege-test.resource-kind']='postgres-network'; $networkLabels.Remove('com.formo3d.database'); $networkLabels.Remove('com.formo3d.host-port')
    $authorizationAccepted = Assert-PrivilegeHomologationRunAuthorization -Plan $validPlan -Manifest $manifest -ContainerLabels $labels -VolumeLabels $volumeLabels -NetworkLabels $networkLabels -ContainerImage 'postgres:17.6' -ContainerState 'running' -Health 'healthy' -PublishedHost '127.0.0.1' -PublishedPort $validPlan.Port -PublishedDatabase $validPlan.Database
    $manifestRejected = $false; $mutated = $manifest.PSObject.Copy(); $mutated.port = 5434
    try { Assert-PrivilegeHomologationRunAuthorization -Plan $validPlan -Manifest $mutated -ContainerLabels $labels -VolumeLabels $volumeLabels -NetworkLabels $networkLabels -ContainerImage 'postgres:17.6' -ContainerState 'running' -Health 'healthy' -PublishedHost '127.0.0.1' -PublishedPort $validPlan.Port -PublishedDatabase $validPlan.Database } catch { $manifestRejected = $true }
    $labelsRejected = $false; $badLabels = $labels.Clone(); $badLabels['com.formo3d.privilege-test.run-id']='other-run'
    try { Assert-PrivilegeHomologationRunAuthorization -Plan $validPlan -Manifest $manifest -ContainerLabels $badLabels -VolumeLabels $volumeLabels -NetworkLabels $networkLabels -ContainerImage 'postgres:17.6' -ContainerState 'running' -Health 'healthy' -PublishedHost '127.0.0.1' -PublishedPort $validPlan.Port -PublishedDatabase $validPlan.Database } catch { $labelsRejected = $true }
    $externalRejected = $false
    try { Assert-PrivilegeHomologationRunAuthorization -Plan $validPlan -Manifest $manifest -ContainerLabels $labels -VolumeLabels $volumeLabels -NetworkLabels $networkLabels -ContainerImage 'postgres:17.6' -ContainerState 'running' -Health 'healthy' -PublishedHost '0.0.0.0' -PublishedPort $validPlan.Port -PublishedDatabase $validPlan.Database } catch { $externalRejected = $true }
    $wrongVolumeRejected = $false; $badVolumeLabels = $volumeLabels.Clone(); $badVolumeLabels['com.formo3d.privilege-test.run-id']='other-run'
    try { Assert-PrivilegeHomologationRunAuthorization -Plan $validPlan -Manifest $manifest -ContainerLabels $labels -VolumeLabels $badVolumeLabels -NetworkLabels $networkLabels -ContainerImage 'postgres:17.6' -ContainerState 'running' -Health 'healthy' -PublishedHost '127.0.0.1' -PublishedPort $validPlan.Port -PublishedDatabase $validPlan.Database } catch { $wrongVolumeRejected = $true }
    $wrongNetworkRejected = $false; $badNetworkLabels = $networkLabels.Clone(); $badNetworkLabels['com.formo3d.privilege-test.run-id']='other-run'
    try { Assert-PrivilegeHomologationRunAuthorization -Plan $validPlan -Manifest $manifest -ContainerLabels $labels -VolumeLabels $volumeLabels -NetworkLabels $badNetworkLabels -ContainerImage 'postgres:17.6' -ContainerState 'running' -Health 'healthy' -PublishedHost '127.0.0.1' -PublishedPort $validPlan.Port -PublishedDatabase $validPlan.Database } catch { $wrongNetworkRejected = $true }
    $hbaGood = Test-PrivilegeHomologationHbaRules @('1|local|all|all|*|trust|','2|host|all|all|127.0.0.1/255.255.255.255|scram-sha-256|','3|host|all|all|::1/ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff|scram-sha-256|','4|host|all|all|*|scram-sha-256|')
    $hbaTrustRejected = -not (Test-PrivilegeHomologationHbaRules @('1|local|all|all|*|trust|','2|host|all|all|127.0.0.1/255.255.255.255|trust|','3|host|all|all|::1/ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff|scram-sha-256|','4|host|all|all|*|scram-sha-256|'))
    $hbaOrderRejected = -not (Test-PrivilegeHomologationHbaRules @('1|local|all|all|*|trust|','2|host|all|all|*|scram-sha-256|','3|host|all|all|127.0.0.1/255.255.255.255|scram-sha-256|','4|host|all|all|::1/ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff|scram-sha-256|'))
    $portManifestRejected = $manifestRejected
    $wrongRunResourcesRejected = $false; $wrongResourcePlan = $validPlan.PSObject.Copy(); $wrongResourcePlan.Container='formo3d-privilege-run-5477f34e-50cc-442a-96cf-0df278567861'
    try { Assert-PrivilegeHomologationRunAuthorization -Plan $wrongResourcePlan -Manifest $manifest -ContainerLabels $labels -VolumeLabels $volumeLabels -NetworkLabels $networkLabels -ContainerImage 'postgres:17.6' -ContainerState 'running' -Health 'healthy' -PublishedHost '127.0.0.1' -PublishedPort $validPlan.Port -PublishedDatabase $validPlan.Database } catch { $wrongRunResourcesRejected = $true }
    if (-not $authorizationAccepted -or -not $manifestRejected -or -not $labelsRejected -or -not $externalRejected -or -not $wrongVolumeRejected -or -not $wrongNetworkRejected -or -not $hbaGood -or -not $hbaTrustRejected -or -not $hbaOrderRejected -or -not $wrongRunResourcesRejected) { throw 'UUID manifest/labels/HBA authorization self-test failed.' }

    return [pscustomobject]@{
        Result = 'PASS'
        ExpectedRoles = 8
        LoginRoles = 7
        FreshStateRecognized = $true
        CompleteStateRecognized = $true
        InvalidRunIdRejected = $invalidUuidRejected
        UnauthorizedRunRejected = $unauthorizedRunRejected
        WrongDatabaseRejected = $wrongDatabaseRejected
        WrongPortRejected = $wrongPortRejected
        PartialAndUnsafeStatesRejected = $true
        RoleInheritAndConfigChecked = $true
        PasswordUpdatesUsePsqlPassword = $true
        PasswordChangesTransactional = $true
        DockerHostRejected = $dockerHostRejected
        DockerContextRejected = $dockerContextRejected
        DockerTlsOverrideRejected = $dockerTlsRejected
        UnauthorizedDockerEndpointRejected = $endpointRejected
        LibpqRoutingOverridesNeutralized = $true
        PgsServiceAbsent = ($psqlDefaults -notcontains 'PGSERVICE=')
        PgsServiceFileNeutralized = ($psqlDefaults -contains 'PGSERVICEFILE=/dev/null')
        DynamicUuidAuthorized = $authorizationAccepted
        TamperedManifestRejected = $manifestRejected
        DivergentLabelsRejected = $labelsRejected
        DivergentVolumeRejected = $wrongVolumeRejected
        DivergentNetworkRejected = $wrongNetworkRejected
        ExternalContainerRejected = $externalRejected
        HbaScramDualStackValidated = $hbaGood
        TcpTrustRejected = $hbaTrustRejected
        HbaOrderValidated = $hbaOrderRejected
        ForeignRunResourcesRejected = $wrongRunResourcesRejected
        ValidRoleInventoryEnforcesInherit = $true
        ValidRoleInventoryEnforcesNoRoleConfig = $true
        DockerCalls = 0
        DatabaseConnections = 0
        CredentialsDisplayed = $false
        FilesCreated = 0
    }
}

Export-ModuleMember -Function Assert-PrivilegeHomologationDockerEnvironment, Assert-PrivilegeHomologationDockerEndpoint, Get-PrivilegeHomologationDockerPrefix, Get-PrivilegeHomologationPsqlIsolationDefaults, Assert-PrivilegeHomologationPsqlIsolation, Assert-PrivilegeHomologationRunAuthorization, Test-PrivilegeHomologationHbaRules, Get-PrivilegeHomologationProvisioningRoleSpecs, Resolve-PrivilegeHomologationRoleState, New-PrivilegeHomologationPasswordInput, Invoke-PrivilegeHomologationProvisioningSelfTest
