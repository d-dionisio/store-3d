# Arquitetura da Loja 3D

Este documento registra as decisões técnicas vigentes da Loja 3D. Ele deve ser atualizado sempre que uma etapa alterar a arquitetura, os limites do sistema ou uma decisão descrita abaixo.

Última atualização: 13 de novembro de 2026 — Etapa 10.5.

## Visão geral

A Loja 3D é uma plataforma de e-commerce com dois fluxos comerciais:

1. Venda de produtos próprios impressos em 3D.
2. Solicitação de orçamento para impressões personalizadas a partir de arquivos STL ou 3MF.

A implementação permanece em um monorepo e, neste momento, não utiliza microsserviços.

```text
Next.js frontend → API Go → PostgreSQL
                         ↘ object storage futuro para imagens e modelos 3D
```

## Stack aprovada

- Frontend: Next.js com App Router, React, TypeScript e Tailwind CSS.
- Backend: Go com `net/http` e roteamento da biblioteca padrão.
- PostgreSQL: versão 17.
- Driver: `github.com/jackc/pgx/v5` e `pgxpool`.
- Migrations: `github.com/golang-migrate/migrate/v4` com SQL em arquivos.
- Desenvolvimento local: Docker Compose.
- Identificadores principais: UUID com `gen_random_uuid()`.
- Valores monetários: `BIGINT` em centavos.
- Datas operacionais: `TIMESTAMPTZ`.

## Organização do repositório

```text
frontend/                 aplicação Next.js
backend/cmd/api/          processo HTTP
backend/cmd/migrate/      comando independente de migrations
backend/internal/http/    roteamento, handlers e middleware
backend/internal/infrastructure/postgres/
                          configuração, pool e readiness
backend/internal/testsupport/postgres/
                          guard e helpers PostgreSQL para testes
backend/cmd/integration-db/
                          status e migrations do banco descartável de integração
backend/migrations/       migrations estruturais up/down
backend/seeds/            dados iniciais separados do schema
backend/tests/            testes SQL de integridade
docs/                     documentação arquitetural
```

Os diretórios de domínio e aplicação serão criados somente quando surgirem responsabilidades comerciais reais. Não serão adicionadas interfaces ou abstrações sem consumidores concretos.

## Frontend

O frontend segue a identidade Hybrid Premium:

- Luxury Minimal para catálogo e páginas comerciais.
- Dark Tech para impressão personalizada.
- Server Components por padrão e Client Components apenas onde há interação.
- Catálogo, categorias, destaques e detalhes carregados da API Go em Server Components.
- Filtros e paginação representados na URL, com a API como fonte de verdade.
- DTOs `snake_case` convertidos explicitamente para modelos TypeScript `camelCase`.
- Valores monetários mantidos em centavos inteiros até a apresentação.
- Carrinho persiste apenas IDs e quantidade; produto, variante e preço são revalidados na API.
- `API_URL` atende o servidor e `NEXT_PUBLIC_API_URL` o navegador; ambas são configurações públicas.
- Checkout, orçamento, frete e acompanhamento ainda são protótipos sem operação comercial real.

As imagens demonstrativas são assets originais locais. O frontend não deve depender de fotografias de produtos de terceiros apresentadas como itens da loja.

## API e ciclo de vida

A API usa um único processo Go e `http.Server` com timeouts explícitos. O encerramento é gracioso em `SIGINT` ou `SIGTERM`.

A composição cria três pools PostgreSQL com DSNs obrigatórios e sem fallback: `DATABASE_URL` para domínios gerais, `PAYMENT_API_DATABASE_URL` para comandos/consulta de pagamentos e `WEBHOOK_INGRESS_DATABASE_URL` para recepção/deduplicação durável. As URLs precisam apontar para o mesmo endpoint/database, mas com os papéis de processo correspondentes. Cada pool é validado antes do uso, verifica a identidade efetiva (`current_database()`, `current_user`, PostgreSQL 17) e é fechado no encerramento ou em falha parcial de startup. Nenhum DSN é registrado.

`PaymentCommandRepository` expõe apenas comandos PIX/cartão e consulta de status. `PaymentWebhookIngressRepository` expõe apenas persistência/deduplicação da Inbox. O Payment Worker permanece em processo e pool próprios, usando exclusivamente `PAYMENT_WORKER_DATABASE_URL`; a transação de reconciliação não é dividida. O Email Worker usa exclusivamente `EMAIL_WORKER_DATABASE_URL`. As roles/runtime URLs ainda dependem de provisionamento operacional e grants fora desta alteração; até lá, os processos recusam o antigo `formo3d_test`.

## Health e readiness

- `GET /api/v1/health` é um liveness check do processo HTTP e não depende do banco.
- `GET /api/v1/ready` executa `Ping` no PostgreSQL.
- Banco disponível: readiness retorna HTTP 200.
- Banco indisponível: readiness retorna HTTP 503 sem detalhes internos da conexão.

Essa separação permite que infraestrutura de orquestração diferencie processo vivo de instância pronta para receber tráfego.

## API pública de catálogo

O catálogo segue a separação:

```text
HTTP DTOs → casos de uso → interface de repositório → PostgreSQL
```

- Entidades de domínio não possuem tags JSON nem dependem de HTTP ou PostgreSQL.
- DTOs HTTP são contratos públicos separados.
- A interface de repositório pertence à camada de aplicação.
- O repositório PostgreSQL usa `pgxpool`, contextos e queries parametrizadas.
- Produtos são paginados; variantes e imagens são carregadas em lote para evitar N+1.
- Ordenação SQL usa uma allowlist fechada.
- Apenas registros ativos e variantes comercializáveis são públicos.
- Variante com estoque controlado exige saldo disponível.
- Produtos sem variante comercializável não aparecem na API.

Endpoints atuais:

- `GET /api/v1/products`
- `GET /api/v1/products/{slug}`
- `GET /api/v1/categories`

## Administração

- O painel `/admin` usa identidade Dark Tech e é separado do layout público.
- Administradores pertencem a `admin_users`, sem reutilizar tokens de upload ou confiar em flags do frontend.
- Senhas usam bcrypt. O primeiro administrador nasce por um bootstrap interativo, explicitamente habilitado e permanentemente bloqueado quando já existe qualquer usuário interno. Em `APP_ENV=homologation`, o CLI reutiliza `ValidateHomologationDatabaseURL` antes do prompt e do pool, restringindo o destino ao banco isolado local e rejeitando hosts, portas, usuários, bancos ou overrides incompatíveis; desenvolvimento e produção preservam o fluxo anterior.
- Sessões usam token aleatório de 256 bits, armazenado apenas como SHA-256, expiram em 8 horas e podem ser revogadas.
- O cookie é HTTP-only, SameSite Strict e Secure quando `APP_ENV=production`.
- Operações mutáveis exigem token CSRF vinculado à sessão; login possui rate limiting e bloqueio temporário após falhas.
- `quote_viewer` e `admin` podem consultar orçamentos; não existem operações de aprovação ou preço nesta etapa.
- Login, logout, dashboard, listagem e detalhe geram eventos em `admin_audit_events`.
- Arquivos administrativos expõem apenas metadata; não há endpoint de download, chave de objeto ou URL assinada.
- Gestão de usuários internos reutiliza a sessão administrativa e CSRF existentes. Somente `admin` cria contas, altera roles/status, redefine senhas ou revoga sessões; todas essas operações são auditadas.
- `/admin/usuarios` é apenas uma interface sobre essa API: mutações consomem a evidência de reautenticação vinculada à sessão, mantida somente em memória. A consulta deriva estado do MFA e sessões ativas sem expor segredos. Um advisory lock protege o último administrador ativo contra rebaixamento ou bloqueio concorrente.
- O adaptador de e-mail de desenvolvimento nunca registra magic links, tokens ou dados pessoais. Acesso real de clientes permanece condicionado a um adaptador transacional configurado.

## Migrations

