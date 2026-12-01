# Diagnóstico NTFS / WRITE_DAC — Site Store 3D

- Run ID: `fb27f2ec-18aa-44e6-8498-f1f31769cd39`
- Timestamp UTC: `2026-11-29T19:43:35.8693766Z`
- Windows / PowerShell: `Microsoft Windows NT 10.0.26300.0` / `7.6.10`
- Identity / SID: `DDIONISIO\dougl` / `S-1-5-21-3082743196-3195253701-877425985-1002`
- Administrator enabled / token elevated: `False` / `False`
- Integrity SID: `S-1-16-8192`
- Temp run directory: `C:\Users\dougl\AppData\Local\Temp\site-store-3d-writedac-fb27f2ec-18aa-44e6-8498-f1f31769cd39`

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
| READ_DATA | `0x00000001` | True | True | `0x00000001` |  |
| WRITE_DATA | `0x00000002` | True | True | `0x00000002` |  |
| DELETE | `0x00010000` | True | True | `0x00010000` |  |
| WRITE_DAC | `0x00040000` | True | True | `0x00040000` |  |

## Security descriptor

Directory before:

- Object type: `System.Security.AccessControl.DirectorySecurity`; owner SID: `S-1-5-21-3082743196-3195253701-877425985-1002`; protected: `True`
- Group SID: `S-1-5-21-3082743196-3195253701-877425985-1002`; DACL SDDL: `D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;S-1-5-21-3082743196-3195253701-877425985-1002)`
- ACE `S-1-5-18` / Allow / FullControl / inherited=False
- ACE `S-1-5-32-544` / Allow / FullControl / inherited=False
- ACE `S-1-5-21-3082743196-3195253701-877425985-1002` / Allow / FullControl / inherited=False

File before / after restrictive ACL / after restore:

- FileBefore type=`System.Security.AccessControl.FileSecurity` owner SID=`S-1-5-21-3082743196-3195253701-877425985-1002` group SID=`S-1-5-21-3082743196-3195253701-877425985-1002` protected=`False` DACL SDDL=`D:(A;ID;FA;;;SY)(A;ID;FA;;;BA)(A;ID;FA;;;S-1-5-21-3082743196-3195253701-877425985-1002)`
  - ACE `S-1-5-18` / Allow / FullControl / inherited=True
  - ACE `S-1-5-32-544` / Allow / FullControl / inherited=True
  - ACE `S-1-5-21-3082743196-3195253701-877425985-1002` / Allow / FullControl / inherited=True
- FileAfterRestrictiveAcl type=`System.Security.AccessControl.FileSecurity` owner SID=`S-1-5-21-3082743196-3195253701-877425985-1002` group SID=`S-1-5-21-3082743196-3195253701-877425985-1002` protected=`True` DACL SDDL=`D:PAI(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;S-1-5-21-3082743196-3195253701-877425985-1002)`
  - ACE `S-1-5-18` / Allow / FullControl / inherited=False
  - ACE `S-1-5-32-544` / Allow / FullControl / inherited=False
  - ACE `S-1-5-21-3082743196-3195253701-877425985-1002` / Allow / FullControl / inherited=False
- FileAfterRestore type=`System.Security.AccessControl.FileSecurity` owner SID=`S-1-5-21-3082743196-3195253701-877425985-1002` group SID=`S-1-5-21-3082743196-3195253701-877425985-1002` protected=`False` DACL SDDL=`D:AI(A;ID;FA;;;SY)(A;ID;FA;;;BA)(A;ID;FA;;;S-1-5-21-3082743196-3195253701-877425985-1002)`
  - ACE `S-1-5-18` / Allow / FullControl / inherited=True
  - ACE `S-1-5-32-544` / Allow / FullControl / inherited=True
  - ACE `S-1-5-21-3082743196-3195253701-877425985-1002` / Allow / FullControl / inherited=True

- Set-Acl: **PASS — applied and re-read from NTFS**
- Restore: **PASS — semantic DACL comparison, inheritance, owner and group verified; SACL not requested**
- Semantic DACL comparison: equivalent=True; restore valid=True; protection original/restored=False/False; ACE count original/restored=3/3
- Owner original/restored: `S-1-5-21-3082743196-3195253701-877425985-1002` / `S-1-5-21-3082743196-3195253701-877425985-1002`; equal=True
- Group original/restored: `S-1-5-21-3082743196-3195253701-877425985-1002` / `S-1-5-21-3082743196-3195253701-877425985-1002`; equal=True
- Cleanup: **PASS — exact UUID directory removed**

**Outcome: BLOCKED.** This diagnostic does not establish complete NTFS homologation without successful on-disk ACL application and a separate-identity denial test.
