# NTFS access isolation — Site Store 3D

- Run ID: `f5b8bc1a-fea7-4f25-b37c-750153818c41`
- UTC: `2026-11-29T20:10:07.7857940Z`
- Primary identity/SID: `DDIONISIO\dougl` / `S-1-5-21-3082743196-3195253701-877425985-1002`
- Requested second identity: `DOMINIO\usuario-existente`
- Second identity authentication: **BLOCKED** (authenticated token SID must match the resolved account SID)
- Outcome: **BLOCKED**
- Cleanup: **PASS — no run-owned lab remained**
- Setup/launch error type: `System.Management.Automation.MethodInvocationException` (details omitted)

No authenticated child result was received. No access denial is inferred; the run remains BLOCKED.

DENIED is recorded only when the actual OS operation returns access-denied evidence (Win32 error 5 or HRESULT 0x80070005). BLOCKED is not a denial. PASS requires all four real operations to be denied under the authenticated second SID.
