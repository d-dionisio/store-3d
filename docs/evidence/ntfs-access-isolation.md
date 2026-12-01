# NTFS access isolation — procedure and evidence

This procedure validates access from a second, already-existing Windows account. It does not create accounts, change Windows policy, use stored credentials, or access database/payment systems. `runas.exe` prompts interactively for authentication; the password is not accepted by this script, placed in process arguments, or written to files.

## Preconditions

- Run from an interactive PowerShell 7 session on Windows, as the primary account that previously applied and restored the synthetic DACL successfully.
- Identify an existing, enabled, non-administrative account which is not the primary account. Use its account name only, in `DOMAIN\user` or `user@domain` form. The script resolves its SID, then requires a successful real `runas` logon whose token SID matches that SID. An unusable identity produces BLOCKED, not a simulated denial.
- The child token must not have an enabled Administrators role. Do not elevate either process.
- The test is intentionally manual. Do not run unattended or supply a password through a parameter, environment variable, file, or command line.

## Run

From the repository root in the interactive PowerShell session:

```powershell
pwsh -NoProfile -File .\ops\postgres\test-PrivilegeHomologationAccessIsolation.ps1 -SecondIdentity 'DOMAIN\existing-user'
```

`runas.exe` requests the second account's password interactively. The script creates a UUID-named directory below the current user's temporary directory, four synthetic probe files, and a temporary child-result file. The second account receives traversal on the UUID directory only; it receives no inherited rights on probe files. The result file alone grants that identity Modify so the child can return sanitized evidence.

The child performs real OS operations on separate probe files for `READ_DATA`, `WRITE_DATA`, `WRITE_DAC`, and `DELETE`. Separate files prevent a successful earlier operation from changing the baseline for later checks. WRITE_DAC submits a synthetic DACL directly and does not require reading the existing DACL first. Each operation is classified DENIED only for observed Windows access-denied evidence (Win32 error 5 or HRESULT `0x80070005`); other errors are BLOCKED. Any successful operation is GRANTED and makes the outcome FAIL. PASS requires authentication of the expected second SID and four real DENIED results.

The parent validates the run UUID/path and removes only that exact, non-reparse-point temporary directory. A failure to authenticate or execute the child remains BLOCKED. The report is created with a unique UUID filename under `docs/evidence` and contains SIDs, token group/privilege metadata, DACL evidence, operation outcomes, and sanitized error codes only.

## Evidence interpretation

- `PASS`: the expected second identity authenticated, its token was non-administrative, and all four actual operations returned access denied.
- `FAIL`: at least one operation succeeded, or the run-owned lab could not be cleaned up.
- `BLOCKED`: no usable second identity/logon/result was available, a probe could not run, or the result was not a real access-denied outcome.
- This test alone does not complete NTFS homologation: the broader policy, primary identity behavior, and repeatability still require review. Do not infer a denial from DACL inspection alone.

No second identity was exercised while preparing this script. Runtime evidence must be produced by the operator in the authorized interactive Windows session.
