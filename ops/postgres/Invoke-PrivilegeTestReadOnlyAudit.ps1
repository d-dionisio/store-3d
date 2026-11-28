[CmdletBinding()]
param()

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

$expectedContainer = 'formo3d-postgres-privilege-test'
$expectedDatabase = 'formo3d_privilege_test'
$expectedAdmin = 'formo3d_privilege_admin'
$expectedContext = 'desktop-linux'
$expectedComposeService = 'postgres-privilege-test'
$expectedComposeFile = 'compose.privilege-test.yaml'
$expectedVolume = 'formo3d_postgres_privilege_test_data'
$reportRoot = [System.IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..\..\docs\evidence'))
$timestamp = Get-Date -Format 'yyyyMMdd-HHmmss-fff'
$reportPath = Join-Path $reportRoot "privilege-test-readonly-audit-$timestamp.md"
$status = 'BLOCKED'
$phase = 'startup'
$checks = [System.Collections.Generic.List[object]]::new()
$inventoryJson = $null

function Add-Check {
    param([string]$Name, [string]$Result, [string]$Evidence)
    $checks.Add([pscustomobject]@{ Name=$Name; Result=$Result; Evidence=$Evidence })
}

function Invoke-ReadOnlyPsql {
    param([Parameter(Mandatory)][string]$Sql)
    $module = Get-Module PrivilegeCredentialRecovery
    if (-not $module) { throw 'Recovery module is not loaded.' }
    & $module {
        param($query, $database)
        Invoke-DockerPsql -PsqlArgs @('-X','-qAt','-w','-v','ON_ERROR_STOP=1','-h','/var/run/postgresql','-p','5432','-U','formo3d_privilege_admin','-d',$database,'-c',$query) -InputText $null
    } $Sql $expectedDatabase
}

try {
    if (-not (Get-Command docker -ErrorAction SilentlyContinue)) { throw 'Docker CLI unavailable.' }
    $phase = 'Docker context'
    $context = (& docker context show 2>$null | Out-String).Trim()
    if ($LASTEXITCODE -ne 0 -or $context -ne $expectedContext) { throw 'Docker context mismatch or unavailable.' }
    Add-Check 'Docker context' 'PASS' 'desktop-linux selected.'

    $phase = 'container and endpoint'
    Import-Module (Join-Path $PSScriptRoot 'PrivilegeCredentialRecovery.psm1') -Force
    $recoveryModule = Get-Module PrivilegeCredentialRecovery
    $descriptor = & $recoveryModule { Get-ContainerDescriptor }
    if ($descriptor.Name -ne $expectedContainer -or $descriptor.VolumeName -ne $expectedVolume -or $descriptor.PublishedHost -ne '127.0.0.1' -or $descriptor.PublishedPort -ne 5434) { throw 'Container descriptor mismatch.' }
    Add-Check 'Docker Engine, image, health, volume and sole published port' 'PASS' 'Approved existing PostgreSQL 17.6 container; expected named volume; exactly 127.0.0.1:5434.'

    $phase = 'Compose labels'
    $labelJson = & docker inspect $expectedContainer --format '{{json .Config.Labels}}' 2>$null
    if ($LASTEXITCODE -ne 0 -or -not $labelJson) { throw 'Container labels unavailable.' }
    $labels = $labelJson | ConvertFrom-Json
    $configFiles = @(([string]$labels.'com.docker.compose.project.config_files' -split ',') | ForEach-Object { [System.IO.Path]::GetFileName($_.Trim()) })
    if ($labels.'com.docker.compose.service' -ne $expectedComposeService -or $labels.'com.docker.compose.oneoff' -ne 'False' -or $configFiles.Count -ne 1 -or $configFiles[0] -ne $expectedComposeFile -or [string]::IsNullOrWhiteSpace([string]$labels.'com.docker.compose.project')) { throw 'Compose labels do not identify the expected dedicated service.' }
    $volumeLabelJson = & docker volume inspect $expectedVolume --format '{{json .Labels}}' 2>$null
    if ($LASTEXITCODE -ne 0 -or -not $volumeLabelJson) { throw 'Dedicated volume labels unavailable.' }
    $volumeLabels = $volumeLabelJson | ConvertFrom-Json
    if ($volumeLabels.'com.docker.compose.volume' -ne 'privilege_test_postgres_data' -or $volumeLabels.'com.docker.compose.project' -ne $labels.'com.docker.compose.project') { throw 'Volume labels do not match the dedicated Compose project.' }
    Add-Check 'Container and volume Compose labels' 'PASS' 'Expected Compose service/config and matching project-owned volume; project path omitted.'

    $phase = 'PostgreSQL identity and migration'
    $identitySql = @'
BEGIN READ ONLY;
SELECT current_database() || '|' || session_user || '|' || current_user || '|' || current_setting('server_version_num') || '|' ||
       (SELECT count(*)::text || ':' || COALESCE(max(version)::text,'none') || ':' || COALESCE(bool_and(NOT dirty)::text,'false')
          FROM public.schema_migrations) || '|' ||
       (SELECT rolsuper::text FROM pg_catalog.pg_roles WHERE rolname = session_user) || '|' ||
       current_setting('shared_preload_libraries');
ROLLBACK;
'@
    $identity = (Invoke-ReadOnlyPsql -Sql $identitySql).Trim()
    $expectedIdentity = "$expectedDatabase|$expectedAdmin|$expectedAdmin|170006|1:31:true|true|"
    if ($identity -cne $expectedIdentity) { throw 'PostgreSQL identity, server version, migration state, or setup-role attributes mismatch.' }
    Add-Check 'Database, PostgreSQL version, migration and local admin identity' 'PASS' 'formo3d_privilege_test; PostgreSQL 17.6; migration 31 clean; session_user=current_user=formo3d_privilege_admin; setup SUPERUSER confirmed.'

    $phase = 'roles and privileges inventory'
    $inventorySql = @'
BEGIN READ ONLY;
WITH expected_roles(rolname) AS (VALUES
 ('formo3d_privilege_admin'), ('formo3d_migrator'), ('formo3d_api'), ('formo3d_payment_api'),
 ('formo3d_webhook_ingress'), ('formo3d_payment_worker'), ('formo3d_email_worker'), ('formo3d_integration_test')
), user_schemas AS (
 SELECT n.oid, n.nspname, r.rolname AS owner, n.nspacl
 FROM pg_catalog.pg_namespace n JOIN pg_catalog.pg_roles r ON r.oid=n.nspowner
 WHERE n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'
), user_objects AS (
 SELECT c.oid, n.nspname AS schema_name, c.relname AS object_name, c.relkind,
        r.rolname AS owner, c.relacl
 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
 JOIN pg_catalog.pg_roles r ON r.oid=c.relowner
 WHERE n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'
   AND c.relkind IN ('r','p','v','m','f','S')
), user_functions AS (
 SELECT p.oid, n.nspname AS schema_name, p.proname AS function_name,
        pg_catalog.pg_get_function_identity_arguments(p.oid) AS identity_arguments,
        r.rolname AS owner, p.prosecdef AS security_definer, p.proacl
 FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid=p.pronamespace
 JOIN pg_catalog.pg_roles r ON r.oid=p.proowner
 WHERE n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'
)
SELECT pg_catalog.jsonb_pretty(pg_catalog.jsonb_build_object(
 'roles', (SELECT COALESCE(jsonb_agg(jsonb_build_object(
   'role', e.rolname, 'exists', (r.oid IS NOT NULL), 'login', r.rolcanlogin,
   'superuser', r.rolsuper, 'createdb', r.rolcreatedb, 'createrole', r.rolcreaterole,
   'replication', r.rolreplication, 'bypassrls', r.rolbypassrls, 'inherit', r.rolinherit,
   'connlimit', r.rolconnlimit
 ) ORDER BY e.rolname), '[]'::jsonb) FROM expected_roles e LEFT JOIN pg_catalog.pg_roles r USING (rolname)),
 'memberships', (SELECT COALESCE(jsonb_agg(jsonb_build_object(
   'member', member_role.rolname, 'granted_role', granted_role.rolname,
   'admin_option', am.admin_option, 'inherit_option', am.inherit_option, 'set_option', am.set_option
 ) ORDER BY member_role.rolname, granted_role.rolname), '[]'::jsonb)
 FROM pg_catalog.pg_auth_members am
 JOIN pg_catalog.pg_roles member_role ON member_role.oid=am.member
 JOIN pg_catalog.pg_roles granted_role ON granted_role.oid=am.roleid
 WHERE member_role.rolname IN (SELECT rolname FROM expected_roles)
    OR granted_role.rolname IN (SELECT rolname FROM expected_roles)
    OR member_role.rolname='formo3d_owner' OR granted_role.rolname='formo3d_owner'),
 'owner_role', (SELECT jsonb_build_object('role',rolname,'exists',true,'login',rolcanlogin,
   'superuser',rolsuper,'createdb',rolcreatedb,'createrole',rolcreaterole,
   'replication',rolreplication,'bypassrls',rolbypassrls,'inherit',rolinherit)
   FROM pg_catalog.pg_roles WHERE rolname='formo3d_owner'),
 'database_connect', (SELECT COALESCE(jsonb_agg(jsonb_build_object(
   'role', e.rolname, 'database', d.datname,
   'connect', has_database_privilege(e.rolname, d.datname, 'CONNECT'),
   'database_owner', pg_catalog.pg_get_userbyid(d.datdba)
 ) ORDER BY e.rolname, d.datname), '[]'::jsonb)
 FROM expected_roles e CROSS JOIN pg_catalog.pg_database d
 WHERE d.datname IN ('formo3d_privilege_test','loja_3d_test','loja_3d_integration_test','postgres')),
 'schemas', (SELECT COALESCE(jsonb_agg(jsonb_build_object(
   'schema', nspname, 'owner', owner, 'acl', COALESCE(nspacl::text,'(default)')
 ) ORDER BY nspname), '[]'::jsonb) FROM user_schemas),
 'objects', (SELECT COALESCE(jsonb_agg(jsonb_build_object(
   'schema', schema_name, 'name', object_name, 'kind', relkind,
   'owner', owner, 'acl', COALESCE(relacl::text,'(default)')
 ) ORDER BY schema_name, object_name), '[]'::jsonb) FROM user_objects),
 'functions', (SELECT COALESCE(jsonb_agg(jsonb_build_object(
   'schema', schema_name, 'name', function_name, 'identity_arguments', identity_arguments,
   'owner', owner, 'security_definer', security_definer, 'acl', COALESCE(proacl::text,'(default)')
 ) ORDER BY schema_name, function_name, identity_arguments), '[]'::jsonb) FROM user_functions),
 'default_privileges', (SELECT COALESCE(jsonb_agg(jsonb_build_object(
   'owner', owner_role.rolname, 'schema', COALESCE(n.nspname,'(all schemas)'),
   'object_type', d.defaclobjtype, 'acl', COALESCE(d.defaclacl::text,'(default)')
 ) ORDER BY owner_role.rolname, n.nspname, d.defaclobjtype), '[]'::jsonb)
 FROM pg_catalog.pg_default_acl d JOIN pg_catalog.pg_roles owner_role ON owner_role.oid=d.defaclrole
 LEFT JOIN pg_catalog.pg_namespace n ON n.oid=d.defaclnamespace)
));
ROLLBACK;
'@
    $inventoryJson = Invoke-ReadOnlyPsql -Sql $inventorySql
    $parsedInventory = $inventoryJson | ConvertFrom-Json
    if (@($parsedInventory.roles | Where-Object { -not $_.exists }).Count -gt 0) { throw 'One or more expected roles are absent.' }
    $unsafeRuntime = @($parsedInventory.roles | Where-Object { $_.role -ne $expectedAdmin -and
        (-not $_.login -or $_.superuser -or $_.createdb -or $_.createrole -or $_.replication -or $_.bypassrls) })
    if ($unsafeRuntime.Count -gt 0) { throw 'A non-setup identity has missing LOGIN or an administrative role attribute.' }
    if (-not $parsedInventory.owner_role -or $parsedInventory.owner_role.login -or $parsedInventory.owner_role.superuser -or
        $parsedInventory.owner_role.createdb -or $parsedInventory.owner_role.createrole -or $parsedInventory.owner_role.replication -or $parsedInventory.owner_role.bypassrls) {
        throw 'The NOLOGIN owner role is absent or has administrative attributes.'
    }
    $memberships = @($parsedInventory.memberships)
    if ($memberships.Count -ne 1 -or $memberships[0].member -ne 'formo3d_migrator' -or
        $memberships[0].granted_role -ne 'formo3d_owner' -or $memberships[0].admin_option -or
        $memberships[0].inherit_option -or -not $memberships[0].set_option) {
        throw 'Role memberships differ from the sole reviewed migrator SET ROLE membership.'
    }
    $integrationCommercialConnect = @($parsedInventory.database_connect | Where-Object {
        $_.role -eq 'formo3d_integration_test' -and $_.database -in @('loja_3d_test','loja_3d_integration_test') -and $_.connect
    })
    if ($integrationCommercialConnect.Count -gt 0) { throw 'Integration-test identity can CONNECT to a prohibited shared database.' }
    Add-Check 'Role attributes, memberships, CONNECT, schema ACLs and ownership' 'PASS' 'Expected role flags and sole migrator SET ROLE membership validated; ACL/ownership inventory captured without secret verifiers or function bodies.'

    $status = 'PASS'
} catch {
    $status = if ($phase -in @('Docker context','container and endpoint','Compose labels','PostgreSQL identity and migration')) { 'BLOCKED' } else { 'FAIL' }
    Add-Check $phase $status 'Validation did not complete; details intentionally suppressed.'
} finally {
    if (-not (Test-Path -LiteralPath $reportRoot -PathType Container)) { throw 'Evidence directory is unavailable; sanitized report was not written.' }
    $report = [System.Collections.Generic.List[string]]::new()
    $report.Add('# PostgreSQL privilege-test read-only pre-check')
    $report.Add('')
    $report.Add("- Timestamp (local): $(Get-Date -Format 'yyyy-MM-dd HH:mm:ss zzz')")
    $report.Add("- Context expected: ``$expectedContext``")
    $report.Add("- Container target: ``$expectedContainer``")
    $report.Add("- Database target: ``$expectedDatabase``")
    $report.Add('- Mode: read-only; no credential values or DSNs recorded.')
    $report.Add('')
    $report.Add('| Check | Result | Sanitized evidence |')
    $report.Add('|---|---|---|')
    foreach ($check in $checks) { $report.Add("| $($check.Name) | $($check.Result) | $($check.Evidence) |") }
    if ($inventoryJson) {
        $report.Add('')
        $report.Add('## Initial catalog inventory (sanitized)')
        $report.Add('')
        $report.Add('The following JSON contains role attributes, memberships, database CONNECT, schema/table/function ACL metadata, owners and default privileges. It excludes password verifiers, secrets, DSNs and function source.')
        $report.Add('')
        $report.Add('```json')
        $report.Add($inventoryJson)
        $report.Add('```')
    }
    $report.Add('')
    $report.Add("**Overall: $status**")
    $report.Add('')
    $report.Add('No ALTER ROLE, DDL, GRANT, REVOKE, migration, data mutation, container lifecycle command or credential-file operation is performed by this script.')
    [System.IO.File]::WriteAllText($reportPath, ($report -join [Environment]::NewLine), [System.Text.UTF8Encoding]::new($false))
    Remove-Module PrivilegeCredentialRecovery -Force -ErrorAction SilentlyContinue
}

"Sanitized report: $reportPath"
"Overall: $status"
if ($status -ne 'PASS') { exit 1 }
