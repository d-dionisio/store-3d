# Proxy restrito do webhook Mercado Pago

O comando `backend/cmd/webhook-proxy` encaminha uma única combinação:

```text
POST /api/v1/webhooks/mercado-pago
```

Qualquer outra rota recebe `404`; outro método recebe `405`. O proxy limita o corpo (inclusive chunked) a 64 KiB antes de encaminhar, aplica limites por cliente e global, remove `Authorization`, `Cookie` e cabeçalhos de encaminhamento recebidos, preserva `X-Signature`, `X-Request-Id` e a query `data.id`, e responde com erro genérico se o upstream falhar. Em produção, o upstream permitido é o serviço interno `api:8080`; fora dela, permanece loopback. Corpo, assinatura e credenciais não são registrados.

```mermaid
flowchart LR
  MP[Mercado Pago] -->|HTTPS| T[Cloudflare Tunnel]
  T -->|rede privada| N[Nginx]
  N -->|XFF sobrescrito; IP estável confiável| P[Webhook proxy]
  P -->|somente POST da rota permitida| API[API Go]
  P -. 404 .-> B[demais rotas]
```

### Premissas de confiança na infraestrutura

- O Cloudflare Tunnel deve encaminhar somente ao Nginx privado; não publicar diretamente as portas do Gateway, Webhook Proxy ou API. O Webhook Proxy e a API devem compartilhar apenas a rede privada necessária, sem porta de host publicada.
- Nginx deve aceitar tráfego de origem somente do conector `cloudflared`/rede autorizada e sobrescrever (não anexar) `X-Forwarded-For` com um único endereço validado. Se o endereço original vier de `CF-Connecting-IP`, Nginx só pode usá-lo depois de garantir que a requisição veio pelo Tunnel confiável; nunca confiar nesse cabeçalho em ingresso público direto.
- Em `APP_ENV=production`, `WEBHOOK_PROXY_TRUSTED_PROXY_IP` é obrigatório e deve ser o IP privado estável exato do Nginx visto no `RemoteAddr` pelo Webhook Proxy. O processo rejeita conexão de qualquer outro peer e aceita apenas um `X-Forwarded-For` contendo um IP literal, sem lista. Sem proxy confiável em desenvolvimento/homologação, a chave de rate limit é o IP do socket peer; cabeçalhos encaminhados são ignorados.
- Limites padrão: 60 requisições por minuto por IP e 600 por minuto globais. Cada mapa mantém no máximo 1.024 chaves por janela; novas chaves são negadas ao atingir o teto. O limite global protege capacidade, mas os valores ainda precisam ser ajustados a partir de tráfego Sandbox/retries observados antes da exposição. Limites muito baixos podem causar 429 legítimo.
- A API continua sendo a autoridade para HMAC, timestamp, deduplicação e validade financeira. O proxy não valida nem substitui a assinatura do Mercado Pago.
- O HTTPS termina na infraestrutura de ingresso. A rede entre Nginx, Webhook Proxy e API deve ser isolada e não publicada. Este projeto não inicia nem configura um túnel automaticamente.

## Validação local antes da exposição

1. Inicie PostgreSQL e a API na porta 8080.
2. Em outro terminal, execute:

   ```powershell
   cd backend
   go run ./cmd/webhook-proxy
   ```

   Mantenha esse processo aberto. Antes de iniciar o túnel, confirme que existe um listener em `127.0.0.1:8090`. Um túnel apontado para a porta sem esse processo retorna HTTP 502 antes de alcançar a API.

3. Confirme que uma rota privada está bloqueada:

   ```powershell
   curl.exe -i http://127.0.0.1:8090/api/v1/admin/quotes
   ```

   O resultado esperado é `404`.

4. Envie um POST sem assinatura ao caminho permitido. O `401` da API comprova o encaminhamento e a validação HMAC, sem aceitar a notificação:

   ```powershell
   curl.exe -i -X POST "http://127.0.0.1:8090/api/v1/webhooks/mercado-pago?data.id=test" -H "Content-Type: application/json" -d "{}"
   ```

## Validação externa manual

Somente após autorização explícita do responsável:

1. Exponha **a porta 8090**, nunca a porta 8080, por um túnel HTTPS confiável.
2. Cadastre `https://<dominio-do-tunel>/api/v1/webhooks/mercado-pago` nas notificações de teste da aplicação Mercado Pago.
3. Selecione o tópico `order`.
4. Configure no backend o segredo de webhook exibido para esse ambiente e reinicie a API.
5. Dispare uma Order sandbox e acompanhe apenas status e IDs sanitizados.
6. Confirme que a notificação possui `x-signature`, `x-request-id` e `data.id`, recebe HTTP 200 quando aceita, e que a API consulta a Order autenticadamente antes de reconciliar.
7. Reenvie a mesma notificação e confirme deduplicação; envie evento mais antigo e confirme que `provider_updated_at` impede regressão.
8. Tente externamente `/api/v1/health`, `/api/v1/admin/quotes` e `/api/v1/customer/profile`; todos devem retornar `404` pelo proxy.
9. Ao terminar, encerre o túnel e o proxy e remova/inative a URL temporária no painel.

Uma entrega assinada localmente não é evidência de entrega real pela internet. Guarde como evidência externa o horário, status HTTP, tópico, estado anterior/posterior e identificadores truncados, sem assinatura, token, dados do cartão ou dados pessoais.
