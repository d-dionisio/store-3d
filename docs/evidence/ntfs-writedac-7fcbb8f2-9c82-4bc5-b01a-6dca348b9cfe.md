# Diagnóstico NTFS / WRITE_DAC — Site Store 3D

- Run ID: `7fcbb8f2-9c82-4bc5-b01a-6dca348b9cfe`
- Timestamp UTC: `2026-11-29T19:08:12.4299973Z`
- Windows / PowerShell: `Microsoft Windows NT 10.0.26300.0` / `7.6.10`
- Identity / SID: `DDIONISIO\dougl` / `S-1-5-21-3082743196-3195253701-877425985-1002`
- Administrator enabled / token elevated: `False` / `False`
- Integrity SID: `S-1-16-8192`
- Temp run directory: `C:\Users\dougl\AppData\Local\Temp\site-store-3d-writedac-7fcbb8f2-9c82-4bc5-b01a-6dca348b9cfe`

## Token

Groups (SID and attributes only):

- `S-1-16-8192` — 
- `S-1-1-0` — Grupo obrigatório, Ativado por padrão, Grupo ativado
- `S-1-5-114` — Grupo usado apenas para negar
- `S-1-5-21-3082743196-3195253701-877425985-1003` — Grupo obrigatório, Ativado por padrão, Grupo ativado
- `S-1-5-32-544` — Grupo usado apenas para negar
- `S-1-5-32-545` — Grupo obrigatório, Ativado por padrão, Grupo ativado
- `S-1-5-4` — Grupo obrigatório, Ativado por padrão, Grupo ativado
- `S-1-2-1` — Grupo obrigatório, Ativado por padrão, Grupo ativado
- `S-1-5-11` — Grupo obrigatório, Ativado por padrão, Grupo ativado
- `S-1-5-15` — Grupo obrigatório, Ativado por padrão, Grupo ativado
- `S-1-11-96-3623454863-58364-18864-2661722203-1597581903-2098204460-861151283-1458423253-1556646200-2539839290` — Grupo obrigatório, Ativado por padrão, Grupo ativado
- `S-1-5-113` — Grupo obrigatório, Ativado por padrão, Grupo ativado
- `S-1-2-0` — Grupo obrigatório, Ativado por padrão, Grupo ativado
- `S-1-5-64-36` — Grupo obrigatório, Ativado por padrão, Grupo ativado

Privileges:

- `SeShutdownPrivilege` — Desativado
- `SeChangeNotifyPrivilege` — Ativada
- `SeUndockPrivilege` — Desativado
- `SeIncreaseWorkingSetPrivilege` — Desativado
- `SeTimeZonePrivilege` — Desativado

## AccessCheck

| Right | Requested mask | API succeeded | Allowed | Granted mask | Error |
|---|---:|---:|---:|---:|---|

## Security descriptor

Directory before:

- UNAVAILABLE — descriptor capture did not complete.

File before / after restrictive ACL / after restore:

- FileBefore: UNAVAILABLE
- FileAfterRestrictiveAcl: UNAVAILABLE
- FileAfterRestore: UNAVAILABLE

- Set-Acl: **NOT_RUN**
- Restore: **NOT_REQUIRED**
- Cleanup: **PASS — exact UUID directory removed**
- Diagnostic error (sanitized): `{"Type":"System.Management.Automation.PropertyNotFoundException","HResult":"0x80131501","NativeErrorCode":null,"Category":"NotSpecified","Message":"The property 'Count' cannot be found on this object. Verify that the property exists."}`

**Outcome: BLOCKED.** This diagnostic does not establish complete NTFS homologation without successful on-disk ACL application and a separate-identity denial test.
