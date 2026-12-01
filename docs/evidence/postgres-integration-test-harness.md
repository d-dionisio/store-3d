# PostgreSQL Integration Test Harness — Etapas 6.1.4–6.1.5

Status: harness e ciclo de preparação/descarte preparados; **homologação PostgreSQL real não executada**.

## Limite autorizado

O ambiente legado compartilhado permanece em `127.0.0.1:5434/formo3d_privilege_test` e não é reutilizado pelo novo orquestrador. As execuções UUID usam exclusivamente `127.0.0.1:5435/formo3d_privilege_test`, PostgreSQL **17.6** (`server_version_num=170006`) e, após uma etapa posterior e separada de inicialização, `public.schema_migrations=(31,false)`. Container, volume e rede recebem nomes e labels exclusivos por execução. O perfil novo usa ponteiros de credencial `PRIVILEGE_HOMOLOGATION_*`; não há fallback para os arquivos do alvo antigo.

Esta rota usa `public` porque as migrations oficiais 000030/000031 qualificam esse schema e instalam ali as funções/ACLs que os testes de privilégio exercitam. Não são executadas migrations por teste. A fronteira de descarte é o database inteiro provisionado para esse propósito, combinado com UUIDs exclusivos e operações por identidade.

## Arquitetura e configuração

Pacote: `backend/internal/testsupport/privilegetest`.

| Uso | Variável obrigatória | Login esperado |
|---|---|---|
| Setup Manager, somente fixtures/setup/cleanup | `PRIVILEGE_TEST_SETUP_DATABASE_URL` | `formo3d_privilege_admin` (superuser limitado ao container descartável) |
| API | `PRIVILEGE_TEST_API_DATABASE_URL` | `formo3d_api` |
| API financeira | `PRIVILEGE_TEST_PAYMENT_API_DATABASE_URL` | `formo3d_payment_api` |
| Webhook ingress | `PRIVILEGE_TEST_WEBHOOK_INGRESS_DATABASE_URL` | `formo3d_webhook_ingress` |
| Payment Worker | `PRIVILEGE_TEST_PAYMENT_WORKER_DATABASE_URL` | `formo3d_payment_worker` |
| Email Worker | `PRIVILEGE_TEST_EMAIL_WORKER_DATABASE_URL` | `formo3d_email_worker` |
| Setup de schema de integração, sem privilégio runtime | `PRIVILEGE_TEST_INTEGRATION_DATABASE_URL` | `formo3d_integration_test` |

Não existe fallback. O parser rejeita host, porta, database, usuário, overrides de destino/identidade e `search_path` diferente de `public`; configura `search_path=public` no pool. A senha não é mantida numa API pública de configuração nem incluída em erros. `Open` valida a identidade efetiva de cada conexão (`current_database`, `current_user`, `session_user`, versão e search_path) e consulta migration 31 limpa usando somente o pool de setup. `RuntimeConnections` não contém referência ao Setup Manager; a identidade de integração fica separada e `OpenRuntimePool` aceita apenas os cinco runtimes. Todos os pools são fechados juntos em falha parcial ou `Close()`.

### Ciclo de vida descartável

Arquivos: `compose.privilege-homologation.yaml` e `ops/postgres/privilege-homologation.ps1`. O comando `Plan` é local e não contata Docker. `Prepare` exige `-ConfirmDisposableEnvironment`, arquivos de senha externos ao repositório e ACL privada; valida que 5434 está livre, cria volume/container/rede com UUID e labels de ownership, inicializa PostgreSQL `17.6`, provisiona owner/migrator/runtimes/setup de integração, prepara o database negativo `formo3d_privilege_other_test`, aplica migrations oficiais via `APP_ENV=privilege-test`/`cmd/migrate` e exige `server_version_num=170006`, migration 31 limpa e identidades seguras. `Destroy` também exige confirmação e UUID do manifest; verifica nome e labels exatos de todos os recursos antes de remover apenas container, rede e volume daquela execução. Não chama `compose down`, não trata ausência de labels como ownership e não reutiliza os nomes fixos dos ambientes anteriores.

O `Prepare` requer estes nomes de variáveis no processo, cada um apontando a um arquivo de senha aleatória (32–128 caracteres alfanuméricos, `_` ou `-`) com herança ACL desativada e acesso limitado ao operador/SYSTEM/Administrators: `PRIVILEGE_TEST_BOOTSTRAP_PASSWORD_FILE`, `PRIVILEGE_TEST_MIGRATOR_PASSWORD_FILE`, `PRIVILEGE_TEST_API_PASSWORD_FILE`, `PRIVILEGE_TEST_PAYMENT_API_PASSWORD_FILE`, `PRIVILEGE_TEST_WEBHOOK_INGRESS_PASSWORD_FILE`, `PRIVILEGE_TEST_PAYMENT_WORKER_PASSWORD_FILE`, `PRIVILEGE_TEST_EMAIL_WORKER_PASSWORD_FILE` e `PRIVILEGE_TEST_INTEGRATION_PASSWORD_FILE`. Não guardar esses arquivos no repositório. Exemplos de operação (não executados): `.ops\postgres\privilege-homologation.ps1 -Action Plan`; depois, somente sob autorização específica, `-Action Prepare -ConfirmDisposableEnvironment`; e finalmente `-Action Destroy -RunId <UUID-do-manifest> -ConfirmDisposableEnvironment`.

