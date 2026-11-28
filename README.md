# Loja 3D

Storefront Lumé Studio para uma plataforma de objetos autorais produzidos por impressão 3D, integrado à API Go e ao catálogo PostgreSQL.

## Identidade Lumé Studio

O storefront público utiliza a linguagem **Editorial Luxury**: Cormorant Garamond e Inter via `next/font`, paleta marfim/grafite/dourado discreto, header transparente sobre a homepage e superfícies sólidas nas rotas internas. O painel administrativo mantém sua identidade Dark Tech independente.

Os assets editoriais são locais em `frontend/public/images`, evitando dependência de imagens remotas. O redesign não altera contratos da API, autenticação, carrinho, frete ou pagamentos.

## Otimização consultiva da produção

O painel `/admin/producao/otimizacao` compara FIFO, menor tempo, menor prazo, agrupamento por material/cor e uma estratégia combinada. O motor apenas recomenda e simula: não atribui impressoras, altera filas, reserva bobinas ou executa transições. Contratos, pontuação e limitações estão em [`docs/production-optimization.md`](docs/production-optimization.md).

## Pré-requisitos

- Node.js 22 ou superior e npm
- Go 1.25 ou superior
- Docker Desktop com Docker Compose v2
- Git

## Configuração

Na raiz do projeto, copie o arquivo de exemplo:

```powershell
Copy-Item .env.example .env
```

Use credenciais locais próprias em `.env`. O arquivo é ignorado pelo Git. Depois, crie a configuração pública do frontend:

```powershell
Copy-Item .env.example frontend/.env.local
```

O Next.js usa `API_URL` nos Server Components e `NEXT_PUBLIC_API_URL` nas consultas do carrinho no navegador. As URLs não contêm credenciais.

## PostgreSQL

Suba o banco e confira o healthcheck:

```powershell
docker compose up -d postgres
docker compose ps
```

Os dados são preservados no volume nomeado `postgres_data`. O startup da API não altera o schema; migrations são executadas explicitamente pelo comando independente documentado abaixo.

Para interromper o serviço, execute `docker compose down`. Adicionar `-v` também remove o volume e todos os dados locais.

## Backend

O módulo usa provisoriamente `example.com/loja-3d/backend`. Troque esse caminho quando existir um repositório remoto definitivo.

Em outro terminal:

```powershell
Set-Location backend
$env:HTTP_PORT = "8080"
$env:FRONTEND_ORIGIN = "http://localhost:3000"
$env:DATABASE_URL = "postgres://loja_3d:change_me_for_local_development@localhost:5432/loja_3d?sslmode=disable"
$env:DB_MAX_CONNS = "10"
$env:DB_MIN_CONNS = "2"
$env:DB_CONNECT_TIMEOUT = "5s"
go run ./cmd/api
```

A API valida a configuração, inicializa um pool `pgxpool`, confirma a conexão com `Ping` e fecha o pool durante o encerramento do processo. Credenciais e a URL de conexão não são registradas em logs.

Para uploads de orçamento, configure `R2_ACCOUNT_ID`, `R2_BUCKET`, `R2_ACCESS_KEY_ID` e `R2_SECRET_ACCESS_KEY` somente no ambiente da API. O bucket privado deve permitir CORS `PUT` de `http://localhost:3000` com os headers `Content-Type`, `x-amz-meta-sha256` e `x-amz-checksum-sha256`, expondo `ETag` e `x-amz-checksum-sha256`. Sem essas variáveis, a API inicia, mas o upload fica indisponível.

### Administrador local

Depois de aplicar as migrations, crie o primeiro administrador em um terminal interativo. Em homologação, defina `APP_ENV=homologation` e use somente o `DATABASE_URL` provisionado para o banco isolado: o CLI valida loopback, porta `5433`, banco `loja_3d_test`, usuário `formo3d_test` e rejeita hosts ou overrides de conexão incompatíveis antes de solicitar dados ou abrir o pool. A validação não altera o comportamento de desenvolvimento e produção.