As migrations:

- São numeradas por domínio.
- Possuem pares reversíveis `.up.sql` e `.down.sql`.
- Permanecem como SQL explícito.
- Não são executadas automaticamente no startup da API.
- São aplicadas pelo comando `go run ./cmd/migrate`.
- Suportam `up`, `down [steps]` e `version`.
- Mantêm seeds fora das migrations estruturais.

## Infraestrutura PostgreSQL de integração

Os três contextos de dados são independentes: desenvolvimento usa `DATABASE_URL`; homologação mantém o banco persistente `loja_3d_test` e seus seeds; testes de integração novos usam exclusivamente `TEST_DATABASE_URL` apontando a `127.0.0.1:5433/loja_3d_integration_test` com o usuário dedicado `formo3d_integration_test` em PostgreSQL 17.x. `loja_3d_test` não é descartável.

`internal/testsupport/postgres` faz parsing estrito do URL com pgx, rejeita host/porta/banco/usuário diferentes e overrides ou fallbacks de destino, e nunca consulta `DATABASE_URL`. Antes dos fixtures, `Open`/`OpenURL` valida por consulta a identidade efetiva (`current_database()`, `current_user`, `server_version_num`). O pacote fornece UUIDs de fixture, transações com rollback registrado e cleanup explicitamente limitado a um ID. Não aplica migrations automaticamente.

O comando separado `go run ./cmd/integration-db status|migrate` usa apenas `TEST_DATABASE_URL`. `status` valida a identidade e lê o estado de migrations. `migrate` só aceita uma base realmente sem estado de migration e sem relações de usuário em schemas não sistêmicos, aplica os SQL oficiais e confirma versão limpa; não cria databases, executa `down` nem utiliza banco de desenvolvimento/homologação. A preparação do servidor, role e database permanece manual e externa ao comando.

`go test -p 1 ./...` é apenas uma redução de concorrência entre pacotes: não fornece isolamento de dados. Os testes PostgreSQL legados não foram migrados nesta etapa e não devem receber `TEST_DATABASE_URL` até cada fixture, escrita, ID fixo e limpeza ser revisada. A estratégia futura é adaptação gradual para schema/fixtures próprios ou transações com rollback; cenários concorrentes devem usar conexões distintas e cleanup por chaves próprias. Procedimento e limites em `docs/evidence/postgres-integration-test-isolation.md`.

Ordem atual:

1. Catálogo.
2. Clientes e endereços.
3. Orçamentos e arquivos.
4. Pedidos, itens e snapshots.
5. Frete e envios.
6. Pagamentos e reembolsos.
7. Produção.
8. Índices adicionais.

## Modelo comercial

### Catálogo e variantes

- Um produto possui uma categoria principal.
- Um produto possui uma ou mais variantes.
- A variante representa produto, material, cor, tamanho opcional e acabamento opcional.
- SKU, preço e estoque pertencem à variante.
- Combinações duplicadas são impedidas com `UNIQUE NULLS NOT DISTINCT`.
- Estoque disponível e reservado são controlados por variante.
- Imagens podem ser gerais do produto ou específicas da variante.
- FK composta garante que uma imagem não referencie variante de outro produto.

Produtos, categorias e variantes podem ser arquivados por soft delete porque participam de histórico comercial. Dados históricos não devem ser apagados em cascata.

### Orçamento para pedido

O fluxo aprovado é:

```text
solicitação → análise → proposta → aprovação → pedido → pagamento → produção
```

- Antes da aprovação, `quotes` é a fonte de verdade.
- Um orçamento aprovado origina no máximo um pedido.
- `orders.quote_id` é único quando preenchido.
- O subtotal do pedido originado de orçamento deve corresponder ao valor aprovado.
- Após a conversão, `orders` e `order_items` preservam o contrato comercial.
- Produção nunca começa diretamente no orçamento; ela referencia um item do pedido.

### Pedidos e snapshots

Pedidos armazenam snapshots de:

- Cliente e contato.
- Endereço.
- Nome e descrição do produto.
- SKU, material, cor, tamanho e acabamento.
- Preço unitário, quantidades e totais.
- Frete contratado.

Itens são classificados como `catalog` ou `custom`. Itens de catálogo exigem produto e variante coerentes. Itens personalizados exigem pedido originado de orçamento e não referenciam variante de catálogo.

### Frete

O provedor planejado é Melhor Envio. O modelo separa:

- `shipping_services`: serviço externo conhecido, sem preço fixo.
- `shipping_quotes`: cotação temporária por destino e pacote.
- `order_shipping`: snapshot do frete escolhido.
- `shipments`: pacote efetivamente despachado.
- `shipment_items`: itens e quantidades em cada envio.

Um pedido pode possuir vários envios. FKs compostas garantem que shipment e item pertençam ao mesmo pedido. Um trigger impede que a quantidade acumulada enviada ultrapasse a quantidade comprada.

### Pagamentos

O modelo não armazena PAN, CVV ou credenciais de cartão.

- `payments`: obrigação financeira consolidada do pedido.
- `payment_attempts`: tentativas individuais e idempotentes no provedor.
- `payment_status_events`: histórico de estados.
- `payment_webhook_events`: deduplicação e auditoria de notificações.
- `payment_refunds`: reembolsos idempotentes.

Identificadores externos são únicos por provedor. Webhooks podem referenciar a tentativa correspondente e notificações duplicadas são rejeitadas pela chave do evento.

### Produção

- `production_jobs` sempre referencia `order_items`.
- Produção exige pagamento confirmado com saldo pago positivo.
- Reimpressões são representadas por novos jobs para o mesmo item.
- Falhas, pós-processamento e controle de qualidade possuem estados próprios.

## Arquivos e object storage

Fotografias e modelos STL/3MF não são armazenados como binários no PostgreSQL.

O banco mantém:

- Provedor, bucket e chave do objeto.
- Nome original e tipo.
- Tamanho.
- Checksum SHA-256.
- Estado da verificação de segurança.
- Política de retenção e confirmação de exclusão.

Arquivos personalizados:

- Devem ficar em bucket privado.
- Possuem limite inicial de 200 MiB.
- Aceitam somente STL e 3MF.
- Precisam ser aprovados pela verificação de segurança antes da análise técnica.
- Devem ser acessados por URLs assinadas e temporárias.

### Upload público de orçamento

- O navegador envia STL/3MF diretamente ao bucket privado Cloudflare R2 por URL SigV4 válida por 15 minutos.
- `quote_uploads` representa autorizações transitórias; tokens de posse e consulta são persistidos somente como SHA-256.
- A autorização fixa chave aleatória, tamanho, tipo e checksum antes do PUT; o header padrão `x-amz-checksum-sha256` obriga o storage a validar o payload e a confirmação compara o resultado retornado pelo R2.
- 3MF exige assinatura ZIP, mas permanece `pending`: proteção completa contra decompression bomb depende do scanner assíncrono ainda não implementado.
- A criação de `quotes`, `quote_files` e o consumo do upload ocorre na mesma transação.
- Arquivos definitivos entram como `security_status = pending`, nunca como `clean`.
- Uploads abandonados dependem de job de limpeza futuro e lifecycle rule no bucket.

## Integridade e status

- Foreign Keys usam `RESTRICT`, `CASCADE` ou `SET NULL` conforme a responsabilidade histórica.
- Status são `TEXT` com `CHECK`, evitando enums PostgreSQL difíceis de evoluir.
- Constraints simples permanecem no banco.
- Regras que cruzam linhas ou tabelas usam triggers e também deverão ser respeitadas pelos serviços Go.
- Índices cobrem catálogo, histórico do cliente, filas de status, webhooks, retenção de arquivos e produção.

## Estratégia de testes

- Testes unitários não dependem de banco externo.
- Readiness usa uma dependência mínima injetada, permitindo simular sucesso e falha.
- Testes de integração usam `TEST_DATABASE_URL` e PostgreSQL isolado.
- As migrations são validadas em banco vazio no ciclo `up → down → up`.
- A suíte SQL de constraints roda em transação com rollback.