O bootstrap `formo3d_privilege_admin` só é usado no container novo para setup/provisionamento; os cinco DSNs runtime permanecem distintos. Senhas são lidas de arquivos externos com ACL restrita, passam ao Postgres por stdin (não argumentos/logs), não são gravadas no manifest e não são impressas. O script não executa testes da aplicação: os cenários com fixtures existentes ainda precisam ser adaptados, listados na matriz abaixo. Não executar `Prepare`/`Destroy` nesta etapa.

`SetupManager.WithTx` é a interface privilegiada para setup; `SetupManager.CleanupRun` usa um cleaner concreto de statements fixos para IDs UUID registrados. Não passar seu pool/transação a repositórios de negócio. Testes de concorrência usam os pools runtime separados, nunca uma transação compartilhada entre identidades.

### Identidades do ambiente efêmero

| Identidade | LOGIN | Escopo no ambiente preparado |
|---|---:|---|
| `formo3d_privilege_admin` | Sim | Bootstrap/setup somente no container UUID; identidade superuser local e nunca runtime. |
| `formo3d_owner` | Não | Proprietário restrito do database/schema e dos objetos das migrations. |
| `formo3d_migrator` | Sim | Migrations por startup `SET ROLE formo3d_owner`; membership sem INHERIT/ADMIN. |
| `formo3d_api` | Sim | Grants explícitos da migration 000030. |
| `formo3d_payment_api` | Sim | Grants explícitos de comandos de pagamento. |
| `formo3d_webhook_ingress` | Sim | Recepção/deduplicação de webhook. |
| `formo3d_payment_worker` | Sim | Reconciliação financeira e Inbox. |
| `formo3d_email_worker` | Sim | Email Outbox. |
| `formo3d_integration_test` | Sim | CONNECT + CREATE no database alvo para schemas próprios; sem membership e sem DML em `public`. |

O bootstrap não recebe membership para as identidades runtime; o fato de ser superuser dentro do container novo não o torna um DSN de aplicação. O database negativo `formo3d_privilege_other_test` existe somente no cluster do run e tem `PUBLIC CONNECT` revogado, para o teste de negação de conexão.

## Execuções e fixtures

`Run` gera UUID v4 criptograficamente aleatórios para o run e para fixtures. IDs precisam ser reservados pelo run antes de inserir; o ledger aceita apenas IDs UUID próprios. O cleanup recebe objetos tipados (`FixtureKind`, UUID exato), ordenados por dependência, e usa statements estáticos com `WHERE id=$1`, em transação e com timeout. No caso da Inbox, replay keys são apagadas apenas pelo `inbox_id` próprio antes da Inbox. Não aceitar nomes de tabela/SQL fornecidos pelo teste. Falha de cleanup permanece retryable; sucesso é idempotente. A suíte deve rodar serialmente entre testes (`go test -p 1`); a concorrência é deliberada dentro de um cenário, com pools independentes.

**Limite conhecido do cleanup:** migrations 000020, 000022 e 000028 tornam `production_events`, `material_spool_adjustments`, `production_cost_profiles` e `production_run_cost_snapshots` append-only. Triggers podem gerar eventos e FKs `RESTRICT` impedir remover jobs/runs/pais. O ledger recusa cleanup de qualquer run que registre jobs/runs, materiais de execução, inspeções, bobinas ou linhas históricas associadas, antes de excluir qualquer outro fixture. Não desativar triggers, não remover constraints e não contornar com `session_replication_role`. Até haver política aprovada para fixtures de produção (por exemplo, recriar apenas o database realmente descartável entre suítes), cenários que gerem histórico append-only não podem alegar cleanup automático completo; devem ser bloqueados/isolados por reset operacional autorizado em etapa posterior.

Fixtures também devem registrar itens auxiliares/filhos retornados por mecanismos de domínio. O cleaner cobre somente os tipos enumerados em `cleanupTable`; relações não incluídas, como quotes ou frete associados, poderão causar falha por FK, sem ampliação da limpeza. Não há DELETE genérico. Novos tipos exigem revisão de FKs e testes próprios.

## Matriz de integração dos testes atuais

Inventário estático em `internal/infrastructure/postgres` e `internal/infrastructure/mail`. “Orchestrator atual” significa `privilegetest.Orchestrator`; não significa que o teste já esteja conectado a ele. Nenhum teste PostgreSQL foi executado nesta revisão.

