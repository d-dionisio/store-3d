# Etapa 6.1.2 — Preparação das conexões PostgreSQL

Status desta preparação: **bloqueada; nenhum DSN foi carregado nem conexão PostgreSQL aberta**.

## Contratos encontrados no código

| Processo | Variável | Role que o código exige | Destino permitido em homologação |
|---|---|---|---|
| API geral | `DATABASE_URL` | `formo3d_api` | `127.0.0.1:5434/formo3d_privilege_test` |
| Comandos de pagamento da API | `PAYMENT_API_DATABASE_URL` | `formo3d_payment_api` | `127.0.0.1:5434/formo3d_privilege_test` |
| Recepção de webhook | `WEBHOOK_INGRESS_DATABASE_URL` | `formo3d_webhook_ingress` | `127.0.0.1:5434/formo3d_privilege_test` |
| Payment Worker | `PAYMENT_WORKER_DATABASE_URL` | `formo3d_payment_worker` | `127.0.0.1:5434/formo3d_privilege_test` |
| Email Worker | `EMAIL_WORKER_DATABASE_URL` | `formo3d_email_worker` | `127.0.0.1:5434/formo3d_privilege_test` |
| TestSupport PostgreSQL | `TEST_DATABASE_URL` | `formo3d_integration_test` (fixo no código) | **Somente** `127.0.0.1:5433/loja_3d_integration_test` (fixo no código) |

Os cinco DSNs de runtime são carregados explicitamente, sem fallback entre
variáveis. A API exige os três DSNs e confere que apontem ao mesmo endpoint,
com roles distintas. Os workers leem apenas suas próprias variáveis. A
identidade efetiva é conferida após conectar.

## Bloqueio de compatibilidade do TestSupport

`internal/testsupport/postgres/config.go` fixa host, porta, database e usuário
de `TEST_DATABASE_URL` para `127.0.0.1:5433`, `loja_3d_integration_test` e
`formo3d_integration_test`. Logo, **não existe hoje um valor de
`TEST_DATABASE_URL` que satisfaça simultaneamente esse guard e o escopo desta
homologação**, que proíbe `loja_3d_integration_test` e exige
`formo3d_privilege_test:5434`.

Além disso, `CreateSchema` cria schema UUID e `ApplyOfficialMigrations` executa
o conjunto oficial de DDL nesse schema. Isso demanda privilégios de criação e
migração; as identidades runtime são intencionalmente sem privilégios de DDL.
Portanto, não se deve apontar `TEST_DATABASE_URL` a uma identidade runtime nem
afrouxar seu guard para fazê-lo passar. A solução requer desenho aprovado de
um harness de testes no database descartável, com identidade de setup/migração
separada das identidades runtime usadas pelos testes de aceitação.

Os testes em `privilege_acceptance_integration_test.go` seguem outro contrato:
usam DSNs `PRIVILEGE_TEST_*_DATABASE_URL` por identidade. O DSN
`PRIVILEGE_TEST_SETUP_DATABASE_URL` é usado pelo harness para preparar fixtures
no banco descartável; não é uma credencial de serviço/runtime. Esses testes
não resolvem o contrato de `TEST_DATABASE_URL` dos demais testes de repositório.

## Privilégios exigidos pelos testes

| Grupo | Necessidade identificada estaticamente | Situação para o banco de privilégio |
|---|---|---|
| TestSupport compartilhado | `CREATE SCHEMA`, DDL completo das migrations e DML de fixtures; pools adicionais no mesmo schema para concorrência | Incompatível com roles runtime sem DDL e com o destino hardcoded atual |
| Testes de aceitação de privilégios | Conexões separadas por role para verificar grants e executar cenários; uma conexão setup separada prepara fixtures no database descartável | Contrato próprio `PRIVILEGE_TEST_*`; precisa de DSNs locais e inspeção runtime ainda não feita |
| Testes unitários de parser/guards | Nenhuma conexão PostgreSQL | Podem ser executados agora |

O TestSupport não usa `DATABASE_URL` como fallback. `cmd/integration-db` também
usa `TEST_DATABASE_URL` explicitamente. Testes unitários contêm DSNs sintéticos
para verificar rejeições; isso não abre conexões. Os testes de aceitação usam
`formo3d_privilege_admin` apenas no DSN de setup/fixture (`PRIVILEGE_TEST_SETUP_DATABASE_URL`), nunca como identidade de runtime. Não usar
`formo3d_test` ou `formo3d_privilege_admin` em qualquer DSN de serviço.

## Disponibilidade observada nesta preparação

