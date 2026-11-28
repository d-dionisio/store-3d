# Infraestrutura da Payment Webhook Inbox

Migration `000029_create_payment_webhook_inbox` adiciona infraestrutura de persistência durável para uma futura etapa de recepção/processamento assíncrono de webhooks. Ela não muda o handler atual, a reconciliação financeira ou os fluxos PIX/cartão; não habilita o provedor nem cria worker.

## Estruturas

- `payment_webhook_inbox` mantém o envelope JSON recebido, seu SHA-256, o recurso do provedor, metadados opcionais da notificação, estado de processamento, tentativas, disponibilidade, lease e código de erro sanitizado. Os estados previstos são `received`, `processing`, `retryable`, `processed`, `ignored` e `dead_letter`.
- `payment_webhook_replay_keys` mantém apenas um digest de 32 bytes da identidade autenticada de entrega, vinculado ao inbox e ao provedor. A unicidade impede duplicação da mesma chave enquanto o registro existir. A FK `ON DELETE RESTRICT` impede apagar o inbox deixando chaves de replay órfãs.

As constraints vinculam o uso de lease ao estado `processing`, exigem `completed_at` nos estados terminais, validam formato/tamanho de campos e impedem chaves de replay sem inbox correspondente. Os índices parciais atendem a filas prontas, leases vencidos e chaves com expiração declarada. `notification_id` e `event_type` são metadados não confiáveis e não têm unicidade financeira. O recurso externo também só pode ser tratado como autenticado depois da validação da requisição pela aplicação.

## Retry, replay e retenção

Não foi configurado TTL padrão, limpeza automática ou retenção arbitrária. `expires_at` é opcional: `NULL` significa que a estrutura não autoriza expiração automática. Antes de preencher expirações e remover chaves, é necessário homologar a política operacional de retry do Mercado Pago, incluindo se reenvios renovam timestamp/assinatura. A etapa de processamento deverá tratar expiração e substituição de chaves atomicamente. Deduplicação financeira deve continuar baseada na identidade autoritativa do pagamento e seus estados/tempos do provedor, não no manifesto HTTP nem no `notification_id`.

O endpoint agora valida HMAC/timestamp/data.id antes de persistir. A aplicação calcula um digest da identidade autenticada (provedor, recurso, request ID e timestamp), e o repositório grava Inbox + chave de replay na mesma transação. O handler responde `201` para novo registro e `200` para duplicata exata somente depois do commit; persistência indisponível retorna erro para permitir retry. Reutilização do mesmo digest com envelope ou recurso divergente retorna conflito, sem inserir outra linha.

O fluxo não consulta o provedor nem faz reconciliação financeira; registros permanecem `received` até uma etapa futura. O corpo só é mantido como envelope; `notification_id` e `event_type` continuam metadados não confiáveis. Assinatura e request ID em claro não são persistidos. O teste PostgreSQL de recepção usa schema UUID, migrations oficiais, dois pools independentes, falha induzida por trigger e recuperação após rollback.

As chaves de replay atualmente são inseridas com `expires_at = NULL`; portanto, não são removidas automaticamente e podem crescer sem limite até a política de retry/retention ser homologada. Essa limitação precisa ser resolvida antes de ativar o processamento/uso operacional amplo. Esta etapa não constitui homologação operacional do protocolo.

## Worker opt-in — Etapa 12.2.2.4

Foi adicionada infraestrutura de aplicação e persistência para claim e transições da fila. `ClaimWebhookInbox` usa uma transação, `FOR UPDATE SKIP LOCKED`, prioriza `available_at` (o instante de próxima tentativa), depois `received_at` e ID, incrementa `attempts` e gera um `lease_token` UUID com expiração. `available_at` é o campo existente da migration 29; não foi criada migration adicional. Leases expirados podem ser recuperados. Quando um item já alcançou o limite de tentativas e volta a ser elegível ou tem lease expirado, ele é movido a `dead_letter`, sem remoção.

Conclusão, retry e dead-letter exigem status `processing`, token vigente e lease não expirado. O token novo na recuperação funciona como fencing token: conclusão atrasada retorna lease perdido e não sobrescreve o estado. Retry agenda `available_at`; a política de aplicação usa backoff exponencial limitado com full jitter. Códigos de erro persistidos são validados contra a constraint sanitizada; mensagens brutas, payloads e credenciais não são registrados pelo worker.

O worker não é iniciado pelo processo da API. Sem `WebhookInboxProcessor` explicitamente fornecido, `Run` e `ProcessBatch` falham antes de chamar o claim; assim eventos recebidos permanecem `received`. Nenhum processador Mercado Pago ou reconciliação financeira foi conectado nesta etapa. Para encerramento, o loop aceita `context.Context`, usa timeouts por mensagem e retorna normalmente em cancelamento. Claims ainda não processados no cancelamento ficam protegidos pela lease e recuperáveis após expiração.

### Evidência de validação desta etapa

