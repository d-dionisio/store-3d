# Privilege-test journey adapters — Etapa 6.1.5.7

## Escopo e segurança

Esta etapa liga adapters locais aos serviços/repositórios existentes; não executa a homologação PostgreSQL. Nenhum Docker, banco, migration, role, serviço ou provedor externo foi iniciado. Nenhum estado financeiro foi fabricado por INSERT. Os testes locais usam provider determinístico sem rede.

O contrato das 27 jornadas está em `backend/internal/testsupport/privilegetest/report.go`. Cada cenário continua `BLOCKED` até sua execução e confirmação de persistência no banco descartável com as identidades reais. A presença de teste compilável ou adapter não equivale a PASS.

## Adapters locais concretos

- **Financeiro** (`backend/internal/testsupport/privilegejourney/financial.go`): compõe o `payment.Service`, repositórios PostgreSQL de Payment API, Webhook Ingress e Payment Worker, o processor e worker reais, usando pools fornecidos por `privilegetest.Connections` somente depois de validação de identidade. Recusa pools compartilhados. PIX/cartão só podem operar para fixtures de cliente/pedido pertencentes à execução; liquidação continua dependendo de recepção Inbox e reconciliação. Há abertura explícita de um segundo pool Payment Worker para concorrência, sem fallback de DSN.
- **Provider local** (`backend/internal/testsupport/paymentprovider`): aprova, recusa, mantém pendente, simula timeout/falha de comunicação, duplicata e reembolso deterministicamente. Não faz HTTP externo.
- **Email Outbox** (`backend/internal/testsupport/privilegetest/outbox_journey.go` e `backend/internal/infrastructure/mail/outbox.go`): usa o pool Email Worker validado; enfileira mensagem marcada pelo UUID da execução e reivindica somente os IDs fornecidos, sob namespace da execução. Há abertura explícita de pool independente para concorrência. A jornada verifica transições por read-back e pode conduzir o handler de webhook Resend em processo, sem chamar o Resend.
- **Autenticação administrativa** (`backend/internal/testsupport/privilegetest/admin_mfa_journey.go`): cliente para as etapas HTTP reais de senha e MFA, restringindo a URL a loopback e retornando cookie/CSRF emitidos pelo handler; não cria sessão artificial. Ainda requer serviços reais, fixture MFA criada pelo fluxo permitido e conexão à suíte privilege-test.
- **Router raiz** (`backend/internal/http/router_admin.go`): `NewRootHandler` reutiliza o router completo já usado pela aplicação e registra a rota POST Resend separadamente. `cmd/api` e testes usam a mesma composição. A composição dos handlers de autenticação continua dependendo das instâncias reais de serviço fornecidas pelo chamador.

## Matriz das 27 jornadas

| ID | Adapter atual | Estado desta etapa |
|---|---|---|
| `admin_login_mfa` | Cliente HTTP `AuthenticateAdminMFA`; bootstrap/router ainda pendentes | BLOCKED |
| `admin_reauthentication` | Nenhum adapter privilege-test conectado | BLOCKED |
| `admin_role_and_session_revocation_concurrency` | Nenhum adapter privilege-test conectado | BLOCKED |
| `runtime_privilege_matrix` | Harness de conexões/identidades existente; executor ainda não coletou evidência de runtime | BLOCKED |
| `migrator_set_owner_role` | Harness existente; sem execução com role real nesta etapa | BLOCKED |
| `protected_row_locks` | Nenhum cenário privilege-test conectado | BLOCKED |
| `financial_helper_boundaries` | Nenhum cenário privilege-test conectado | BLOCKED |
| `webhook_duplicate_concurrency` | Composição financeira existe; cenário concorrente privilege-test não ligado | BLOCKED |
| `pix_reservation_concurrency` | Serviço real e provider local compostos; bootstrap e pools concorrentes de cenário pendentes | BLOCKED |
| `card_reservation_concurrency` | Serviço real e provider local compostos; bootstrap e pools concorrentes de cenário pendentes | BLOCKED |
| `payment_search_path_shadow` | Nenhum adapter privilege-test conectado | BLOCKED |
| `paid_order_production_gate` | Fluxo de liquidação disponível na composição; fixture/command de produção ainda pendentes | BLOCKED |
| `integration_database_boundary` | Guard estático existente; sem prova de conexão negativa real nesta etapa | BLOCKED |
| `api_order_boundary` | Nenhum adapter de jornada HTTP de pedido conectado | BLOCKED |
| `restricted_objects_and_ddl` | Harness existente; sem execução de negações com identidades reais | BLOCKED |
| `worker_reconciliation_refund_atomicity` | Worker/processor real e provider local compostos; cenário e fixtures executáveis pendentes | BLOCKED |
| `inbox_receive_durable` | Serviço real de recepção disponível na composição; persistência PostgreSQL não executada | BLOCKED |
| `inbox_worker_leases_and_recovery` | Worker real disponível; jornada de lease não ligada ao executor | BLOCKED |
| `inbox_reconciliation_ordering` | Processor real disponível; cenário de ordenação ainda não ligado | BLOCKED |
| `inbox_atomic_completion_workers` | Worker real disponível; segundo worker/persistência ainda não exercitados | BLOCKED |
| `inbox_card_approval` | Composição financeira disponível; cenário de aprovação não executado | BLOCKED |
| `production_lifecycle` | Nenhum adapter; teste legado ainda requer revisão de auth/fixture | BLOCKED |
| `production_integrity` | Nenhum adapter privilege-test conectado | BLOCKED |
| `production_analytics` | Nenhum adapter privilege-test conectado | BLOCKED |
| `production_cost_profiles` | Nenhum adapter privilege-test conectado | BLOCKED |
| `production_cost_concurrency` | Nenhum adapter privilege-test conectado | BLOCKED |
| `email_outbox_processing` | Adapter run-owned concreto; precisa de PostgreSQL e identidade reais | BLOCKED |

## Contrato de evidência

Para converter qualquer cenário para PASS, o executor ainda precisa: abrir os pools independentes com DSNs dedicados e validar `current_user`/`session_user`; preparar fixtures próprias; executar a jornada; consultar estado persistido usando conexão autorizada; recolher evidência de concorrência/rollback quando indicada; e falhar se o teste for SKIP, não executado, perder conexão ou identidade.

## Bloqueios remanescentes

1. Bootstrap end-to-end de pedido/catálogo e fixtures administrativas legítimas.
2. Router real para os fluxos HTTP de autenticação e qualidade, com MFA/RBAC e sem sessão fabricada.
3. Cenários de concorrência financeira e Outbox ligados ao executor com pools independentes e verificações finais.
4. Adapters de Produção e das verificações de privilégios ainda ausentes.
5. Execução PostgreSQL descartável real com todas as identidades; até lá o resultado é NO-GO.
