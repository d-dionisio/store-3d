# Preparação do observador de Webhooks Mercado Pago Sandbox

## Escopo e segurança

`backend/cmd/webhook-observer` é uma ferramenta manual e isolada para observar entregas do Sandbox. Ela não usa PostgreSQL, não escreve na Payment Inbox, não chama o Mercado Pago, não inicia o worker e não executa reconciliação financeira. O callback aceita somente POST no caminho `/webhooks/mercado-pago`, com HMAC válido para o segredo configurado como Sandbox. A ferramenta verifica a autenticidade criptográfica, mas intencionalmente não aplica a tolerância temporal financeira: ela existe para observar retries assinados antigos e não pode ser conectada ao fluxo financeiro.

O callback escuta somente loopback HTTP. Para cadastrar uma URL HTTPS no painel, o operador deverá usar um túnel/reverse proxy sob controle operacional aprovado que encaminhe **somente** o caminho do webhook ao callback local. O proxy termina TLS e, portanto, processa o corpo em trânsito: escolha uma configuração sem retenção ou captura de corpo, sem logs de query/cabeçalhos/corpo e com validação TLS; não use um endpoint público compartilhado. Se o provedor do túnel não oferecer esses controles, não o utilize. Configure também limite de taxa e duração da exposição no proxy, pois a aplicação limita tamanho/capacidade, mas não implementa rate limit por origem. Não encaminhe a porta de controle. O listener de controle fica em outra porta loopback, exige Bearer token efêmero e oferece apenas plano de resposta, relatório e reset.

O segredo de Sandbox e o token de controle são variáveis do processo, não argumentos de linha de comando nem arquivos. Nenhum é impresso. O observador não persiste eventos: mantém no máximo 100 registros em memória e perde-os ao encerrar. Os fingerprints do relatório são HMACs com chave aleatória efêmera por processo. O payload bruto só existe durante o processamento da requisição; calcula-se SHA-256 em memória e o buffer de leitura é limpo ao sair do handler, conservando-se apenas seu fingerprint HMAC. A resposta registrada é a que o handler tentou emitir; a ferramenta não consegue comprovar que o Mercado Pago a recebeu.

O experimento precisa usar uma aplicação/credencial Sandbox separada. Nunca configure segredo de produção. A validade HMAC permite que requisições assinadas previamente sejam observadas, mas uma captura válida ainda poderia ser reproduzida contra este coletor inerte e ocupar capacidade. A cota de registros é limitada; encerre e reinicie o utilitário entre experimentos.

## Inicialização manual

Não iniciar automaticamente. Em PowerShell no diretório raiz do repositório, abra uma sessão dedicada e carregue somente o segredo de assinatura Sandbox. Exemplo de preparação interativa (o valor não é exibido nem escrito em arquivo):

```powershell
$secure = Read-Host 'Segredo de assinatura do webhook Sandbox' -AsSecureString
$ptr = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($secure)
$rng = [Security.Cryptography.RandomNumberGenerator]::Create()
$tokenBytes = New-Object byte[] 32
$rng.GetBytes($tokenBytes)
$observerControlToken = [Convert]::ToBase64String($tokenBytes)
$backend = (Resolve-Path .\backend).Path

try {
  $env:WEBHOOK_OBSERVER_ENV = 'sandbox'
  $env:WEBHOOK_OBSERVER_SANDBOX_SECRET = [Runtime.InteropServices.Marshal]::PtrToStringBSTR($ptr)
  $env:WEBHOOK_OBSERVER_CONTROL_TOKEN = $observerControlToken
  $env:WEBHOOK_OBSERVER_CALLBACK_ADDR = '127.0.0.1:8090'
  $env:WEBHOOK_OBSERVER_CONTROL_ADDR = '127.0.0.1:8091'
  $job = Start-Job -ArgumentList $backend -ScriptBlock {
    param($backend)
    Set-Location $backend
    go run ./cmd/webhook-observer
  }
  # Use $observerControlToken only in Authorization headers; do not print it.
} finally {
  [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($ptr)
  $rng.Dispose()
  [Array]::Clear($tokenBytes, 0, $tokenBytes.Length)
  Remove-Variable secure, ptr, tokenBytes, rng -ErrorAction SilentlyContinue
  # Keep the process environment and $observerControlToken only while the
  # observer is running; clear them in the shutdown procedure below.
}
```

O job do PowerShell herda as variáveis de ambiente do processo. A conversão de `SecureString` para a variável de ambiente cria uma string gerenciada que não pode ser apagada deterministicamente da memória; use uma sessão dedicada e encerre-a após o experimento. Confira o estado do job e consulte `GET http://127.0.0.1:8091/control/report` com `Authorization: Bearer $observerControlToken`; não use `Receive-Job` para coletar dados além da mensagem sanitizada de inicialização. As portas são fixas e devem estar livres. O comando recusa qualquer bind que não seja loopback.

Para expor o callback ao Sandbox, configure manualmente um túnel HTTPS aprovado apontando para `http://127.0.0.1:8090/webhooks/mercado-pago`. Não exponha `127.0.0.1:8091`. O projeto não instala nem inicia túnel algum.

