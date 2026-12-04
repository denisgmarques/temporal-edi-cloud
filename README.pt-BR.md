# Temporal EDI Cloud Lab

[English](README.md) | **Português**

Um laboratório didático, somente em nuvem, que troca documentos X12 850 (pedido
de compra) e 855 (confirmação do pedido) entre um varejista em Go e um
fornecedor em Java, orquestrados pelo [Temporal](https://temporal.io) na AWS.

Ele cria recursos reais na AWS, que podem custar dinheiro. Leia
[Como executar](#como-executar), [Custos](#custos) e [Limpeza](#limpeza) antes do
primeiro `make up`.

O código, os comentários e a interface estão em inglês.

![O painel ao lado da Web UI do Temporal](images/im1.png)

*O painel (à esquerda) com pedidos que terminaram como `confirmed`, `rejected` e
`needs review`, ao lado do histórico de eventos de um workflow do varejista (à
direita). A linha "Refresh failed" mostra que a página já tinha perdido a conexão
quando a imagem foi capturada.*

## O que dá para aprender aqui

- Workflows, activities, signals e timers do **Temporal**, em Go e em Java, com
  uma [comparação para quem vem do Camunda](#temporal-para-quem-vem-do-camunda).
- **EDI X12**: como são um 850 e um 855, escritos e interpretados à mão.
- **Eventos na AWS**: notificações do S3, SQS, dead-letter queue e uma Lambda
  dentro de uma VPC.
- **Laboratórios cuidadosos na nuvem**: usuário IAM com privilégio mínimo,
  Terraform, instância que se encerra sozinha e verificação de sobras.

## Arquitetura

```mermaid
flowchart LR
  Dev["Máquina do desenvolvedor"] -->|"port forwarding SSM"| Panel
  Dev -->|"port forwarding SSM"| WebUI["Temporal Web UI"]
  subgraph EC2["Uma instância EC2, Docker Compose"]
    Panel["Painel (Go)"]
    WebUI
    Temporal["Temporal dev server"]
    Retailer["Worker do varejista (Go)"]
    Supplier["Worker do fornecedor (Java) com ERP simulado"]
  end
  Panel -->|"novo pedido, decisão"| Temporal
  Temporal --- Retailer
  Temporal --- Supplier
  Retailer -->|"850"| S3[("Bucket S3")]
  Supplier -->|"855"| S3
  Panel -->|"ver, reenviar, arquivo quebrado"| S3
  S3 -->|"objeto criado"| SQS["Fila SQS"]
  SQS --> Lambda["Lambda router (Go, na VPC)"]
  SQS -->|"após 5 recebimentos"| DLQ["Dead-letter queue"]
  Panel -->|"espia"| DLQ
  Lambda -->|"inicia ou sinaliza"| Temporal
```

### Fluxo de um pedido

1. O painel inicia um workflow do varejista, que grava o 850 em
   `to-supplier/<instanceId>/<po>-850.x12` e espera o 855.
2. O S3 notifica o SQS, e a Lambda router inicia o workflow do fornecedor.
3. O fornecedor valida o pedido, reserva estoque em um ERP simulado e espera uma
   decisão no painel. Uma validação que falha ou uma reserva recusada é rejeitada
   na hora, sem decisão.
4. O fornecedor grava o 855 em `to-retailer/<instanceId>/<po>-855.x12`.
5. O mesmo caminho por S3, SQS e Lambda sinaliza o workflow do varejista, que
   termina com um resultado.

| Resultado | Quando |
|-----------|--------|
| `confirmed` | O 855 aceita o pedido sem mudanças |
| `rejected` | O 855 rejeita o pedido |
| `needs review` | O 855 altera o pedido ou traz um código desconhecido |
| `cancelled without response` | Nenhum 855 chega antes do prazo do varejista |

| Timer | Padrão | Efeito |
|-------|--------|--------|
| Lembrete do varejista | 5 minutos | Alerta `REMINDER` no painel |
| Prazo de decisão do fornecedor | 8 minutos | A reserva é liberada e um 855 de rejeição é gravado |
| Prazo de resposta do varejista | 10 minutos | O pedido fica `cancelled without response` |

Não há banco de dados. Cada componente grava as entradas da sua linha do tempo
como objetos JSON em `events/<instanceId>/`, e o painel monta a página a partir
deles. Os documentos X12 são um pequeno subconjunto da versão 004010, com
exatamente uma linha de pedido.

### Arquivos passam pelo S3, avisos pelo SQS

O arquivo EDI nunca entra na fila. O S3 envia uma pequena notificação JSON com o
bucket e a chave, e a Lambda baixa o arquivo do S3:

```json
{"Records": [{"eventName": "ObjectCreated:Put",
  "s3": {"bucket": {"name": "..."},
         "object": {"key": "to-supplier/<instanceId>/<po>-850.x12"}}}]}
```

O fornecedor não roda na Lambda. O processo dele espera minutos por uma pessoa e
mantém estado, por isso é um workflow do Temporal cujo worker roda na instância. A
Lambda é só um cliente do Temporal: inicia um workflow e sinaliza o outro.

### O workflow decide, a activity faz

Um workflow nunca acessa o S3. Ele pede ao Temporal que execute uma activity e
recebe o resultado:

```go
// apps/retailer/workflow.go
workflow.ExecuteActivity(ctx, activities.Write850, purchaseOrder).Get(ctx, &key)
```

A activity monta o texto X12 e grava o objeto. O Temporal pode reexecutar o
código do workflow a partir do histórico, então esse código precisa ser
determinístico. Uma activity pode rodar mais de uma vez, então a mesma entrada
sempre gera a mesma chave e os mesmos bytes.

Os workers buscam tarefas em uma task queue; o servidor Temporal nunca os chama.
Varejista e fornecedor dividem um servidor apenas para manter o laboratório
pequeno e barato, cada um com a sua task queue.

### Temporal para quem vem do Camunda

| Temporal | Ideia mais próxima no Camunda |
|----------|-------------------------------|
| Função de workflow | Definição de processo, escrita como código |
| Execução de workflow, com o número do pedido no id | Instância de processo com business key |
| Activity | Service task; erros técnicos são repetidos e nenhum incident é criado |
| Worker buscando em uma task queue | External task worker |
| Signal | Mensagem correlacionada a uma instância em execução |
| Timer ao lado da espera por signal | Timer boundary event em uma receive task |
| Selector | Event-based gateway |
| Reuso de workflow id rejeitado | Business key única, mesmo depois de a instância terminar |
| Replay do histórico | Sem variáveis persistidas: o código roda de novo e precisa ser determinístico |

### Rede e segurança

A instância fica em uma sub-rede pública apenas para acessar a internet. Nenhuma
regra de entrada admite a internet; a única permite que a Lambda router alcance o
Temporal na porta 7233. Não há chave SSH, e o painel e a Web UI são acessados por
port forwarding do SSM. A Lambda roda em uma sub-rede privada e acessa o S3 por
um gateway endpoint. Não há NAT gateway nem load balancer. A instância usa uma
role IAM, então nenhuma chave de acesso fica armazenada nela.

### Estrutura

| Caminho | Conteúdo |
|---------|----------|
| `apps/retailer` | Worker do varejista (Go) |
| `apps/supplier` | Worker do fornecedor (Java 25, Maven) |
| `apps/panel` | Painel web (Go, uma página HTML) |
| `apps/lambda` | Lambda router (Go) |
| `internal` | Código Go compartilhado entre as aplicações |
| `deploy` | Arquivo Docker Compose da instância |
| `infra` | Configuração Terraform |
| `scripts` | Scripts dos alvos do `make`, scripts e políticas IAM |
| `testdata` | Documentos de exemplo usados pelos testes em Go e Java |

## Siga um pedido

Envie 5 `WIDGET-1` e acompanhe no código:

| Passo | O que acontece | Código |
|-------|----------------|--------|
| 1 | O painel inicia o workflow do varejista | `apps/panel/server.go`, `createOrder` |
| 2 | Uma activity grava o 850 no S3 | `apps/retailer/workflow.go`, `activities.go` |
| 3 | A Lambda lê a notificação e o arquivo | `apps/lambda/router.go`, `Handle` |
| 4 | Ela inicia o workflow Java pelo nome do tipo | `apps/lambda/main.go`, `StartSupplier` |
| 5 | O fornecedor valida, reserva e espera | `SupplierWorkflowImpl.java` |
| 6 | Sua decisão chega como um signal | `apps/panel/main.go`, `SignalDecision` |
| 7 | O fornecedor grava o 855 no S3 | `X12Writer855.java` |
| 8 | A Lambda sinaliza o workflow do varejista | `apps/lambda/router.go`, `routeAcknowledgment` |
| 9 | O varejista classifica a resposta e termina | `internal/x12/classify.go` |

### Os documentos

O painel lista todos os arquivos e permite vê-los e reenviá-los:

![Arquivos EDI no painel e a entrada do workflow do varejista](images/im2.png)

Um 850 como o varejista o grava:

```text
ISA*00*          *00*          *ZZ*RETAILER       *ZZ*SUPPLIER       *261204*2149*U*00401*536467960*0*T*>~
GS*PO*RETAILER*SUPPLIER*20261204*2149*536467960*X*004010~
ST*850*0001~
BEG*00*NE*PO2612042149204E6FA0**20261204~
PO1*1*5*EA***VP*WIDGET-1~
CTT*1~
SE*5*0001~
GE*1*536467960~
IEA*1*536467960~
```

`*` separa os elementos e `~` encerra um segmento. `ISA`/`IEA` é o envelope do
intercâmbio, `GS`/`GE` o grupo funcional e `ST`/`SE` o documento. Quem escreve o
documento escreve também o envelope: Go no 850, Java no 855.

### A linha do tempo

Cada componente registra o que fez. É aqui que aparece o motivo de uma rejeição
automática, por exemplo `unknown SKU WIDGET-2`:

![Linha do tempo no painel e uma activity na Web UI do Temporal](images/im3.png)

### Lendo o código Go com olhos de Java

| Go | Ideia mais próxima em Java |
|----|----------------------------|
| `func (r *Router) Handle(...)` | Um método de `Router`; `r` é um `this` explícito |
| `valor, err := chamada()` | Um erro retornado em vez de uma exceção lançada |
| `%w` e `errors.Is` | Causa da exceção e `catch` por tipo |
| Interface satisfeita implicitamente | `implements` sem escrever |
| `defer cancel()` | `finally` |
| Nome com maiúscula ou minúscula | Público ou visível só no pacote |

## Como executar

### Pré-requisitos

Os scripts foram escritos para Linux (GNU `bash` e `tar`). O macOS traz
ferramentas mais antigas e diferentes, então conte com instalar as versões GNU.

- Go 1.25 ou superior, com o download automático de toolchain ativado (o padrão)
- JDK 25 e Maven 3.6.3 ou superior
- Terraform 1.9 ou superior
- AWS CLI v2
- `make`, `git`, `zip`, `jq` e `python3`
- Docker, para `make secrets` (alguns testes são pulados sem ele)
- O plugin AWS Session Manager, para `make panel`

Um comando sem uma ferramenta obrigatória termina com um erro que diz qual é.

### Instale o plugin Session Manager

Debian ou Ubuntu, x86_64:

```bash
curl "https://s3.amazonaws.com/session-manager-downloads/plugin/latest/ubuntu_64bit/session-manager-plugin.deb" -o session-manager-plugin.deb
sudo dpkg -i session-manager-plugin.deb
```

Fedora, RHEL ou outro Linux baseado em RPM, x86_64:

```bash
sudo dnf install -y https://s3.amazonaws.com/session-manager-downloads/plugin/latest/linux_64bit/session-manager-plugin.rpm
```

macOS (use `mac` em vez de `mac_arm64` em uma máquina Intel):

```bash
curl "https://s3.amazonaws.com/session-manager-downloads/plugin/latest/mac_arm64/session-manager-plugin.pkg" -o session-manager-plugin.pkg
sudo installer -pkg session-manager-plugin.pkg -target /
sudo ln -s /usr/local/sessionmanagerplugin/bin/session-manager-plugin /usr/local/bin/session-manager-plugin
```

Confira com `session-manager-plugin --version`. Outros sistemas estão na
documentação da AWS, "Install the Session Manager plugin for the AWS CLI".

### Teste offline

```bash
make test
```

Os testes rodam offline: não usam credenciais nem chamam APIs da AWS. A primeira
execução baixa o toolchain do Go, as dependências de Go e Maven e o provider do
Terraform.

### Revise e depois autorize

Nada toca na AWS até você executar estes passos, nesta ordem.

1. **Revise** as políticas IAM em `scripts/iam/`, os scripts
   `scripts/iam-create.sh` e `scripts/iam-remove.sh` e os arquivos Terraform em
   `infra/`.
2. **Crie o usuário do laboratório**, com credenciais de administrador:

   ```bash
   AWS_PROFILE=seu-perfil-admin bash scripts/iam-create.sh
   ```

   Ele pede uma confirmação digitada, cria um usuário com privilégio mínimo e
   permissions boundary e guarda a chave de acesso no perfil local `lab` da AWS
   CLI. A chave secreta nunca é exibida.
3. **Implante**:

   ```bash
   make up
   ```

   Compila as aplicações, verifica se o tipo de instância é elegível ao plano
   gratuito, roda o Terraform (que mostra o plano e pergunta antes de criar) e
   espera até 15 minutos a instância avisar que está pronta. O tipo padrão é
   `t3.small`. Se ele não for elegível ou 2 GiB não bastarem, use
   `TF_VAR_instance_type=c7i-flex.large make up`.
4. **Abra o laboratório**:

   ```bash
   make panel
   ```

   Enquanto roda, o painel fica em <http://localhost:8080> e a Web UI do Temporal
   em <http://localhost:8233>. Ctrl+C encerra as duas sessões.

A instância se encerra sozinha 4 horas depois do boot. Rode `make up` de novo para
obter outra.

### Roteiro de demonstração

O ERP simulado conhece estes produtos. Ele vive na memória do worker do
fornecedor, então as reservas de pedidos aceitos se acumulam até o worker
reiniciar.

| SKU | Estoque | Comportamento |
|-----|---------|---------------|
| `WIDGET-1` | 100 | Normal |
| `GADGET-2` | 10 | Normal, fácil de exceder |
| `BLOCKED-9` | 50 | O ERP recusa a reserva |
| `FLAKY-7` | 50 | Erro técnico nas duas primeiras tentativas de cada pedido, depois sucesso |

| Teste | Faça | Espere |
|-------|------|--------|
| Caminho feliz | Envie um 850 de 5 `WIDGET-1` e clique em Accept | `confirmed` |
| Rejeição | Envie um pedido e clique em Reject | `rejected`, reserva liberada |
| Alteração | Envie 5 `WIDGET-1`, Accept with changes, quantidade 3 | `needs review` |
| Rejeição automática | Envie 11 `GADGET-2`, quantidade 0, um SKU desconhecido ou `BLOCKED-9` | `rejected` sem decisão |
| Repetições | Envie `FLAKY-7` e olhe a activity na Web UI | O pedido ainda chega à decisão |
| Sem decisão | Envie um pedido e espere | Lembrete em 5 minutos, `rejected` em 8 |
| Duplicata | Escolha um 850 ou 855 já aplicado e use Resend same file | Uma entrada de duplicata, sem segundo efeito |
| Mensagem inutilizável | Use Send broken file | `DEAD-LETTERED` em cerca de 3 minutos |

Um pedido de quantidade 1 não pode ser aceito com alterações.

### Configure os timers

| Variável Terraform | Padrão (segundos) |
|--------------------|-------------------|
| `retailer_response_deadline_seconds` | 600 |
| `retailer_reminder_after_seconds` | 300 |
| `supplier_decision_deadline_seconds` | 480 |
| `panel_refresh_seconds` | 3 |

Defina com `TF_VAR_<nome>` no `make up`. O lembrete precisa vir antes do prazo do
varejista. Um valor alterado **substitui a instância**, assim como um `make up`
posterior sem ele, que volta ao padrão. A variável `instance_type` escolhe o tipo
da instância.

### Produza `cancelled without response`

Com os timers padrão o fornecedor sempre responde primeiro: o prazo de decisão
dele (8 minutos) rejeita o pedido antes do prazo do varejista (10 minutos). Deixe
o prazo do varejista menor que o do fornecedor:

```bash
TF_VAR_retailer_response_deadline_seconds=120 TF_VAR_retailer_reminder_after_seconds=60 make up
```

Isso substitui a instância. Depois rode `make panel`, envie um pedido e não
decida: o lembrete aparece em 1 minuto e o pedido fica
`cancelled without response` em 2. O 855 de rejeição que o fornecedor grava aos 8
minutos é ignorado e não muda o resultado.

### Dead-letter queue e recuperação

Uma mensagem que não pode ser processada é entregue **5 vezes, com 30 segundos de
intervalo**, e então vai para a dead-letter queue, cerca de 3 minutos no total (o
intervalo pode ser um pouco maior). São inutilizáveis, por exemplo, um arquivo X12
quebrado ou um 855 de um pedido desconhecido. Elas não iniciam nem sinalizam
workflows, e as outras mensagens do mesmo lote são processadas normalmente. O
painel marca o arquivo como dead-lettered. Ele só olha a fila e nunca apaga.

Um arquivo válido também pode parar lá, por exemplo se o Temporal ficou
inacessível nesses 3 minutos. **Recupere reenviando**: selecione o arquivo no
painel e use Resend same file, que grava conteúdo idêntico na mesma chave e gera
uma nova notificação. A mensagem antiga continua na dead-letter queue, e a marca
no painel também; acompanhe a linha do tempo para ver a nova entrega. Reenviar um
arquivo quebrado só o manda para a fila de novo.

Entregas repetidas são inofensivas: um 850 entregue de novo não inicia nada, e um
855 de um pedido já encerrado é consumido e ignorado.

### O que se perde quando a instância é substituída

Uma instância substituída (após o autoencerramento ou após uma mudança de código
ou configuração) começa vazia. **O histórico do Temporal e o estado do ERP
simulado são perdidos**: pedidos em andamento não continuam. Os arquivos EDI
anteriores permanecem no bucket, mas o painel lista e reenvia apenas os da
instância atual, e a garantia contra duplicatas cobre apenas eles.

### Notificações enfileiradas de uma instância anterior

Notificações que ainda estão na fila quando a instância muda ficam fora dessa
garantia:

| Notificação que sobrou | O que acontece |
|------------------------|----------------|
| 850, entregue quando a nova instância já responde | Pode iniciar um workflow do fornecedor na nova instância, que aparece no lado Supplier. O 855 gerado é de um pedido que o novo varejista não conhece e vai para a dead-letter queue. |
| 855 | O pedido é desconhecido na nova instância e vai para a dead-letter queue. O painel não mostra, porque o arquivo é da instância anterior. |
| Qualquer uma, entregue sem nenhuma instância | A entrega falha e a mensagem vai para a dead-letter queue. |

### Antes do primeiro push

```bash
make secrets
```

Verifica o conteúdo e todo o histórico do git com o gitleaks (via Docker) em busca
de chaves, tokens, endereços de e-mail e ids de conta AWS, e termina com erro se
achar algo. E-mails nos metadados dos commits não contam como achados.

Um scanner não reconhece dados de créditos, então também **confira manualmente**
que nenhum arquivo, imagem ou commit traz informações sobre seus créditos AWS,
como saldos, capturas de faturamento ou códigos promocionais. `git log --all -p`
mostra tudo o que um push publicaria.

## Problemas comuns

| Sintoma | Causa e solução |
|---------|-----------------|
| `InvalidClientTokenId` no `iam-create.sh` | A chave de administrador está errada ou inativa. Nada foi criado |
| `localhost:8233` mostra outros workflows | Um Temporal local já usa a porta. Pare-o e rode `make panel` de novo |
| Um pedido ficou `rejected` sem você rejeitar | Leia a Timeline: SKU desconhecido (os nomes diferenciam maiúsculas), reserva recusada ou prazo de decisão vencido |
| O console da Lambda não mostra o código | A função é um binário Go compilado. Leia `apps/lambda` |
| `AccessDenied` no `make up` ou `make destroy` | O usuário do laboratório não altera as próprias permissões. Corrija a política em `scripts/iam/`, publique uma nova versão como administrador, espere um minuto e rode de novo |
| `make destroy` demora em um security group ou sub-rede | A AWS ainda está liberando as interfaces de rede da Lambda. Deixe rodando |

Não há rollback: depois de um apply ou destroy que falhou, o Terraform mantém no
estado o que restou, e rodar o comando de novo continua dali.

## Custos

Todos os valores são **estimativas** em dólares para `us-east-1`, escritas em
dezembro de 2026 sem uma fatura para comparar. Confira nas páginas de preços
atuais da AWS antes de confiar neles. O período do plano gratuito da conta para a
qual este laboratório foi escrito termina cerca de 7 semanas após o início de
dezembro de 2026, isto é, por volta do fim de janeiro de 2027. Confira a data
exata e os créditos restantes no console AWS Billing.

| Recurso | Preço estimado | Estimativa neste laboratório |
|---------|----------------|------------------------------|
| EC2 `t3.small` | 0,021 por hora | 0,08 por sessão de 4 horas (`c7i-flex.large`: cerca de 0,085 por hora, 0,34 por sessão) |
| Endereço IPv4 público | 0,005 por hora | 0,02 por sessão |
| Volume raiz EBS gp3, 16 GiB | 0,08 por GB-mês | Menos de 0,01 por sessão; apagado com a instância |
| Armazenamento e requisições S3 | 0,023 por GB-mês; 0,005 por 1.000 PUT ou LIST; 0,0004 por 1.000 GET | Alguns centavos por sessão; a maior parte é o painel aberto listando o bucket a cada 3 segundos |
| SQS | 1 milhão de requisições por mês grátis, depois cerca de 0,40 por milhão | 0 esperado. A Lambda consulta a fila mesmo ociosa: cerca de 650.000 requisições por mês com cinco pollers, enquanto o laboratório estiver implantado |
| Lambda | 0,20 por milhão de requisições; 0,0000166667 por GB-segundo | Cerca de 0: poucas execuções curtas com 256 MB, dentro da franquia mensal |
| CloudWatch Logs | 0,50 por GB ingerido; 0,03 por GB-mês armazenado | Cerca de 0; mantidos por 7 dias |
| VPC, internet gateway, S3 gateway endpoint, port forwarding SSM | Sem cobrança | 0 |

Uma sessão de 4 horas em `t3.small` fica em torno de 0,20. A instância e o
endereço público param de custar quando ela é encerrada. O bucket, as filas (com a
consulta ociosa) e os logs permanecem até o `make destroy`. A instância usa
créditos de CPU no modo standard, então não há cobrança de créditos excedentes.

## Limpeza

A instância se encerra 4 horas após o boot, mas **o autoencerramento mantém todos
os outros recursos** (bucket, filas, Lambda, rede, roles) até você removê-los.
Limpe nesta ordem.

1. Remova o laboratório, incluindo os arquivos do bucket e as mensagens das filas:

   ```bash
   make destroy
   ```

   O Terraform lista o que vai remover e pergunta antes. A AWS pode demorar para
   liberar as interfaces de rede de uma Lambda em VPC, então este passo pode ser
   lento ou falhar uma vez. Rode de novo se acontecer.
2. Confirme que nada sobrou:

   ```bash
   make check
   ```

   Ele só lê. Passa quando nenhum recurso do laboratório resta, lista cada sobra
   caso contrário e também falha quando uma consulta falha.
3. Remova o usuário IAM, as chaves de acesso, as políticas, a permissions boundary
   e o perfil local `lab`, com credenciais de administrador:

   ```bash
   AWS_PROFILE=seu-perfil-admin bash scripts/iam-remove.sh
   ```

   Ele se recusa enquanto existirem roles do laboratório, confere o próprio
   resultado e pode ser executado de novo com segurança. O `make check` precisa do
   perfil `lab`, então rode-o antes deste passo.
4. **Arquivo de estado que sobra**: o Terraform guarda o estado localmente em
   `infra/` (`terraform.tfstate` e o backup). Não o apague antes de o
   `make destroy` ter sucesso, senão o Terraform deixa de saber o que criou. Depois
   de um `make check` limpo, pode apagar. O git o ignora e ele pode conter dados da
   conta, então nunca o publique.

## Licença

[MIT](LICENSE)