No ambiente PowerShell consultado, todas as seis variáveis estavam ausentes
nos escopos de processo, usuário e máquina. Seus valores não foram lidos nem
exibidos. A tentativa anterior de consultar o Docker Engine retornou acesso
negado no named pipe; nesta etapa não foi feita nova tentativa de contornar
essa permissão. Assim, database, versão PostgreSQL, migration, roles e
identidades efetivas não foram confirmados em runtime nesta execução. Os dados
de PostgreSQL 17.6/migration 31 fornecidos no contexto são evidência do
operador, não uma verificação repetida aqui.

## Configuração local segura no PowerShell

Quando o harness e a identidade de teste forem aprovados e as credenciais
forem provisionadas pelo operador, carregar DSNs **somente no processo
PowerShell temporário**, obtidos diretamente do cofre local aprovado. Não usar
`setx`, `$PROFILE`, `.env`, argumentos de linha de comando ou arquivos do
repositório. Não colar valores em comandos que sejam salvos no histórico.

Após atribuir os DSNs a partir do cofre, verificar somente presença:

```powershell
$names = @(
  'TEST_DATABASE_URL', 'DATABASE_URL', 'PAYMENT_API_DATABASE_URL',
  'WEBHOOK_INGRESS_DATABASE_URL', 'PAYMENT_WORKER_DATABASE_URL',
  'EMAIL_WORKER_DATABASE_URL'
)
$names | ForEach-Object {
  [pscustomobject]@{
    Name = $_
    Set  = -not [string]::IsNullOrWhiteSpace([Environment]::GetEnvironmentVariable($_, 'Process'))
  }
}
```

Não executar essa preparação antes de resolver a incompatibilidade do
TestSupport. Depois da homologação, limpar somente o ambiente do processo:

```powershell
$names | ForEach-Object { Remove-Item -LiteralPath "Env:$_" -ErrorAction SilentlyContinue }
```

As variáveis de processo também ficam disponíveis aos processos filhos
iniciados nesse PowerShell. Usar uma janela dedicada, não iniciar serviços
além do escopo autorizado e encerrá-la ao terminar.

## Validações estáticas

Comandos direcionados (não conectam ao PostgreSQL):

```powershell
go test ./internal/testsupport/postgres -run '^(TestParseURL|TestValidateEffectiveDestinationFallbacks|TestConfigFromLookupRequiresTestURLAndNeverFallsBack|TestConfigFromEnvWithSearchPath|TestValidateIdentity|TestNewFixtureIDIsUniqueUUID)$' -count=1 -v
go test ./internal/infrastructure/postgres -run '^(TestLoadConfigRequiresDatabaseURL|TestValidateHomologationPoolConfig|TestLoadConfigRejectsInvalidValues|TestLoadConfigRejectsMinGreaterThanMax|TestLoadConfigUsesConfiguredValues|TestValidateHomologationDatabaseURL|TestLoadConfigFromLookupUsesOnlyNamedDSN|TestValidateRuntimePoolConfigRequiresProcessIdentityAndExpectedEnvironment|TestRuntimeRoleAllowlistExcludesAdministrativeAndFallbackIdentities|TestVerifyRuntimeIdentityChecksEffectiveDatabaseRoleAndVersion|TestVerifyRuntimeIdentityAcceptsOnlyExplicitHomologationTuples)$' -count=1 -v
go test ./cmd/api -run '^TestLoadAPIDatabases' -count=1 -v
go test ./cmd/payment-worker -run '^Test(LoadWorkerConfig|VerifyDatabaseIdentity)' -count=1 -v
go test ./cmd/email-worker -run '^(TestEmailWorkerDatabaseConfigurationHasNoFallback|TestPrepareWorkerDatabaseHomologationGuard|TestVerifyWorkerDatabaseIdentity)$' -count=1 -v
```

Esses testes provam parsing, allowlists e ausência de fallback no código; não
provam autenticação, ACLs ou identidade efetiva do PostgreSQL provisionado.

## Pendências para liberar a Etapa 6.1

1. Definir e aprovar harness que aplique migrations/fixtures no database
   descartável sem reutilizar uma identidade runtime e sem tocar nos databases
   compartilhados.
2. Resolver explicitamente o contrato de `TEST_DATABASE_URL` (ou substituir
   TestSupport por configuração segregada de setup e runtime com guards
   específicos).
3. Disponibilizar os seis DSNs via cofre local; os cinco de runtime devem usar
   as roles da tabela e o destino `127.0.0.1:5434/formo3d_privilege_test`.
4. Restaurar acesso autorizado ao Docker Engine e confirmar container,
   PostgreSQL 17.x e migration 31 limpa.
5. Fazer verificação read-only de identidade e roles com cada DSN antes dos
   testes; não registrar DSNs ou senhas.

Até resolver esses pontos, não executar testes de integração nem declarar a
homologação pronta.