Para planejar duas respostas 503 e depois 200:

```powershell
$headers = @{ Authorization = "Bearer $observerControlToken" }
$plan = '{"fail_count":2,"failure_status":503,"success_status":200}'
Invoke-RestMethod -Method Post -Uri 'http://127.0.0.1:8091/control/response-plan' `
  -Headers $headers -ContentType 'application/json' -Body $plan
```

Use então o painel Sandbox para simular uma notificação ou, no experimento aprovado, produzir um evento Orders de teste. O plano responde 503 às próximas duas requisições HMAC-válidas e 200 às subsequentes. Para mudar o próximo resultado para 200, envie o plano completo `{"fail_count":0,"failure_status":503,"success_status":200}`; isso não força uma nova chamada do Mercado Pago, apenas determina a resposta da próxima entrega recebida.

Consulte o relatório sanitizado:

```powershell
Invoke-RestMethod -Method Get -Uri 'http://127.0.0.1:8091/control/report' -Headers $headers |
  ConvertTo-Json -Depth 6
```

O relatório contém IDs locais aleatórios, fingerprints HMAC efêmeros, comparações `baseline/same/different/not_present`, offset relativo em milissegundos, indicador `X-Retry` quando numérico e o status que o callback emitiu. Não contém assinatura, segredo, token, valores brutos de IDs nem payload.

## Experimentos

## Comportamento documentado do provedor

Para Checkout API Orders, a documentação oficial informa que a confirmação deve ser HTTP 200 ou 201 dentro de 22 segundos; sem confirmação, o provedor tenta novamente, inicialmente em intervalos de 15 minutos, ampliando o intervalo após as primeiras tentativas. Ela também descreve simulação e reenvio pelo painel. A documentação consultada não especifica se `x-request-id`, `ts`, o ID da notificação ou o payload são preservados entre tentativas. A simulação serve para testar a recepção; não há garantia documentada de que ela acione o mecanismo de retries automáticos. Portanto, os metadados precisam ser observados separadamente para retry automático e reenvio manual, sem extrapolar o cronograma de outro produto Checkout.

### A — Retry automático

1. No Sandbox, configure temporariamente uma URL HTTPS de teste exclusiva para este coletor e o evento Orders.
2. Arme um plano de respostas com falhas controladas. Não presuma que a simulação manual acionará retries automáticos.
3. Gere uma notificação de teste pelo mecanismo Sandbox disponível. O utilitário não cria pagamentos nem altera pedidos do sistema Formô.
4. Aguarde as tentativas conforme o painel/documentação; a agenda pode levar tempo. Responda 200 assim que a coleta planejada estiver completa.
5. Compare os fingerprints e estados de igualdade de request ID, timestamp, ID de notificação e payload, além do `X-Retry` e intervalos.
6. Exporte apenas o JSON sanitizado. Não salve headers brutos, assinatura ou corpo.

### B — Reenvio manual

1. Registre uma entrega Sandbox original.
2. Pelo painel Sandbox, solicite o reenvio manual da notificação.
3. Compare os mesmos campos e classifique esta tentativa separadamente dos retries automáticos.
4. Registre se o painel mostra a entrega/resultado, mas não infira renovação de headers apenas pelo status visual.

O painel oficial permite simular notificações, inspecionar detalhes e reenviar eventos. A documentação disponível não afirma se `x-request-id`, `ts`, ID de notificação ou payload permanecem iguais entre retries/reenvios. A ferramenta registra evidência observada, não transforma uma amostra Sandbox em garantia contratual.

## Encerramento

Pare o túnel primeiro; em seguida pare o job (`Stop-Job $job; Remove-Job $job`). No mesmo PowerShell, limpe o ambiente e variáveis locais:

```powershell
Remove-Item Env:WEBHOOK_OBSERVER_SANDBOX_SECRET, Env:WEBHOOK_OBSERVER_CONTROL_TOKEN, `
  Env:WEBHOOK_OBSERVER_ENV, Env:WEBHOOK_OBSERVER_CALLBACK_ADDR, `
  Env:WEBHOOK_OBSERVER_CONTROL_ADDR -ErrorAction SilentlyContinue
Remove-Variable observerControlToken, headers, plan, job, backend -ErrorAction SilentlyContinue
```

Limpar também o segredo de qualquer sessão ou ferramenta externa utilizada para o túnel. Não há migration ou configuração de produção envolvida.

## Limitações

- Ainda não há experimento executado; retries automáticos e reenvio manual continuam desconhecidos.
- O teste local comprova comportamento do coletor, não comportamento do Mercado Pago.
- Não há autenticação temporal neste endpoint de observação; HMAC Sandbox, isolamento, limite de registros e ausência de efeitos financeiros são essenciais.
- Um 200/201 observado é o status emitido localmente, não prova de confirmação pelo provedor.
- Replay keys financeiras continuam sem expiração (`expires_at = NULL`); nenhuma política ou limpeza foi habilitada.