## Inteligência operacional da produção (Etapa 10.5)

- O planejamento é consultivo: não reserva material, não altera prioridade, prazo, impressora ou estado.
- Indicadores globais são agregados no PostgreSQL e não dependem da primeira página da fila.
- Risco segue a precedência `overdue → blocked → attention → normal`; dados ausentes geram atenção, nunca bloqueio.
- Previsões usam estimativa explícita ou mediana dos últimos 90 dias, com quantidade de amostras e confiança expostas.
- A margem operacional é 20%. O dashboard usa período padrão de 30 dias.
- Bobinas `sealed`, `available` e `in_use` compõem o saldo utilizável; quarentena, descarte e esgotamento são excluídos.
- Materiais e cores nunca são substituídos automaticamente.

## Integração frontend/API

- O cliente HTTP aplica timeout de 8 segundos e erros tipados.
- Catálogo e detalhes usam `no-store`; categorias revalidam em 5 minutos.
- Busca, filtros, ordenação e paginação permanecem responsabilidade da API.
- Imagens locais usam `next/image`; hosts externos exigirão allowlist após a escolha do object storage.
- Falha da API, carregamento, resultado vazio e 404 possuem estados próprios.

## Limites atuais

Ainda não foram implementados:

- Autenticação e autorização.
- Repositories e serviços comerciais.
- APIs de pedidos e orçamentos.
- Upload e object storage real.
- Integração com Melhor Envio.
- Integração com provedor de pagamentos.
- Emissão fiscal.
- Painel administrativo.

## Decisões pendentes

- Provedor de autenticação e política de anonimização.
- Provedor de object storage e prazo definitivo de retenção.
- Provedor de pagamento e mapeamento dos seus estados.
- Regras de reserva e liberação concorrente de estoque.
- Política de pagamentos e reembolsos parciais.
- Estratégia de divisão automática em múltiplos pacotes.
- Emissão fiscal e retenção legal de dados.
- Suporte futuro a múltiplas categorias ou coleções por produto.

## Propostas administrativas (Etapa 7.3)

- `quotes` mantém o estado agregado do fluxo (`submitted → under_review → quoted → approved/rejected/expired`); `quote_proposals` preserva a composição comercial imutável por versão.
- Existe no máximo um rascunho por orçamento. O envio fecha o rascunho, copia preço, prazo e validade para o snapshot de `quotes` e impede um segundo envio concorrente pela combinação de lock pessimista e estado.
- Custos e preço final são `BIGINT` em centavos; margem é armazenada em basis points. O domínio rejeita custos negativos e preço inferior a custos mais margem.
- Alterações de preço, início da análise, envio e expiração registram auditoria dentro da mesma transação PostgreSQL.
- Uma proposta somente pode ser enviada quando há arquivo associado e todos os arquivos estão `clean`. Estados `pending`, `scanning`, `rejected` e `failed` permanecem bloqueados.
- O frete é explicitamente separado por `shipping_included`; o padrão é não incluído.
- A integração de e-mail ainda não está configurada. O envio comercial é persistido com `notification_status=not_configured`, sem simular entrega. O link seguro ao cliente depende da autenticação/capability prevista para a Etapa 7.4.
- Mutações administrativas exigem sessão `admin`, cookie HTTP-only e token CSRF. Leitores (`quote_viewer`) não podem iniciar análise nem precificar.

## Identidade e área do cliente (Etapa 7.4)

- A autenticação do cliente é independente da administrativa. `customer_magic_links` e `customer_sessions` nunca compartilham cookies, tokens ou tabelas com `admin_sessions`.
- Magic links usam 32 bytes aleatórios, persistem somente SHA-256, expiram em 15 minutos e são consumidos atomicamente uma única vez.
- O endpoint de solicitação sempre devolve uma resposta genérica. Isso evita revelar se um endereço possui conta ou orçamento.
- Após provar a titularidade do e-mail, o backend cria ou verifica `users` e associa somente os orçamentos legados ainda sem usuário cujo e-mail normalizado seja idêntico.
- Sessões duram 30 dias, são revogáveis e usam cookie HTTP-only, `Secure` em produção e `SameSite=Lax`. Decisões e logout exigem token CSRF separado.
- Toda consulta filtra simultaneamente por `user_id` e referência. Referências fornecidas pelo navegador não são consideradas autorização.
- `quote_proposal_decisions` identifica orçamento, versão exata, cliente, decisão e horário. Locks no orçamento e constraints únicas impedem aceite/recusa concorrente ou duplicado.
- Apenas a versão mais recente enviada, ainda válida e com todos os arquivos `clean`, pode ser aceita ou recusada. O conteúdo da proposta enviada permanece imutável.
- O adaptador `development` apenas registra a mensagem no log e só pode ser habilitado quando `APP_ENV=development`. Em produção, o adaptador permanece indisponível até a integração de um provedor real.
- A aceitação atualiza o orçamento para `approved`, mas não cria pedido, reserva estoque, cobra pagamento ou inicia produção.

## Conversão de orçamento aprovado em pedido (Etapa 8.1)

- A conversão é uma operação explícita do cliente após o aceite. Aprovar uma proposta não cria automaticamente um pedido.
- `CustomerRepository.ConvertQuote` bloqueia o orçamento com `SELECT ... FOR UPDATE`, valida proprietário, status `approved`, decisão `accepted`, versão mais recente e validade no instante da decisão.
- `orders.quote_id` permanece a proteção idempotente principal. O índice único existente impede mais de um pedido por orçamento; chamadas repetidas retornam o pedido já criado.
- O pedido inicia em `pending_payment`. Esse estado não representa pagamento, reserva de estoque, produção ou contratação de frete.
- A migration 13 adiciona ao pedido snapshots de `quote_proposal_id`, versão, prazo de fabricação, indicação de frete e observações comerciais.
- Itens personalizados mantêm quantidade e `approved_total_cents`. O total aprovado não é reconstruído por divisão unitária, evitando perda de centavos quando preço ÷ quantidade não é exato.
- Material, cor, dimensões, descrição, cliente, telefone, preço e quantidade são copiados no momento da conversão e não dependem de consultas futuras ao catálogo.
- Pedido, item, evento inicial e auditoria do cliente são gravados na mesma transação. Qualquer falha provoca rollback integral.

## Checkout e fechamento de compras (Etapa 8.2)

- O armazenamento local do carrinho contém somente `productVariantId` e quantidade. Preço, nome, SKU, atributos e disponibilidade são reconsultados no PostgreSQL.
- O checkout de catálogo bloqueia as variantes durante a criação do pedido, valida produto, variante e atributos ativos, disponibilidade e limite de quantidade, e grava snapshots dos itens.
- `orders.checkout_key_hash` guarda somente SHA-256 da chave de idempotência. Um advisory lock por chave e o índice único impedem pedidos duplicados em requisições concorrentes.
- `order_addresses` é o snapshot de entrega. Alterações posteriores em `addresses` não modificam pedidos existentes.
- `payment_readiness` distingue `awaiting_address`, `awaiting_shipping_quote` e `ready`. O status comercial continua `pending_payment`.
- Produtos físicos exigem frete. Pedidos personalizados também exigem frete quando `shipping_included=false`. Sem `order_shipping` real, `PrepareOrderForPayment` retorna `shipping_required` e não inventa preço.
- O contrato futuro de Melhor Envio utiliza as tabelas existentes `shipping_quotes` e `order_shipping`; a Etapa 8.2 não cria cotações simuladas.

## Etapa 9.1 — cotação de frete

