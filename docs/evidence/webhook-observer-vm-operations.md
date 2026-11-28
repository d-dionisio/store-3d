# Operação preparada — Webhook Observer em VM

## Estado e escopo

Esta documentação prepara um reverse proxy Nginx próprio para o observer do Mercado Pago Sandbox. Nada foi instalado ou iniciado: não há VM, certificado, DNS, firewall ou webhook configurado. O processo Go é manual e separado da API financeira; escuta callback em `127.0.0.1:8090` e controle em `127.0.0.1:8091`. O Nginx tem uma única rota de aplicação, `POST /webhooks/mercado-pago`; o controle nunca é encaminhado.

Topologia:

```text
Mercado Pago Sandbox --HTTPS:443--> VM/Nginx
                                      | exact POST path only
                                      +--> 127.0.0.1:8090 observer
                                      X    127.0.0.1:8091 control (not proxied)
```

O hostname e endereço público da VM serão visíveis. Esta arquitetura protege o endereço da estação local/rede privada, não oculta o endereço público da VM. Não configurar encaminhamento para a workstation.

## Arquivos preparados

- `ops/webhook-observer/nginx/nginx.conf.template`
- `ops/webhook-observer/systemd/formo3d-webhook-observer.service`
- `ops/webhook-observer/systemd/webhook-observer.env.example`
- `ops/webhook-observer/systemd/formo3d-webhook-observer.tmpfiles`
- `ops/webhook-observer/systemd/formo3d-webhook-observer-exposure-stop.service`
- `ops/webhook-observer/systemd/formo3d-webhook-observer-exposure-stop.timer`
- `ops/webhook-observer/firewall/security-group-policy.example.md`

Substituir `OBSERVER_HOSTNAME` em ambas as referências do template por um hostname dedicado. Emitir o certificado antes de ativar Nginx, preferencialmente por ACME DNS-01; a configuração não abre nem escuta na porta 80. Não habilitar sites padrão do Nginx nessa VM.

## Nginx

O template limita TLS a 1.2/1.3, exige certificado, não habilita cache, nega métodos diferentes de POST na rota exata e responde 404 para caminhos/hosts sem rota. Aplica limite de corpo de 64 KiB e timeouts explícitos também ao virtual host padrão, e encaminha apenas `POST /webhooks/mercado-pago` para `127.0.0.1:8090`. Não define log format nem usa `$request`, `$request_uri`, `$args` ou cabeçalhos em logs. `access_log off`; error log vai para `/dev/null` com severidade `crit`, descartando também erros ordinários de requisição que poderiam incluir URI. Isso não controla metadados registrados pelo provedor da VM.

O request buffering está desligado e o proxy não armazena resposta em arquivo. O limite de corpo e `client_body_buffer_size` são iguais; se o Nginx ainda precisar de arquivo temporário (por exemplo, particularidades do framing), o único caminho permitido no template é `/run/nginx-observer/body`, volátil em Linux. Antes da operação, confirmar que `/run` é tmpfs e que o diretório temporário não foi redirecionado para disco. `formo3d-webhook-observer.tmpfiles` prepara os diretórios; instalar a regra tmpfiles só na VM aprovada.

O Nginx entrega ao observer os headers necessários à validação HMAC, mas não os registra. O parâmetro `data.id` é encaminhado ao callback para validação e não deve aparecer em logs de aplicação, Nginx, proxy ou firewall.

## Limites propostos — não ativados

O template propõe um limite por IP de `1r/s` com burst 5, um limite agregado por virtual host de `2r/m` com burst 5, e concorrência máxima 4 por IP/8 global. `nodelay` evita manter uma tentativa atrasada além da janela de confirmação do webhook.

É um ponto inicial conservador para um experimento de um único evento: a documentação de Checkout API Orders descreve a primeira nova tentativa após 15 minutos, enquanto o burst permite algumas reentregas/reenvios próximos. Limites muito baixos podem devolver 429 a reenvios legítimos, reduzir a amostra e levar o provedor a tentar novamente; limites altos facilitam esgotar o máximo de 100 registros em memória. O limite global protege contra distribuírem requisições por múltiplos IPs. Ajustar somente após definir quantos eventos serão observados; não ativar um teste que possa ultrapassar a capacidade do observer.

O bucket por IP usa o endereço de origem que chega diretamente ao Nginx. Não confiar em `X-Forwarded-For` nem configurar `real_ip` sem proxy anterior explicitamente confiável. Se houver load balancer/CDN na frente, reprojetar e auditar a cadeia antes de usar esse rate limit. Um HTTP 429 não será armazenado no relatório do observer; correlacionar tentativas pelo painel do Sandbox e pelas métricas agregadas aprovadas, sem coletar request data.

## Segredos e serviço systemd

O arquivo versionado `webhook-observer.env.example` contém placeholders, não credenciais. Na VM, instalar uma cópia como `/etc/formo3d/webhook-observer.env`, substituindo por segredo de assinatura da aplicação Sandbox e token aleatório exclusivo. Restringir diretório a `root:root 0750` e arquivo a `root:root 0600`; nunca colocar esses valores na linha de comando, unidade versionada, shell history ou repositório.

O modelo systemd roda como usuário sem privilégios `webhook-observer`, sem capabilities, com filesystem protegido, limites de memória/tasks e `Restart=no`. O filtro IP da unidade permite somente loopback em entrada/saída, impedindo conexões do observer à Internet; Nginx acessa a aplicação pela interface local. stdout/stderr da aplicação são descartados; journal do systemd registra apenas ciclo de vida/exit status da unidade. Instalar o binário revisado em `/opt/formo3d/bin/webhook-observer` com proprietário root e sem escrita pelo usuário de serviço. O modelo não habilita nem inicia automaticamente o serviço.

Há modelos de timer e serviço de encerramento. Antes de instalar, substituir `REPLACE_WITH_APPROVED_DURATION` por uma duração finita aprovada (por exemplo, valor systemd `20min` somente se o proprietário decidir que essa janela atende ao experimento). Não há valor padrão escolhido nesta etapa. Em uma futura execução autorizada, iniciar o timer imediatamente antes do Nginx; ao expirar, ele para Nginx e observer. Confirmar que o timer ficou ativo e definir também um operador responsável por verificar o encerramento. Não habilitar o timer para boot.

## Firewall e VM