```powershell
$env:ADMIN_BOOTSTRAP_ENABLED = "true"
try {
  go run ./cmd/admin bootstrap
} finally {
  $env:ADMIN_BOOTSTRAP_ENABLED = "false"
}
```

O comando solicita e-mail, nome e confirmação de senha sem ecoá-la. Ele exige ao menos 12 caracteres, terminal interativo, autorização explícita e banco sem nenhum usuário interno. Após a primeira conta, o bootstrap fica permanentemente bloqueado. No primeiro login, o fluxo normal exige configurar e confirmar TOTP antes de emitir sessão. Inicie a API com `APP_ENV=production` em produção para exigir cookie Secure. O painel fica em `http://localhost:3000/admin/login`.

Administradores autenticados podem gerenciar contas pelos endpoints `/api/v1/admin/users`. Toda mutação exige `X-CSRF-Token`; reset de senha, bloqueio e revogação encerram sessões conforme documentado em `docs/access-operations.md`.

Com uma sessão administrativa e MFA válidos, acesse `http://localhost:3000/admin/usuarios`. A interface reutiliza os endpoints, RBAC, CSRF e reautenticação existentes; não cria outro sistema de autenticação. Consulte `docs/admin-user-management.md` para operações, permissões e limitações.

### Migrations

Com o PostgreSQL ativo, execute a partir de `backend`:

```powershell
$env:DATABASE_URL = "postgres://loja_3d:change_me_for_local_development@localhost:5432/loja_3d?sslmode=disable"
go run ./cmd/migrate up
go run ./cmd/migrate version
```

`down` desfaz uma migration por padrão. Também aceita um número explícito de etapas:

```powershell
go run ./cmd/migrate down
go run ./cmd/migrate down 2
```

O comando procura os arquivos em `backend/migrations`. Para execução a partir de outro diretório, configure `MIGRATIONS_PATH` com uma URL `file://` adequada. Migrations nunca são aplicadas automaticamente durante o startup da API.

#### Banco descartável de integração PostgreSQL

O banco de integração é diferente do banco de homologação `loja_3d_test`, que contém seeds e não é descartável. O provisionamento do role dedicado `formo3d_integration_test` e database `loja_3d_integration_test` deve ser feito manualmente no cluster confirmado pelo operador, sem credenciais comerciais. A URL não comprova isolamento de container/volume; isso permanece uma decisão operacional. Não há criação automática de database.

Disponibilize somente `TEST_DATABASE_URL` no processo PowerShell, por um segredo local aprovado, apontando para `127.0.0.1:5433/loja_3d_integration_test`. Não use `DATABASE_URL` como fallback. A partir de `backend`, valide primeiro a identidade e o estado; apenas se `status` informar `migration_version=none`, aplique as migrations oficiais:

```powershell
go run ./cmd/integration-db status
# Confira database, user, PostgreSQL 17.x e migration_version=none.
go run ./cmd/integration-db migrate
go run ./cmd/integration-db status
```

O comando `migrate` falha fechado se a base não estiver vazia, usa apenas `TEST_DATABASE_URL`, não cria databases nem executa `down`. Os testes comuns não executam migrations; o helper `internal/testsupport/postgres` valida host, porta, database, usuário e identidade efetiva antes dos fixtures. Até a revisão dos testes legados estar concluída, não execute a suíte PostgreSQL geral contra este database. Veja `docs/evidence/postgres-integration-test-isolation.md`.

### Catálogo demonstrativo

Após aplicar as migrations, carregue o seed separado:

```powershell
Get-Content -Raw seeds/development.sql | psql $env:DATABASE_URL
```

O seed contém produtos fictícios e não deve ser usado como catálogo de produção.

Teste o endpoint:

```powershell
Invoke-RestMethod http://localhost:8080/api/v1/health
```

Resposta esperada:

```json
{
  "status": "ok",
  "service": "loja-3d-api"
}
```

Readiness do PostgreSQL:

```powershell
Invoke-RestMethod http://localhost:8080/api/v1/ready
```