- Testes unitários `TestWebhookInbox*`: PASS.
- Compilação dos testes do pacote PostgreSQL (`-run '^$'`): PASS.
- `go vet ./internal/application/payment ./internal/infrastructure/postgres`: PASS.
- `git diff --check`: PASS.
- `TestPaymentWebhookInboxWorkerPostgreSQL`: SKIP nesta execução, porque `TEST_DATABASE_URL` não estava disponível no processo de teste. Concorrência PostgreSQL, `SKIP LOCKED`, fencing e rollback do worker permanecem pendentes de execução real no banco dedicado de integração; não são declarados homologados.

## Reconciliação financeira — Etapa 12.2.2.5

O `MercadoPagoWebhookInboxProcessor` consulta `GetPayment` usando somente `external_resource_id`, derivado do `data.id` autenticado na recepção. O corpo armazenado não é usado como fonte de estado. O ID retornado pelo provedor precisa corresponder ao recurso e a reconciliação valida referência comercial, BRL e valor em centavos.

Após a chamada HTTP, `ReconcileWebhookInbox` abre uma transação curta, valida e bloqueia a Inbox com lease/token, bloqueia tentativa/pagamento/pedido e aplica a reconciliação existente. Confirmação do pedido, evento de status, outbox de e-mail, gate de jobs de produção, refund idempotente e marcação da Inbox como `processed`/`ignored` participam do mesmo commit. Falha em qualquer escrita reverte efeitos financeiros e conclusão da Inbox; o lease continua recuperável. Não há janela de commit financeiro seguido por falha isolada ao marcar a Inbox.

Snapshots: timestamp anterior é ignorado e a Inbox fica `ignored`; timestamp igual com os mesmos campos financeiros é concluído como no-op; timestamp igual divergente é conflito permanente; timestamp novo é aplicado. Sem timestamp do provedor, somente um snapshot idêntico pode ser concluído como no-op; divergência sem ordenação vai para dead-letter. Timestamps são normalizados à precisão de microssegundos do PostgreSQL. Não se inventa timestamp local para `provider_updated_at`. Um erro de referência/moeda/valor, identidade, conflito de snapshot ou conflito terminal do pedido é permanente; falha de rede/timeout/HTTP 408/429/5xx e indisponibilidade local do pedido é retryable. Demais falhas de banco sobem ao worker e usam retry.

O cliente classifica status HTTP do provedor sem carregar corpo ou credenciais no erro. O processor é uma dependência explícita do worker, mas não foi conectado ao startup da API nem habilitado em produção. O teste do cliente usa servidor TLS local, sem tráfego externo.

### Evidência de validação da etapa 12.2.2.5

- Testes unitários do processor/worker e classificação local do cliente Mercado Pago: PASS.
- Compilação do pacote PostgreSQL: PASS.
- Testes PostgreSQL de reconciliação Inbox (aprovação PIX/cartão, recusa/cancelamento/estorno, ordenação, concorrência e rollback): SKIP nesta execução, pois `TEST_DATABASE_URL` não estava disponível. Não são considerados homologados até rodar no TestSupport dedicado.
- `go vet` e `git diff --check`: PASS na validação final desta etapa.

## Testes

`TestPaymentWebhookInboxMigrationPostgreSQL` usa apenas `TEST_DATABASE_URL` validada pelo TestSupport, schema UUID isolado e migrations oficiais. O teste exercita constraints, unicidade, FK, rollback transacional e um down/up de uma versão apenas dentro do schema criado pelo teste. Sem `TEST_DATABASE_URL` apropriada, o teste é skip; não deve ser apontado para `DATABASE_URL` nem para `loja_3d_test` compartilhado.

## Processo independente — Etapa 13.2

Foi adicionado `backend/cmd/payment-worker`, separado do startup da API. Nesta entrega, o executável só aceita `APP_ENV=homologation`, `MERCADO_PAGO_ENVIRONMENT=sandbox` e `PAYMENT_WEBHOOK_WORKER_ENABLED=true`; qualquer ambiente diferente, inclusive `production`, é recusado antes da conexão. O destino homologation é validado pelo guard existente e restrito a `127.0.0.1:5433/loja_3d_test`, usuário `formo3d_test`; depois da conexão são conferidos database, usuário e PostgreSQL 17.x. Não existe fallback para `TEST_DATABASE_URL` ou outro destino.

O comando compõe `PaymentRepository`, `MercadoPagoWebhookInboxProcessor` e `WebhookInboxWorker` já existentes. Usa timeout HTTP/por item, pool limitado, batch padrão 1, shutdown por Ctrl+C/SIGTERM e mantém lease/fencing/retry/dead-letter existentes. A operação e a lista completa de variáveis estão em [`payment-worker-operations.md`](payment-worker-operations.md). O worker não é iniciado automaticamente nem habilita pagamentos de produção.

Nesta execução, os testes unitários do comando e da aplicação passaram. O teste PostgreSQL específico do worker foi SKIP porque `TEST_DATABASE_URL` não estava disponível ao processo da ferramenta; nenhum acesso ao banco ocorreu. O PASS PostgreSQL anterior mencionado no contexto foi reportado pelo operador e não foi reexecutado nesta etapa. Portanto, a implementação do executável ainda precisa de homologação PostgreSQL pelo TestSupport antes de uso em staging.
