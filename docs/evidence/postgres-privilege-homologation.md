# PostgreSQL privilege migrations 000030–000031 — homologação isolada

## Escopo e isolamento

Homologação realizada exclusivamente no container `formo3d-postgres-privilege-test`, imagem PostgreSQL `17.6`, database `formo3d_privilege_test`, publicada somente em `127.0.0.1:5434`. O volume dedicado é `formo3d_postgres_privilege_test_data`. Foi criado também `formo3d_privilege_other_test` para o teste negativo de CONNECT.

Os bancos `loja_3d_test` e `loja_3d_integration_test`, seus containers e volumes existentes não foram acessados nem modificados. Os fixtures são sintéticos e estão apenas no database descartável. Segredos foram gerados aleatoriamente e mantidos fora do repositório; nenhum valor foi registrado aqui.

## Estado e ownership

- PostgreSQL: `17.6` (`server_version_num=170006`).
- Versão final: `31`, `dirty=false`.
- Tabelas de negócio em `public`: `76`; as 76 pertencem a `formo3d_owner`.
- Rotinas em `public`: nenhuma com owner diferente de `formo3d_owner`.
- Rotinas existentes com `EXECUTE` efetivo para `PUBLIC`: `0`.
- Rotinas SECURITY DEFINER da migration 000031: owner `formo3d_owner`; `search_path=pg_catalog, public, pg_temp`; referências do corpo qualificadas. A função de criação de jobs é executável por `formo3d_api` e `formo3d_payment_worker`; a função de lock de pedido é executável somente por `formo3d_payment_api`. A função trigger não tem EXECUTE concedido diretamente a runtimes.
- Runtime identities e integração: LOGIN, sem SUPERUSER, CREATEDB, CREATEROLE, REPLICATION ou BYPASSRLS e sem memberships.
- Membership: `formo3d_migrator` pode `SET ROLE formo3d_owner`, sem INHERIT nem ADMIN OPTION.
- Não há acesso da role de integração ao segundo database descartável.
- `PUBLIC` mantém apenas o `USAGE` padrão do schema `public`; runtimes não têm CREATE nele e não recebem privilégios de objetos por isso.

O papel `formo3d_privilege_admin` é um superuser de bootstrap restrito ao container descartável, utilizado somente para fixtures/auditoria. Não é identidade runtime e não deve ser provisionado em ambientes da aplicação.

## Correções verificadas durante a homologação

1. A migration 000030 referenciava `order_id` em grants de `orders`, coluna inexistente nessa tabela. Os grants foram corrigidos para as colunas efetivamente existentes.
2. A migration 000031 fixou `search_path` transacional para `public, pg_catalog` em ambas as direções, permitindo validar `current_schema()` sem usar caminho controlado pelo chamador.
3. O upsert de `payment_refunds` na reconciliação usa `ON CONFLICT DO UPDATE`. Em PostgreSQL 17, além do INSERT/UPDATE por coluna, a expressão exige SELECT nas colunas lidas pela ação de conflito. A migration 000030 agora concede SELECT somente em `idempotency_key`, `amount_cents`, `status` e `processed_at` ao worker.
4. O `REVOKE EXECUTE` por schema não substitui a revogação do default global de execução de novas funções. A migration 000030 agora revoga explicitamente esse default para `formo3d_owner`.

## Resultado dos testes PostgreSQL reais

Executados com conexões autenticadas pelas roles dedicadas e fixtures sintéticas no database descartável:

- `TestRuntimePrivilegeMatrixPostgreSQL`: PASS (API, payment API, webhook ingress, payment worker e email worker).
- `TestMigratorCanSetOwnerRolePostgreSQL`: PASS.
- `TestPaymentAndWebhookRolesCannotLockProtectedRowsPostgreSQL`: PASS (2 cenários).
- `TestRuntimeRolesCannotExecuteFinancialHelpersOutsideTheirBoundaryPostgreSQL`: PASS (5 cenários).
- `TestWebhookIngressConcurrentDuplicateReceiptPostgreSQL`: PASS; um único recebimento vencedor, duplicata idempotente e conflito de identidade rejeitado.
- `TestPaymentAPIConcurrentPIXReservationIsIdempotentPostgreSQL`: PASS; inclui consulta de status após reserva.
- `TestPaymentAPIConcurrentCardReservationHasSingleWinnerPostgreSQL`: PASS.
- `TestPaymentOrderLockHelperIgnoresSearchPathShadowPostgreSQL`: PASS.
- `TestProductionJobDefinerRequiresSettlementAndRollsBackPostgreSQL`: PASS; pagamento liquidado aceito, não liquidado rejeitado e rollback não persiste job.
- `TestIntegrationRoleCannotConnectToOtherDatabasePostgreSQL`: PASS; cria/remove schema próprio no database permitido e conexão ao database vizinho negada.
- `TestAPICanCreateOrderButCannotMutatePaymentsPostgreSQL`: PASS.
- `TestRuntimeRolesCannotReadRestrictedObjectsOrCreatePublicDDLPostgreSQL`: PASS (6 cenários de leitura negada e DDL em `public` negado).
- `TestPaymentWorkerReconciliationAtomicityAndRefundPostgreSQL`: PASS após o ajuste mínimo de SELECT para o upsert; falha de valor não persiste efeitos, aprovação conclui pagamento/pedido/job/Inbox atomicamente e estorno registra o refund.
- `TestEmailWorkerClaimsAndCompletesOutboxPostgreSQL`: PASS.

As baterias foram direcionadas por função de teste; não foi executado `go test ./...`. Nenhum caso listado foi considerado aprovado por SKIP.

O worker consome/atualiza a Outbox e remove eventos de entrega antigos durante a retenção. A gravação de `email_delivery_events` ocorre no handler do webhook Resend (`internal/infrastructure/mail/webhook.go`), na API; não é uma escrita do processo Email Worker. A matriz de grants segue o uso efetivo do código.

## Migrations e reversibilidade

- UP 000030 e 000031: PASS; estado `31`, limpo.
- DOWN em duas etapas: PASS; estado `29`, limpo; as 76 tabelas foram preservadas, a função estreita de lock foi removida e as funções de produção voltaram a SECURITY INVOKER. CREATE no schema, SELECT de orders e execução da função de produção ficaram negados à API. O DOWN não restaurou grants públicos amplos.
- UP novamente: PASS; estado final `31`, limpo, 76 tabelas preservadas e ownership intacto.
- Default ACL: uma função e uma tabela de prova foram criadas em transação sob `formo3d_owner`; PUBLIC e API não obtiveram EXECUTE/SELECT; a transação terminou em ROLLBACK. PASS.
- `go test ./migrations -count=1 -v`: PASS.
- `go test ./internal/infrastructure/postgres -run '^$' -count=1`: PASS (compilação, sem testes PostgreSQL).
- `go vet ./internal/infrastructure/postgres ./migrations`: PASS.
- `git diff --check`: PASS (avisos Git de conversão LF/CRLF em arquivos preexistentes, sem erro de whitespace).

## Limitações e estado operacional

Esta homologação comprova migrations e fronteiras PostgreSQL no ambiente isolado; não habilita nem comprova implantação nos bancos compartilhados. Não houve chamadas ao Mercado Pago/Resend nem pagamentos reais. O volume e o container desta tarefa foram preservados para inspeção; o container fica acessível apenas em loopback e não foi ligado a serviços comerciais.

Os testes exercitam operações representativas e privilégios, não toda a jornada HTTP da aplicação para cada role. A homologação comercial continua bloqueada até revisão/aprovação explícita e implantação controlada fora desta etapa.