- A integração usa exclusivamente `POST /api/v2/me/shipment/calculate`. Token e `User-Agent` ficam no backend; o navegador nunca recebe credenciais do Melhor Envio.
- Produtos de catálogo usam peso e dimensões da variante. Pedidos personalizados usam `order_packages`, preenchido por administrador; dimensões de STL/3MF nunca são tratadas como embalagem.
- `shipping_quotes.order_id` impede selecionar uma cotação de outro pedido. `request_hash` permite reutilizar uma consulta idêntica enquanto ela estiver válida, reduzindo chamadas repetidas.
- `expires_at` é uma validade local (`SHIPPING_QUOTE_TTL`), pois o cálculo não fornece uma expiração universal. Uma cotação expirada não pode ser selecionada.
- `order_shipping` é o snapshot comercial escolhido. A seleção bloqueia concorrência pelo pedido, copia serviço, transportadora, preço e prazo e atualiza o total em uma única transação.
- Um pedido já `ready` ou fora de `pending_payment` não aceita troca de endereço, pacotes ou frete. A compra de etiquetas e rastreamento permanecem fora do escopo.

## Etapa 8.3 — pagamentos Mercado Pago

- PIX utiliza a Orders API (`POST /v1/orders`) com `X-Idempotency-Key`; consultas e webhooks do tópico `order` reconciliam por `GET /v1/orders/{id}`.
- O pedido precisa pertencer ao cliente, estar em `pending_payment`, possuir moeda BRL, total positivo e `payment_readiness=ready` antes da reserva da tentativa.
- `payments` representa a obrigação financeira; `payment_attempts` representa uma chamada idempotente ao provedor. Apenas uma obrigação aberta é permitida por pedido.
- O backend compara `external_reference`, moeda e valor em centavos antes de persistir ou confirmar. PIX expirado é encerrado antes de permitir nova obrigação.
- Webhooks validam HMAC-SHA256 em tempo constante usando `x-signature`, `x-request-id` e `data.id`. O payload apenas dispara consulta autenticada ao Mercado Pago e nunca confirma um pedido diretamente. Quando a notificação de Order não possui um ID de evento no topo, o SHA-256 do payload assinado funciona como chave estável de deduplicação.
- `provider_updated_at` impede regressão por eventos fora de ordem. Eventos são deduplicados, falhas podem ser reprocessadas e toda mudança gera histórico financeiro.
- Somente `paid` confirma o pedido. Estados pending/processing/authorized não iniciam produção. Reembolsos atualizam o agregado e criam registro em `payment_refunds`.
- Cartão usa MercadoPago.js v2 e o Card Payment Brick. Secure Fields mantêm PAN/CVV fora da aplicação; somente o token efêmero chega ao backend e nunca é persistido ou registrado em logs.
- A criação do pedido, itens, endereço, histórico e auditoria ocorre numa única transação. Não há captura de pagamento, produção nem reserva definitiva de estoque.

## Etapa 8.3.1 — validação do sandbox Mercado Pago

- Evidências unitárias, com HTTP mock, PostgreSQL e sandbox real são registradas separadamente em `docs/mercado-pago-sandbox-validation.md`.
- Access Token e assinatura de webhook exclusivos do ambiente de teste são obrigatórios; nunca devem ser enviados ao frontend ou registrados em logs.
- Em 11 de novembro de 2026, a credencial de teste criou e consultou uma order PIX oficial pela Orders API, incluindo QR Code e ticket. O adaptador foi migrado de `/v1/payments` para `/v1/orders` e o teste opt-in do próprio client passou contra o sandbox real.
- O request server-side da Orders API exige `payer.email`; dados adicionais de identificação não são inventados nem persistidos pelo adaptador.
- Nenhum sucesso obtido com mock ou banco local pode ser reportado como validação do sandbox.

## Etapa 8.4 — cartão e 3DS

- Cartão reutiliza `payments`, as tentativas idempotentes e a reconciliação de Orders já usadas pelo PIX; não existe um segundo agregado financeiro.
- A order usa captura automática e `config.online.transaction_security`. `action_required/pending_challenge` continua pendente e nunca confirma pedido.
- A migration 17 preserva parcelas, método e URL temporária do desafio. Token do cartão e documento do pagador são transitórios e não entram no PostgreSQL.
- A URL 3DS só é aceita em HTTPS no domínio `mercadopago.com` ou subdomínio. Apenas a consulta autenticada disparada pelo webhook confirma o pagamento.
- Uma obrigação aberta impede criar outra modalidade no mesmo pedido. Trocar PIX por cartão após gerar cobrança exige cancelamento ou expiração explícita, evitando cobranças simultâneas.
- O Card Payment Brick obtém do provedor as condições de parcelamento para o total atual; a loja não inventa parcelas.
- Recusas comerciais da Orders API podem usar HTTP 402 com a Order no nó `data`; esse retorno é um resultado financeiro válido, não indisponibilidade do provedor.
- Evidências da validação de cartão são mantidas em `docs/mercado-pago-card-sandbox-validation.md`, sempre separando mock, PostgreSQL, sandbox e navegador.

## Etapa 8.4.2 — exposição restrita do webhook

- O sandbox não reproduziu o Challenge documentado para `APRO-CHOK` e `OTHE-CHNO`, embora o payload possua `on_fraud_risk`, `liability_shift=required` e captura automática. Sem `action_required/pending_challenge` e URL real, 3DS permanece não validado; não se altera o contrato por tentativa e erro.
- `cmd/webhook-proxy` é uma borda temporária e independente da API. Só encaminha `POST /api/v1/webhooks/mercado-pago`, preserva os headers HMAC e `data.id`, remove cookies/autorização, limita corpo e taxa e recusa upstream que não seja loopback.
- Um túnel HTTPS autorizado deve apontar para a porta 8090 do proxy, nunca para a 8080 da API. Assim, endpoints administrativos, autenticação de clientes e health checks não ficam publicamente roteáveis.
- O proxy não substitui a validação HMAC, a consulta autenticada da Order, a deduplicação nem a transação financeira já existentes. Ele também não inicia exposição pública automaticamente.

## Etapa 9 — storefront Editorial Luxury

- A marca pública passa a ser Lumé Studio. A mudança é de apresentação; módulos, banco, APIs e referências de pedido permanecem estáveis.
- Cormorant Garamond atende títulos editoriais e Inter atende navegação, formulários e dados transacionais. Ambas usam `next/font`.
- O header é um Client Component isolado por depender de rolagem, rota e menu; as páginas continuam Server Components sempre que possível.
- Na homepage o header começa transparente sobre o hero e ganha superfície translúcida após rolagem. Nas páginas internas nasce sólido para preservar contraste.
- O menu mobile bloqueia rolagem, fecha com Escape, restaura foco e mantém foco contido enquanto aberto.
- Coleções são construídas exclusivamente com categorias retornadas pela API. O mosaico local é tratamento visual e não cria entidades fictícias.
- Carrinho, checkout, frete, PIX, cartão e área do cliente recebem apenas estilos; seus contratos e regras permanecem inalterados.
- O painel administrativo conserva o tema Dark Tech, mantendo separação contextual entre operação e storefront.

## Etapa 9.3.1 — catálogo digital interativo

- `/catalogo` deriva suas edições diretamente das categorias públicas; `/catalogo/[slug]` pagina toda a consulta de produtos ativos e comercializáveis daquela categoria. Não há entidade, migration ou cópia comercial específica de catálogo.
- O Server Component carrega conteúdo e metadados Open Graph. O Client Component fica restrito à navegação, teclado e compartilhamento; preço permanece em centavos até a formatação.
- A virada usa CSS 3D e APIs nativas, sem dependência de flipbook. Em telas menores que 900 px o documento vira uma leitura vertical integral; `prefers-reduced-motion` elimina a animação sem ocultar conteúdo.
- URLs de compartilhamento usam a localização atual no navegador. `SITE_URL` define a base canônica dos metadados no servidor e deve apontar para o domínio público em produção.

## Etapa 9.3.2 — gestão editorial de catálogos

