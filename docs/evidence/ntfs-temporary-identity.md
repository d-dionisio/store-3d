# Temporary Windows identity for NTFS isolation checks

## Scope and current gate

`ops/postgres/test-PrivilegeHomologationTemporaryIdentity.ps1` is a local-only synthetic filesystem probe. It is unrelated to PostgreSQL, Docker, migrations, or payment credentials. This implementation does not execute account creation, account removal, ACL changes, or the operational test. Runtime homologation remains **NO-GO**.

The report distinguishes a structurally valid child assertion from independently verified OS evidence. Even if the child reports four denials and all parent-observed file states remain unchanged, overall probe status remains `BLOCKED` until an independent Windows audit source can bind each denied access to the run PID, token SID, operation, and object. An unchanged file cannot prove that a read attempt occurred.

## Disabled-first account lifecycle

The account is created through the native local-account API with `UF_ACCOUNTDISABLE` set in the creation request. It must be read back as disabled, and the exact local name, UUID description marker, and returned SID must match before the ownership proof is recorded. The binding is persisted before the account is enabled. The account is then enabled only for the test and `Get-LocalUser` must confirm `Enabled = true`.

Cleanup does not use report durability as a prerequisite for containment. If the current account can still be proved to be the exact run-owned name/UUID/SID, cleanup attempts `Disable-LocalUser` even after a report write failure and then re-reads `Get-LocalUser`; `Enabled = false` is mandatory. A critical containment failure is recorded in memory and emitted through a sanitized recovery signal when possible. If ownership cannot be proven, the script does not modify or remove the account. Because creation requested disabled state, an account whose SID could not be captured is preserved for manual recovery and reported as incomplete.

Removal requires all of the following: exact ownership proof, a fresh `Get-LocalUser` result with `Enabled = false`, complete process inspection with no remaining temporary-SID processes, and durable run evidence. Failure of any condition preserves the account and UUID lab and produces `Cleanup=INCOMPLETE`.

## Process boundary

The launched PowerShell PID, creation time, token SID, run UUID, exit code, and child-script SHA-256 are recorded and cross-checked. Timeout cleanup terminates only the exact root process returned by this invocation after checking PID, start time, and token SID. It does not use `Kill(true)` or kill processes solely by SID.

Afterward, process tokens are inventoried. CIM parent-PID ancestry is diagnostic only. Since this launcher does not create the child suspended and assign it to a Windows Job Object before execution, ancestry alone is not sufficient ownership proof for terminating descendants. A remaining same-SID process—including a possible descendant, another operation, or a process with unverifiable identity—is preserved and blocks account removal. The process-cleanup path can consequently return `INCOMPLETE`; this is intentional fail-closed behavior, not successful cleanup.

If failure occurs before a child is launched, cleanup may proceed only after a complete process-token inventory reports zero processes for the proven SID. If the inventory cannot inspect any still-live process token, absence is not proven and cleanup remains `INCOMPLETE`. This may make cleanup unavailable on systems where the elevated operator cannot query protected processes; the script does not weaken that check.

## Child evidence and stdout trust

The child script is copied into the UUID lab with a protected DACL granting the temporary identity read/execute only. Its SHA-256 is measured before launch and after exit. Parent-owned stdout/stderr captures have restrictive DACLs; the child can still write to its inherited stdout handle, so stdout is explicitly treated as **self-reported and untrusted**, not an independent attestation. Strict JSON parsing rejects duplicate properties; schema validation rejects extra/missing/duplicate operations, invalid PID/SID/UUID/hash, nonzero exit, and `DENIED` without native `Win32Exception.NativeErrorCode = 5`.

The parent also compares before/after file existence, SHA-256, owner, group, DACL SDDL, and inheritance state. This independently detects observable changes from successful write, DACL, or delete operations. It cannot independently prove that a read was attempted or that any reported denial occurred. The child JSON alone can never produce an overall `PASS`.

## Reports and recovery

The initial report is created before account changes. Updates use a protected temporary file, flush, and atomic replacement, preserving the last valid report if an update fails. A sanitized recovery sidecar is attempted when an update fails; if that also fails, a sanitized error is written to stderr. These fallbacks are best-effort and do not claim durable evidence. A missing final report update or recovery signal keeps the result incomplete; reports never include the generated password.

## Local tests

```powershell
pwsh -NoProfile -File .\ops\postgres\test-PrivilegeHomologationTemporaryIdentity.ps1 -SelfTest
```

The self-test exercises pure decision helpers and compiles the native declarations without calling account APIs. It does not create accounts or processes, change ACLs, or write lab files. It cannot prove runtime behavior of NetUserAdd flags, Windows token inspection, process enumeration, CIM ancestry, filesystem APIs, account disable/enable, or report durability.

## Remaining blockers before any operational run

- Obtain a reviewed, independent Windows audit mechanism that can attest each access attempt and denial; otherwise the overall probe correctly remains `BLOCKED`.
- Decide whether a suspended native launcher plus Job Object containment is required. Current code never kills unowned descendants; residual processes block cleanup.
- Runtime-test disabled-at-creation and account state transitions in a separately approved disposable Windows lab before relying on the native account call operationally.
- Validate recovery sidecar/report ACLs, atomic replacement, and failure behavior under actual filesystem errors.

No runtime NTFS homologation has been performed or claimed by this change.
