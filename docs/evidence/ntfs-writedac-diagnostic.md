# Preparação do diagnóstico NTFS / WRITE_DAC

## Estado

**Preparado; não executado nesta etapa.** O teste requer uma sessão PowerShell interativa fora do processo gerenciado que bloqueou `Set-Acl`. Executá-lo aqui repetiria o mesmo contexto e não responderia à pergunta sobre a camada de execução.

O script `ops/postgres/test-PrivilegeHomologationWriteDAC.ps1` cria um diretório UUID em `%TEMP%`, cria somente um arquivo com conteúdo sintético, captura owner/DACL/SDDL, mede READ_DATA, WRITE_DATA, DELETE e WRITE_DAC com a API nativa `AccessCheck`, tenta aplicar a DACL restritiva no arquivo, relê o descritor e restaura o descritor original. A limpeza só pode remover o diretório cujo nome foi gerado pela execução; um reparse point ou divergência de caminho bloqueia a remoção recursiva. O relatório de cada execução recebe nome UUID e não sobrescreve relatório anterior.

`AccessCheck` recebe um token de impersonação duplicado do token do processo e o security descriptor binário lido do arquivo. `AccessAllowed=false` é um resultado válido da medição, não um erro da API. A máscara concedida é relatada separadamente da máscara pedida. O script também registra status de elevação, grupos (SID/atributos), privilégios listados pelo Windows e integrity SID.

O teste não executa como administrador automaticamente, não cria contas, não usa credenciais, não toca em arquivos fora do laboratório e não chama Docker/PostgreSQL. A aprovação do `WRITE_DAC` não substitui a tentativa de `Set-Acl`; ambos os resultados são necessários para distinguir ACL efetiva de restrição do contexto de execução.

## Evidência anterior

A execução gerenciada anterior registrou `UnauthorizedAccessException`, HRESULT `0x80070005`, apesar de o operador ser owner e possuir ACE `FullControl`; leitura, escrita e exclusão comuns passaram. Isso sugere uma restrição no contexto de execução, mas não comprova a decisão `WRITE_DAC` do access checker. A medição preparada permanece pendente.

## Execução pelo operador

Em uma janela PowerShell 7 interativa normal (não elevada inicialmente), a partir da raiz do repositório:

```powershell
pwsh -NoProfile -File .\ops\postgres\test-PrivilegeHomologationWriteDAC.ps1
```

O processo não deve ser elevado para a primeira tentativa. O script grava o relatório sanitizado `docs/evidence/ntfs-writedac-<UUID>.md`; guardar o código de saída exibido pelo PowerShell. Se o AccessCheck permitir `WRITE_DAC` e `Set-Acl` falhar, repetir não é suficiente: investigar o mecanismo de execução/ACL provider com a evidência, sem conceder privilégios adicionais. Se AccessCheck negar, revisar a DACL e token efetivos antes de qualquer alteração. Se AccessCheck não executar, o resultado é BLOCKED.

## Parecer atual

**NO-GO / BLOCKED.** A aplicação real de ACL e a leitura de `AccessCheck` ainda não foram executadas na sessão interativa autorizada. Nenhuma alteração foi feita nos módulos de provisionamento.