- `editorial_catalogs` armazena somente título, slug, descrição, chamadas editoriais, status, capa referenciada e controle de versão. `editorial_catalog_products` guarda apenas `product_id` e posição; preço, nome, estoque, imagens e disponibilidade continuam no catálogo comercial.
- A capa seleciona um registro existente de `product_images`. Upload editorial novo permanece fora do escopo até existir um fluxo de imagens de produto administrável.
- Publicação exige catálogo não vazio e revalida todos os produtos pelas mesmas regras públicas: produto, categoria, variante, material e cor ativos, além de estoque disponível quando controlado.
- `version` implementa concorrência otimista. Metadados, reordenação e publicação com versão obsoleta retornam conflito, impedindo sobrescrita silenciosa.
- Rascunhos existem apenas sob `/api/v1/admin/catalogs`; a API pública filtra `status=published` e remove produtos que deixaram de ser comercializáveis.
- Todas as mutações exigem sessão administrativa com role `admin` e token CSRF. Criação, edição, produtos, publicação e despublicação geram eventos em `admin_audit_events`.
- A interface administrativa usa substituição ordenada transacional para salvar a composição completa; endpoints explícitos de adicionar e remover também são oferecidos para outros clientes.

## Etapa 9.3.1.1 — Luxury Digital Showroom

- O catálogo público deixa de usar o leitor em formato flipbook e adota uma narrativa vertical contínua. O leitor anterior permanece disponível apenas para a prévia administrativa, evitando regressão no painel.
- `/catalogo` compõe hero, coleções, seleção da edição mais recente, destaques e categorias exclusivamente a partir dos catálogos publicados e de seus produtos comerciais. Não há mocks nem cópia de preço, estoque ou conteúdo de produto.
- `/catalogo/[slug]` alterna proporções e posicionamentos com base na ordem editorial persistida. A variação é de apresentação; URLs, slugs e dados comerciais continuam sendo os mesmos da API.
- Interações de revelação ficam em um Client Component isolado com `IntersectionObserver`. Conteúdo, metadados Open Graph e composição permanecem em Server Components; `prefers-reduced-motion` remove animações e rolagem suave.
- O showroom usa uma folha de estilos restrita ao segmento `/catalogo`, com tokens próprios de ivory, sand, taupe, graphite e white. O Design System global, checkout e painel administrativo não são alterados.
- Produtos repetidos entre edições são deduplicados apenas para as seleções visuais da home. Isso não cria coleção, preço ou disponibilidade paralelos.

## Etapa 10.2 — schema e domínio de produção 3D

- `production_jobs` representa a obrigação produtiva ligada ao item do pedido; `production_runs` representa cada tentativa física. Reimpressões são novas execuções ligadas por `reprint_of_run_id`, preservando métricas e falhas anteriores.
- As colunas legadas de impressora, tempo e material permanecem temporariamente em `production_jobs`. A migration 20 copia seus valores para a primeira execução e cria um evento de migração, sem apagar histórico.
- Um job só entra em `queued` pela função transacional `transition_production_job`. O trigger bloqueia atualizações diretas, valida concorrência otimista por `version` e, sob os mesmos locks, exige pedido confirmado/em produção, pagamento `paid`, valor integral, moeda idêntica e reembolso zero. `partially_refunded` nunca libera produção.
- O status `in_production` é aceito apenas para permitir reimpressões de um pedido cujo primeiro ciclo já começou; estados cancelado, enviado ou entregue permanecem bloqueados.
- `production_events` é append-only. Toda transição executada pelas funções oficiais preserva estado anterior, novo estado, horário, administrador e descrição. Eventos de migração podem não possuir administrador por serem ações do sistema.
- `material_spools` mantém saldo e custo por quilograma. Inserir um consumo bloqueia a bobina, rejeita saldo insuficiente, debita consumo e desperdício atomicamente e grava o custo vigente como snapshot imutável. Uma execução pode usar várias bobinas.
- Uma inspeção só pode ser registrada durante `quality_check`. Concluir uma execução exige inspeção aprovada; concluir o job exige pelo menos uma execução concluída e aprovada. Reimpressões exigem execução anterior falha ou cuja inspeção mais recente tenha sido rejeitada.
- Impressoras começam com cadastro manual e tecnologia FDM. A estrutura contempla dimensões úteis e manutenção, sem integração automática com Bambu Lab nesta etapa.
- Os papéis `production_operator` e `production_manager` são adicionados sem remover `admin` ou `quote_viewer`. O down converte esses papéis para `admin` antes de restaurar a constraint antiga, permitindo reversão determinística.
- O domínio `internal/domain/production` não depende de HTTP, PostgreSQL ou bibliotecas externas. Ele replica as regras centrais para falhar cedo, enquanto o PostgreSQL continua sendo a última barreira transacional.

## Etapa 10.3 — aplicação e API administrativa de produção

- A camada segue `HTTP → application/production → domain/production → ProductionRepository → PostgreSQL`. Handlers não executam SQL e o domínio permanece sem dependências de infraestrutura.
- A migration 22 cria uma unicidade parcial para o job principal de cada item. Duplicatas legadas são preservadas como jobs filhos antes da criação do índice; nenhum histórico é descartado.
- `create_production_jobs_for_paid_order` é executada dentro da reconciliação financeira. Pedido, pagamento e itens ficam bloqueados, o gate financeiro é revalidado e a criação usa `ON CONFLICT`, tornando webhook, reconciliação e retry idempotentes.
- Operações compostas de job/run, reimpressão, inspeção/aprovação e ajuste de bobina usam transações. Funções de transição PostgreSQL continuam sendo a autoridade final para estados, versão e eventos.
- Ajustes manuais de bobina possuem ledger append-only separado do consumo produtivo. Ambos usam versão ou lock de linha; consumo mantém o snapshot de custo definido na Etapa 10.2.
- `admin` e `production_manager` administram recursos, fila, conclusão, cancelamento, qualidade e reimpressões. `production_operator` executa trabalhos, registra falhas, consumo e inspeções. `quote_viewer` não acessa produção.
- Toda mutação HTTP exige sessão administrativa e CSRF. Operações administrativas geram `admin_audit_events`; transições e atividades produtivas também preservam `production_events`.

## Etapa 10.4 — painel administrativo de produção

- O frontend de produção consome exclusivamente a API administrativa criada na Etapa 10.3. Não mantém estado produtivo paralelo e não altera jobs localmente antes da confirmação do backend.
- Server Components carregam fila, impressoras e bobinas com o cookie administrativo. Client Components ficam restritos a filtros e ações interativas; mutações reutilizam o token CSRF da sessão MFA existente.
- O backend permanece como autoridade de RBAC, transições, gate financeiro, auditoria e concorrência. A interface mostra somente ações coerentes com o estado observado, mas não substitui a autorização do servidor.
- Métricas e alertas são derivados apenas dos campos disponíveis. Campos ausentes nos DTOs — como estoque mínimo, nomes de material/cor, inspeções detalhadas e tempos — são explicitamente tratados como limitações, sem mocks.
- A identidade visual Dark Tech permanece encapsulada no segmento administrativo e usa CSS responsivo sem nova biblioteca de gráficos ou gerenciamento de estado.
- A homologação operacional usa `loja_3d_production_test`, isolado do banco de desenvolvimento. O ciclo completo, RBAC, CSRF, concorrência e recursos são exercitados contra PostgreSQL real; evidências e limitações estão em `docs/production-panel-homologation.md`.

## Etapa 6.2 — Luxury Smart Cart