Resposta com o banco disponível:

```json
{
  "status": "ready",
  "database": "connected"
}
```

`/api/v1/health` verifica somente o processo HTTP e continua respondendo 200 quando o banco está indisponível. `/api/v1/ready` executa um `Ping` com timeout e retorna 503 sem expor detalhes internos quando o PostgreSQL não pode ser alcançado.

API pública do catálogo:

```text
GET /api/v1/products
GET /api/v1/products/{slug}
GET /api/v1/categories
```

`/products` aceita `category`, `search`, `color`, `min_price`, `max_price`, `sort`, `page` e `limit`. Preços são representados em centavos. O contrato completo e as diferenças para os mocks do Next.js estão em `docs/api-products.md`.

## Frontend

Em outro terminal:

```powershell
Set-Location frontend
npm install
npm run dev
```

Acesse http://localhost:3000. O frontend possui as rotas:

- `/`: home Hybrid Premium;
- `/produtos` e `/produtos/[slug]`: catálogo PostgreSQL, filtros, paginação e variantes;
- `/personalizados`: simulação visual de orçamento, sem upload;
- `/carrinho`: IDs persistidos em `localStorage`, com produto e preço revalidados na API;
- `/checkout`: protótipo sem coleta de dados sensíveis ou pagamento;
- `/acompanhar-pedido`: timeline com pedido fictício;
- `/sobre`: apresentação provisória da marca.

O frontend consome `/api/v1/products`, `/api/v1/products/{slug}` e `/api/v1/categories`. Inicie PostgreSQL, API e frontend para navegar pelo catálogo.

## Testes e verificações

Backend:

```powershell
Set-Location backend
go test ./...
go vet ./...
```

Os testes PostgreSQL são habilitados somente quando `TEST_DATABASE_URL` estiver definido. Use um banco descartável, já migrado, cujo nome termine em `_test`; nunca reutilize o `DATABASE_URL` de desenvolvimento:

```powershell
$env:TEST_DATABASE_URL = "postgres://loja_3d:change_me_for_local_development@localhost:5432/loja_3d_test?sslmode=disable"
go test ./internal/infrastructure/postgres -run TestNewPoolIntegration -v
```

Frontend:

```powershell
Set-Location frontend
npm run lint
npm test
npm run build
```

Compose:

```powershell
docker compose config
```

## Organização

- `frontend/src/app`: App Router, metadata e oito experiências públicas.
- `frontend/src/components`: layout, catálogo, detalhe, orçamento, carrinho e componentes de UI.
- `frontend/src/data`: mocks legados preservados como referência, fora do fluxo comercial atual.
- `frontend/src/types`: modelos da API, variantes, paginação e carrinho.
- `frontend/src/lib`: configuração e utilitários internos.
- `frontend/src/services`: cliente HTTP tipado, mapeadores do catálogo e health check.
- `backend/cmd/api`: ponto de entrada e ciclo de vida do servidor HTTP.
- `backend/cmd/migrate`: comando independente para `up`, `down` e `version`.

- `backend/internal/http`: roteamento, handlers e middleware CORS.
- `backend/internal/domain/catalog`: entidades e regras do catálogo.
- `backend/internal/application/catalog`: casos de uso e porta do repositório.
- `backend/internal/infrastructure/postgres`: configuração, pool e readiness do PostgreSQL.
- `backend/migrations`: migrations SQL reversíveis.

## Limites do protótipo

Não há autenticação, pagamento, frete, envio de formulário, upload, reserva de estoque ou consulta real de pedidos. O catálogo é real no banco local; checkout e orçamento continuam protótipos. URLs externas de imagens exigirão allowlist quando o object storage for definido.

### Custos de fabricação no painel

As rotas administrativas `/admin/producao/custos`, `/custos/impressoras`, `/custos/execucoes` e `/custos/rentabilidade` apresentam parâmetros versionados, snapshots e relatórios do motor de fabricação. Alterações reutilizam a sessão MFA, CSRF e reautenticação atuais. Confira contratos, semântica imutável e limitações em [`docs/manufacturing-costs-frontend.md`](docs/manufacturing-costs-frontend.md).

