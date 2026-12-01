# Homologação isolada de ACLs NTFS — Site Store 3D

- Run ID: `4bc6ce20-0284-4219-bb63-56d8c10e1719`
- UTC: `2026-11-29T18:49:05.1108899Z`
- Windows: `Microsoft Windows NT 10.0.26300.0`
- PowerShell: `7.6.10`
- Identidade: `DDIONISIO\dougl` (`S-1-5-21-3082743196-3195253701-877425985-1002`)
- Diretório temporário: `C:\Users\dougl\AppData\Local\Temp\site-store-3d-ntfs-4bc6ce20-0284-4219-bb63-56d8c10e1719`
- Cleanup: **COMPLETE**

## Resultados

| Verificação | Resultado | Evidência |
|---|---|---|
| Aplicação efetiva de ACL no diretório via Set-Acl | **BLOCKED** | O Windows negou a alteração de ACL neste processo; nenhuma simulação foi tratada como aprovação. |
| ACL do arquivo e correspondência completa da DACL real | **BLOCKED** | Não executado porque Set-Acl foi negado antes deste estágio ou não havia identidade secundária comprovável. |
| Owner esperado e direitos efetivos para operador, SYSTEM e Administrators | **BLOCKED** | Não executado porque Set-Acl foi negado antes deste estágio ou não havia identidade secundária comprovável. |
| Herança desabilitada no diretório e no arquivo | **BLOCKED** | Não executado porque Set-Acl foi negado antes deste estágio ou não havia identidade secundária comprovável. |
| Leitura e escrita pelo operador autorizado | **BLOCKED** | Não executado porque Set-Acl foi negado antes deste estágio ou não havia identidade secundária comprovável. |
| Negação efetiva de leitura por identidade Windows distinta | **BLOCKED** | Não executado porque Set-Acl foi negado antes deste estágio ou não havia identidade secundária comprovável. |
| Negação efetiva de escrita por identidade Windows distinta | **BLOCKED** | Não executado porque Set-Acl foi negado antes deste estágio ou não havia identidade secundária comprovável. |
| Negação efetiva de exclusão por identidade Windows distinta | **BLOCKED** | Não executado porque Set-Acl foi negado antes deste estágio ou não havia identidade secundária comprovável. |
| Negação efetiva de alteração DACL por identidade Windows distinta | **BLOCKED** | Não executado porque Set-Acl foi negado antes deste estágio ou não havia identidade secundária comprovável. |
| Impossibilidade de sobrescrita por identidade não autorizada | **BLOCKED** | Não executado porque Set-Acl foi negado antes deste estágio ou não havia identidade secundária comprovável. |
| Ausência de ACEs amplas e validação de reparse points | **BLOCKED** | Não executado porque Set-Acl foi negado antes deste estágio ou não havia identidade secundária comprovável. |
| Recuperação após falha e preservação de arquivos preexistentes | **BLOCKED** | Não executado porque Set-Acl foi negado antes deste estágio ou não havia identidade secundária comprovável. |
| Limpeza exclusiva dos artefatos UUID do teste | **PASS** | Cleanup=COMPLETE; nenhum caminho externo ao diretório temporário UUID foi alvo. |

## Evidência ACL

- Owner do diretório: `S-1-5-21-3082743196-3195253701-877425985-1002`
- Herança do diretório desabilitada: `False`
- SDDL do diretório antes/depois: `O:S-1-5-21-3082743196-3195253701-877425985-1002G:S-1-5-21-3082743196-3195253701-877425985-1002D:AI(A;OICIID;0x1301bf;;;S-1-5-21-2235851233-265543062-2427546591-2150253044)(A;OICIID;FA;;;SY)(A;OICIID;FA;;;BA)(A;OICIID;FA;;;S-1-5-21-3082743196-3195253701-877425985-1002)` → `UNAVAILABLE — Set-Acl bloqueado`
- Owner do arquivo: `UNAVAILABLE — estágio não alcançado`
- SDDL do arquivo antes/depois: `UNAVAILABLE — estágio não alcançado` → `UNAVAILABLE — estágio não alcançado`
- Teste sob identidade não autorizada: **UNAVAILABLE**

Nenhuma senha, conteúdo de credencial ou hash secreto foi registrado. Os arquivos usados continham somente texto sintético.