- `CartProvider` continua sendo a única fonte de estado do carrinho para header, drawer, página completa e checkout. Não existe um segundo carrinho específico do drawer.
- O `localStorage` persiste identificador da variante, quantidade e metadados visuais mínimos. Nome, disponibilidade, preço e totais persistidos nunca são autoridade comercial; o backend os revalida antes de exibir o resumo e liberar o checkout.
- A validação comercial é centralizada no provider para evitar chamadas duplicadas pela página, drawer e checkout. Quando o lote contém uma variante inválida, uma validação individual de recuperação identifica o item indisponível sem descartar os demais itens válidos.
- A hidratação ocorre somente no cliente e eventos `storage` sincronizam alterações entre abas. O reducer consolida variantes repetidas e limita quantidades ao mesmo máximo aceito pela API.
- Adicionar um produto abre o drawer sem navegar. O painel funciona como dialog modal, contém foco, fecha por Escape/overlay, restaura o foco anterior, bloqueia a rolagem de fundo e anuncia mudanças relevantes por região viva.
- O drawer usa apenas CSS e APIs nativas para transição e acessibilidade. `prefers-reduced-motion` elimina movimentos, enquanto o rodapé fixo respeita a safe area móvel.

## Etapa 7.6 — isolamento administrativo Zero Trust

- A aplicação preserva o monólito modular, mas passa a ter ingressos independentes: público (`127.0.0.1:8081`), administrativo (`127.0.0.1:8082`) e webhook (`127.0.0.1:8090`). API, Next.js e PostgreSQL não são origens públicas.
- O gateway público usa allowlist de API e nega toda a árvore administrativa depois de decodificar e normalizar o caminho. O gateway admin faz o inverso e aceita somente `/admin*`, assets indispensáveis e `/api/v1/admin*`.
- Cloudflare Access protege todo o hostname administrativo antes da sessão interna. Login, RBAC, CSRF e auditoria da aplicação continuam obrigatórios; nenhum header vindo do cliente concede autorização.
- Cookies permanecem host-only e separados. Em produção, o navegador usa API same-origin através de cada gateway, evitando CORS entre superfícies; a allowlist CORS suporta origens exatas separadas para desenvolvimento.
- O Next.js mantém uma validação por hostname como defesa em profundidade. O build ainda é compartilhado; separar os deployments Next é o hardening futuro recomendado caso também seja necessário isolar artefatos estáticos.
- A referência de arquitetura, ameaças, revogação e implantação está em `docs/admin-zero-trust-architecture.md` e `docs/admin-zero-trust-deployment.md`. Nenhum túnel, DNS ou conta Cloudflare é criado automaticamente.

## Etapa 7.5.1 — senha e MFA

- A identidade existente continua sendo a autoridade: contas administrativas não são duplicadas e clientes preservam o mesmo `users.id`, pedidos e orçamentos ao adotar senha.
- Senhas novas de clientes usam Argon2id; hashes bcrypt existentes são aceitos e recifrados gradualmente após autenticação válida. A política é aplicada no backend.
- MFA administrativo é obrigatório. A senha cria apenas um desafio de curta duração; a sessão com `authentication_level=mfa` nasce somente depois de TOTP ou recuperação válidos.
- MFA do cliente é opcional. Magic links continuam disponíveis, mas não podem contornar um fator já habilitado.
- TOTP usa período de 30 segundos e contador monotônico persistido. Segredos são cifrados por AES-256-GCM com chave externa versionada; códigos de recuperação são armazenados somente como hashes e consumidos em transação.
- Tokens de verificação, redefinição e desafios são aleatórios, armazenados como hash, expiram e têm uso único. Redefinir senha ou desabilitar MFA revoga sessões.
- A migration 23 revoga sessões administrativas anteriores à exigência de MFA e adiciona eventos de segurança. Detalhes operacionais e pendências estão em `docs/authentication-mfa.md`.

## Etapa 7.5.2 — hardening de autenticação

- A migration 24 adiciona evidências de reautenticação vinculadas à sessão e contadores distribuídos PostgreSQL. Evidências são curtas, hash-only e consumidas uma única vez.
- O keyring MFA lê versões antigas autorizadas e cifra somente com a versão ativa. `cmd/mfa-key` audita dependências e recifra todos os fatores em uma transação.
- A checagem opcional de senhas comprometidas usa prefixo SHA-1 k-anônimo e política explícita de indisponibilidade. Senhas completas nunca saem da API.
- Rate limiting compartilhado usa UPSERT atômico; o limitador em memória permanece como defesa local. Nenhum header de encaminhamento não autenticado determina o sujeito.
- Runbooks, rollback e pendências estão em `docs/authentication-hardening.md` e `docs/access-operations.md`.

## Etapa 7.5.3 — e-mail transacional

- `email_outbox` é a fonte operacional de entrega. Payloads, inclusive links sensíveis e destinatário, usam AES-256-GCM com chave separada; apenas o hash do destinatário fica consultável.
- O worker PostgreSQL usa `SKIP LOCKED`, lock recuperável, backoff com jitter, limite de tentativas, expiração e idempotência estável. Resend implementa apenas `EmailSender` e não participa das regras de negócio.
- Proposta enviada e pagamento confirmado gravam a intenção na mesma transação do evento comercial. Webhooks financeiros repetidos não criam e-mails duplicados.
- O webhook Resend valida o corpo bruto segundo o esquema Svix e mantém deduplicação, estados de entrega e supressões. A rota não é exposta automaticamente.
- Tokens de verificação, recuperação e magic link são persistidos na mesma transação da intenção de envio; falha no enqueue reverte ambos e preserva o token anterior. Reenvios concorrentes são serializados.
- A outbox usa keyring independente do MFA, recifra por `cmd/email-key`, encerra payloads expirados/suprimidos antes do envio e aplica retenção configurável somente às tabelas operacionais de e-mail.
- Limites, rotação, retenção, ingresso HTTPS, DNS e rollback estão em `docs/transactional-email.md`.

## Etapa 10.5 — inteligência e homologação de produção

- O planejamento ativo exclui `completed` e `cancelled` por padrão; esses estados só entram quando solicitados explicitamente.
- A previsão prioriza, nesta ordem, histórico da mesma variante e modelo de impressora, mesmo produto e modelo, e mesmo produto independentemente do modelo. Somente execuções concluídas, positivas e dos últimos 90 dias participam.
- A duração histórica usa mediana contínua arredondada. A confiança deriva da quantidade da amostra e a API preserva origem e tamanho da amostra para não apresentar estimativas como certezas.
- Contagens de risco são globais ao conjunto filtrado e calculadas antes da paginação. Estoque baixo é agregado por material e cor.
- Testes destrutivos exigem `TEST_DATABASE_URL` diferente de `DATABASE_URL` e banco com sufixo `_test`. Fixtures transacionais usam rollback; testes concorrentes removem somente IDs exatos em cleanup registrado.
- Evidências de PostgreSQL e o procedimento visual estão em `docs/evidence/production-planning/`.

## Etapa 10.6 — otimização consultiva

- Compatibilidade, pontuação, sequenciamento e simulação são funções puras no domínio; a aplicação apenas autoriza, obtém um snapshot somente leitura e compõe DTOs.
- O motor nunca executa transições. Não há endpoint de “aplicar recomendação”, reserva, atribuição ou consumo automático.
- Dimensões comprovadamente incompatíveis eliminam uma impressora. Ausência de dimensões ou capacidade técnica por material é comunicada como dado insuficiente/ressalva, nunca como incompatibilidade presumida.
- As cinco estratégias compartilham desempates determinísticos. Resultados iguais permanecem reproduzíveis por data de criação e identificador.
- A infraestrutura limita histórico a 90 dias e carrega jobs, impressoras e carga em consultas agregadas, sem N+1.
- Critérios e limitações estão detalhados em `docs/production-optimization.md`.

## Etapa 10.7 — capacidades técnicas de fabricação

- `printers`, `materials` e `material_spools` continuam como identidades operacionais existentes. Capacidades documentadas, requisitos técnicos e instalações físicas são extensões relacionadas, não cadastros paralelos.
- Especificações de impressora são versionadas e preservadas; configuração instalada é mutável com concorrência otimista. Dados desconhecidos permanecem nulos e uma versão verificada exige fonte.
- Instalações de bobina possuem unicidade parcial por bobina e por slot e histórico encerrado imutável. Consumos produtivos anteriores não são reescritos.
- Compatibilidade é uma função de domínio explicável com quatro estados. O motor 10.6 reutiliza a mesma semântica e continua somente leitura e sujeito à decisão humana.
- A migration 26 é aditiva e reversível, sem backfill técnico inventado. Procedimentos estão em `docs/printer-technical-specifications.md` e `docs/material-compatibility.md`.