| Teste(s)/arquivo(s) | Identidade necessária | Fixtures/conexões | Dependências e cleanup | Orchestrator atual? | Concorrência |
|---|---|---|---|---|---|
| `admin_mfa_flow`, `admin_repository`, `identity_reauthentication`, `identity_repository`, `email_atomicity` | Atual: `formo3d_integration_test`; migração ao privilégio DB exigiria setup + API/identidade executor, ainda não definido no harness | Admin, sessões, MFA, usuários/tokens; alguns testes abrem pools independentes | Hoje criam schema UUID e removem schema inteiro; não mover sem roles/ACLs e schema-aware migration equivalente | Não diretamente; manter no TestSupport existente até plano próprio | Contida por schema e pools separados |
| `catalog_repository`, `checkout`, `customer_repository`, `quote_repository`, `proposal_repository`, `admin_quotes`, `editorial_repository`, `shipping_repository`, `order_conversion` | Atual: `formo3d_integration_test`; para privilégio DB precisaria `formo3d_api` e setup fixture | Catálogo/cliente/orçamentos/pedidos; algumas concorrências usam pools separados | Schema UUID oficial no TestSupport; descarte pelo schema. Dependências de catálogo locais ao teste | Não; não são testes da matriz de grants runtime | Sim nos cenários nomeados; caso contrário serial |
| `payment_repository_integration`, `webhook_inbox_integration`, `webhook_inbox_worker`, `payment_webhook_inbox_reconciliation` | Atual: `formo3d_integration_test`; matriz de privilégio exigiria Payment API, Ingress e Worker separados | Pedido/pagamento/tentativa/Inbox; múltiplas conexões em testes concorrentes | Schema UUID isolado permite descartar eventos e efeitos derivados ao remover o schema inteiro | Não; o `public` do privilege DB requer integração específica | Sim nos testes de concorrência; pools independentes |
| `production_integrity`, `production_lifecycle`, `production_optimization`, `production_technical`, `production_analytics`, `production_costs`, `production_costs_concurrency`, `production_planning*` | Atual: `formo3d_integration_test`; aplicação das migrations no schema de teste | Job/run, bobinas, eventos, inspeções, snapshots; fixtures podem gerar histórico via triggers | O schema UUID é propriedade do teste e é descartado em conjunto; nenhum DELETE de histórico. Migration 30/31, porém, fixa privilégios/funções em `public`, então o schema não testa grants de runtime | Não; manter a trilha do TestSupport para lógica de negócio | Cenários próprios usam conexões independentes; execução serial entre testes |
| `TestOutboxIntegration`, `TestAuthenticationTokenAndEmailAreAtomic` | Atual: `formo3d_integration_test`; privilégio DB exigiria Email Worker + setup e, para atomicidade de auth, API/identity | Outbox, tokens de autenticação, eventos; Outbox atualmente cria schema próprio e aplica migration 25 isoladamente | Schema removido ao final; não aplicar só migration 25 no public do DB 31 pois mudaria o objeto de teste | Não diretamente | Outbox inclui concorrência deliberada; demais serial |
| `TestRuntimePrivilegeMatrixPostgreSQL`, `TestPaymentAndWebhookRolesCannotLockProtectedRowsPostgreSQL`, `TestRuntimeRolesCannotExecuteFinancialHelpersOutsideTheirBoundaryPostgreSQL`, `TestRuntimeRolesCannotReadRestrictedObjectsOrCreatePublicDDLPostgreSQL` | API, Payment API, Ingress, Worker, Email Worker | Predominantemente consultas/negações; sem escrita de fixture de negócio | O helper `openPrivilegeTestPool` agora encaminha essas cinco identities a `OpenRuntimePool`, com allowlist e validação pós-conexão. O Setup continua fora dos pools runtime | Parcialmente integrado: validação real da conexão integrada, mas suites ainda não usam `Orchestrator`; exigem DSN do role correspondente e não foram executadas | Serial |
| `TestWebhookIngressConcurrentDuplicateReceiptPostgreSQL` | Ingress + setup para cleanup | Recepção/deduplicação cria Inbox e replay key; concorrência entre chamadas | Hoje não faz cleanup por ID; pode usar orchestrator somente após o repositório expor/permitir obter a identidade da Inbox própria e registrar cleanup exato, ou após adapter demonstrar ownership pela chave run-scoped | Parcial; bloqueado pela correlação e cleanup | Interna concorrente com pool ingress independente |
| `TestPaymentAPIConcurrentPIXReservationIsIdempotentPostgreSQL`, `TestPaymentAPIConcurrentCardReservationHasSingleWinnerPostgreSQL` | Payment API + setup | Hoje exigem pedido “fresco” já preparado e tornam pagamento/tentativas permanentes; não criam fixture própria | Não usar as variáveis atuais de fixture compartilhado. Refazer preparação sob IDs run-owned e cleanup restrito; pagamentos/refunds/tentativas têm FKs que precisam ser testadas | Não ainda | 8 contenders; migrar a dois ou mais pools independentes para comprovar conexões distintas |
| `TestPaymentOrderLockHelperIgnoresSearchPathShadowPostgreSQL` | Payment API | Tabela TEMP temporária e função privilegiada | A sessão TEMP desaparece ao fechar conexão; depende de `TEMPORARY` e testa função em `public`. Harness fixa `search_path=public`; o próprio teste deve mudar em sessão isolada para o caso de shadow | Candidato após confirmar ACL TEMP por consulta | Serial; uma sessão dedicada |
| `TestProductionJobDefinerRequiresSettlementAndRollsBackPostgreSQL` | API + setup | Pedido pago e não pago; chamada da função dentro de transação com rollback | É read/write de teste, mas rollback pode conter efeitos transacionais; requer fixtures próprias e confirmar trigger/eventos dentro da mesma transação. Nunca utilizar IDs externos | Não ainda | Serial |
| `TestPaymentWorkerReconciliationAtomicityAndRefundPostgreSQL` | Setup + Ingress + Worker | Pagamento, tentativa, pedidos, dois eventos Inbox; conclusão e reembolso criam jobs/eventos financeiros/produção | A limpeza por `LIKE` foi removida. O teste agora para se já houver eventos Inbox elegíveis e usa resource UUID único, evitando adquirir/remover evento de outra execução. Porém ainda altera pedido fixture e produz jobs/eventos append-only que não podem ser limpos; requer database/container descartável por execução | Parcialmente mais seguro, mas não usar no DB persistente nem considerar integrado ao Orchestrator | Processamento transacional; cenário de concorrência complementar separado |
| `TestAPICanCreateOrderButCannotMutatePaymentsPostgreSQL` | API + setup | Insere pedido e usa user previamente configurado | Deixa pedido no public; migrar para pedido UUID próprio e cleanup exato depois de confirmar FKs e propriedade do user | Não ainda | Serial |
| `TestEmailWorkerClaimsAndCompletesOutboxPostgreSQL` | Email Worker + setup | Precisa de uma mensagem elegível preexistente e a altera para sent | Pode consumir mensagem de outro teste; não garante fixture própria nem cleanup. Criar outbox ID/fixture run-owned em etapa específica | Não ainda | Claim deve concorrer somente contra fixture exclusiva |
| `TestIntegrationRoleCannotConnectToOtherDatabasePostgreSQL`, `TestMigratorCanSetOwnerRolePostgreSQL` | `formo3d_integration_test`/`formo3d_migrator` | Cria e remove schema ou faz SET ROLE | DSNs dedicados; o orquestrador prepara database negativo e o role de integração com CONNECT/CREATE apenas no alvo | Parcial; identidades adicionadas ao harness, testes existentes ainda precisam validar configuração/run | Serial |
| `TestPaymentWebhookInboxMigrationPostgreSQL` | Integration setup e database/schema descartável | Reaplica migration 29 e rollback/reaplicação | Não executar dentro do `formo3d_privilege_test` já migrado 31; manter no TestSupport/destino dedicado | Não | Serial |
| Testes `*_sandbox*`, `TestCardSandboxRealWebhookDelivery` | Credenciais Sandbox e possíveis chamadas externas | Provedor Mercado Pago | Fora do harness DB-only; nenhum serviço externo nesta etapa | Não | Serial/controle operacional próprio |

