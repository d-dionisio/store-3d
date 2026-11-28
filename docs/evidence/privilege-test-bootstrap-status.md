# Etapa 6.1.5.5 — situação do bootstrap e matriz de jornadas

## Resultado desta etapa

O contrato do catálogo obrigatório agora registra, para cada cenário, teste Go, bootstrap requerido, identidade/pool, dependências, verificação de persistência, concorrência, rollback e prontidão. O catálogo está em `backend/internal/testsupport/privilegetest/report.go` e é validado por teste unitário. `BLOCKED` significa que o contrato está documentado, não que o teste foi executado.

Não foi seguro ligar o bootstrap completo nesta etapa. A composição disponível só fornece pools PostgreSQL; não compõe serviços autenticados de checkout/pagamento/produção. O fixture inserter atual usa SQL de setup para algumas entidades, mas não pode gerar liquidação/refundo, nem uma sessão administrativa autenticada. O `Claim` da Outbox escolhe globalmente elegíveis e não aceita IDs de fixture; chamá-lo sem uma garantia de base recém-criada poderia reivindicar uma mensagem anterior. Por isso nenhum adapter simula estados financeiros, fabrica uma sessão de administrador ou reivindica mensagem não comprovadamente própria.

## Matriz obrigatória (catálogo estático; execução não comprovada)

Os detalhes completos e consumíveis por ferramenta estão nos campos de `RequiredScenario`. A tabela resume a identidade principal e o bloqueio atual.

| ID | Teste real | Identidade/pool | Bootstrap e bloqueio atual |
|---|---|---|---|
| `admin_login_mfa` | `TestAdminMFASessionPostgreSQL` | integration / TestSupport schema | Fixtures MFA próprias; contrato atual exige `TEST_DATABASE_URL` |
| `admin_reauthentication` | `TestAdminReauthenticationPostgreSQL` | integration / TestSupport schema | Sessão e MFA próprias; contrato incompatível |
| `admin_role_and_session_revocation_concurrency` | `TestAdminSessionOperationsSerializeWithRoleChangeAndRevocationPostgreSQL` | integration / pools independentes | Sessões próprias; contrato incompatível |
| `runtime_privilege_matrix` | `TestRuntimePrivilegeMatrixPostgreSQL` | cinco roles / pools separados | Banco provisionado; precisa de execução real |
| `migrator_set_owner_role` | `TestMigratorCanSetOwnerRolePostgreSQL` | migrator | Membership e ownership; precisa de execução real |
| `protected_row_locks` | `TestPaymentAndWebhookRolesCannotLockProtectedRowsPostgreSQL` | payment API + ingress | Ordem fixture paga precisa bootstrap aprovado |
| `financial_helper_boundaries` | `TestRuntimeRolesCannotExecuteFinancialHelpersOutsideTheirBoundaryPostgreSQL` | API, payment API, ingress, email | Grants de migrations e fixtures run-owned |
| `webhook_duplicate_concurrency` | `TestWebhookIngressConcurrentDuplicateReceiptPostgreSQL` | ingress / dois pools | HMAC sintética e Inbox; teste atual usa TestSupport |
| `pix_reservation_concurrency` | `TestPaymentAPIConcurrentPIXReservationIsIdempotentPostgreSQL` | payment API / dois pools | Serviço de pagamento e provider mock; adapter não ligado |
| `card_reservation_concurrency` | `TestPaymentAPIConcurrentCardReservationHasSingleWinnerPostgreSQL` | payment API / dois pools | Serviço de pagamento e provider mock; adapter não ligado |
| `payment_search_path_shadow` | `TestPaymentOrderLockHelperIgnoresSearchPathShadowPostgreSQL` | payment API | Objeto shadow isolado; precisa identidade privilege-test |
| `paid_order_production_gate` | `TestProductionJobDefinerRequiresSettlementAndRollsBackPostgreSQL` | API | Pagamento liquidado por fluxo autorizado; bootstrap ausente |
| `integration_database_boundary` | `TestIntegrationRoleCannotConnectToOtherDatabasePostgreSQL` | integration | Sem escrita comercial; precisa execução real |
| `api_order_boundary` | `TestAPICanCreateOrderButCannotMutatePaymentsPostgreSQL` | API | Ordem criada por comando comercial; serviço fixture ausente |
| `restricted_objects_and_ddl` | `TestRuntimeRolesCannotReadRestrictedObjectsOrCreatePublicDDLPostgreSQL` | todas as roles runtime | Banco provisionado; precisa execução real |
| `worker_reconciliation_refund_atomicity` | `TestPaymentWorkerReconciliationAtomicityAndRefundPostgreSQL` | payment worker | Reconciliador e snapshots locais; bootstrap app necessário |
| `inbox_receive_durable` | `TestPaymentWebhookInboxReceivePostgreSQL` | ingress | Notificação assinada local; TestSupport atual |
| `inbox_worker_leases_and_recovery` | `TestPaymentWebhookInboxWorkerPostgreSQL` | payment worker | Evento próprio; TestSupport atual |
| `inbox_reconciliation_ordering` | `TestPaymentWebhookInboxReconciliationOrderingAndStatusesPostgreSQL` | payment worker | Pagamento e snapshots mockados; TestSupport atual |
| `inbox_atomic_completion_workers` | `TestPaymentWebhookInboxAtomicCompletionAndConcurrentWorkersPostgreSQL` | worker / pools independentes | Inbox e pagamento próprios; TestSupport atual |
| `inbox_card_approval` | `TestPaymentWebhookInboxCardApprovalPostgreSQL` | payment worker | Reserva cartão e provider mock; TestSupport atual |
| `production_lifecycle` | `TestProductionLifecycleIntegration` | production runtime ainda ausente do contrato | Teste usa `TEST_DATABASE_URL` e constrói sessão admin diretamente; bloqueado para jornada autenticada |
| `production_integrity` | `TestProductionIntegrityIntegration` | integration atual | Histórico append-only; descartar database, não limpar linhas |
| `production_analytics` | `TestProductionAnalyticsPostgreSQL` | integration atual | Execuções/custos próprios; usa TestSupport |
| `production_cost_profiles` | `TestProductionCostsPostgreSQL` | integration atual | Perfil próprio e comando de custos; usa TestSupport |
| `production_cost_concurrency` | `TestProductionCostsConcurrencyPostgreSQL` | integration / pools independentes | Updates versionados; usa TestSupport |
| `email_outbox_processing` | `TestEmailWorkerClaimsAndCompletesOutboxPostgreSQL` | email worker | Outbox real; claim global impede provar ownership sem DB vazio verificado ou API scoped claim |

