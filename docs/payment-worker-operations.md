# Operação do Worker Financeiro da Webhook Inbox

## Estado e fronteira de segurança

`backend/cmd/payment-worker` é um processo separado da API. Ele compõe o `PaymentRepository`, `MercadoPagoWebhookInboxProcessor` e `WebhookInboxWorker` existentes; não duplica reconciliação nem inicia junto com a API.

Esta versão é deliberadamente limitada a `APP_ENV=homologation` e `MERCADO_PAGO_ENVIRONMENT=sandbox`. Ela recusa `production` antes de abrir PostgreSQL. Não é autorização para ativar pagamentos ou o worker em produção. O worker exige `PAYMENT_WORKER_DATABASE_URL`, papel efetivo `formo3d_payment_worker`, PostgreSQL 17 e migration limpa explicitamente suportada: versão 29 em `127.0.0.1:5433/loja_3d_test`, ou versão 31 em `127.0.0.1:5434/formo3d_privilege_test`. Database, host e porta são validados como um conjunto; outros destinos são recusados. Não existe fallback para `DATABASE_URL`, `EMAIL_WORKER_DATABASE_URL` nem `TEST_DATABASE_URL`.

## Configuração

Disponibilize as variáveis somente ao processo por um gerenciador de segredos ou ambiente operacional protegido; não use argumentos de linha de comando, arquivos versionados ou logs para segredos:

| Variável | Exigência / padrão |
|---|---|
| `APP_ENV` | Obrigatória; exatamente `homologation` nesta versão. |
| `PAYMENT_WEBHOOK_WORKER_ENABLED` | Obrigatória; exatamente `true`. Ausente ou outro valor recusa a inicialização. |
| `PAYMENT_WORKER_DATABASE_URL` | Obrigatória; deve passar os guards de destino e identidade do worker. Nenhum fallback. |
| `MERCADO_PAGO_ENVIRONMENT` | Obrigatória; exatamente `sandbox`. |
| `MERCADO_PAGO_SANDBOX_ACCESS_TOKEN` | Obrigatória; segredo de teste. |
| `MERCADO_PAGO_SANDBOX_WEBHOOK_SECRET` | Obrigatória para reutilizar o cliente Mercado Pago atual; segredo de teste. |
| `MERCADO_PAGO_WEBHOOK_SIGNATURE_TOLERANCE` | Obrigatória; duração positiva, por exemplo a tolerância aprovada para a recepção. |
| `MERCADO_PAGO_TIMEOUT` | Duração positiva; padrão 8s. |
| `PAYMENT_WEBHOOK_WORKER_BATCH_SIZE` | 1–10; padrão 1. |
| `PAYMENT_WEBHOOK_WORKER_CONCURRENCY` | 1–4; padrão 1; não pode exceder o batch. |
| `PAYMENT_WEBHOOK_WORKER_POLL_INTERVAL` | Duração positiva; padrão 1s. |
| `PAYMENT_WEBHOOK_WORKER_LEASE_DURATION` | Deve ser maior que `process_timeout` mais margem de 5s; padrão 30s. |
| `PAYMENT_WEBHOOK_WORKER_PROCESS_TIMEOUT` | Duração positiva; padrão 20s. |
| `PAYMENT_WEBHOOK_WORKER_MAX_ATTEMPTS` | 1–20; padrão 8. |
| `PAYMENT_WEBHOOK_WORKER_BACKOFF_BASE` | Duração positiva; padrão 1s. |
| `PAYMENT_WEBHOOK_WORKER_BACKOFF_MAX` | Duração maior ou igual à base; padrão 5m. |

O pool do processo é limitado a duas conexões. O processamento interno é limitado pelo valor de concorrência. O claim adquire no máximo `min(batch_size, concurrency)` itens, evitando manter mensagens em lease enquanto aguardam vaga. A duração de lease deve exceder o timeout por mensagem por ao menos 5s. `SKIP LOCKED`/fencing também protege instâncias distintas; o número de instâncias deve ser controlado pelo supervisor. Para a homologação inicial, operar uma instância.

## Inicialização e parada manual

1. Confirme por um canal independente que as variáveis acima foram carregadas no processo, sem imprimir os valores secretos.
2. Confirme PostgreSQL saudável e migration da Inbox aplicada no banco isolado. A API deve estar configurada para o mesmo ambiente sandbox se também receber webhooks.
3. A partir de `backend`, inicie manualmente:

   ```powershell
   go run ./cmd/payment-worker
   ```