Testes unitários sem PostgreSQL (config, repositories com mocks, domínio, handlers e mail) permanecem no fluxo normal e não devem receber DSNs nem pools.

## Estratégia técnica de cleanup

Decisão: manter cleanup por UUID para fixtures relacionais sem histórico imutável; **não tentar limpar produção append-only por DML**. Excluir `production_events` é explicitamente impedido pelo trigger da migration 000020. `material_spool_adjustments` é protegido pela 000022. `production_cost_profiles` e `production_run_cost_snapshots` são protegidos pela 000028. Adicionalmente, relações `ON DELETE RESTRICT` conectam production_jobs → order_items/materials/colors, production_runs → jobs, production_run_materials → runs/spools/admins, quality_inspections → runs/admins, snapshots → runs/perfis/printers e histórico → jobs/runs. Triggers de transição/inspeção/material podem criar eventos implicitamente, então confiar apenas nos IDs visíveis da fixture não prova que todos os dependentes foram registrados.

Logo, não há cleanup SQL seguro para uma execução de produção no `public` compartilhado do container persistente. Recomendação para esses cenários: provisionar, em etapa autorizada futura, um PostgreSQL efêmero exclusivo por suíte (container e volume nomeados com UUID/run label), aplicar o conjunto oficial até 31 nesse alvo, validar identidade/migration/owners e descartar **somente** o container/volume criado por aquela execução. Isso remove todo o histórico junto com o ambiente realmente descartável, preservando triggers, constraints e migrations. Não reiniciar/recriar o container atual nem apagar seu volume. Outra opção válida é continuar usando schema UUID no TestSupport quando o objetivo for regra de domínio, mas isso não comprova ACLs das migrations 030/031 e não satisfaz o requisito de identities reais. Até o provisionamento efêmero ser aprovado, cenários que criem jobs/runs/history/refunds com efeito em produção devem permanecer bloqueados para o `public` persistente.

Para os testes de Inbox, pagamentos e Outbox sem história append-only, o cleaner atual aceita apenas objetos enumerados e UUIDs registrados. Falha FK é um NO-GO, não motivo para ampliar DELETE. Evitar previamente efeitos de produção quando o teste for apenas de ACL/claim; não marcar artificialmente eventos como finalizados para “limpar” a fila.

## Segurança adicional pendente: PUBLIC CONNECT/TEMP