Usar VM dedicada Debian/Ubuntu suportada e atualizada: os modelos assumem Nginx `www-data`, caminhos Certbot `/etc/letsencrypt`, systemd em `/usr/bin/systemctl` e diretórios `/etc` convencionais. Em outra distribuição, adaptar usuário, caminhos e unidades e repetir a validação antes do uso. Nginx deve incluir TLS, proxy HTTP, `limit_req` e `limit_conn`. O modelo systemd usa `IPAddressDeny`/`IPAddressAllow`; validar suporte efetivo do kernel/cgroups/eBPF. A própria documentação do systemd alerta que esses filtros podem não ser suportados em alguns ambientes; se não forem aplicados, não considerar o isolamento de rede do serviço aprovado e exigir uma política equivalente no firewall antes de qualquer exposição. A VM precisa de endereço público e hostname dedicado apontando somente para ela, certificado válido e canal administrativo restrito. Não há necessidade de banco, worker, API Formô, Docker ou acesso à rede comercial. O limite da aplicação é 128 MiB e 32 tarefas; CPU, disco e memória do host devem ser dimensionados e medidos em staging, sem sizing de produção declarado nesta preparação.

Política pretendida para security group do provedor e firewall local, também registrada em `ops/webhook-observer/firewall/security-group-policy.example.md`:

| Direção | Regra pretendida |
|---|---|
| Entrada pública | TCP 443 para a VM; nenhuma porta 80 |
| Administração SSH | Somente IP administrativo fixo ou VPN; não abrir globalmente |
| Entrada para 8090/8091 | Negada sempre; serviços escutam somente loopback |
| Outros serviços/portas | Negados |
| Saída | DNS/NTP e atualizações/certificado conforme necessário; sem credenciais ou chamadas ao Mercado Pago pela aplicação |

Não aplicar firewall remotamente sem preservar uma sessão administrativa de recuperação. Não criar registro AAAA se IPv6 não estiver configurado e filtrado de forma equivalente. Confirmar a partir da VM que somente Nginx escuta publicamente em 443 e os dois listeners do observer estão em loopback.

## Retenção, métricas e acesso

O Observer mantém um buffer circular limitado a 100 entregas **em memória**. Cada linha contém ID local aleatório, offset entre entregas, fingerprints HMAC efêmeros de request-id/timestamp/resource-id/notification-id/payload, comparações same/different, presença do ID da notificação, `X-Retry` normalizado e status HTTP. Não armazena payload, assinatura ou IDs em texto puro. Os fingerprints são dados pseudonimizados e devem ser tratados como restritos; a chave efêmera de fingerprint muda a cada processo. Não há exportação automática nem persistência em banco/arquivo. O buffer dura até `/control/reset` autenticado ou até o encerramento do processo, o que ocorrer primeiro.

| Camada | Dados mantidos e localização | Acesso | Retenção e exclusão |
|---|---|---|---|
| Nginx access/error | Access log desligado; error sink em `/dev/null` com nível `crit`. Sem registro local de query, headers ou corpo. | Nenhum leitor de log de requisição, pois não há arquivo/journal de access log configurado. | Sem retenção local de request logs. Não significa ausência de metadados no provedor. |
| Buffer temporário Nginx | No máximo corpo de até 64 KiB, se o Nginx precisar de arquivo temporário; `/run/nginx-observer/body` em tmpfs. | Processo Nginx durante o tratamento da requisição. | Temporário durante a requisição e removido pelo Nginx; reboot limpa `/run`. Verificar o mount e a ausência de overrides; não assumir que `proxy_request_buffering off` elimina todo uso de arquivo temporário. |
| Métricas do Observer | Buffer em RAM de até 100 registros sanitizados descritos acima; nenhuma persistência. | Operador designado, via listener loopback 8091 e token de controle root-only; acesso de root à VM também pode inspecionar o processo. | Até reset ou parada do processo. Os endpoints de reset e resposta controlada nunca são publicados pelo Nginx. |
| Exportação de relatório | Não automática. Se aprovada, somente JSON sanitizado em armazenamento local criptografado, sem payload/segredo; acesso apenas do operador responsável e revisor nomeado. | Operador e revisor autorizados; admins da VM podem tecnicamente acessar o arquivo. | Proposta: apagar ao aprovar o relatório final, no máximo 7 dias corridos após o encerramento da coleta. Os 7 dias são janela curta de revisão operacional, não requisito legal; depende de aprovação antes de exportar. |
| SO/systemd | Metadados de ciclo de vida/exit status; autenticação SSH e eventos de segurança do SO. stdout/stderr do Observer são descartados pela unidade. | Administradores autorizados da VM. | Prazo efetivo depende da configuração journald/audit da imagem selecionada e ainda é desconhecido. Antes de provisionar, verificar e registrar o prazo; conservar eventos de autenticação/segurança durante a exposição e revisão. Não purgar logs globais de forma ampla. |
| Provedor da VM/rede | Metadados de conta, plano de controle, fluxo de rede e eventos de segurança que o provedor habilitar. Não são payloads da aplicação por configuração local. | Operadores autorizados da conta do provedor e equipe do provedor conforme contrato. | Prazo e possibilidade de exclusão ainda desconhecidos, pois nenhum provedor foi escolhido. Antes de contratar, verificar política/console, desabilitar captura opcional de request/body/header e documentar o período real de auditoria indispensável. Se não puder ser conhecido ou controlado, a exposição fica bloqueada. |
| Segurança da infraestrutura | Registro mínimo de acessos administrativos e alterações de VM/firewall, sem conteúdo HTTP. | Responsável de segurança e administradores autorizados. | Aplicar a política organizacional vigente. Ela não foi fornecida/confirmada nesta etapa; confirmar o prazo antes de provisionar. Não reduzir eventual prazo obrigatório. |

O plano mínimo proposto é: nenhum log de requisição; métricas apenas em RAM; exportação sanitizada opcional por até 7 dias após o encerramento e apagada antes se revisada; eventos de segurança mantidos conforme política organizacional e defaults reais do provedor, que precisam ser conhecidos antes da VM. Portanto, “retenção zero” não é assumida para logs de SO/provedor. Como ainda não há política organizacional nem provedor selecionado e auditado, a retenção total não está homologada e isso é uma condição bloqueante para exposição.

## Atualização, encerramento e remoção

Atualização (manual e com aprovação): revisar release, construir binário em ambiente controlado, verificar hash, copiar como root para caminho versionado, substituir placeholders do Nginx/systemd, validar unidades com `systemd-analyze verify` e Nginx com `nginx -t`, instalar configuração atomicamente e só então iniciar serviços durante janela aprovada. Iniciar o timer de encerramento imediatamente antes do Nginx. Não usar `systemctl enable` nem configurar restart automático. Aplicar correções de segurança do SO/Nginx conforme processo de mudança aprovado.

Encerramento da coleta: fechar primeiro a entrada pública parando o Nginx (`systemctl stop nginx.service`); em seguida remover a URL de Sandbox no painel (quando houver autorização) e remover o DNS; parar o observer (`systemctl stop formo3d-webhook-observer.service`, SIGTERM, timeout 8 s; aplicação encerra em até 5 s). Conferir listeners, limpar variáveis/arquivo secreto e decidir rotação/revogação do segredo Sandbox. Remover certificados e credenciais temporárias conforme política. Conferir logs/exports do provedor e aplicar a retenção aprovada. Em encerramento emergencial, não aguardar o painel/DNS: parar Nginx imediatamente.