4. A inicialização registra somente ambiente, destino PostgreSQL sanitizado, provedor sandbox, batch e tentativas máximas. Não imprime DSN, tokens, segredo HMAC ou payload.
5. Para suspender o consumo, envie `Ctrl+C` no terminal ou `SIGTERM` ao processo. O contexto é cancelado, conexões são fechadas e claims não finalizados permanecem recuperáveis após a lease expirar. Não use `kill -9` salvo emergência.
6. Um erro de claim/execução encerra o processo com falha. O supervisor pode reiniciar com intervalo e limite de tentativas; para operação manual, investigue primeiro o motivo e só então reinicie. Não altere estados da Inbox diretamente.

Este comando não executa migrations, não inicia a API, não cria pagamentos e não é chamado por nenhum startup existente.

## Supervisão recomendada

Em um host Linux de homologação, usar uma unidade systemd separada, usuário de sistema sem login, `EnvironmentFile` fora do repositório com permissões restritas, `Restart=on-failure` com atraso e limite de start-rate, `TimeoutStopSec` maior que o timeout por item, `NoNewPrivileges`, filesystem protegido e sem exposição de portas. Manter o ambiente explicitamente sandbox. Não criar a unidade nem iniciar o serviço como parte desta alteração.

Indicadores operacionais mínimos para o painel/runbook futuro:

- idade e contagem de itens `received` e `retryable`;
- eventos `processing` e idade da lease;
- contagem/idade de `dead_letter`;
- último heartbeat do processo e último claim concluído;
- erros de conexão/consulta ao provedor em categorias sanitizadas.

Ainda não existe endpoint de métricas nem heartbeat por batch. Até instrumentação futura, o supervisor detecta processo encerrado e a fila pode ser acompanhada por consultas agregadas read-only. Não consultar nem exportar payloads.

### Inspeção read-only antes de uma execução manual

O procedimento SQL de inspeção operacional abaixo continua restrito à instância compartilhada de homologação `127.0.0.1:5433/loja_3d_test`, usuário `formo3d_test`; ele não deve ser usado para o banco descartável nem para executar o worker. Antes de abrir a conexão, valide localmente o destino da URL sem imprimi-la. Não use `TEST_DATABASE_URL` como fallback; não conecte a `loja_3d` nem a `loja_3d_integration_test`. Na conexão, inicie uma transação `READ ONLY`, aplique timeout e search_path explícito, e confirme identidade, versão e migration antes de consultar a Inbox. Se qualquer identidade divergir, faça rollback e interrompa.

Exemplo de sequência no `psql` já conectado ao destino previamente validado:

```sql
BEGIN READ ONLY;
SET LOCAL statement_timeout = '3s';
SET LOCAL search_path = pg_catalog, public;

-- Só prossiga à consulta de inventário se estes valores forem exatamente os aprovados.
SELECT current_database() AS database_name,
       current_user AS database_user,
       current_setting('server_version_num')::integer AS server_version_num,
       (SELECT version::bigint FROM public.schema_migrations LIMIT 1) AS migration_version,
       (SELECT dirty FROM public.schema_migrations LIMIT 1) AS migration_dirty;
```

Depois de confirmar `loja_3d_test`, `formo3d_test`, PostgreSQL 17.x, versão 29 e `dirty=false`, execute a agregação abaixo na mesma transação. Ajuste `max_attempts` para o valor efetivo de `PAYMENT_WEBHOOK_WORKER_MAX_ATTEMPTS` que seria usado pelo worker (padrão 8). Ela retorna apenas contagens e idade, sem IDs, payload, hashes ou dados financeiros.