Não foi feita conexão ao PostgreSQL nesta etapa, portanto os ACLs atuais de `CONNECT` e `TEMPORARY` de `PUBLIC` em `formo3d_privilege_test` permanecem **desconhecidos**. A evidência anterior de `REVOKE CONNECT` refere-se a `loja_3d_test`, não a este database. Antes da homologação, consultar read-only `datacl`/`has_database_privilege` para `PUBLIC` e cada role runtime. Não alterar ACL nesta etapa. `TEMPORARY` permite objetos temporários por sessão, mas não `CREATE` persistente em `public`; ainda assim, deve ser avaliado em conjunto com funções privilegiadas e search_path.

Consulta read-only a executar somente após autorização e confirmação do database descartável:

```sql
SELECT d.datname,
       coalesce(bool_or(a.privilege_type = 'CONNECT') FILTER (WHERE a.grantee = 0), false) AS public_connect,
       coalesce(bool_or(a.privilege_type = 'TEMPORARY') FILTER (WHERE a.grantee = 0), false) AS public_temporary
  FROM pg_catalog.pg_database AS d
  LEFT JOIN LATERAL pg_catalog.aclexplode(coalesce(d.datacl, pg_catalog.acldefault('d', d.datdba))) AS a ON true
 WHERE d.datname = 'formo3d_privilege_test'
 GROUP BY d.datname;
```

Para observar permissões efetivas das cinco roles runtime, também read-only:

```sql
SELECT r.rolname,
       has_database_privilege(r.rolname, d.oid, 'CONNECT') AS can_connect,
       has_database_privilege(r.rolname, d.oid, 'TEMPORARY') AS can_temporary,
       has_schema_privilege(r.rolname, 'public', 'USAGE') AS public_usage,
       has_schema_privilege(r.rolname, 'public', 'CREATE') AS public_create
  FROM pg_catalog.pg_database AS d
 CROSS JOIN pg_catalog.pg_roles AS r
 WHERE d.datname = 'formo3d_privilege_test'
   AND r.rolname IN ('formo3d_migrator','formo3d_api','formo3d_payment_api','formo3d_webhook_ingress',
                     'formo3d_payment_worker','formo3d_email_worker','formo3d_integration_test')
 ORDER BY r.rolname;
```

Executar essas consultas conectando ao próprio `formo3d_privilege_test`; elas não alteram ACLs. Registrar resultado sanitizado, sem DSNs ou segredos.

## Testes e estado

Testes unitários do pacote verificam parser/allowlist/role map, ausência de fallback, rejeição do setup como runtime, validação pura de identidade/migration, UUIDs, ordenação/idempotência do cleanup, recusa fail-closed de produção append-only e cancelamento/serialização. Eles não abrem conexões.

Os testes reais de aceitação continuam pendentes: configuração atual das cinco roles, ACLs CONNECT/TEMP, criação e limpeza de fixtures, permissões positivas/negativas e concorrência. Não declare a homologação integrada pronta enquanto houver SKIPs ou cenários sem um adapter de fixture seguro.

Comando de homologação futura, somente após portar os cenários para `Orchestrator`/`SetupManager`, validar cada adapter de fixture/cleanup e receber autorização explícita; configurar os DSNs das identidades necessárias (Setup, cinco runtimes, integração e migrator) no ambiente do processo, nunca em argumentos ou arquivos versionados:

```powershell
Set-Location backend
go test -p 1 ./internal/infrastructure/postgres -run '^(TestRuntimePrivilegeMatrixPostgreSQL|TestPaymentAndWebhookRolesCannotLockProtectedRowsPostgreSQL|TestRuntimeRolesCannotExecuteFinancialHelpersOutsideTheirBoundaryPostgreSQL|TestWebhookIngressConcurrentDuplicateReceiptPostgreSQL|TestPaymentWorkerReconciliationAtomicityAndRefundPostgreSQL|TestEmailWorkerClaimsAndCompletesOutboxPostgreSQL)$' -count=1 -v
```

Esse comando inclui testes de escrita e **não deve ser executado ainda**: os testes existentes listados não foram migrados para o novo Orchestrator. A limpeza ampla por prefixo do teste de reconciliação foi removida; ainda assim, esse caso altera um pedido fixture e produz jobs/eventos append-only que não podem ser limpos no database persistente. Não homologar até portar/revisar os casos, confirmar que nenhum serviço externo é chamado e executar esses cenários em database/container realmente descartável.

## Pendências para liberação

1. Implementar e homologar adapters SQL de fixture/cleanup exatos para cada cenário, incluindo tabelas-filhas/FKs.
2. Definir como executar cenários que geram histórico append-only sem deixar eventos residuais que interfiram em workers; não há solução segura por DELETE sob o schema atual.
3. Confirmar por consulta read-only CONNECT/TEMP efetivos em `formo3d_privilege_test`.
4. Confirmar DSNs e roles no momento da homologação, sem revelar valores.
5. Executar os testes reais somente após autorização, contra o container/database descartável confirmado.

## Etapa 6.1.5 — estado da preparação

O target de migration `APP_ENV=privilege-test` foi adicionado ao `cmd/migrate` e aceita somente `formo3d_migrator@127.0.0.1:5434/formo3d_privilege_test`, com fallbacks restritos ao mesmo host/porta e `SET ROLE formo3d_owner`. A role de integração agora é mapeada separadamente e não pode ser aberta por `OpenRuntimePool`.

