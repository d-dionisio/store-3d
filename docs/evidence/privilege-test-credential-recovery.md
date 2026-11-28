# Recuperação de credenciais do privilege-test

## Estado

Procedimento preparado, não executado. A implementação não reutiliza `Prepare`: esse comando também cria infraestrutura, provisiona roles e executa migrations. A rotação isolada usa o acesso local por socket do container e falha fechada se o container, database, login administrativo, versão, migration ou configuração de logging não corresponderem aos critérios. Nenhuma credencial é colocada em argumentos, saída, manifesto ou arquivos do repositório.

O Compose define `POSTGRES_USER=formo3d_privilege_admin` e injeta sua senha inicial por Docker secret. O provisionador existente executa `psql` dentro do container sem `-h`/DSN, indicando o uso pretendido de autenticação local por socket. A recuperação agora fixa explicitamente o socket Unix `/var/run/postgresql`, porta interna 5432, database e usuário; a identidade efetiva, versão e migration são verificadas por consulta read-only antes da rotação. Isso ainda depende da configuração real de `pg_hba.conf` e só poderá ser confirmado numa execução futura autorizada. O guard também recusa contextos Docker remotos e exige exatamente um mapeamento publicado, em loopback `127.0.0.1:5434`.

## Sequência futura — exige autorização explícita de rotação

Importar o módulo na sessão PowerShell que executará a homologação:

```powershell
Import-Module .\ops\postgres\PrivilegeCredentialRecovery.psm1
```

Preparar oito arquivos independentes fora do repositório, com ACL protegida e ownership validado, e definir os oito `PRIVILEGE_TEST_*_PASSWORD_FILE` no escopo `Process`:

```powershell
New-PrivilegeTestCredentialFiles
```

Se os arquivos já tiverem sido preparados em uma sessão anterior, validar e importar seus ponteiros para a sessão atual:

```powershell
Import-PrivilegeTestCredentialFiles
```

O passo de rotação exige confirmação explícita e valida primeiro o alvo. Usa `psql \password`: a documentação do PostgreSQL diz que o cliente solicita a senha, cifra o valor e envia ao servidor um comando `ALTER ROLE`, evitando a senha em claro no histórico e nos logs SQL. A implementação entrega as duas respostas esperadas por meio do stdin redirecionado; a compatibilidade dessa interação não interativa com o binário/configuração exatos de `psql` ainda não foi testada em runtime. Senha, URI e comandos ALTER não são argumentos de processo, nem são emitidos pelo script. Saídas e erros do cliente são suprimidos e substituídos por mensagens genéricas. A senha em claro existe no pipe stdin e na memória dos processos durante a operação; isso não é um armazenamento/log criado pelo módulo, mas não protege contra captura privilegiada do processo/pipe, depuração do PowerShell, monitoramento do host ou instrumentação externa. Não habilite transcript/debug/trace de terceiros durante a operação; a implementação não controla capturas feitas fora dela. O comando opera uma role por vez, runtime/migrator antes e setup por último, e não é uma transação atômica entre roles. Em falha parcial, a lista de identidades já concluídas é sanitizada e os arquivos são preservados para reexecução idempotente.

```powershell
Invoke-PrivilegeTestCredentialRotation -ConfirmRotation
```

Só após sucesso, compor os oito DSNs Process, sem fallback:

```powershell
Set-PrivilegeTestProcessConfiguration
```

Finalmente, a validação read-only usa `psql` local instalado no Windows, atributos `PG*` temporários no escopo Process e transações `READ ONLY`:

```powershell
Test-PrivilegeTestProcessConnections
```

O destino validado é invariavelmente `127.0.0.1:5434/formo3d_privilege_test`; o usuário de cada DSN é fixo por identidade. O admin só possui DSN de setup e nunca é usado por runtime.

## Rollback e falha parcial

- Antes da rotação: todos os nomes de destino são verificados antes da escrita e os arquivos são criados com `CreateNew`; caminhos existentes nunca são sobrescritos. Cada arquivo recebe ACL protegida antes de receber conteúdo; a ACL e o owner são validados. Se a preparação local falhar depois de criar algum arquivo, os ponteiros Process anteriores são restaurados e qualquer arquivo parcial é preservado com a ACL restrita para revisão manual. Não há tentativa de apagamento: Windows, SSDs e snapshots não oferecem garantia geral de sanitização física por `Remove-Item`.
- Durante a rotação: não há rollback para as senhas anteriores, que são desconhecidas. Não se restauram grants, memberships ou ownership. Os arquivos recém-gerados permanecem como fonte de verdade; depois de investigar a falha, repetir a rotação idempotente para todas as oito identidades.
- Se o acesso local por socket falhar, parar. Não usar identidade runtime, senha antiga, outro database, TCP alternativo, `Prepare` ou credenciais comerciais como contorno.
- Após a validação, encerrar a sessão PowerShell remove seus valores `Process`. A remoção posterior dos arquivos externos deve ser uma operação separada e autorizada; não apagar antes da homologação e da guarda segura de recuperação.

## Gates

1. Container existente, running, imagem `postgres:17.6`, único mapeamento publicado `127.0.0.1:5434`, volume nomeado dedicado, Docker context local via named pipe, database alvo, admin por socket local como `session_user/current_user`, SUPERUSER somente para setup, versão `170006`, migration 31 limpa e oito roles presentes; todas as sete identidades além do setup verificadas sem SUPERUSER.
2. Sem pgAudit/preload de auditoria e com sessão de rotação configurada para não registrar statements ou texto de erro antes de cada `\password`.
3. Arquivos fora do repositório, ACL protegida e exclusiva, 32–128 caracteres válidos; nenhum valor exibido.
4. Rotação explícita de cada role, sem mudar atributos ou privilégios.
5. Oito DSNs únicos validados no parser e por autenticação TCP read-only, cada um confirmando database, identidade, versão e migration.

Qualquer divergência produz `BLOCKED`; não tenta corrigir roles, ACLs do banco, container ou migrations automaticamente.

## Limites de atomicidade e limpeza

A preparação local valida a independência das oito senhas geradas e usa arquivos `CreateNew`, mas o conjunto de oito gravações não é atomicamente comutado como uma unidade. Se houver falha parcial, arquivos protegidos podem permanecer e precisam ser inspecionados pelo operador; não são apagados automaticamente. As strings de senha existem temporariamente na memória do processo PowerShell/.NET, onde não há garantia de zeroização confiável de objetos `String`. A rotação PostgreSQL também ocorre por role e pode parar parcialmente: não há restauração das senhas desconhecidas anteriores. O procedimento de recuperação é reexecutar conscientemente a rotação para todas as oito identities usando os arquivos mantidos, após confirmar que o mesmo destino está correto.