## Etapa 10.8 — monitoramento Bambu Lab

- `PrinterProvider` desacopla transporte e aplicação. O adaptador MQTTs LAN é experimental, somente leitura e não publica comandos.
- A migration 27 separa configuração cifrada, snapshot atual, eventos e trabalhos observados.
- `cmd/printer-monitor` controla concorrência, reconexão, retenção e shutdown.
- Planejamento e otimização usam somente telemetria recente e nunca alteram jobs, runs ou pedidos.

## Etapa 10.8.1 — confiabilidade do monitoramento

- A conexão só fica pronta após autenticação TLS pinada e confirmação da assinatura do tópico de relatório.
- Telemetria desatualizada nunca transforma uma impressora integrada em recurso disponível; `finished` aguarda confirmação física e `idle` respeita o estado operacional cadastrado.
- Credenciais possuem keyring versionado. `cmd/bambu-key` realiza verificação, recriptografia e validação em transação, com dry-run por padrão.
- O formulário administrativo carrega a versão atual para concorrência otimista e nunca devolve o código LAN já armazenado.
- O protocolo permanece experimental e somente leitura; Developer Mode não é requisito nem é habilitado pela aplicação.

## Etapa 10.9 — produtividade e histórico de impressões

- A leitura usa `production_runs`, snapshots de `production_run_materials`, inspeções, eventos, pedidos e telemetria já existentes; não há nova fonte de verdade nem migration.
- A API agrega no PostgreSQL, pagina o histórico e limita rankings a 100 produtos/variantes. Filtros por nomes usam parâmetros `ILIKE`; identificadores exatos permanecem disponíveis como filtros UUID.
- Custo utiliza as linhas de consumo com `cost_per_kg_snapshot_cents` quando existem; registros legados sem linhas usam `production_runs.material_cost_cents`. Não são somados dois snapshots potencialmente redundantes.
- Duração e precisão usam apenas `actual_minutes > 0`; duração estimada ausente/zero não entra no denominador. Taxas de sucesso e falha consideram execuções concluídas e falhas.
- Utilização de impressoras é `null` enquanto não houver histórico confiável de disponibilidade. Eventos de telemetria com coincidência temporal são apresentados como candidatos, nunca associados automaticamente a uma execução.
- Leituras administrativas respeitam os papéis operacionais existentes e são auditadas; `quote_viewer` não tem acesso. O histórico não altera jobs, consumos, pedidos ou valores financeiros.
- Contratos, filtros e limitações estão em `docs/production-api.md`.
- Homologação 10.9.1 retomada em 2026-11-18: engine Docker 28.3.2; PostgreSQL 17.6 em `loja_3d_test`; migrations 27 (`dirty=false`). Nenhuma migration foi aplicada nesta retomada.
- A homologação 10.9.2 aprovou a matriz PostgreSQL de analytics em transação rollback, comparação independente por SQL e sete EXPLAIN com fixture sintética de 7 runs. Os planos observaram scans sequenciais somente em tabelas pequenas e utilizaram índices existentes; nenhum índice foi adicionado.
- A regressão Go (`go test ./...`, sem URLs para que integrações antigas com DELETE não sejam acionadas, mais o teste PostgreSQL direcionado) e `go vet` passaram. Lint, 11 arquivos/32 testes Vitest, typecheck e build frontend passaram. As fixtures foram confirmadas ausentes após rollback.
- RBAC HTTP 401/403/200 foi exercitado com sessão stub após resolução do papel; o fluxo real MFA/sessão não foi simulado. Benchmarks sob volume alto e comparação de contagens comerciais não foram realizados. Evidências e limites: `docs/evidence/production-analytics-homologation.md`.

## Etapa 10.10 — custos completos de fabricação

- Perfis de custo por impressora são versões append-only; um ponteiro separado representa a configuração vigente. Snapshots estimate/actual de cada execução referenciam a versão usada e também são append-only.
- `production_run_materials` continua fonte histórica para massa, desperdício e custo/preço por bobina; nenhuma consulta de custo realizado usa preço atual de `material_spools`.
- Dinheiro é centavos BIGINT e o domínio calcula com aritmética inteira/racional; energia em milliWh, potência em mW, tempo em segundos e massa em gramas. Não são presumidos valores da Bambu Lab A1.
- Pedidos e snapshots comerciais são somente leitura. Receita é atribuída a uma única execução concluída por job para não contar venda novamente em reimpressões.
- Configuração e rentabilidade usam roles `admin`/`production_manager`, sessão administrativa, CSRF, reautenticação forte existente e auditoria. Nenhuma autenticação paralela.
- Migration 28 adiciona perfis e snapshots append-only. Homologação em `loja_3d_test` (PostgreSQL 17.6) executou up/down/up, terminou em 28 `dirty=false`; foram conferidos 57 constraints, 3 triggers e 8 índices, com zero objetos da migration após down.
- `TestProductionCostsPostgreSQL` passou com fixture transacional rollback, cobertura de componentes financeiros, snapshots históricos, reimpressão, restrições e falhas sem resíduos. Nenhuma conexão ao banco comercial foi aberta.
- A implementação usa lock da impressora/versão e da execução/snapshot, além da chave única por tipo de snapshot. Fase 2 homologou corrida real com dois pools PostgreSQL independentes e backends observados simultaneamente em espera por lock: uma atualização otimista venceu, outra conflitou; gravações concorrentes de snapshot foram idempotentes, com uma linha única. Rollback e append-only foram verificados em schema temporário removido ao final. O clone não replica FKs; a ressalva está em `docs/evidence/manufacturing-costs-homologation.md`. Falha na gravação não deixa snapshot parcial, mas run e snapshot não são criados na mesma transação de ciclo de vida.
- Fase 3: testes HTTP automatizados (com sessão stub explicitamente identificada) confirmaram anônimo 401, quote_viewer/operator 403, manager/admin 200 em leituras, CSRF ausente/inválido 403 e reautenticação ausente fail-closed. O fluxo real MFA/sessão/reautenticação não foi submetido a sessão legítima de ponta a ponta. Revisão encontrou que falhas de auditoria são ignoradas pelos handlers e falhas de CSRF/reautenticação retornam antes do audit; durabilidade e cobertura desses eventos permanecem pendentes.
- Fase 4: `go test ./...`, `go vet ./...`, regressões direcionadas de custos, frontend lint, 32 testes Vitest, TypeScript e build passaram. URLs de banco ficaram ausentes durante a suíte Go, portanto integrações PostgreSQL opt-in foram ignoradas e nenhum banco foi acessado. Não houve alteração de migrations/dados comerciais. A revisão visual e a autenticação administrativa real com MFA continuam pendentes; os problemas de auditoria identificados na Fase 3 foram documentados, sem correção de escopo nesta fase.
- Classificação final requisito a requisito e critério de encerramento: `docs/evidence/manufacturing-costs-final-checklist.md`. A Etapa 10.10.1 permanece parcialmente homologada até completar sessão/MFA e reautenticação reais, comprovar auditoria durável/cobertura das rejeições e realizar revisão visual autenticada.

## Etapa 10.10.2.1 — hardening de auditoria dos custos