Comandos de validação que não acessam PostgreSQL:

```powershell
go test ./internal/testsupport/privilegetest -count=1
go test ./cmd/migrate -count=1
go test ./internal/infrastructure/postgres -run '^$' -count=1
go vet ./internal/testsupport/privilegetest ./cmd/migrate ./internal/infrastructure/postgres
git diff --check
```

**Bloqueios antes da homologação integrada:** (1) fixtures próprias de pedidos, usuários e estado financeiro ainda não foram preparadas para os testes que dependem de `PRIVILEGE_TEST_*_USER_ID/ORDER_NUMBER`; (2) webhook concorrente, teste de pagamento/worker e email claim ainda não estão todos encapsulados no `Orchestrator`; (3) o Payment Worker faz eventos append-only, cuja limpeza só pode ser o descarte integral do container/volume daquele run; (4) o test runner ainda não aplica um gate automatizado que trate qualquer `SKIP` obrigatório como falha do conjunto. O script de `Prepare` deixa a infraestrutura em pé e o `Destroy` remove recursos próprios, mas o script **não declara nem executa a suíte integrada** até esses pontos serem resolvidos.

## Etapa 6.1.5.2 — adapters SQL e ciclo PowerShell

`PGXFixtureInserter` foi adicionado para fixtures sintéticas limitadas a SQL fixo e qualificado em `public`, sempre na transação recebida pelo `SetupManager`. A inserter exige a mesma instância de `Run`, IDs de fixture emitidos por ela e dependências pertencentes à execução; também verifica `current_user`/`session_user` do setup antes de qualquer INSERT. As consultas usam parâmetros; erros SQL brutos não são devolvidos. Um insert com zero linhas falha em vez de produzir fixture parcialmente válida. Customer, admin sintético de setup, categoria, material, cor, produto, variante, endereço, orçamento, proposta, pedido, item, pagamento pendente, tentativa, bobina, impressora e run inicial `queued` possuem formas-base. A criação do production job usa `create_production_jobs_for_paid_order`; não há INSERT direto nessa tabela. O adapter recusa criar inspeção/aprovação de qualidade por SQL de setup, pois isso deve passar pelo comando de produção autorizado; ainda falta integrar esse comando no harness.

Os campos de negócio dos builders são intencionalmente valores sintéticos fixos e não configuráveis. Eles atendem apenas pré-condições-base (por exemplo, pedido novo de R$ 10,01 e variante ativa); jornadas que exigem MFA, pedido pago, reembolso, webhook autenticado ou estados divergentes precisam percorrer os repositories/processadores reais e não podem obter tais estados pelo fixture setup. `admin_users` sintéticos são setup-only, têm hash inválido e nunca servem para login. Constraints e triggers continuam ativos. IDs retornados pelo helper financeiro oficial são registrados na execução. Fixtures de catálogo, quote, identidade e produção continuam disposal-only: o descarte seguro é o container/volume isolado, não DELETE ou TRUNCATE.

O adapter `PowerShellLifecycleAdapter` invoca o script com o UUID v4 recebido pelo executor, nunca gera um segundo identificador. Preparação e descarte exigem autorização booleana explícita, e descarte verifica primeiro manifesto/labels/saúde/migration. `privilege-homologation.ps1` agora aceita `-RunId`, cria manifest com `CreateNew`, oferece `Validate` para target vazio ou execução preparada, e **retém** manifesto e recursos se `Prepare` falhar. Recuperação/descarte após falha requer ação posterior explícita `Destroy`; não há limpeza automática no `catch`.

O script atual ainda executa health check, provisionamento e migrations dentro de `Prepare`; portanto as etapas subsequentes são verificações de pós-condição, não execuções independentes. `PowerShellExecutionDriver.ProvisionIdentities` agora valida as identidades runtime por conexões dedicadas; a etapa de migration confirma a identidade efetiva e o estado 31 limpo. `ConcretePhaseDriver` compõe validação explícita dos oito DSNs, readiness pelo TestSupport, validação runtime, runner allowlisted e gravação do relatório. Cada fase registrada recebe ID, estado, duração e evidência de vocabulário fechado; fases não alcançadas ficam `BLOCKED` e evidência não validada não pode sustentar `GO`.

O bootstrapper de jornadas continua deliberadamente como dependência obrigatória, não como SQL genérico: seu contrato recebe o `Run` associado ao UUID da execução e as conexões com identidades distintas. O driver valida que IDs de usuário/pedido foram emitidos pelo mesmo `Run`, e que números de pedido derivam de pedidos próprios. Ainda não existe implementação concreta que percorra os fluxos autorizados para todos os estados financeiros e da Outbox, nem o comando real de inspeção de qualidade foi conectado. Assim, o novo phase driver falha fechado sem um bootstrapper completo; não se deve executar a suíte integrada ainda.

### Matriz dos 27 cenários obrigatórios