<!-- payment-webhook-inbox-inspection-query:start -->
```sql
WITH params AS MATERIALIZED (
    SELECT 8::integer AS max_attempts,
           clock_timestamp() AS observed_at
), inbox AS (
    SELECT i.status, i.attempts, i.available_at, i.lease_expires_at,
           i.received_at, i.provider, i.external_resource_id
    FROM payment_webhook_inbox AS i
), classified AS (
    SELECT i.*,
           (i.attempts < p.max_attempts AND (
               (i.status IN ('received', 'retryable') AND i.available_at <= p.observed_at)
               OR
               (i.status = 'processing' AND i.lease_expires_at <= p.observed_at)
           )) AS is_claimable,
           (i.attempts >= p.max_attempts AND (
               (i.status IN ('received', 'retryable') AND i.available_at <= p.observed_at)
               OR
               (i.status = 'processing' AND i.lease_expires_at <= p.observed_at)
           )) AS will_dead_letter_on_claim
    FROM inbox AS i
    CROSS JOIN params AS p
), counts AS (
    SELECT count(*) FILTER (WHERE i.status = 'received') AS received,
           count(*) FILTER (WHERE i.status = 'retryable') AS retryable,
           count(*) FILTER (WHERE i.status = 'processing') AS processing,
           count(*) FILTER (WHERE i.status = 'processed') AS processed,
           count(*) FILTER (WHERE i.status = 'ignored') AS ignored,
           count(*) FILTER (WHERE i.status = 'dead_letter') AS dead_letter,
           count(*) FILTER (
               WHERE i.status = 'processing' AND i.lease_expires_at <= p.observed_at
           ) AS expired_leases,
           count(*) FILTER (WHERE i.is_claimable) AS eligible_count,
           count(*) FILTER (WHERE i.will_dead_letter_on_claim) AS attempt_limit_due,
           count(*) FILTER (
               WHERE i.status IN ('received', 'retryable', 'processing')
                 AND (i.provider IS DISTINCT FROM 'mercado_pago'
                      OR NULLIF(btrim(i.external_resource_id), '') IS NULL)
           ) AS active_events_with_unexpected_provider_or_missing_resource,
           p.observed_at,
           min(i.received_at) FILTER (WHERE i.is_claimable) AS oldest_eligible_received_at
    FROM params AS p
    LEFT JOIN classified AS i ON TRUE
    GROUP BY p.observed_at
)
SELECT received, retryable, processing, processed, ignored, dead_letter,
       expired_leases, eligible_count, attempt_limit_due,
       active_events_with_unexpected_provider_or_missing_resource,
        CASE WHEN oldest_eligible_received_at IS NULL THEN NULL
             ELSE EXTRACT(EPOCH FROM (observed_at - oldest_eligible_received_at))
        END AS oldest_eligible_age_seconds
FROM counts;
```
<!-- payment-webhook-inbox-inspection-query:end -->

`eligible_count` e `oldest_eligible_age` usam exatamente os estados e horários elegíveis no claim: `received`/`retryable` com `available_at <= agora`, ou `processing` com lease vencida, desde que `attempts < max_attempts`. `attempt_limit_due` separa linhas prontas que o claim primeiro move para `dead_letter`, em vez de processar novamente. `expired_leases` conta todas as leases vencidas, inclusive as que chegaram ao limite.

O SQL de claim usa `FOR UPDATE SKIP LOCKED` e atualiza `processing`/`attempts` dentro da transação; a consulta de inventário não usa lock e é apenas uma fotografia agregada. Por isso os números podem mudar entre inspeção e inicialização. O worker não tem uma janela de espera inicial: no start, tenta o primeiro claim imediatamente. A inspeção não prova que um evento é uma notificação Sandbox conhecida; se houver evento elegível não reconhecido, limite atingido, dead-letter sem triagem ou identidade inesperada, o gate é NO-GO até revisão operacional. Alertas/SLO ainda dependem de aprovação do responsável.

Encerre a inspeção com `COMMIT` (ou `ROLLBACK`); a transação é read-only e não altera a Inbox. A relação não qualificada `payment_webhook_inbox` respeita o `search_path` explícito: no procedimento manual ele é `pg_catalog, public`; nos testes do TestSupport, somente o schema UUID fica no caminho, sem fallback para `public`.

Dead-letter preserva o evento para investigação. Reprocessamento deve ocorrer por uma operação controlada futura que revalide o pagamento autoritativamente; não editar status/token diretamente nem reenviar o payload manualmente.

## Recuperação e limites conhecidos

- A claim e as transições usam a implementação existente com lease, fencing token, retries limitados e dead-letter. A reconciliação financeira e o fechamento da Inbox compartilham transação conforme implementação existente.
- Após queda, leases vencidas podem ser recuperadas; o supervisor não deve tentar limpar locks manualmente.
- A idempotência financeira continua pertencendo à reconciliação do repositório, não ao processo nem a um marcador local.
- Retry real do Mercado Pago, comportamento de reenvio e política de expiração/expurgo das replay keys continuam pendentes. Nenhum TTL foi criado.
- Esta versão não pode rodar em produção. A habilitação futura exige autorização própria, gate explícito de produção, configuração separada e homologação operacional completa; não basta trocar `APP_ENV` ou uma variável.

## Evidência da Etapa 13.2

- O TestSupport e os testes PostgreSQL do worker/reconciliação foram reportados como aprovados pelo operador antes desta etapa.
- Nesta implementação, `go test ./cmd/payment-worker ./internal/application/payment -count=1`: PASS, incluindo a validação e o limite de concorrência.
- Testes Go do pacote PostgreSQL foram solicitados apenas para `TestPaymentWebhookInboxWorkerPostgreSQL`; SKIP porque `TEST_DATABASE_URL` não estava disponível no processo. Nenhuma conexão foi tentada por esta execução.
- `go vet` dos pacotes afetados: PASS; `git diff --check`: PASS (apenas avisos Git de conversão LF/CRLF em arquivos preexistentes modificados).
- Nenhum serviço, worker ou chamada externa foi iniciada.