O mecanismo continua sendo `admin_audit_events`/`AdminService.Audit`; não foi criado subsistema nem migration. A gravação de sucesso para perfil versionado e snapshot de custo é feita antes do commit na mesma transação do repositório. Eventos de leitura e recusas usam a infraestrutura existente fora da transação de consulta/mutação que falhou; quando esse registro falha, a resposta é genérica 503 e não afirma sucesso nem entrega o resultado de leitura. Eventos de segurança usam nomes fechados e contexto mínimo (ator/sessão autenticados, quando disponíveis, e IP parseado); tokens e detalhes de erro não são persistidos. Testes de handler são automatizados com repositórios de teste e não comprovam sessão/MFA real. O operador executou posteriormente os testes de atomicidade e concorrência PostgreSQL em `loja_3d_test` (PostgreSQL 17.6, migration 28 limpa), após corrigida a condição da falha induzida. A cobertura limita-se às rotas de custo; handlers gerais de produção ainda usam o helper best-effort anterior e exigem etapa própria.

## Etapa 10.10.2.2 — reautenticação administrativa

- A evidência continua vinculada à sessão existente, armazenada somente como hash, expira por TTL configurável e é consumida uma vez no endpoint sensível. A identidade e a sessão são revalidadas e bloqueadas na mesma transação, em ordem alinhada à desativação administrativa; admin requer prova TOTP/recovery, sessão ativa/não expirada, usuário ativo e nível MFA.
- O teste unitário confirma que a aplicação continua exigindo MFA e usa o TTL configurado. `TestAdminReauthenticationPostgreSQL` foi criado para cobrir casos temporais, vínculo de identidade/sessão, revogação, corrida em dois pools independentes e rollback após falha induzida de persistência, usando schema descartável estritamente em `loja_3d_test`.
- A compilação do teste e `go vet ./...` passaram localmente. A primeira execução pelo operador falhou somente ao preparar fixture expirada, por constraint `expires_at > created_at`; corrigida a fixture, a repetição passou em PostgreSQL 17.6/`loja_3d_test`, migration 28 limpa, incluindo concorrência em pools independentes e rollback de falha induzida. Sessão administrativa legítima com MFA e teste visual autenticado continuam pendentes. Evidências em `docs/evidence/manufacturing-costs-homologation.md`.

## Etapa 10.10.2.3 — MFA e sessão administrativa

O mecanismo ativo continua sendo Identity existente: senha, desafio, TOTP/código de recuperação e sessão persistida com nível `mfa`; não foi criado login paralelo. O handler seta cookie HTTP-only, SameSite Strict e Secure conforme ambiente. A sessão só nasce depois da validação/consumo da prova MFA. CSRF segue obrigatório nas mutações/logout e as operações sensíveis continuam consumindo evidência de reautenticação. Foi corrigida a distinção entre fator inexistente e falha de infraestrutura: apenas o primeiro permite setup; os demais falham fechados. Eventos de desafio/sucesso MFA são persistidos junto à transação correspondente. `TestAdminMFASessionPostgreSQL` passou em PostgreSQL 17.6, migration 28 limpa, exclusivamente em `loja_3d_test`, com schema efêmero removido. A validação de conta humana em navegador permanece pendente.

### Etapa 10.10.2.4 — homologação visual administrativa

Não foi possível iniciar inspeção autenticada: não havia navegador de automação acessível nem frontend/API escutando nas portas locais verificadas. Chrome em execução, por si só, não prova que há sessão administrativa MFA legítima, e nenhum dado de sessão foi acessado. Nenhum serviço foi iniciado, nenhuma tela capturada e nenhuma alteração de UI foi feita. Rotas de produção estão presentes no código; páginas frontend para os recursos de custos/rentabilidade não foram localizadas. O relatório e procedimento manual estão em `docs/evidence/production-visual-homologation.md`.

### Interface frontend do motor de custos — Etapa 10.10.2.4.1

O Next.js adiciona dashboard, perfis por impressora, snapshots por execução e rentabilidade sob `/admin/producao/custos*`, integrados ao `AdminShell`. Páginas Server Components carregam relatórios e recursos com o cookie administrativo existente; componentes Client cuidam de seleção, formulários e mutações. `production-api.ts` centraliza os DTOs e chamadas HTTP.

Mutações reutilizam `reauthenticateAdmin` da identidade existente e o CSRF da sessão. A prova de uso único fica somente em memória durante a operação e é enviada em `X-Reauthentication-Token`; autenticação, autorização e auditoria não são replicadas no frontend. O backend permanece responsável por RBAC, CSRF, reautenticação, versionamento e dados suficientes.

A UI não implementa fórmulas: apresenta breakdown, valores em centavos formatados, basis points e métricas entregues pela API. Analytics genérico é explicitamente rotulado como custo de material; relatórios específicos fornecem custo completo/margens. Gerar estimate persiste snapshot imutável. Não foram inventados endpoint de estimate sem persistência nem KPI agregado indisponível.

### Etapa 10.10.2.4.4 — homologação visual Playwright

A suíte read-only usa o storageState MFA pré-existente, validado sem renovação pelo global setup, e não inicia serviços nem cria registros. O inventário atual cobre 12 rotas estáticas, 2 dinâmicas via links reais e quatro viewports. A execução de 2026-11-19 UTC planejou 60 casos: 22 aprovados, 2 reprovados e 36 bloqueados. As reprovações de 820×1180 são overflow horizontal em histórico (`scrollWidth=899`) e detalhe de job (`scrollWidth=839`). Os bloqueios refletem telas de indisponibilidade da API/relatórios e falta de item real para abrir detalhe de execução. Capturas e relatórios ficam em diretórios locais ignorados; a matriz é `docs/evidence/production-visual-matrix.md`. A etapa não é considerada integralmente homologada.

### Etapa 10.10.2.4.3 — infraestrutura de homologação visual

O frontend inclui Playwright Test/Chromium, autenticação manual pela tela administrativa existente e um teste inicial, somente leitura, do dashboard de produção em 1440×1200. O helper não recebe nem lê senha/MFA, não chama APIs de sessão diretamente e persiste o estado com `browserContext.storageState()` fora do repositório, por padrão sob `%LOCALAPPDATA%\Formo3D\playwright`. O cookie HTTP-only da sessão é necessário ao dashboard SSR; o CSRF permanece no `sessionStorage` da aplicação e não é persistido pelo estado Playwright, pois o primeiro teste não executa mutações. Nenhum teste é inicializado via `webServer` e a ferramenta não inicia serviços. Relatórios, traces, screenshots e o estado de autenticação são dados administrativos locais; a matriz visual completa ainda depende de sessão MFA legítima e será tratada na etapa seguinte.

### Etapa 10.10.2.4.5 — correções responsivas e limite da homologação

As capturas anteriores atribuíram os dois overflows a constraints de CSS, sem evidência de regressão de componentes ou dados. Os filtros do histórico receberam tracks e controles com largura mínima zero e quebra responsiva; o resumo do detalhe de job passou a quebrar referências longas. A tabela de detalhe permanece em contêiner com rolagem interna, sem mascarar overflow da página.

A investigação de disponibilidade requer distinguir erro 401/403/500, configuração da API e ausência de registros. A rodada anterior observou estados visuais, não os status das consultas SSR; essa retomada evitou repetir consultas porque não podia provar que a API local estivesse ligada ao banco isolado. Assim, não atribuímos causa sem evidência e a homologação visual pós-correção permanece pendente até haver serviços ativos e fonte de dados autorizada. Nenhuma autenticação, autorização ou integração backend foi alterada.

# Webhook Inbox de pagamentos

A migration 000029 fornece `payment_webhook_inbox` e `payment_webhook_replay_keys`. O claim usa `FOR UPDATE SKIP LOCKED`, leases UUID e fencing; retries são limitados e dead-letter preserva o evento. O processor opt-in consulta o recurso autenticado no Mercado Pago e compartilha uma transação com a reconciliação financeira e conclusão da Inbox. Ele não é iniciado pela API nem habilitado automaticamente. `provider_updated_at` é a única versão temporal do snapshot; timestamps ausentes não são substituídos pelo relógio local. O fluxo não usa o payload do webhook para definir estado financeiro. A política de TTL de replay segue pendente. Evidências e limitações: [documentação da Inbox](payment-webhook-inbox.md).

