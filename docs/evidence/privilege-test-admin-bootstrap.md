# Bootstrap administrativo do privilege-test

O primeiro administrador das jornadas HTTP de identidade é criado somente no
database descartável `formo3d_privilege_test`, por `SetupManager` após
`privilegetest.Open` validar todas as conexões, PostgreSQL 17.6 e migration 31
limpa. O bootstrap revalida `current_database()`, `current_user`, `session_user`,
versão e `search_path` dentro da transação e exige a identidade exclusiva de
setup `formo3d_privilege_admin`.

O email sintético incorpora o UUID da execução (`example.invalid`); o UUID do
administrador é emitido e rastreado pelo `Run`. Uma trava advisory transacional
compatível com o caminho one-shot legado serializa a operação. O bootstrap só
insere se `admin_users` estiver vazio, cria a conta como `admin` com hash Argon2
de uma senha aleatória em memória e grava `admin.bootstrap` com o UUID da
execução em metadados. Conta e evidência são confirmadas na mesma transação.
Nenhuma sessão, fator MFA, cookie ou token é criado por SQL.

Após o commit, a jornada usa o router de aplicação `NewRootHandler` no loopback:
login por senha, enrollment MFA inicial via challenge real, TOTP, cookie/CSRF
emitidos pelo handler, leitura protegida para verificar RBAC, reautenticação
com recovery code de uso único, mutação protegida por reautenticação e logout.
O pool `formo3d_api` executa os handlers; o pool de setup não é passado aos
serviços de runtime. O pool `formo3d_integration_test` apenas verifica usuário,
MFA, sessão revogada e auditoria. Relatórios recebem somente UUID e resultados
booleanos sanitizados.

O processo é deliberadamente one-shot por database. Se a transação inicial
falhar, ela é revertida. Se o commit ocorrer e qualquer parte HTTP/readback
falhar, o harness deve marcar a execução como BLOCKED e descartar o database
inteiro por meio do fluxo explicitamente autorizado de descarte; não se deve
tentar apagar administrador, sessão, MFA ou auditoria isoladamente. Reexecutar
no mesmo database é recusado quando já existe qualquer administrador.

O teste `TestPrivilegeAdminBootstrapHTTPJourneyPostgreSQL` usa exclusivamente
as oito variáveis `PRIVILEGE_TEST_*_DATABASE_URL`, o UUID da execução e a chave
MFA sintética fixa do harness. Sem essa configuração, ele SKIPa quando executado
fora do executor; portanto, um SKIP nunca representa homologação aprovada. O
teste ainda precisa passar no PostgreSQL descartável com as identidades reais
antes de mudar o gate para GO.