### Homologação visual Playwright (manual MFA)

O Playwright usa Chromium instalado e não inicia serviços automaticamente. Com frontend/API já disponíveis, execute `cd frontend; npm run test:e2e:auth` e conclua o login e o MFA manualmente na janela aberta. A sessão é salva pelo `storageState` em `%LOCALAPPDATA%\Formo3D\playwright\admin.json` (fora do repositório); nunca compartilhe esse arquivo. Depois execute `npm run test:e2e`. O teste inicial é somente leitura e cobre `/admin/producao` em 1440×1200. `PW_BASE_URL`, `PW_AUTH_STATE` e `PW_SCREENSHOT_PATH` permitem configurar origem e caminhos; não inclua credenciais na URL. Screenshot e relatórios podem conter dados administrativos e permanecem locais/ignorados pelo Git. Instruções detalhadas em `docs/evidence/playwright-setup.md`.

## Propostas de orçamento

Após autenticar em `/admin/login`, abra `/admin/orcamentos/{reference}`. Um administrador pode iniciar a análise, salvar a composição em centavos e enviar a proposta. O envio exige todos os anexos em estado `clean`; não libera download dos arquivos.

Endpoints protegidos:

- `POST /api/v1/admin/quotes/{reference}/analysis`
- `PUT /api/v1/admin/quotes/{reference}/pricing`
- `POST /api/v1/admin/quotes/{reference}/proposal`
- `POST /api/v1/admin/quotes/expire`

As requisições mutáveis exigem o cookie de sessão e `X-CSRF-Token`. A migration `000011_create_quote_proposals` é aplicada com o comando independente já documentado. E-mail ainda não é enviado: a proposta fica registrada como `not_configured` até a configuração de um provedor.

## Área do cliente, senha e MFA

Aplique a migration 23 antes de habilitar os novos fluxos. Configure `AUTH_MFA_ENCRYPTION_KEY` com exatamente 32 bytes aleatórios em Base64 e mantenha a chave fora do Git. `AUTH_MFA_KEY_VERSION` começa em `1`. Sem uma chave válida, autenticação por senha/MFA falha fechada; em produção a API não inicia.

Administradores entram em `/admin/login` com senha e obrigatoriamente concluem TOTP. No primeiro acesso, a tela apresenta o QR e entrega os códigos de recuperação uma única vez. Clientes podem usar `/cadastro`, `/login`, `/esqueci-minha-senha`, `/redefinir-senha`, `/verificar-email` e `/minha-conta/seguranca`.

O magic link existente permanece disponível para clientes sem MFA. O adaptador de e-mail de desenvolvimento não entrega mensagens nem imprime tokens: cadastro, verificação e recuperação reais exigem um provedor transacional configurado. Consulte `docs/authentication-mfa.md` para política, endpoints, rotação de chave e pendências operacionais.

### Worker de e-mail transacional

A migration 25 adiciona uma outbox cifrada. Configure as variáveis `EMAIL_*` e `RESEND_*` descritas em `docs/transactional-email.md`. Com `EMAIL_DELIVERY_ENABLED=false`, nenhuma mensagem externa é enviada. Após verificar domínio, remetente e credenciais em ambiente autorizado:

```powershell
cd backend
go run ./cmd/email-worker
```

O worker é independente da API; reiniciar a API não perde mensagens pendentes. A rota interna de webhook é `POST /api/v1/webhooks/resend`, mas não deve ser publicada sem proxy HTTPS dedicado e segredo Svix configurado.

Configure o adaptador local somente durante desenvolvimento:

```dotenv
APP_ENV=development
EMAIL_PROVIDER=development
FRONTEND_ORIGIN=http://localhost:3000
```

Em `/minha-conta`, informe o e-mail usado na solicitação. O adaptador local não entrega mensagens e não registra o link ou token nos logs. Portanto, o login real exige um provedor transacional. `EMAIL_PROVIDER=development` é ignorado quando `APP_ENV=production`.