O catálogo `RequiredScenarios` aponta para as seguintes funções reais do pacote PostgreSQL (o teste unitário do catálogo agora verifica os nomes no código-fonte). “Registrado” significa somente que a função existe e será selecionada pelo regex; nenhum caso foi executado nesta etapa.

| ID | Função Go existente | Identidade/entrada atual | Estado de integração |
|---|---|---|---|
| `admin_login_mfa` | `TestAdminMFASessionPostgreSQL` | `TEST_DATABASE_URL`; login/MFA por repositories | Registrado; não adaptado ao DB/roles privilege-test |
| `admin_reauthentication` | `TestAdminReauthenticationPostgreSQL` | `TEST_DATABASE_URL`; MFA/reautenticação | Registrado; não adaptado ao DB/roles privilege-test |
| `admin_role_and_session_revocation_concurrency` | `TestAdminSessionOperationsSerializeWithRoleChangeAndRevocationPostgreSQL` | `TEST_DATABASE_URL`; conexões independentes | Registrado; não adaptado ao DB/roles privilege-test |
| `runtime_privilege_matrix` | `TestRuntimePrivilegeMatrixPostgreSQL` | DSNs individuais de runtime | Registrado; precisa de todos os DSNs |
| `migrator_set_owner_role` | `TestMigratorCanSetOwnerRolePostgreSQL` | DSN migrator | Registrado; precisa DSN dedicado |
| `protected_row_locks` | `TestPaymentAndWebhookRolesCannotLockProtectedRowsPostgreSQL` | Payment API + webhook ingress DSNs | Registrado; sem execução |
| `financial_helper_boundaries` | `TestRuntimeRolesCannotExecuteFinancialHelpersOutsideTheirBoundaryPostgreSQL` | DSNs individuais | Registrado; sem execução |
| `webhook_duplicate_concurrency` | `TestWebhookIngressConcurrentDuplicateReceiptPostgreSQL` | setup + webhook ingress | Registrado; fixture concorrente não automatizada |
| `pix_reservation_concurrency` | `TestPaymentAPIConcurrentPIXReservationIsIdempotentPostgreSQL` | Payment API + `PIX_USER_ID`/`PIX_ORDER_NUMBER` | Registrado; depende fixture nova e pronta |
| `card_reservation_concurrency` | `TestPaymentAPIConcurrentCardReservationHasSingleWinnerPostgreSQL` | Payment API + IDs/número de pedido | Registrado; depende fixture nova e pronta |
| `payment_search_path_shadow` | `TestPaymentOrderLockHelperIgnoresSearchPathShadowPostgreSQL` | Payment API | Registrado; sem fixture de pedido |
| `paid_order_production_gate` | `TestProductionJobDefinerRequiresSettlementAndRollsBackPostgreSQL` | API + IDs de pedidos liquidado/não liquidado | Registrado; fixtures não automatizadas |
| `integration_database_boundary` | `TestIntegrationRoleCannotConnectToOtherDatabasePostgreSQL` | Integration DSN + database negativo | Registrado; provisionamento de outro DB é setup do script |
| `api_order_boundary` | `TestAPICanCreateOrderButCannotMutatePaymentsPostgreSQL` | API + `API_USER_ID` | Registrado; depende customer fixture |
| `restricted_objects_and_ddl` | `TestRuntimeRolesCannotReadRestrictedObjectsOrCreatePublicDDLPostgreSQL` | DSNs individuais | Registrado; sem execução |
| `worker_reconciliation_refund_atomicity` | `TestPaymentWorkerReconciliationAtomicityAndRefundPostgreSQL` | Setup + ingress + worker + `WORKER_ORDER_NUMBER` | Registrado; jornada/fixture não automatizada |
| `inbox_receive_durable` | `TestPaymentWebhookInboxReceivePostgreSQL` | `TEST_DATABASE_URL`/TestSupport | Registrado; guard aponta a outro database e será SKIP sem adaptação |
| `inbox_worker_leases_and_recovery` | `TestPaymentWebhookInboxWorkerPostgreSQL` | `TEST_DATABASE_URL`/TestSupport | Registrado; guard aponta a outro database e será SKIP sem adaptação |
| `inbox_reconciliation_ordering` | `TestPaymentWebhookInboxReconciliationOrderingAndStatusesPostgreSQL` | `TEST_DATABASE_URL`/TestSupport | Registrado; guard aponta a outro database e será SKIP sem adaptação |
| `inbox_atomic_completion_workers` | `TestPaymentWebhookInboxAtomicCompletionAndConcurrentWorkersPostgreSQL` | `TEST_DATABASE_URL`/TestSupport | Registrado; guard aponta a outro database e será SKIP sem adaptação |
| `inbox_card_approval` | `TestPaymentWebhookInboxCardApprovalPostgreSQL` | `TEST_DATABASE_URL`/TestSupport | Registrado; guard aponta a outro database e será SKIP sem adaptação |
| `production_lifecycle` | `TestProductionLifecycleIntegration` | `TEST_DATABASE_URL`/TestSupport | Registrado; precisa migração de fixture/identidade |
| `production_integrity` | `TestProductionIntegrityIntegration` | `TEST_DATABASE_URL`/TestSupport | Registrado; precisa migração de fixture/identidade |
| `production_analytics` | `TestProductionAnalyticsPostgreSQL` | `TEST_DATABASE_URL`/TestSupport | Registrado; precisa migração de fixture/identidade |
| `production_cost_profiles` | `TestProductionCostsPostgreSQL` | TestSupport + fixtures próprias | Registrado; precisa de fixture/identidade no target |
| `production_cost_concurrency` | `TestProductionCostsConcurrencyPostgreSQL` | TestSupport + pools independentes | Registrado; precisa de fixture/identidade no target |
| `email_outbox_processing` | `TestEmailWorkerClaimsAndCompletesOutboxPostgreSQL` | Email Worker DSN | Registrado; fixture elegível e isolamento não integrados |