**Parecer desta execução: NO-GO (BLOCKED).**

## Diagnóstico complementar do processo Windows

Execuções read-only adicionais em diretórios temporários UUID:

- Identidade efetiva: `DDIONISIO\dougl`, SID `S-1-5-21-3082743196-3195253701-877425985-1002`.
- `WindowsPrincipal.IsInRole(Administrator)`: `false`; o SID `BUILTIN\Administrators` aparece como deny-only no token. Mandatory integrity: medium (`S-1-16-8192`). O token reportou somente `SeChangeNotifyPrivilege` habilitado; `SeTakeOwnershipPrivilege`, `SeRestorePrivilege` e `SeSecurityPrivilege` não aparecem disponíveis.
- O owner do diretório e arquivo sintéticos era o SID do operador. A DACL herdada continha uma ACE `FullControl` para esse mesmo SID, além de SYSTEM e Administrators. O diretório/arquivo ainda tinham herança habilitada antes da tentativa restritiva.
- Leitura, escrita e exclusão do arquivo sintético pela identidade atual foram exercidas e passaram. Isso não comprova `WRITE_DAC` efetivo.
- A chamada real ao setter do módulo falhou com `System.UnauthorizedAccessException`, HRESULT `0x80070005` (`E_ACCESSDENIED`), categoria `PermissionDenied`; a mensagem do .NET foi `Attempted to perform an unauthorized operation.` O caminho foi omitido da mensagem registrada.
- A negação ocorreu apesar de owner e ACE `FullControl` do usuário. O setter não altera o owner; logo, a falta de `SeTakeOwnershipPrivilege` não explica por si só essa operação de DACL. `SeRestorePrivilege`/`SeSecurityPrivilege` também não são necessários para uma alteração ordinária de DACL.
- Inventário local read-only: 5 contas locais, apenas 1 habilitada (a identidade atual), nenhuma outra conta local habilitada não-serviço. `New-LocalUser` está disponível como comando, mas não foi invocado; criar outra identidade exigiria autorização/privilégio administrativo e permanece BLOCKED.
- A tentativa de alteração e a limpeza foram limitadas a diretórios sintéticos em `%TEMP%`; ambos foram removidos. Nenhuma conta, ACL externa, política do Windows ou módulo de produção foi alterado.

### Causa e proposta

Evidência suficiente para localizar o bloqueio no contexto de execução gerenciado do processo (operação de alteração do descritor de segurança negada), não em uma ACL que negue leitura/escrita ao operador. A ACE `FullControl` e o sucesso de I/O não são prova de que o host autorize `WRITE_DAC`; a origem interna exata da negação não pode ser distinguida apenas pelo HRESULT genérico. Não é justificado adicionar privilégios de ownership/restore, mudar a ACL alvo ou executar como administrador para contornar o bloqueio.

Próximo passo seguro: repetir a bateria, sem mudanças nos módulos, em uma sessão PowerShell interativa autorizada fora do processo gerenciado do Codex, primeiro sem elevação. Se `Set-Acl` continuar retornando `E_ACCESSDENIED`, obter uma análise `AccessCheck`/WRITE_DAC no mesmo laboratório antes de propor qualquer mudança. Para a negativa real, usar uma identidade não administrativa existente e autorizada; não criar conta permanente. A criação de identidade temporária em VM descartável fica sujeita a autorização operacional separada.

### Status do diagnóstico

| Cenário | Status | Evidência |
|---|---|---|
| Ler owner, SDDL, DACL e herança | PASS | `Get-Acl` e SDDL do objeto temporário coletados. |
| Ler/escrever/excluir como operador | PASS | Operações reais no marcador sintético. |
| Alterar DACL com `Set-Acl` | BLOCKED | `UnauthorizedAccessException`, `0x80070005`, apesar da ACE FullControl do owner. |
| Restaurar ACL original depois de alterá-la | BLOCKED | Não houve alteração a restaurar. |
| Provar negação sob segunda identidade | BLOCKED | Nenhuma segunda conta local habilitada disponível; nenhuma conta criada. |
| Homologação NTFS | NO-GO | Aplicação real da ACL e bloqueio entre identidades continuam sem prova. |