## Estado dos adapters

| Jornada | Estado | Evidência/limite |
|---|---|---|
| Financeira | BLOCKED | `payment.Service` oferece PIX/cartão, mas o Phase Driver não compõe serviço, fake provider e validação read-back. Fixtures de liquidação/reembolso não podem ser SQL direto. |
| Webhook Inbox | BLOCKED | O service/repository de recepção e worker existem; fixtures de Inbox e reconciliação atuais estão nos testes TestSupport e não foram migradas às identidades privilege-test. |
| Email Outbox | BLOCKED | `mail.Outbox` tem Enqueue/Claim/Sent/Failed; Claim não é escopado por ID/run. Não se chamou Resend nem se criou evento de entrega. |
| Qualidade | BLOCKED | `production.Service` expõe `CreateQualityInspection`, `ApproveProductionRun` e `RejectProductionRun`; autorização exige sessão administrativa e funções gerenciais. O bootstrap não pode inventar essa sessão. |
| `TEST_DATABASE_URL` | BLOCKED | TestSupport aceita apenas seu destino próprio e schemas isolados; o executor privilege-test exige DSNs `PRIVILEGE_TEST_*` para database/runtime diferentes. Não há conversão segura de um contrato ao outro ainda. |

Nenhum cenário PostgreSQL real foi executado nesta etapa. A matriz permanece inteiramente sem status PASS de execução. Nenhum teste foi marcado `SKIP` como aprovação; os contratos não resolvidos continuam `BLOCKED` e o executor deve resultar em `NO-GO`.

## Próximos bloqueios para remover

1. Definir uma composição de teste que instancia os serviços reais com os pools de runtime e provider HTTP local, criando pedido por comando autorizado.
2. Migrar testes TestSupport para aceitar explicitamente o ambiente descartável e identities adequadas, sem `DATABASE_URL`/`TEST_DATABASE_URL` fallback e mantendo suas fixtures de schema apenas onde grants/owners globais não sejam o objeto do teste.
3. Fornecer comando de autenticação MFA real para o cenário de qualidade (ou manter esse caso fora do bootstrap e executar seu teste HTTP/MFA completo).
4. Dar ao worker de e-mail uma operação de claim dirigida/ownership verificável, ou demonstrar pré-condição de database recém-criada e Inbox Outbox vazia antes do claim.
5. Executar PostgreSQL 17.6 com as oito conexões explícitas e comprovar asserções de persistência e concorrência antes de habilitar `GO`.