O runner remove do ambiente filho qualquer variável de DSN herdada e exige um mapa explícito com os oito DSNs (setup, migrator, cinco runtimes e integration) e os IDs/números das fixtures run-owned. `DATABASE_URL`, `TEST_DATABASE_URL` e DSNs de homologação compartilhada não são aceitos nem herdados. As funções ainda dependentes de `TEST_DATABASE_URL` são incompatíveis com o destino fixo `127.0.0.1:5434/formo3d_privilege_test` e permanecem pendentes de adaptação; sem o mapa completo o runner falha antes de chamar `go test`, e depois da adaptação qualquer SKIP obrigatório continua `NO-GO`. Não apontar o alvo para `loja_3d_integration_test`.

### Validação desta etapa

Executados: testes unitários do package, incluindo SQL adapter com fake `pgx.Tx`, classificação de dependências/zero-row, criação de job pela função liquidada, sanitização de erro, adapter PowerShell com invoker fake, e correspondência dos 27 nomes com funções Go reais. Nenhum teste PostgreSQL real foi executado. A sintaxe PowerShell pode ser validada estaticamente em `pwsh`; Docker/Compose e PostgreSQL não devem ser iniciados nesta etapa.

## Etapa 6.1.5.1 — Executor e gate de homologação

O pacote `internal/testsupport/privilegetest` agora contém a coordenação por fases (`Executor`/`ExecutionDriver`), lock de execução com criação exclusiva de arquivo, registro dos cenários obrigatórios, parser do fluxo `go test -json` e gravação de relatório JSON que nunca sobrescreve evidência anterior. O executor exige ordem fixa: configuração/manifesto, preparação, health, provisionamento, migrations oficiais, verificação da versão/migration, identidades runtime, suíte, descarte opcional e relatório. O descarte só é chamado após `PrepareEnvironment` ter concluído nesta execução e quando `DiscardAuthorized` foi explicitamente habilitado. Lock obsoleto não é roubado automaticamente.

O catálogo obrigatório está em `RequiredScenarios`; `RequiredGoTestPattern()` seleciona apenas esses nomes de teste, e `RunRequiredPostgreSQLSuite()` executa o padrão com `-p 1`, JSON e sem expor stderr. O gate trata teste sem evento como `BLOCKED`, qualquer `SKIP` no teste ou subteste como `SKIP`, falha como `FAIL` e só permite `GO` se todos os cenários registrados passarem, o processo terminar com sucesso, PostgreSQL for exatamente 17.6, migration 31 estiver limpa e as identidades runtime/integration/migrator esperadas tiverem sido validadas. O relatório aceita somente nomes de roles em allowlist e não copia os textos de saída dos testes.

`BusinessFixtureBuilder` fornece entry points tipados e IDs UUID do `Run`, exige dependências registradas pela mesma execução e delega INSERTs numa transação para um `FixtureInserter` revisado. Isso é uma interface de construção, não uma implementação de fixtures SQL: ainda não há adapter concreto de todos os domínios nem fixture completa para os testes que exigem IDs de usuário/pedido. Tipos de catálogo/quote e qualquer fixture de produção/history são marcados como disposal-only pelo cleaner. Não se declara que os builders já populam registros de negócio. O descarte integral do ambiente exclusivo continua sendo a limpeza segura para eventos append-only.

**Estado da etapa 6.1.5.4:** testes unitários de `privilegetest` passaram, `go vet` passou e o pacote PostgreSQL compilou sem executar testes (`-run '^$'`). `git diff --check` passou (Git emitiu apenas avisos de normalização LF/CRLF de arquivos já alterados no worktree). Não houve execução de testes PostgreSQL, `RunRequiredPostgreSQLSuite`, Docker, conexão, migration, provisionamento ou serviço. A implementação concreta do bootstrap de cenários financeiros/Outbox e a integração do comando autorizado de qualidade ainda são bloqueios; testes obrigatórios dependentes de `TEST_DATABASE_URL` também não foram adaptados ao destino/identidades privilege-test. Portanto, o resultado permanece **NO-GO**, e qualquer cenário ausente, não executado ou ignorado continua sem aprovação.

Nesta etapa nenhum Docker foi iniciado, nenhum container/volume/rede foi criado ou removido, nenhum PostgreSQL foi acessado, nenhuma migration foi executada, nenhuma role/grant/ownership/dado existente foi alterado e nenhum processo de aplicação foi iniciado.
