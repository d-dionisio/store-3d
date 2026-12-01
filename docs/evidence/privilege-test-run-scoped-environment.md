# PostgreSQL privilege-test run-scoped environment

This profile is separate from the preserved shared container at
`127.0.0.1:5434/formo3d_privilege_test`. Each new run selects an available
high loopback port and records it in a UUID v4 manifest. It accepts only
`127.0.0.1:<manifest-port>/formo3d_privilege_test`, PostgreSQL 17.6, and
container/volume/network names derived from that UUID. It never falls back to
the 5434 endpoint or its credential files.

## Resource creation only

`CreateEnvironment` creates one UUID-named container, volume, and network with
ownership labels and a `created-by=CreateEnvironment` marker. It starts
PostgreSQL with a new external bootstrap-password file and a read-only HBA
configuration: local socket authentication is separate, while all TCP
connections require SCRAM-SHA-256 (including explicit IPv4 and IPv6 loopback
rules). It does not provision roles, apply migrations, start application
services, or run tests. The volume is intentionally retained if creation or
health validation fails; cleanup requires a separate explicit authorization.

Required Process variable (value must be an external path with private NTFS
ACLs; do not echo it):

- `PRIVILEGE_HOMOLOGATION_BOOTSTRAP_PASSWORD_FILE`

`Plan` writes a protected, non-secret `<run-id>.plan.json` containing the
selected UUID-scoped endpoint and binds its SHA-256 digest and run UUID to
Process-scoped authorization markers. Keep the same PowerShell process for
the following bootstrap and create steps. The bootstrap credential module
reads and validates this exact manifest and digest; it does not accept a host,
database, image, or port as free parameters. `CreateEnvironment` consumes the
same plan and writes the final resource-ownership manifest after validating
its fields. Digest markers are not secrets and are removed after successful
environment creation or explicit destruction.
This digest binding detects manifest-only edits between `Plan` and bootstrap;
it is not protection against malicious code running as the same Windows user,
which remains within the local operator trust boundary.

Create only the bootstrap secret for a planned UUID run with
`ops/postgres/PrivilegeHomologationBootstrapCredential.psm1`. It generates a
64-character CSPRNG value in a new, run-specific file under
`%LOCALAPPDATA%\Formo3D\privilege-homologation\run-scoped-credentials`, with
inheritance disabled and access restricted to the current user, SYSTEM, and
Administrators. It refuses an existing run directory or Process pointer and
does not read or reuse any legacy `PRIVILEGE_TEST_*` credential file. The
password itself is never returned or displayed.

Secret strings necessarily exist transiently in managed PowerShell memory.
The modules clear byte/character buffers and drop string references, but the
.NET runtime does not guarantee physical zeroization of immutable strings.
These credential-generation modules do not spawn child processes; only file
paths are placed in environment variables.

The next stages must provide distinct external password files under the
`PRIVILEGE_HOMOLOGATION_*_PASSWORD_FILE` names. Do not copy or import
`PRIVILEGE_TEST_*_PASSWORD_FILE` values automatically.

Run from the repository root in the operator's PowerShell session:

```powershell
$run = (& .\ops\postgres\privilege-homologation.ps1 -Action Plan | Select-String '^run_id=').Line.Split('=', 2)[1]
Import-Module .\ops\postgres\PrivilegeHomologationBootstrapCredential.psm1 -Force
New-PrivilegeHomologationBootstrapCredential -RunId $run
# The command above only creates the external credential and sets its pointer
# in this PowerShell process. It does not invoke Docker or connect to PostgreSQL.
& .\ops\postgres\privilege-homologation.ps1 -Action CreateEnvironment -RunId $run -ConfirmDisposableEnvironment
& .\ops\postgres\privilege-homologation.ps1 -Action ValidateCreated -RunId $run
```

For this preparation stage, execute only the first three lines through the
credential-generation command. The `CreateEnvironment` and `ValidateCreated`
commands belong to a separately authorized stage and are not part of bootstrap
credential preparation.

If role credential creation fails, Process pointers are restored and cleanup
targets only files successfully created by that invocation. Failed recovery is
reported as `Recovery=INCOMPLETE` and is not success. Remaining protected files
require manual review. Deleting a file does not guarantee physical overwrite or
erasure from SSDs, snapshots, backups, or filesystem journals.

The script refuses any Docker context other than the already-selected local
`desktop-linux` named pipe, any occupied port, any pre-existing exact resource
name, any label mismatch, extra published port, unexpected image, volume,
network, database, server version, or unhealthy container. Follow-up actions
require the exact manifest created by `CreateEnvironment`; manifest identity,
UUID-derived names, port labels, Docker labels, image, volume/network mounts,
and published binding must agree. It does not switch Docker contexts or print
credential values. A malformed or mismatched manifest fails closed; it is not
repaired automatically.

## Status for this preparation

The Codex process could not access the Docker Desktop named pipe (`Acesso
negado`). No Docker resources were created or changed. The existing 5434
container was not modified. The new bootstrap-password pointer was absent from
the Codex process environment, so creation remains blocked until the operator
uses the local PowerShell session with a newly provisioned external secret.
No schema or migrations were initialized.