Endpoints:

- `POST /api/v1/customer/magic-links`
- `POST /api/v1/customer/magic-links/verify`
- `DELETE /api/v1/customer/session`
- `GET /api/v1/customer/profile`
- `GET /api/v1/customer/quotes`
- `GET /api/v1/customer/quotes/{reference}`
- `POST /api/v1/customer/quotes/{reference}/decision`

As páginas protegidas ficam em `/minha-conta/orcamentos` e `/minha-conta/orcamentos/{reference}`. Aceite, recusa e logout exigem `X-CSRF-Token`. Para produção ainda é necessário implementar um provedor real de e-mail e substituir o adaptador indisponível.

## Conversão de proposta aprovada em pedido

Depois que o cliente aceita a versão mais recente de uma proposta, a tela do orçamento disponibiliza “Converter em pedido”. A operação usa:

```http
POST /api/v1/customer/quotes/{reference}/convert
Cookie: loja3d_customer_session=...
X-CSRF-Token: ...
```

Resposta inicial ou idempotente:

```json
{
  "data": {
    "reference": "PED-...",
    "status": "pending_payment"
  }
}
```

O pedido apenas registra a obrigação comercial aprovada. Checkout, pagamento, frete, estoque e produção não são iniciados nesta etapa. A estrutura necessária é aplicada pela migration `000013_add_quote_order_snapshots`.

## Checkout

O checkout de catálogo revalida o carrinho no backend e aceita somente IDs de variantes e quantidades. Endpoints principais:

- `POST /api/v1/customer/cart/validate`
- `GET|POST /api/v1/customer/addresses`
- `POST /api/v1/customer/orders/catalog`
- `PUT /api/v1/customer/orders/{reference}/delivery-address`
- `POST /api/v1/customer/orders/{reference}/prepare-payment`
- `GET /api/v1/customer/orders`
- `GET /api/v1/customer/orders/{reference}`

`POST /orders/catalog` exige `Idempotency-Key`, sessão do cliente e CSRF. Pedidos que precisam de frete permanecem em `awaiting_shipping_quote`; nenhum preço de entrega é simulado. As páginas ficam em `/checkout`, `/checkout/confirmacao`, `/minha-conta/pedidos` e `/minha-conta/pedidos/{reference}`.

## Cotação de frete — Melhor Envio

Configure no `.env` um token do sandbox, `MELHOR_ENVIO_USER_AGENT` com nome e e-mail técnico e o CEP de origem. A API usa `MELHOR_ENVIO_BASE_URL=https://sandbox.melhorenvio.com.br` por padrão de desenvolvimento.

- `POST /api/v1/customer/orders/{reference}/shipping-quotes`: consulta ou reaproveita modalidades ainda válidas.
- `POST /api/v1/customer/orders/{reference}/shipping-selection`: seleciona uma cotação pertencente ao pedido e preserva seu snapshot.
- `PUT /api/v1/admin/orders/{reference}/packages`: registra peso e dimensões finais de pedidos personalizados.

As três operações exigem sessão e CSRF; as duas primeiras exigem propriedade do pedido. Para aplicar a estrutura: `cd backend`, `go run ./cmd/migrate up` e `go run ./cmd/migrate version`. Sem token configurado, a API continua iniciando, mas a cotação retorna HTTP 503 e nenhum valor fictício é usado.

## Pagamento PIX com Mercado Pago

Configure `MERCADO_PAGO_ENVIRONMENT=sandbox`, o access token e a assinatura secreta do webhook de teste. Credenciais de produção possuem variáveis separadas e não devem ser copiadas para arquivos versionados.

Quando as credenciais do provedor estiverem configuradas, `MERCADO_PAGO_WEBHOOK_SIGNATURE_TOLERANCE` também é obrigatória e deve conter uma duração Go positiva (por exemplo, formato `30s` ou `2m`). Não há valor padrão: escolha a janela somente após validar a política operacional de retries e sincronização de relógio do webhook Orders.

