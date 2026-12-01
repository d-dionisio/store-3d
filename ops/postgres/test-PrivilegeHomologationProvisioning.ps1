$ErrorActionPreference = 'Stop'

$modulePath = Join-Path $PSScriptRoot 'PrivilegeHomologationProvisioning.psm1'
$scriptPath = Join-Path $PSScriptRoot 'privilege-homologation.ps1'
$grantPath = Join-Path $PSScriptRoot '07-grant-run-integration-connect.psql'
$sharedWasLoaded = [bool](Get-Module -Name 'PrivilegeHomologationProvisioning')
Import-Module -Name $modulePath -Force

try {
    $tokens = $null
    $parseErrors = $null
    [void][System.Management.Automation.Language.Parser]::ParseFile($scriptPath, [ref]$tokens, [ref]$parseErrors)
    if ($parseErrors.Count -gt 0) { throw 'Provisioning orchestrator PowerShell parser validation failed.' }
    [void][System.Management.Automation.Language.Parser]::ParseFile($modulePath, [ref]$tokens, [ref]$parseErrors)
    if ($parseErrors.Count -gt 0) { throw 'Provisioning helper module PowerShell parser validation failed.' }

    $result = Invoke-PrivilegeHomologationProvisioningSelfTest
    if ($result.Result -ne 'PASS' -or $result.ExpectedRoles -ne 8 -or $result.LoginRoles -ne 7 -or -not $result.FreshStateRecognized -or -not $result.CompleteStateRecognized -or -not $result.InvalidRunIdRejected -or -not $result.UnauthorizedRunRejected -or -not $result.WrongDatabaseRejected -or -not $result.WrongPortRejected -or -not $result.PartialAndUnsafeStatesRejected -or -not $result.RoleInheritAndConfigChecked -or -not $result.PasswordUpdatesUsePsqlPassword -or -not $result.PasswordChangesTransactional -or -not $result.DockerHostRejected -or -not $result.DockerContextRejected -or -not $result.DockerTlsOverrideRejected -or -not $result.UnauthorizedDockerEndpointRejected -or -not $result.LibpqRoutingOverridesNeutralized -or -not $result.PgsServiceAbsent -or -not $result.PgsServiceFileNeutralized -or -not $result.DynamicUuidAuthorized -or -not $result.TamperedManifestRejected -or -not $result.DivergentLabelsRejected -or -not $result.DivergentVolumeRejected -or -not $result.DivergentNetworkRejected -or -not $result.ExternalContainerRejected -or -not $result.HbaScramDualStackValidated -or -not $result.TcpTrustRejected -or -not $result.HbaOrderValidated -or -not $result.ForeignRunResourcesRejected -or $result.DockerCalls -ne 0 -or $result.DatabaseConnections -ne 0 -or $result.CredentialsDisplayed -or $result.FilesCreated -ne 0) {
        throw 'Provisioning module self-test did not satisfy its no-side-effect contract.'
    }

    $orchestrator = [System.IO.File]::ReadAllText($scriptPath)
    $securityModuleText = [System.IO.File]::ReadAllText($modulePath)
    $documentation = [System.IO.File]::ReadAllText((Join-Path $PSScriptRoot 'README.md'))
    if ($orchestrator -notmatch "ValidateSet\([^\r\n]*'ProvisionRoles'") { throw 'ProvisionRoles action is not an explicit validated action.' }
    if (-not $orchestrator.Contains("if (`$Action -eq 'ProvisionRoles') { Invoke-ProvisionRoles; exit 0 }")) { throw 'ProvisionRoles action is not dispatched.' }
    if ($orchestrator -notmatch 'ProvisionRoles requires -ConfirmDisposableEnvironment') { throw 'ProvisionRoles is missing the explicit disposable-environment confirmation.' }
    if ($orchestrator -notmatch 'Assert-LocalDockerContext' -or $orchestrator -notmatch 'Assert-CreatedContainerDescriptor' -or $orchestrator -notmatch 'Assert-AllOwnedResourcesExist') { throw 'Provisioning is not connected to the existing Docker ownership guards.' }
    if (-not $orchestrator.Contains('Get-AuthorizedDockerEndpoint') -or -not $orchestrator.Contains('Get-PrivilegeHomologationDockerPrefix')) { throw 'Docker commands are not pinned to and checked against the authorized endpoint.' }
    $dockerInvokerStart = $orchestrator.IndexOf('function Invoke-Docker {')
    $dockerInvokerEnd = $orchestrator.IndexOf('function Assert-LocalDockerContext {', $dockerInvokerStart)
    if ($dockerInvokerStart -lt 0 -or $dockerInvokerEnd -le $dockerInvokerStart -or $orchestrator.Substring($dockerInvokerStart, $dockerInvokerEnd - $dockerInvokerStart) -notmatch 'Get-AuthorizedDockerEndpoint') { throw 'A Docker operation can bypass the endpoint preflight wrapper.' }
    if (-not $orchestrator.Contains('Assert-PrivilegeHomologationPsqlIsolation') -or -not $orchestrator.Contains("'-h',`$tcpAddress") -or -not $orchestrator.Contains("'-h',`$tcpHost") -or -not $orchestrator.Contains("'-p','5432'")) { throw 'psql does not force explicit IPv4/IPv6 TCP endpoints for authentication probes.' }
    if (-not $securityModuleText.Contains("'--interactive'")) { throw 'The non-TTY psql password script does not explicitly retain stdin attachment.' }
    if (-not $securityModuleText.Contains('PGSERVICEFILE=/dev/null') -or -not $orchestrator.Contains("'-u','PGSERVICE','-u','PGHOSTADDR','psql'")) { throw 'External libpq service configuration is not neutralized.' }
    if ($securityModuleText -match "--env',\s*'PGSERVICE=") { throw 'The provisioning module must unset PGSERVICE, never pass an empty value.' }
    if ($securityModuleText -notmatch 'DOCKER_CONTEXT|DOCKER_HOST' -or $securityModuleText -notmatch "--context" -or $orchestrator -notmatch 'Endpoints\.docker\.Host') { throw 'Docker context and daemon endpoint are not pinned.' }
    if ($orchestrator -notmatch 'Invoke-PrivilegeHomologationProvisioningSelfTest' -and $orchestrator -notmatch 'Resolve-PrivilegeHomologationRoleState') { throw 'Provisioning helper module is not used.' }
    if ($orchestrator -notmatch 'New-PrivilegeHomologationRoleCredentials') { throw 'Existing protected credential module is not integrated.' }
    if (-not $orchestrator.Contains('Import-Module -Name $provisioningModule -Force -ErrorAction Stop')) { throw 'Pure provisioning guard module is not imported before use.' }
    if ($orchestrator -notmatch "'01-provision-runtime-roles.sql'" -or $orchestrator -notmatch "'06-provision-integration-test-role.sql'") { throw 'Official role SQL scripts are not used.' }
    if ($orchestrator -notmatch "'03-grant-runtime-connect.psql'" -or $orchestrator -notmatch "'07-grant-run-integration-connect.psql'") { throw 'Target-specific CONNECT grants are not applied.' }
    $provisionStart = $orchestrator.IndexOf('function Invoke-ProvisionRoles {')
    $provisionEnd = $orchestrator.IndexOf('function Invoke-Destroy {', $provisionStart)
    if ($provisionStart -lt 0 -or $provisionEnd -le $provisionStart) { throw 'ProvisionRoles function boundaries are invalid.' }
    $provisionCode = $orchestrator.Substring($provisionStart, $provisionEnd - $provisionStart)
    $provisioningModule = [System.IO.File]::ReadAllText($modulePath)
    if (-not $provisionCode.Contains('Assert-PrivilegeHomologationProvisioningTarget $plan') -or -not $provisionCode.Contains('Read-RunManifest')) { throw 'Run UUID, manifest, and exact target guards are not used by provisioning.' }
    if (-not $provisioningModule.Contains("'\password '")) { throw 'Role passwords are not set using psql masked password flow.' }
    if ($provisionCode -match 'MIGRATOR_DATABASE_URL|go run ./cmd/migrate|ALTER ROLE .*PASSWORD') { throw 'ProvisionRoles unexpectedly configures a DSN, runs migrations, or sends literal password SQL.' }
    if (-not $provisionCode.Contains('deliberately-invalid-credential') -or -not $orchestrator.Contains('PGPASSWORD') -or -not $provisionCode.Contains('RoleSettingsCount') -or -not $provisionCode.Contains('$publicConnectCount') -or -not $provisionCode.Contains('$otherConnectCount') -or -not $provisionCode.Contains('Assert-RunHbaAndLoopbackAuthentication')) { throw 'Password authentication or effective privilege checks are missing.' }
    if (-not $orchestrator.Contains('inet_client_addr()::text') -or -not $orchestrator.Contains("@('::1','::1')") -or -not $orchestrator.Contains("@('127.0.0.1','127.0.0.1')")) { throw 'Dual-stack HBA probes do not verify the source address observed by PostgreSQL.' }
    if (-not $orchestrator.Contains('SHOW hba_file') -or -not $orchestrator.Contains('/etc/postgresql/pg_hba.conf')) { throw 'The active PostgreSQL HBA path is not verified.' }
    if (-not $provisionCode.Contains('$grantSql') -or -not $provisionCode.Contains('BEGIN;')) { throw 'Database grants are not submitted in one transaction.' }
    if ($provisionCode.IndexOf('provisioned=PASS') -lt $provisionCode.IndexOf('$otherDatabaseRejected') -or $provisionCode.IndexOf('provisioned=PASS') -lt $provisionCode.IndexOf('$setRole')) { throw 'The success report is emitted before privilege and login checks finish.' }
    if (-not $provisionCode.Contains('otherDatabaseRejected') -or -not $provisionCode.Contains('schemaCreateCount') -or -not $provisionCode.Contains('publicConnectCount')) { throw 'Effective database/schema/PUBLIC privilege denial checks are incomplete.' }
    if ($orchestrator -notmatch 'StandardInput\.Write\(\$InputText\)' -or $orchestrator -notmatch 'ArgumentList\.Add\(\$argument\)' -or $orchestrator -match 'ArgumentList\.Add\(\$InputText\)') { throw 'Protected psql input is not isolated from process arguments.' }
    if ($orchestrator -match "'Prepare'|Invoke-Prepare|Action -eq 'Prepare'") { throw 'Removed legacy Prepare action or implementation is still present.' }
    if ($provisionCode -notmatch '\$roleAndPasswordSql\s*=.*BEGIN;' -or $provisionCode -notmatch '\$roleState -eq ''Fresh''') { throw 'Fresh role creation and credentials are not combined in the role transaction.' }
    if (-not $provisionCode.Contains('schemaCreateCount') -or -not $provisionCode.Contains('$otherDatabaseRejected') -or -not $orchestrator.Contains('pg_db_role_setting')) { throw 'Schema CREATE, real other-database denial, or role/database settings are not audited.' }
    if ($documentation -notmatch 'not globally atomic' -or $documentation -notmatch 'Do not treat a failed run as rolled') { throw 'Documentation overstates recovery atomicity or omits partial-state handling.' }
    if ($documentation -notmatch 'redirected stdin using `\\password`' -or $documentation -notmatch 'PUBLIC CONNECT.*PUBLIC TEMPORARY|PUBLIC CONNECT`\s+and `PUBLIC TEMPORARY') { throw 'Documentation is inconsistent with the psql credential and disposable PUBLIC ACL flows.' }

    $runtimeSql = [System.IO.File]::ReadAllText((Join-Path $PSScriptRoot '01-provision-runtime-roles.sql'))
    $integrationSql = [System.IO.File]::ReadAllText((Join-Path $PSScriptRoot '06-provision-integration-test-role.sql'))
    foreach ($role in @('formo3d_migrator','formo3d_api','formo3d_payment_api','formo3d_webhook_ingress','formo3d_payment_worker','formo3d_email_worker')) {
        if (-not $runtimeSql.Contains($role)) { throw 'Existing runtime role script omits an expected login.' }
    }
    foreach ($attribute in @('NOSUPERUSER','NOCREATEDB','NOCREATEROLE','NOREPLICATION','NOBYPASSRLS')) {
        if (-not $runtimeSql.Contains($attribute) -or -not $integrationSql.Contains($attribute)) { throw 'Role provisioning scripts do not preserve required least-privilege attributes.' }
    }
    if (-not $runtimeSql.Contains('formo3d_owner NOLOGIN') -or -not $integrationSql.Contains('formo3d_integration_test LOGIN') -or -not $runtimeSql.Contains('formo3d_owner TO formo3d_migrator WITH INHERIT FALSE, SET TRUE')) { throw 'Existing owner or membership contract changed.' }

    $grant = [System.IO.File]::ReadAllText($grantPath)
    if ($grant -notmatch "current_database\(\) = 'formo3d_privilege_test'" -or $grant -notmatch "session_user = 'formo3d_privilege_admin'" -or $grant -notmatch 'GRANT CONNECT, CREATE ON DATABASE formo3d_privilege_test TO formo3d_integration_test' -or $grant -notmatch 'REVOKE CONNECT ON DATABASE postgres FROM PUBLIC' -or $grant -notmatch 'REVOKE TEMPORARY ON DATABASE postgres FROM PUBLIC' -or $grant -notmatch 'REVOKE CONNECT ON DATABASE template1 FROM PUBLIC' -or $grant -match 'loja_3d') {
        throw 'UUID-run integration grant target is not narrowly guarded.'
    }

    $roleModule = [System.IO.File]::ReadAllText((Join-Path $PSScriptRoot 'PrivilegeHomologationRoleCredentials.psm1'))
    if ($roleModule.Contains('$script:RoleCredentialRunId =') -or $roleModule.Contains('if ($RunId -ne $script:RoleCredentialRunId)')) { throw 'Credential generation is still pinned to a previous UUID.' }

    $hba = [System.IO.File]::ReadAllText((Join-Path $PSScriptRoot 'privilege-homologation.pg_hba.conf'))
    if ($hba -notmatch '(?m)^local\s+all\s+all\s+trust$' -or $hba -notmatch '(?m)^host\s+all\s+all\s+127\.0\.0\.1/32\s+scram-sha-256$' -or $hba -notmatch '(?m)^host\s+all\s+all\s+::1/128\s+scram-sha-256$' -or $hba -notmatch '(?m)^host\s+all\s+all\s+all\s+scram-sha-256$' -or $hba -match '(?m)^host\s+.*\s+trust\s*$') { throw 'Disposable HBA policy is missing dual-stack SCRAM or permits TCP trust.' }
    if (-not $orchestrator.Contains('created_by = ''CreateEnvironment''') -or -not $orchestrator.Contains('$manifest.created_by -ne ''CreateEnvironment''')) { throw 'Manifest does not prove official CreateEnvironment provenance.' }
    if (-not $orchestrator.Contains("manifest_type = 'authorized-run-plan'") -or -not $orchestrator.Contains("created_by = 'Plan'") -or -not $orchestrator.Contains('Read-RunPlanManifest')) { throw 'Bootstrap plan manifest is not produced and consumed by the official UUID flow.' }
    if (-not $orchestrator.Contains('Get-AvailableRunPort') -or -not $orchestrator.Contains('Port = (Get-AvailableRunPort)') -or $orchestrator.Contains('Port = 5435')) { throw 'Provisioning port is fixed or not selected dynamically per new run.' }
    if (-not $securityModuleText.Contains('Assert-PrivilegeHomologationRunAuthorization') -or -not $securityModuleText.Contains('Test-PrivilegeHomologationHbaRules')) { throw 'Manifest/labels or HBA pure guards are absent.' }
    'PASS: Local static and helper checks passed. Repository files were read; no Docker, PostgreSQL, migrations, credential material, or database files were used.'
} finally {
    Remove-Module -Name PrivilegeHomologationProvisioning -Force -ErrorAction SilentlyContinue
    if (-not $sharedWasLoaded) { Remove-Module -Name PrivilegeHomologationProvisioning -Force -ErrorAction SilentlyContinue }
}