Sequência de inicialização futura, somente após aprovação operacional e instalação revisada: validar unidades com `systemd-analyze verify`, validar a configuração com `nginx -t`, iniciar o Observer e confirmar apenas os listeners loopback, iniciar o timer de encerramento com a duração finita aprovada e, por último, iniciar Nginx. Não habilitar as unidades no boot. Esses comandos são procedimento futuro e não foram executados nesta etapa.

Remoção da exposição: confirmar DNS removido, security group sem 443, Nginx parado/desabilitado, observer parado/desabilitado, listeners 8090/8091 fechados, webhook Sandbox removido e nenhum processo de agente/túnel ativo. Desprovisionar a VM somente após a retenção/auditoria aprovada e sem criar snapshots que preservem segredos. Esta etapa não executa nenhum desses comandos.

## Verificações locais preparadas

Os testes já existentes em `backend/internal/webhookobserver` verificam caminho, método, HMAC, rejeição de body excessivo, controle não autenticado, status do response plan e capacidade em memória. Os testes de `backend/cmd/webhook-observer` verificam que listeners não-loopback são recusados.

Na futura VM, antes de qualquer exposição:

1. Substituir hostname/caminhos do certificado e executar `nginx -t -c /etc/nginx/nginx.conf` sem recarregar o serviço. O template é um `nginx.conf` completo, não um fragmento `conf.d`.
2. Com observer local e dados sintéticos, validar POST na rota exata; método diferente deve retornar 405; outros paths e hosts devem retornar 404; corpo >64 KiB deve retornar 413.
3. Validar 8091 por loopback na VM e confirmar que a configuração Nginx não contém `proxy_pass` para 8091; a partir de máquina externa, 8090/8091 não devem conectar.
4. Testar bursts sintéticos e confirmar resposta 429 após os limites. Fazer o teste sem o segredo real do Sandbox e zerar estado depois.
5. Usar marcadores fictícios na query/body/header em staging e verificar que não aparecem em access/error logs, journal, arquivos temporários persistentes nem exportação do provedor. Confirmar `/run` tmpfs.
6. Enviar SIGTERM em staging, verificar saída limpa e listeners fechados; validar que `Restart=no` não recria o processo.

**Validação nesta preparação:** arquivos Nginx/systemd são modelos e não foram instalados. `nginx` e `openssl` não estão disponíveis no ambiente local; por isso a sintaxe efetiva do Nginx, TLS, firewall, rate limit em execução e shutdown systemd continuam pendentes de teste numa VM de staging. Nenhum teste exigiu exposição pública.

## Checklist de autorização futura

- [ ] VM dedicada aprovada, atualizada e sem dados comerciais.
- [ ] Dono aprovou endereço/hostname público e janela exata de exposição.
- [ ] Política de retenção OS e provedor verificada e documentada.
- [ ] Provedor confirma ausência de request-body/header capture e logs de query; flow logs opcionais estão desligados.
- [ ] Certificado TLS válido e renovação DNS-01 planejada.
- [ ] Nginx `-t` passou e arquivo contém somente rota exata + catch-all 404.
- [ ] Rate limit/limites de conexão testados com dados sintéticos e compatíveis com experimento aprovado.
- [ ] Firewall permite apenas 443 público; SSH administrativo restrito; 80/8090/8091 fechados externamente.
- [ ] Secrets Sandbox e token control isolados, arquivo root-only, nenhum segredo de produção.
- [ ] Unidade systemd não habilitada para boot, sem restart automático.
- [ ] Timer de encerramento contém janela finita aprovada, foi validado e está ativo antes da abertura pública.
- [ ] Plano de encerramento/remoção, rotação de segredo e limpeza de metadados confirmado.
- [ ] Aprovação explícita separada antes de abrir o endpoint público ou cadastrar webhook Sandbox.

## Etapa 12.2.2.6.3.2.3 — seleção da VM e política para aprovação

Esta seção é uma proposta, não autorização de compra ou exposição. Nenhuma VM foi provisionada, nenhum serviço foi instalado e nenhum fornecedor foi contratado.

### Comparação de fornecedores

