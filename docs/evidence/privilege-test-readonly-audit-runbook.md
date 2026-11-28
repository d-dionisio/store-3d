# Pré-verificação read-only do privilege-test

Execute no PowerShell interativo do operador, na raiz do repositório, usando a sessão que já consegue consultar o Docker Desktop. O script não solicita nem lê arquivos de senha ou DSNs.

```powershell
Set-Location 'C:\caminho\para\store_3d'
& '.\ops\postgres\Invoke-PrivilegeTestReadOnlyAudit.ps1'
```

Não use `Prepare`, `docker compose up/down`, comandos de rotação ou conexão TCP manual como fallback. Não altere permissões, Docker context ou ACLs para contornar falhas. Se a execução indicar BLOCKED/FAIL, preserve o relatório criado e pare.

## O que o script valida

1. Contexto selecionado `desktop-linux` e endpoint local permitido pelo guard do módulo.
2. Container existente, em execução e healthy, imagem PostgreSQL 17.6, volume nomeado esperado e publicação única `127.0.0.1:5434`.
3. Labels do Compose para serviço/configuração esperados e labels do volume pertencentes ao mesmo projeto.
4. Antes de ler catálogos: `current_database()`, `session_user`, `current_user`, `server_version_num`, estado limpo da migration 31 e identidade administrativa.
5. Depois do gate de identidade: atributos das oito roles, membership do migrator/owner, CONNECT efetivo para databases relevantes, schemas/ACLs, owners e ACLs de objetos, rotinas e default privileges.

As consultas são executadas pelo `psql` dentro do container, via socket local, cada uma em transação `READ ONLY` encerrada com `ROLLBACK`. O script não cria containers/volumes, não abre conexões TCP, não grava credenciais, não configura DSNs e não executa SQL de alteração. Se o destino divergir, para antes do inventário de catálogos.

## Relatório

Um novo relatório Markdown com timestamp é criado em `docs/evidence/privilege-test-readonly-audit-<timestamp>.md`; o script não sobrescreve um relatório anterior. O inventário contém somente metadados de roles, ACLs, memberships, CONNECT e ownership. Não consulta `pg_authid`, verifiers de senha, DSNs ou corpos de funções.

O resultado PASS significa que as validações implementadas foram satisfeitas e o inventário foi coletado; revise os grants/ACLs no relatório antes de autorizar a rotação. FAIL/BLOCKED não autoriza prosseguir.
