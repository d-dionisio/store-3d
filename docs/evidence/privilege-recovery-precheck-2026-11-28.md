# Pré-verificação de recuperação privilege-test — 2026-11-28

Inventário inicial sanitizado para comparação posterior. Nenhum segredo, DSN, conteúdo de credencial ou dado de banco foi coletado.

| Verificação | Resultado | Evidência |
|---|---|---|
| Docker context | PASS | Contexto selecionado: `desktop-linux`. |
| Endpoint local do Docker | PASS | Endpoint do contexto correspondeu ao guard de named pipe local; valor não preservado no relatório. |
| Container `formo3d-postgres-privilege-test` | BLOCKED | Inspeção interrompida antes de consultar o container. |
| Labels e volume exclusivos | BLOCKED | Dependem da inspeção do container. |
| Único publish `127.0.0.1:5434` | BLOCKED | Dependem da inspeção do container. |
| PostgreSQL 17.6 | BLOCKED | Sem Engine/conexão, não verificado. |
| Database `formo3d_privilege_test` | BLOCKED | Sem conexão, não verificado. |
| Migration 31 limpa | BLOCKED | Nenhuma consulta executada. |
| Autenticação local `formo3d_privilege_admin` | BLOCKED | Nenhuma conexão por socket tentada. |
| Atributos das oito roles | BLOCKED | Nenhuma consulta executada. |
| Memberships, CONNECT, ACLs e ownership | BLOCKED | Nenhuma consulta executada. |

**Decisão:** interrompido por falha da pré-condição Docker Engine. Nenhum SQL, conexão PostgreSQL, rotação, alteração de role, migration ou operação de container foi executado. A recuperação de credenciais não está tecnicamente autorizada para a próxima etapa até o Engine ficar acessível e todas as verificações obrigatórias passarem.