- `POST /api/v1/customer/orders/{reference}/payments/pix`: cria ou recupera a tentativa PIX idempotente.
- `GET /api/v1/customer/orders/{reference}/payment`: consulta o estado financeiro persistido.
- `POST /api/v1/webhooks/mercado-pago?data.id={order_id}`: recebe notificações assinadas do tópico `order`.

Cadastre a URL pública HTTPS do último endpoint no painel do Mercado Pago para o tópico de Orders. O webhook consulta a order diretamente no provedor antes de confirmar o pedido. Sem credenciais configuradas, a API inicia normalmente e a criação de PIX retorna HTTP 503.

## Pagamento com cartão

Copie `NEXT_PUBLIC_MERCADO_PAGO_PUBLIC_KEY` para `frontend/.env.local` usando a Public Key do mesmo ambiente do Access Token. O frontend carrega o MercadoPago.js v2 oficial e o Card Payment Brick consulta as modalidades e parcelas. PAN e CVV permanecem nos Secure Fields; a API recebe somente token efêmero, método, parcelas e identificação do pagador.

- `POST /api/v1/customer/orders/{reference}/payments/card`: cria a tentativa com sessão, CSRF e `Idempotency-Key`.
- Quando o provedor exige 3DS, a resposta contém `RequiresAction` e uma URL HTTPS validada do domínio Mercado Pago.
- O webhook de Orders continua sendo a única confirmação assíncrona que muda o pedido para confirmado.

Aplique a migration 17 com `cd backend` e `go run ./cmd/migrate up`. Use Public Key e Access Token de teste da mesma aplicação e nunca coloque o Access Token em uma variável `NEXT_PUBLIC_*`.

## Proxy temporário do webhook

Para uma validação externa autorizada, mantenha a API em `127.0.0.1:8080` e execute `go run ./cmd/webhook-proxy` no diretório `backend`. O proxy escuta em `:8090` e só encaminha `POST /api/v1/webhooks/mercado-pago`; todas as demais rotas ficam bloqueadas. Aponte o túnel HTTPS exclusivamente para a porta 8090. O procedimento e os testes de bloqueio estão em `docs/mercado-pago-webhook-proxy.md`. O projeto nunca abre o túnel automaticamente.

## Perímetro administrativo Zero Trust

O ambiente preparado separa o ingresso público (`127.0.0.1:8081`) do administrativo (`127.0.0.1:8082`). Com API e Next.js em execução, configure `ZERO_TRUST_LOCAL_TOKEN` com ao menos 24 caracteres e inicie `go run ./cmd/access-gateway` em `backend`. Em desenvolvimento, o token testa a segunda entrada local; ele é proibido em produção, onde o hostname administrativo deve estar integralmente protegido pelo Cloudflare Access.

No deployment dividido, mantenha `API_URL=http://127.0.0.1:8080` para Server Components e deixe `NEXT_PUBLIC_API_URL` vazio para chamadas same-origin. O domínio público não encaminha `/admin*` nem `/api/v1/admin*`. O domínio administrativo não encaminha loja, cliente ou webhook. Consulte `docs/admin-zero-trust-architecture.md` e `docs/admin-zero-trust-deployment.md`; `infra/cloudflared/config.yml.example` é apenas referência e não contém credenciais nem inicia um Tunnel.

## Catálogos editoriais administráveis

Aplique a migration 18 com `cd backend` e `go run ./cmd/migrate up`. Administradores com role `admin` gerenciam as edições em `/admin/catalogos`; todas as mutações exigem o cookie de sessão e `X-CSRF-Token`.

API pública:

- `GET /api/v1/editorial-catalogs`
- `GET /api/v1/editorial-catalogs/{slug}`

API administrativa:

- `GET|POST /api/v1/admin/catalogs`
- `GET|PUT /api/v1/admin/catalogs/{id}`
- `POST|PUT /api/v1/admin/catalogs/{id}/products`
- `DELETE /api/v1/admin/catalogs/{id}/products/{productID}?expected_version={version}`
- `POST /api/v1/admin/catalogs/{id}/publish`
- `POST /api/v1/admin/catalogs/{id}/unpublish`

