# Etapa 6.1.5.6 — contratos de desbloqueio das jornadas

## Provider financeiro local

`internal/testsupport/paymentprovider` implementa a porta do provider da aplicação, de forma determinística e sem rede. Configura resultados `approve`, `reject`, `pending`, `timeout`, `communication_failure` e `duplicate`; expõe lookup por ID e snapshots de reembolso. A assinatura helper é um formato local de teste, não uma implementação do protocolo Mercado Pago. Testes de protocolo continuam sendo responsabilidade do cliente oficial e de fixtures HMAC próprias.

O uso correto é compor `payment.New(repositoryReal, providerDouble, ttl)` com `postgres.NewPaymentRepository(poolDaRolePaymentAPI)` em teste de integração. O bootstrap ainda não dispõe de comando de checkout para criar o pedido nem de um processador de jornada que faça reserva → Inbox assinada → worker/reconciliação → read-back. Portanto aprovar/rejeitar/reembolsar por SQL segue proibido e os cenários end-to-end financeiros continuam `BLOCKED`.

## Email Outbox por execução

`mail.Outbox` mantém intacto `Claim(limit)` de produção. Foram adicionados `EnqueueRunOwned`, `ClaimRunOwned`, `RunOwnedMessageState` e `RunOwnedProviderMessageExists`. O enqueue inclui UUID do run no namespace de idempotência; a aquisição recebe IDs explícitos e confirma esse namespace na query, mantendo validade, tentativas, supressão, quota e `FOR UPDATE SKIP LOCKED`. O read-back não retorna payload cifrado.

`privilegetest.RunOwnedOutboxJourney` conduz enqueue, claim exato, sent/failure, e pode disparar o handler Resend existente em memória com HMAC sintética. Não chama Resend externo. Eventos só são aceitos pelo adapter se o provider-message ID tiver sido marcado como enviado na instância do journey e pertencer ao namespace do run. Essas APIs têm testes unitários de contrato/escopo, mas ainda não têm prova PostgreSQL. Não usar esse adapter fora do database/container descartável exclusivo.

## Autenticação/MFA e qualidade

O caminho autêntico já existe no handler administrativo: POST `/api/v1/admin/session` produz desafio de senha; POST `/api/v1/admin/session/mfa` valida TOTP/recovery e emite cookie; o middleware/service autentica a sessão e o service de produção decide RBAC. `TestAdminMFASessionPostgreSQL` percorre esse fluxo HTTP real. Não se deve passar `admindomain.Session` fabricada para `ProductionService` como prova de autenticação.

O bloqueio é de composição: `TestProductionLifecycleIntegration` ainda constrói uma Session diretamente, e o harness privilege-test não tem uma jornada que faça login/MFA e preserve cookie/CSRF para os comandos de qualidade. O contrato de teste precisa reutilizar o fluxo HTTP do teste de MFA e chamar as rotas de qualidade com o cookie e CSRF obtidos; esse adaptador não foi implementado aqui. Testes de qualidade permanecem `BLOCKED` até esse fluxo e suas permissões serem homologados.

## Contrato explícito de DSN

- TestSupport existente: `TEST_DATABASE_URL` somente para `127.0.0.1:5433/loja_3d_integration_test` com `formo3d_integration_test`.
- Harness de privilégio: `PRIVILEGE_TEST_SETUP_DATABASE_URL`, `PRIVILEGE_TEST_MIGRATOR_DATABASE_URL`, `PRIVILEGE_TEST_API_DATABASE_URL`, `PRIVILEGE_TEST_PAYMENT_API_DATABASE_URL`, `PRIVILEGE_TEST_WEBHOOK_INGRESS_DATABASE_URL`, `PRIVILEGE_TEST_PAYMENT_WORKER_DATABASE_URL`, `PRIVILEGE_TEST_EMAIL_WORKER_DATABASE_URL` e `PRIVILEGE_TEST_INTEGRATION_DATABASE_URL`, todos parseados para `127.0.0.1:5434/formo3d_privilege_test` e usuários esperados.

Não há alias nem fallback entre eles. Testes TestSupport que exigem schemas/migrations continuam bloqueados para migration automática ao harness de privilégio até existir um adapter explícito de schema autorizado por `formo3d_integration_test` nesse database descartável. Testes cujo objetivo é verificar ACL/owners devem continuar mirando `public` no container descartável, não em schema alternativo. Nenhuma configuração foi conectada nesta etapa.

## Matriz dos 27 cenários

`RequiredScenario` agora inclui serviço, identidade/pool, provider double, autenticação, bootstrap/fixtures, dependências, read-back, concorrência, rollback, critério de aceitação e readiness. Os campos são descrição de contrato; cada readiness continua `BLOCKED` até execução e evidência no relatório. Os testes de TestSupport (`admin_login_mfa`, `admin_reauthentication`, Inbox receive/worker/reconciliation/card, produção lifecycle/integrity/analytics/costs) não são convertidos silenciosamente por fornecer outro DSN.

## Validação

Esta etapa não iniciou Docker, não conectou PostgreSQL, não aplicou migrations, não provisionou identidades e não executou os 27 cenários. Testes unitários de `paymentprovider`, `mail`, `privilegetest`, `application/identity` e `application/production`, compilação e `go vet` podem validar contratos locais, mas não comprovam persistência/ACL/concorrência. O resultado operacional permanece **NO-GO** até todos os cenários obrigatórios PASS no container exclusivo PostgreSQL 17.6.