| Fornecedor | Região local e tamanho de referência | Preço público verificável | Retenção/metadados do provedor | Avaliação |
|---|---|---|---|---|
| AWS Lightsail | São Paulo (`sa-east-1`); bundle Linux Small com 2 vCPU, 2 GB RAM e 60 GB SSD | US$ 12/mês. A franquia de transferência em São Paulo é reduzida à metade da franquia padrão, ou seja, 1,5 TB para este bundle. Estimativa proporcional de 72 h: cerca de US$ 1,18 antes de impostos/câmbio, calculada como US$ 12 × 72/730; confirmar o valor final no console. | O CloudTrail Event History disponibiliza eventos de gerenciamento por 90 dias e esses eventos não podem ser apagados manualmente. Não habilitar VPC Flow Logs, captura de tráfego ou serviços opcionais de inspeção para este experimento. A retenção de telemetria de rede fora dessa configuração precisa ser confirmada no contrato/console. | **Recomendação técnica condicional:** preço, região e capacidade são verificáveis e a exclusão do recurso é operacionalmente simples. Só aprovar se 90 dias de metadados de plano de controle forem aceitos e a retenção de rede for esclarecida. [Planos Lightsail](https://docs.aws.amazon.com/lightsail/latest/userguide/amazon-lightsail-bundles.html), [regiões](https://docs.aws.amazon.com/lightsail/latest/userguide/understanding-regions-and-availability-zones-in-amazon-lightsail.html), [franquia de transferência](https://docs.aws.amazon.com/lightsail/latest/userguide/amazon-lightsail-faq-data-transfer-allowance.html), [CloudTrail](https://docs.aws.amazon.com/awscloudtrail/latest/userguide/working-with-cloudtrail-event-history.html). |
| Google Cloud Compute Engine | `southamerica-east1` (Osasco); E2-small (2 vCPU, 2 GiB) como referência | A tabela pública consultada lista US$ 0,016752855/h para E2-small, aproximadamente US$ 12,23 por 730 h, antes de disco, IP, tráfego e impostos. Essa taxa não foi confirmada para São Paulo; exigir cotação no calculator para a região exata antes de comparar. | O bucket `_Required` retém eventos de auditoria obrigatórios por 400 dias e não pode ser reduzido ou apagado. O bucket `_Default` tem 30 dias por padrão e é configurável. | Tecnicamente compatível, mas **não recomendado** para este experimento enquanto a retenção obrigatória de 400 dias não for aceita. [Preço de VMs](https://cloud.google.com/products/compute/pricing/general-purpose), [regiões](https://docs.cloud.google.com/compute/docs/regions-zones?hl=pt-BR), [retenção Cloud Logging](https://docs.cloud.google.com/logging/docs/store-log-entries). |
| Vultr Cloud Compute | São Paulo; escolher uma classe com pelo menos 2 GB RAM, 1 vCPU e 25 GB SSD (ou superior) | O preço exato depende do plano e da região e precisa ser confirmado no painel. A página oficial anuncia US$ 0,005/h apenas para o menor plano de 0,5 GB, insuficiente para a recomendação desta seção; não usar esse valor como estimativa do plano selecionado. Faturamento Cloud Compute é horário, limitado ao teto mensal do plano. | A documentação publicada informa retenção de 30 dias para logs de atividade da conta. Há produto opcional de Audit Logs com retenção muito maior; não habilitar. Retenção de telemetria de rede/fluxos não ficou comprovada nesta pesquisa e precisa de resposta contratual/documentada do fornecedor. | Alternativa potencialmente melhor em retenção de logs de conta, mas **não pode ser selecionada ainda**: confirmar preço regional do plano mínimo e retenção de metadados de rede. [Visão geral de Cloud Compute](https://docs.vultr.com/product-overviews/cloud-compute), [variação regional](https://docs.vultr.com/support/platform/billing/is-pricing-the-same-in-all-data-center-locations), [cobrança](https://docs.vultr.com/support/platform/billing/how-am-i-billed-for-my-servers), [logs de conta](https://docs.vultr.com/public/doc-assets/pdfs/collection_item/platform-other-account-logs.pdf). |

Os preços são em USD, sem conversão cambial, impostos, domínio, DNS, tráfego excedente ou serviços opcionais. Em Lightsail, parar a instância não encerra a cobrança; ao terminar, deve-se excluir a instância e confirmar separadamente que nenhum snapshot ou recurso pago foi mantido. A estimativa de 72 horas é aproximada, não cotação. Fontes: [regras de faturamento Lightsail](https://docs.aws.amazon.com/lightsail/latest/userguide/amazon-lightsail-frequently-asked-questions-faq-billing-and-account-management.html), [faturamento Vultr](https://docs.vultr.com/support/platform/billing/how-am-i-billed-for-my-servers).

### Recomendação e requisitos mínimos

Recomenda-se **AWS Lightsail em São Paulo, Linux Small (2 vCPU, 2 GB RAM, 60 GB SSD)** como opção-base para aprovação técnica, não para implantação imediata. É um porte conservador para Nginx e o Observer Go sem Docker, sem banco e sem worker financeiro. A RAM do processo segue limitada pela unidade systemd; a VM precisa ainda suportar o sistema, Nginx e atualizações. Reservar disco para SO, pacote, certificado e auditoria curta; não armazenar payloads nem snapshots. Para esse tamanho, custo de referência: US$ 12 para mês cheio ou aproximadamente US$ 1,18 por 72 horas, mais impostos/câmbio e eventuais extras. Reavaliar no console na data de aprovação.

Debian estável ou Ubuntu Server LTS suportado pelo fornecedor, com systemd e kernel atualizado. O porte mínimo aprovado para esta proposta é 2 vCPU, 2 GiB RAM e 25 GB SSD; o plano AWS recomendado excede o mínimo de disco. O ambiente requer suporte efetivo a cgroups/eBPF para `IPAddressDeny`/`IPAddressAllow`; se não houver, a unidade não está isolada como pretendido e a exposição permanece bloqueada até alternativa de filtragem equivalente ser testada. `/run` deve ser tmpfs. Sem Docker, PostgreSQL, API comercial, worker financeiro ou acesso à rede da loja.

### Política operacional de retenção proposta

Os prazos abaixo são uma política proposta para aprovação, não uma descrição de configuração já implantada.

| Categoria | O que manter | Prazo proposto | Acesso e exclusão | Controle |
|---|---|---|---|---|
| Nginx access/error | Nenhum access log; error sink em `/dev/null` no nível configurado. Sem query, headers ou corpo em log. Temporários de request somente em `/run` tmpfs. | Logs de requisição: zero local. Temporário: duração da requisição; `/run` é limpo em reboot. | Não exportar. Na parada, confirmar ausência de arquivos fora de tmpfs. | Controlável pelo operador; não controla metadados do provedor. |
| Observer | Buffer circular sanitizado em RAM, até 100 eventos, com fingerprints e metadados pseudonimizados; sem payload, assinatura ou IDs em texto. | Até reset ou encerramento do processo; exportação sanitizada opcional por no máximo 7 dias corridos após a exposição, e apagar antes quando o relatório for aprovado. | Operador designado e um revisor; exportação criptografada, arquivo com permissão restrita, exclusão verificável ao fim. Fingerprints continuam sendo dados restritos. | Controlável pelo operador. Nenhuma persistência automática do Observer. |
| Journal/systemd e logs do SO | Ciclo de vida/exit status da unidade, eventos de boot e segurança estritamente necessários; stdout/stderr do Observer continuam descartados. | Proposta: no máximo 7 dias após o desligamento da exposição, desde que retenção técnica seja comprovada na imagem. | Administrador da VM e responsável de segurança; aplicar retenção limitada da unidade/host e apagar somente artefatos desta VM, sem limpeza global não escopada. Manter evidência sanitizada mínima se incidente exigir. | Configurável em parte pelo operador; validar journald, auth e rotação na imagem antes da exposição. |
| SSH/autenticação | Sucesso/falha de autenticação, usuário/horário/origem e alterações de configuração necessárias para resposta a incidente; nunca conteúdo de sessão. | Proposta: 7 dias após encerramento; incidentes sob retenção de segurança aprovada. | Acesso restrito a administradores e responsável de segurança; exclusão conforme configuração e procedimento aprovado. | Controlável no SO, exceto metadados de login retidos pelo provedor. |
| Firewall | Não manter logs por pacote/origem por padrão; somente contadores agregados em memória durante a sessão e eventos de alteração de regra. | Contadores até o fim da sessão; eventos de segurança segundo a retenção do provedor. | Responsável de segurança; descartar contadores na destruição da VM. | Operador controla log local; provedor pode manter auditoria de alterações por prazo próprio. |
| Provedor | Eventos de controle (criação, alteração, login, firewall) necessários à segurança. Não habilitar captura de requisição, fluxo ou conteúdo opcional. | AWS: aceitar explicitamente o histórico CloudTrail de 90 dias, não apagável pelo operador. Revisar a alternativa Vultr apenas após obter retenção exata de rede por escrito. | Conta/cloud administrators e, conforme contrato, equipe do provedor; exclusão da VM não apaga o histórico de auditoria já retido. | Retenção obrigatória/externa; não pode ser reduzida pelo operador. AWS 90 dias é o limite conhecido nesta recomendação. |
| Relatório exportado | Somente campos sanitizados e hashes/fingerprints necessários à comparação; sem identificadores em claro ou segredos. | Até aprovação do relatório, máximo 7 dias corridos do término da coleta. | Operador e revisor; criptografado em armazenamento local controlado; excluir com verificação após prazo. | Operador controla cópia local; backups automáticos devem estar desativados ou ter retenção conhecida. |

Se a necessidade de investigação exigir preservar evidência de incidente, parar a coleta e obter aprovação de segurança para retenção específica antes de exportar. Não prometer retenção zero: logs de conta, autenticação e auditoria do provedor podem permanecer após a exclusão da VM.

### Acesso, firewall e duração da exposição

- Acesso administrativo por chave SSH individual; autenticação por senha e login SSH direto de root desabilitados. MFA na conta do provedor. Porta TCP 22 só de IP administrativo fixo (/32 ou IPv6 /128) ou VPN/canal privado; se o IP mudar, atualizar regra por procedimento controlado, nunca abrir SSH para `0.0.0.0/0`.
- Firewall deny-by-default na nuvem e no host. Entrada pública somente TCP 443. TCP 80 fechado. Portas 8090 e 8091 sem regra pública e listeners estritamente em loopback. Não aplicar allowlist dos IPs do Mercado Pago sem uma lista oficial, estável e validada; manter a rota exata, validação HMAC e rate limiting.
- Egress do Observer bloqueado exceto loopback; Nginx e atualização do SO recebem somente saídas necessárias para DNS/NTP, atualização e ACME. Não encaminhar chamadas financeiras nem conectar ao PostgreSQL.
- Não colocar CDN, WAF, load balancer ou proxy que capture request/headers à frente. Se necessário por infraestrutura, revisar retenção e desabilitar logs de query, headers e body antes de aprovar.
- **Prazo máximo proposto por sessão: 2 horas**, com timer systemd independente e encerramento automático de Nginx e Observer. O prazo é um limite operacional conservador, não uma garantia de observar todos os retries: o Mercado Pago documenta uma primeira nova tentativa após 15 minutos e intervalos que aumentam, então uma janela de 2 horas permite observar tentativas iniciais, mas pode perder reenvios posteriores. Uma extensão exige nova aprovação; não reiniciar o timer automaticamente. Fonte: [notificações Checkout API Orders](https://www.mercadopago.com.br/developers/pt/docs/checkout-api-orders/optional-notifications).
- Operador designado acompanha a sessão. Em suspeita de exposição: primeiro bloquear TCP 443 no security group, depois parar Nginx/Observer, revogar/remover o webhook Sandbox e rotacionar o segredo Sandbox; preservar apenas evidência sanitizada necessária. Notificar o responsável de segurança e registrar a linha do tempo sem copiar payloads/assinaturas.

### Checklist reproduzível para uma VM futura

Executar somente depois de aprovar e provisionar uma VM isolada; nada desta lista foi executado nesta etapa.

1. Confirmar SO suportado e atualizado, usuário de serviço sem privilégio, binário com hash verificado e ausência de qualquer credencial de produção.
2. Conferir `/run` com `findmnt -no FSTYPE /run` (esperado `tmpfs`); revisar configuração Nginx e validar `client_body_temp_path` somente sob `/run`.
3. Validar sintaxe e unidades sem iniciar: `nginx -t -c /etc/nginx/nginx.conf`; `systemd-analyze verify` passando explicitamente as units de serviço e timer. Validar que `Restart=no`, listeners e timer de 2h estão efetivos.
4. Validar TLS/cadeia e hostname com `openssl s_client -connect HOST:443 -servername HOST -verify_return_error`; conferir validade/renovação e permissões do certificado. Certificado ACME deve usar método aprovado; porta 80 não precisa ser aberta se DNS-01 for utilizado.
5. Validar isolamento systemd/cgroup: conferir versão do kernel, cgroup v2 e suporte efetivo a `IPAddressDeny`/`IPAddressAllow`; verificar egress permitido/negado em teste local. Se o filtro não operar, reprovar e implementar/testar defesa equivalente antes de expor.
6. Revisar firewall do provedor e `nftables`/firewall do host. A partir de uma origem externa controlada, confirmar 443 acessível durante teste, 22 acessível somente da origem administrativa, e 80/8090/8091 e demais portas inacessíveis. Confirmar que IPv6 está igualmente filtrado ou desativado.
7. Com payloads sintéticos, validar rota exata: POST autorizado pelo Observer; método diferente retorna 405; caminho/host não previsto retorna 404; body acima do limite retorna 413; `data.id`/query não aparece em logs. Não usar segredo real nessa fase.
8. Gerar bursts sintéticos e comprovar respostas 429 nos limites de 1r/s por IP (burst 5), 2r/m agregado (burst 5), máximo 4 conexões/IP e 8 globais. Confirmar que tentativas legítimas do cenário podem caber no limite; se não, redesenhar e reapresentar a política, não elevar valores informalmente.
9. Inserir marcadores fictícios distintos em query, headers e body; procurar somente esses marcadores nos logs Nginx, journal, `/run`, logs de firewall e painel/exportação do provedor. A aprovação requer nenhuma captura indevida e retenção observada dentro da política aprovada.
10. Testar SIGTERM e timer: Nginx encerra entrada, Observer encerra graciosamente, listeners 8090/8091 fecham, o serviço não reinicia e a VM não sobe os serviços no boot. Depois da sessão, excluir a instância e verificar que snapshots, discos, IPs e backups não ficaram retidos.

### Bloqueios para aprovação de provisionamento

1. Aprovação explícita de fornecedor, região, orçamento (incluindo USD/câmbio/impostos) e aceitação dos 90 dias de CloudTrail; ou cotação/termos Vultr que demonstrem retenção equivalente e preço do plano adequado.
2. Confirmação documentada da retenção de metadados de rede e autenticação do fornecedor escolhido, incluindo serviços opcionais desativados.
3. Política organizacional de retenção e responsável de segurança; aprovação formal dos prazos locais de 7 dias e exportação máxima de 7 dias.
4. IP administrativo/VPN, hostname e domínio sob controle do operador, método DNS-01 e responsável por manter renovação sem abrir porta 80.
5. Aprovação da janela de exposição de 2 horas e do risco de não capturar retries mais tardios; plano de resposta a incidente e operador de plantão definidos.
6. Homologação offline real de Nginx, TLS, cgroups/eBPF, systemd, firewall e retenção na VM isolada. O ambiente Windows atual não oferece essas ferramentas; os itens permanecem **pendentes**, não aprovados.

**Decisão desta etapa:** recomendação técnica condicional, sem autorização de provisionamento. Nenhuma exposição pública, cadastro de webhook, chamada ao Mercado Pago ou alteração do fluxo financeiro foi realizada.

## Etapa 12.2.2.6.3.2.4 — validação final antes do provisionamento

Pesquisa documental atualizada em 2026-11-21. Esta atualização não acessou conta AWS e não comprova configuração de uma conta específica.

### Lightsail: disponibilidade, sistema, preço e serviços acessórios

| Item | Evidência e avaliação |
|---|---|
| Região | AWS anunciou a disponibilidade do Lightsail em South America (São Paulo) em 12/06/2026. A disponibilidade geral da região está **confirmada documentalmente**; a disponibilidade do bundle no console/conta específica ainda deve ser conferida pelo operador, pois não acessamos conta AWS. [Anúncio regional](https://aws.amazon.com/about-aws/whats-new/2026/06/amazon-lightsail-aws-regions/). |
| Bundle recomendado | Linux/Unix com IPv4 público: **2 vCPU, 2 GB RAM, 60 GB SSD, US$ 12/mês** na tabela pública atual. São Paulo recebe metade da franquia anunciada: **1,5 TB de transferência**. A tabela conta entrada e saída para a franquia e cobra somente excedente de saída; o preço regional publicado para excedente é **US$ 0,15/GB**. O consumo esperado do Observer é muito inferior à franquia, mas o preço do plano não é uma fatura/cotação da conta. [Preço do bundle e transferências](https://aws.amazon.com/lightsail/pricing/). |
| 72 horas | Estimativa base: **aprox. US$ 1,18** (US$ 12 × 72/730 horas), antes de tributos/câmbio e extras. A AWS confirma cobrança horária limitada ao custo mensal e rateio ao excluir antes do fim do mês. O cálculo é estimativa aritmética sobre o preço mensal; confirmar a taxa efetiva no console/estimador antes de aprovar. Instância parada continua sendo cobrada: encerrar significa excluir, não apenas parar. [Cobrança Lightsail](https://docs.aws.amazon.com/lightsail/latest/userguide/amazon-lightsail-frequently-asked-questions-faq-billing-and-account-management.html). |
| IP | O bundle público inclui endereço IPv4. Static IP custa zero enquanto anexado à instância; se ficar destacado por mais de uma hora, a tarifa publicada é US$ 0,005/h. Não criar IP estático separado se o endereço dinâmico atender ao experimento; se DNS exigir estático, anexar durante todo o ciclo e excluir/liberar ao destruir. |
| Disco e snapshots | Os 60 GB SSD estão incluídos. Não criar disco adicional (block storage: US$ 0,10/GB-mês). Deixar snapshots automáticos desligados; snapshots custam US$ 0,05/GB-mês e o mecanismo automático mantém até sete recentes. Não criar snapshot “por segurança”, pois pode preservar segredos e seguir sendo cobrado depois da exclusão da VM. [Snapshots](https://docs.aws.amazon.com/lightsail/latest/userguide/amazon-lightsail-faq-snapshots.html). |
| DNS e TLS | Usar domínio/subdomínio sob controle do operador. DNS zone Lightsail é gratuito dentro das cotas, mas registro/renovação do domínio depende do registrador. Certificados Lightsail/ACM não podem ser instalados diretamente numa instância individual; são para balanceadores (ou outros recursos compatíveis). Para manter Nginx na própria VM e porta 80 fechada, o caminho proposto é certificado ACME com validação DNS-01; a credencial de automação DNS deve ser escopada ao registro necessário e armazenada root-only, nunca em user-data ou linha de comando. DNS-01 não requer abrir porta 80. Se optar por Load Balancer para certificado gerenciado, isso altera a arquitetura e acrescenta US$ 18/mês, além de nova superfície/logging; não faz parte da recomendação atual. [Certificados Lightsail](https://docs.aws.amazon.com/lightsail/latest/userguide/amazon-lightsail-faq-certificates.html), [DNS-01](https://letsencrypt.org/docs/challenge-types/), [DNS Lightsail](https://docs.aws.amazon.com/lightsail/latest/userguide/amazon-lightsail-frequently-asked-questions-faq-billing-and-account-management.html). |
| Sistema | Ubuntu Server 24.04 LTS é a recomendação; o catálogo/documentação atual inclui Ubuntu 24. Ubuntu e Debian são suportados, mas Debian 11 não deve ser selecionado: a documentação AWS informa fim de LTS em 31/08/2026. Confirmar release exato disponível no console no dia do provisionamento. [Blueprints e versões](https://docs.aws.amazon.com/lightsail/latest/userguide/compare-options-choose-lightsail-instance-image.html), [SO suportados](https://docs.aws.amazon.com/lightsail/latest/userguide/amazon-lightsail-faq-instances.html). |

**Custo-base confirmado na lista pública:** US$ 12/mês e recursos do bundle acima. **Estimativa, não preço de checkout:** US$ 1,18 por 72 h. **Extras evitáveis:** snapshots, volume adicional, IP estático destacado, tráfego de saída acima de 1,5 TB, registro do domínio, câmbio e tributos. Sem load balancer nem serviços de log opcionais. A exclusão da instância deixa recursos destacados (static IP, discos, snapshots ou load balancer) ativos e faturáveis; o checklist de destruição precisa verificar cada recurso residual. [Exclusão de instância](https://docs.aws.amazon.com/lightsail/latest/userguide/delete-an-amazon-lightsail-instance.html).

### Matriz de privacidade e retenção AWS

Estados significam: **CONFIRMADA** = documentado por fonte oficial; **CONFIGURÁVEL** = comportamento controlável pelo operador, mas deve ser validado na imagem/conta concreta; **DESCONHECIDA** = documentação consultada não permite afirmar o comportamento ou a configuração da conta não foi inspecionada.

| Categoria | Estado | Conclusão e limite da evidência |
|---|---|---|
| CloudTrail Event History | **CONFIRMADA** | Disponível por padrão, contém histórico imutável por 90 dias de eventos de gerenciamento; mostra somente management events e não permite exclusão manual. Mudanças de configuração de recursos são pesquisáveis por região. Não equivale a access log HTTP. [Event History](https://docs.aws.amazon.com/awscloudtrail/latest/userguide/working-with-cloudtrail-event-history.html). |
| API/console Lightsail e autenticação da conta AWS | **CONFIRMADA** | Todas as chamadas API do Lightsail, inclusive Console/API/SDK, são capturadas no CloudTrail. A documentação diz que o registro pode conter ação, IP de origem, identidade, horário e detalhes/parâmetros da solicitação. ConsoleLogin também é evento de gerenciamento. Não incluir segredo em launch script, user-data ou parâmetros de API: detalhes de operações de controle podem ser registrados. Retenção base observável pelo Event History: 90 dias; uma trail pode encaminhar cópias para S3 por prazo adicional. [Lightsail e CloudTrail](https://docs.aws.amazon.com/lightsail/latest/userguide/logging-lightsail-api-calls-using-aws-cloudtrail.html), [limites Event History](https://docs.aws.amazon.com/awscloudtrail/latest/userguide/working-with-cloudtrail-event-history.html). |
| Payload HTTP do webhook em CloudTrail | **DESCONHECIDA (não documentado como captura)** | CloudTrail documenta chamadas administrativas/API de controle do Lightsail; as fontes consultadas não dizem que ele captura o corpo HTTP do tráfego recebido pela VM. Portanto, **não afirmamos que CloudTrail registre payloads**, mas também não extrapolamos isso para todos os mecanismos internos, produtos opcionais ou acesso operacional AWS. O Nginx continuará sem access log e nenhum serviço de inspeção/entrega de logs será adicionado. |
| VPC Flow Logs / metadados de rede | **CONFIGURÁVEL / aplicabilidade Lightsail DESCONHECIDA** | VPC Flow Logs pode coletar metadados de tráfego de interfaces VPC e publicar em CloudWatch Logs, S3 ou Firehose, com retenção/custo no destino; é uma configuração explícita, não um access log de conteúdo. A documentação consultada não confirmou se a interface gerenciada de uma instância Lightsail fica disponível para associação a esse recurso. Não habilitar Flow Logs, CloudTrail network activity events ou destinos de logging. Retenção de telemetria interna do provedor permanece desconhecida. [VPC Flow Logs](https://docs.aws.amazon.com/vpc/latest/userguide/flow-logs.html). |
| Outras trilhas, Lake, CloudWatch, WAF, load balancer, logs de fluxo | **CONFIGURÁVEL** | São serviços/armazenamentos adicionais com destinos e retenções próprias; não fazem parte da arquitetura. Não criar trail, event data store, bucket, grupo de logs, WAF, load balancer ou subscription. A ausência deles na proposta precisa ser confirmada na conta antes do GO; Event History permanece separado de trails/Event Data Stores. |
| Logs Nginx e Observer | **CONFIGURÁVEL** | Templates desligam access logs e descartam erros Nginx; Observer escreve stdout/stderr em `null` e conserva buffer sanitizado somente em RAM. Validar configuração efetiva e que nenhum agente/cloud-init centralize esses logs. |
| SSH e autenticação na VM | **CONFIGURÁVEL** | Journald/auth logs são governados pela imagem e configuração do host. Proposta continua em até 7 dias após encerrar exposição, mas não homologada até medir retenção real no Ubuntu selecionado. Eventos de console AWS, separadamente, permanecem nos 90 dias do Event History. |
| Logs operacionais internos do provedor/suporte | **DESCONHECIDA** | Nenhuma fonte pública consultada define toda telemetria interna de rede, antifraude, abuso, suporte e acesso técnico ao host físico, nem um prazo único para esses dados. Exigir revisão dos termos/política aplicáveis e confirmação do fornecedor; se isso não puder ser esclarecido, manter NO-GO para endpoint público. |
| Trails pré-existentes na conta AWS | **DESCONHECIDA** | Não acessamos a conta. Uma trail preexistente pode copiar eventos para S3/CloudWatch com retenção diferente e independente do Event History. Antes de provisionar, o operador deve confirmar se já existem trails, organization trails, Event Data Stores, buckets ou políticas de retenção. Não alterar uma política de conta compartilhada para esta experiência sem autorização do proprietário da conta. |

**Recomendação objetiva:** AWS é compatível com retenção mínima **somente se “mínima” significar minimizar o que o operador coleta e documentar/aceitar o histórico obrigatório de 90 dias de gerenciamento**, e se o estado de trails/logging da conta for conhecido. Se a regra exigir que todo metadado do provedor seja apagável em até 7 dias, AWS Lightsail é **NO-GO** por causa do Event History imutável de 90 dias. Mesmo sob a primeira interpretação, metadados internos/telemetria de rede desconhecidos exigem decisão explícita do responsável por privacidade/segurança.

### Retry, simulação e reenvio manual: experimentos diferentes

Para Checkout API Orders, a documentação confirma resposta 200/201 em até 22 segundos; sem confirmação, há nova tentativa após 15 minutos e os intervalos se ampliam depois da terceira tentativa, mas a página de Orders consultada não define a tabela completa dos intervalos posteriores. A sequência 0/15/30 min e depois 6/48/96 h aparece em documentação de outras notificações Checkout; **não transferir automaticamente esses intervalos para Orders**. [Orders notifications](https://www.mercadopago.com.br/developers/en/docs/checkout-api-orders/notifications), [notificações de pagamentos com sequência publicada](https://www.mercadopago.com.br/developers/pt/docs/checkout-pro-preferences/payment-notifications).

Uma janela de 2 horas **é suficiente para tentar observar o primeiro retry documentado de Orders** se a entrega inicial chegar no começo da janela e o endpoint não responder 200/201. Ela **não** cobre os intervalos ampliados e não prova a política completa. Essa é apenas avaliação documental; nenhum teste foi iniciado.

| Experimento | O que mede | Critério mínimo de evidência futura |
|---|---|---|
| Simulação do painel | Reachability, TLS, caminho/método, resposta e metadados de uma entrega de teste. A ferramenta documentada é uma simulação; não está documentado que ela agende retries automáticos. | Um relatório local aleatório por entrega; status HTTP; tempo relativo; presença e igualdade/diferença dos fingerprints de `x-request-id`, `ts`, `data.id`/ID da notificação e hash do body. Sem valores originais, assinatura ou payload no relatório. Não usar resultado da simulação como prova de retries. |
| Retry automático | Reenvio causado por não receber 200/201 dentro do prazo. | Em experimento separado, receber uma notificação real de Sandbox; responder com falha controlada na tentativa inicial; manter endpoint apenas até observar primeira repetição documentada; responder 200/201 para encerrar assim que a amostra exigida for coletada. Registrar intervalo relativo e igualdade/diferença sanitizada dos quatro metadados. Limite de 2h não valida intervalos posteriores. Não inferir que um retry observado representa toda a política. |
| Reenvio manual | Ação manual no painel, distinta da política automática de confirmação HTTP. | Reenviar evento previamente selecionado no Sandbox em janela autorizada e comparar os mesmos fingerprints. Documentação confirma que o painel permite reenvio/visualização, mas não garante estabilidade de `x-request-id`, `ts`, ID ou body; somente observação controlada pode estabelecer o resultado. |

Antes de qualquer experimento futuro, definir se o caso depende de criar uma ordem/pagamento Sandbox e confirmar que não afeta produção. Nesta etapa não houve simulação, retry, reenvio, pagamento ou cadastro de URL.

### Roteiro Linux reproduzível, sem execução nesta etapa

Assumindo Ubuntu Server 24.04 LTS, Nginx no host e templates deste diretório. Executar somente numa VM aprovada e inicialmente com 443 bloqueada no firewall de nuvem.

1. **Identidade e atualização:** conferir release (`. /etc/os-release; printf '%s %s\n' "$ID" "$VERSION_ID"`), atualizar pacotes por procedimento controlado, criar usuário sem privilégio do Observer, aplicar chave SSH individual, desabilitar senha/root remoto, MFA na conta AWS e confirmar ausência de credenciais de produção.
2. **Nginx:** revisar arquivo renderizado/hostname, verificar sem reload `sudo nginx -t -c /etc/nginx/nginx.conf`; confirmar em `sudo nginx -T` que não há access log ativo, nenhum log format usa request URI/query/headers, só existe upstream `127.0.0.1:8090`, rota exata POST e catch-all 404.
3. **systemd:** executar `sudo systemd-analyze verify` com as units service/stop/timer. Revisar `Restart=no`, usuário, capabilities vazias, limites e `IPAddressDeny/Allow`. `systemd-analyze security` é revisão estática e não prova o filtro efetivo.
4. **cgroups/eBPF e rede do serviço:** conferir kernel, cgroup v2 (`stat -fc %T /sys/fs/cgroup`) e propriedades carregadas (`systemctl show ... -p IPAddressDeny -p IPAddressAllow`). Provar enforcement em unidade de teste sem segredo: loopback necessário funciona; uma conexão para endpoint privado de teste controlado é negada. Se não provar, NO-GO e não iniciar o listener público.
5. **TLS:** `openssl version`; emitir ACME por DNS-01 em domínio próprio usando credencial DNS de escopo mínimo; validar cadeia/SAN/validade com `openssl s_client -connect HOST:443 -servername HOST -verify_return_error`. Não abrir 80. Lightsail ACM não termina TLS diretamente na instância; não adicionar Load Balancer sem nova análise de custo/privacidade.
6. **Temporários/ports:** `findmnt -no FSTYPE,TARGET /run` deve mostrar `tmpfs`; confirmar `client_body_temp_path` apenas sob `/run`. `ss -lntp` deve mostrar Nginx em 443 e Observer somente `127.0.0.1:8090/8091`; nunca 0.0.0.0/:: em 8090/8091.
7. **Firewall:** comparar regras do firewall Lightsail e `nftables` do host. Entrada: 443 público, 22 só CIDR administrativo/VPN, 80/8090/8091 negadas, IPv6 desligado ou regras equivalentes. Fazer teste de portas de uma estação externa controlada; não usar a API financeira ou domínio comercial.
8. **Rotas e rate limit:** com 443 ainda bloqueada externamente, testar localmente com hostname de staging e payloads sintéticos. POST da rota exata chega apenas ao Observer; métodos diferentes 405; caminhos/hosts inesperados 404; corpo acima de 64 KiB 413; burst além de 1r/s por IP (burst 5), 2r/m agregado (burst 5), 4 conexões/IP e 8 globais recebe 429. Inspecionar Nginx, journal, `/run` e exportações para marcadores sintéticos.
9. **Timer:** em staging sem exposição, testar stop timer com override temporário curto (por exemplo 1 min), confirmar `systemctl list-timers`, aguardar e verificar Nginx/Observer parados, sem restart. Remover override; antes da janela real, confirmar `OnActiveSec=2h`, timer ativo antes de permitir 443 e operador acompanhando. Não usar a unidade com placeholder literal.
10. **Encerramento/destruição:** revogar 443 no firewall como primeiro passo; parar Nginx, confirmar timer/Observer encerrados e sockets fechados; remover registro DNS e configuração de webhook após autorização; apagar credencial DNS, token e segredo Sandbox segundo rotação; exportar somente relatório sanitizado aprovado e eliminá-lo até 7 dias; excluir a instância (parar não interrompe cobrança), depois verificar e excluir snapshot, disco, static IP destacado e quaisquer outros recursos. CloudTrail Event History de 90 dias não é apagável pelo operador.

Nenhuma dessas verificações de Linux foi executada: o ambiente desta sessão é Windows sem Nginx/systemd/OpenSSL utilizáveis e sem acesso à conta AWS. Assim, configuração de runtime, suporte efetivo aos filtros e retenção real continuam pendentes, não aprovados.

### Matriz GO / NO-GO para provisionamento

O provisionamento só recebe GO quando **todas** as linhas bloqueantes estiverem aprovadas e registradas. “GO condicional” abaixo descreve a adequação técnica da proposta, não autorização.

| Critério | Evidência exigida | Estado atual |
|---|---|---|
| Plano/região/custo | Bundle Linux/IPv4 2 vCPU/2 GB/60 GB em São Paulo confirmado na conta; custo/72h e teto mensal aceitos. | **NO-GO** — preço público consultado; console/conta e aceite financeiro não verificados. |
| Retenção do provedor | Aceite formal dos 90 dias de Event History; estado de trails/Event Data Stores conhecido; retenção de metadados de rede/operação esclarecida. | **NO-GO** — 90 dias confirmados; conta e telemetria interna desconhecidas. Se o limite máximo global for 7 dias, descartar Lightsail. |
| Responsável | Nome/função de operador, revisor de relatório e responsável de segurança/on-call. | **NO-GO** — não designados nesta etapa. |
| Sandbox | Aplicação/conta e credenciais estritamente Sandbox disponíveis ao proprietário, com rotação planejada; nenhuma credencial compartilhada com produção. | **NO-GO** — disponibilidade não confirmada; segredo não solicitado/coletado. |
| Domínio/TLS | Hostname dedicado sob controle, DNS-01 possível e titular responsável pela credencial DNS escopada; sem porta 80; renovação durante exposição ou vida curta do certificado definida. | **NO-GO** — domínio e operador DNS não definidos. |
| Administração | Chave SSH individual, IP fixo/VPN, MFA AWS e recuperação aprovada, sem SSH aberto globalmente. | **NO-GO** — origem administrativa/canal não definidos; conta AWS não inspecionada. |
| Rate limit | Aprovação de 1r/s/IP burst 5, 2r/m global burst 5, 4 conexões/IP e 8 globais; teste sintético no Nginx. | **NO-GO** — valores são proposta; runtime não testado. |
| Rollback/destruição | Operador ensaiou revogar 443, parar, remover DNS/webhook, destruir VM e confirmar ausência de recursos faturáveis/snapshots. | **NO-GO** — não executado nem ensaiado. |
| Homologação Linux | `nginx -t`, `systemd-analyze verify`, TLS, tmpfs, firewall, loopback, rate limit, filtros e timer aprovados em VM isolada sem endpoint público. | **NO-GO** — indisponível no ambiente atual. |
| Janela operacional | Aprovação explícita de no máximo 2h, responsável presente e critério para parar após primeira evidência de retry. | **NO-GO** — proposta documentada, não aprovada. |
| Separação financeira | Firewall e arquitetura comprovam ausência de acesso a banco, API comercial, Inbox ou worker financeiro; endpoint é observer Sandbox isolado. | **GO de projeto, pendente de runtime** — os templates apontam loopback e egress restrito, mas a efetividade precisa ser provada na VM. |

**Resultado global atual: NO-GO para provisionamento e NO-GO para exposição.** Não houve autorização de conta/contratação; a próxima decisão humana necessária é aceitar ou rejeitar a retenção imutável de 90 dias e escolher se deseja continuar com AWS após confirmar as trilhas da conta e as condições de logging do fornecedor.