Somente catálogos publicados e com produtos atualmente comercializáveis aparecem em `/catalogo`. Preço, estoque e dados do produto nunca são copiados para as tabelas editoriais.

## Painel de produção

Com as migrations 19 a 22 aplicadas, a API e o frontend em execução e uma sessão administrativa com MFA válida, acesse `/admin/producao`. As páginas de impressoras e materiais ficam em `/admin/producao/impressoras` e `/admin/producao/materiais`.

As ações usam os endpoints administrativos existentes, exigem CSRF e respeitam o RBAC do backend: `admin` e `production_manager` gerenciam recursos e todo o fluxo; `production_operator` executa somente as operações autorizadas. Consulte `docs/production-api.md` para contratos e limitações atuais dos DTOs.

### Planejamento operacional

O dashboard de produção usa agregações globais do PostgreSQL. A visão `/admin/producao/planejamento` apresenta risco, previsão, capacidade das impressoras e necessidade conhecida de material sem alterar a fila ou reservar estoque. Os endpoints de planejamento são somente leitura e aceitam as mesmas roles de consulta da produção. Estimativas históricas usam a mediana dos últimos 90 dias e informam explicitamente quando os dados são insuficientes.

### Gestão técnica de produção

A migration 26 adiciona especificações versionadas, configuração instalada e histórico de bobinas sem preencher capacidades desconhecidas. Aplique com `cd backend` e `go run ./cmd/migrate up`. No painel, use `/admin/producao/impressoras`, `/admin/producao/materiais` e `/admin/producao/compatibilidade`.

`admin` e `production_manager` alteram dados técnicos; `production_operator` possui consulta operacional. Todas as mutações exigem CSRF e preservam a autenticação MFA existente. Consulte `docs/printer-technical-specifications.md`, `docs/material-compatibility.md` e `docs/production-api.md`.

### Monitoramento Bambu Lab

Aplique a migration 27, configure `BAMBU_LAN_ENCRYPTION_KEY` e cadastre a conexão LAN no painel. Inicie com `cd backend` e `go run ./cmd/printer-monitor`. A integração exige IP privado e pinagem SHA-256 do certificado e não publica comandos. Consulte `docs/bambulab-integration.md` e `docs/printer-monitoring.md`.

### Homologação visual administrativa (Etapa 10.10.2.4.4)

Com frontend/API já ativos e sessão administrativa MFA legítima salva pelo fluxo manual, execute em `frontend`: `npm run test:e2e:visual`. O comando não inicia serviços nem faz mutações. A rodada mais recente cobriu 12 rotas estáticas, 2 dinâmicas e quatro resoluções: 22 aprovadas, 2 reprovadas por overflow em tablet e 36 bloqueadas por indisponibilidade ou ausência de dados reais. Capturas/relatório locais ficam em `frontend/test-results/visual-homologation/etapa-10.10.2.4.4/` e `frontend/playwright-report/visual-homologation-10.10.2.4.4/`. Consulte `docs/evidence/production-visual-homologation.md`; essa rodada não encerra a homologação visual.

#### Correção responsiva (Etapa 10.10.2.4.5)

Os dois overflows registrados em tablet foram corrigidos em CSS (filtros do histórico e resumo do detalhe de job); lint, Vitest (12 arquivos/37 testes), TypeScript e build passaram. A revalidação Playwright autenticada ficou pendente porque os serviços locais não estavam escutando e não se confirmou que a API estivesse conectada a banco isolado. Nenhum serviço foi iniciado e nenhuma consulta à API/banco foi feita nesta retomada. As capturas antigas foram preservadas; não houve nova captura. Status e causa das páginas anteriormente indisponíveis seguem sem determinação até uma execução com fonte de dados segura. Detalhes: `docs/evidence/production-visual-homologation.md`.

