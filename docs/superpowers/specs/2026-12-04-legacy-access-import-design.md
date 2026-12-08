# Importador do sistema legado (Visual Basic + Access) — desenho

Data: 2026-12-04 · Status: **aprovado em 2026-12-08** · Repositório: `bancada-api`

## Intenção

O primeiro cliente do Bancada usa um sistema em Visual Basic com banco Microsoft Access
(`ControleData.mdb`, ~35 MB, 1997–2026). Para ele trocar de sistema sem perder a história, os clientes,
os equipamentos e as ordens de serviço antigas precisam entrar no Bancada, e a equipe precisa continuar
trabalhando nas OS que estavam abertas no dia da virada.

A API de OS não aceita OS histórica: `POST /v1/service-orders` sempre cria `received`, com a data de agora,
número do contador e checklist obrigatório, e chegar a `delivered` passa por orçamento e saldo (o financeiro
ainda é um stub). Importar 30 mil OS por ela as deixaria todas datadas de hoje. Por isso o importador é um
comando próprio.

## Objetivos

- Importar **clientes**, **equipamentos** e **OS** de um `.mdb` real, mantendo o número original da OS
  (`CONTER`) e as datas de entrada e saída.
- Ser **idempotente**: rodar duas vezes não duplica nada (teste e depois a virada).
- Ter **simulação** (`--dry-run`, o padrão) que não escreve nada e produz um relatório do que faria.
- Nada some em silêncio: tudo que for pulado, corrigido ou duvidoso aparece no relatório.
- Respeitar RLS, convenções de sync (ADR-03) e auditoria.

## Fora do escopo

- Financeiro (`tblCaixa`, `tblRecibo`, `Pagar`), estoque, compras, fornecedores, funcionários e o
  `relatorio` (75 mil linhas): não existem módulos para recebê-los.
- Vendas de balcão e lançamentos financeiros: linhas de `aparelho` com `Aparelho` = VENDA (3.573), VALE
  (169), HAVER (105) ou CREDITO (19). Não são serviço, **não viram OS**; aparecem contadas no relatório
  (decisão de 2026-12-08).
- OS sem `Aparelho` informado (cerca de 390): **ficam de fora por ora**, contadas no relatório, até o
  cliente dizer como tratá-las (decisão provisória de 2026-12-08).
- Orçamentos e itens das OS antigas (o Access guarda só `Valor Total`, preenchido em 429 OS).
- Qualquer tela, endpoint ou mudança em `api/openapi.yaml`.
- Suportar outros sistemas legados. O leitor é específico do `ControleData`; só a camada de gravação é
  pensada para ser reaproveitada depois.

## O que seria um fracasso mesmo funcionando

- A fila de OS do dia a dia nascer poluída com centenas de OS mortas de 2005.
- Gravar com `bancada_owner` ou `bancada_system`, ou furar o RLS.
- Dados pessoais dos clientes (CSVs, relatórios) irem para o Git ou para logs.

## Restrições

- Todas as gravações usam o papel `bancada_app`, com `app.account_id` definido na transação.
- Dinheiro em centavos inteiros; erros e textos de produto em português.
- `.mdb` e CSVs contêm dados pessoais (LGPD): ficam fora do repositório (`legacy-import/` no `.gitignore`).
- A máquina de desenvolvimento não tem `mdbtools`, `pip` nem `sudo`; há Docker.

## Abordagens consideradas

1. **Comando Go de importação** (escolhida por você). Grava a OS direto em estado final, com número e datas
   originais, sem a máquina de estados.
2. Só clientes e equipamentos pela API existente. Perde o histórico e as garantias na tela do cliente
   (RF-35/36).
3. Endpoint `POST /v1/imports/...`. Reaproveitável, mas cria superfície em produção, com spec, policy e
   testes, para algo que roda uma vez por cliente.

## Desenho

### Duas etapas

1. **Exportar** (`scripts/legacy-export.sh <arquivo.mdb> <pasta-saida>`): Docker com `mdbtools`, monta o
   `.mdb` como somente leitura e gera um CSV por tabela (`aparelho`, `Clientes`). *Minha escolha:* o
   Access fica isolado nesta etapa, e o Go só lê CSV, um formato neutro que serve de contrato para outros
   clientes depois.
2. **Importar** (`go run ./cmd/api import-legacy`), em `internal/legacyimport/`:

```
--dir <pasta com os CSV>      --account <uuid>   --branch <uuid>   --owner-email <email>
--dry-run (padrão) | --apply  --open-months 12   --type-map <csv>   --report <pasta>
```

A conta e a filial já existem (criadas por `POST /v1/auth/signup`); o ator das gravações é o dono da conta.

### Mapeamento

| Origem | Destino | Regra |
|---|---|---|
| `Clientes` | `customers` | `type` = `company` se o documento tem 14 dígitos, senão `individual`. `name` = `NomeDaEmpresa`. |
| `CFFouCNPJ` | `customers.document` | Só dígitos; vale se tiver 11 ou 14 (o `CHECK` do banco). Inválido ou repetido vira `null` e o original vai para `notes` (42 repetidos hoje). |
| `CódigoDoCliente`, endereço, bairro, cidade, CEP, RG, nascimento, filiação, referencial, convênio, limite, restrição | `customers.notes` | O cadastro não tem colunas de endereço; entra como texto legível, começando por "Código no sistema anterior: N". |
| `Telefone`, `CELULAR`, `TelResidencial`, `EMAIL`, `NomeDoContato` | `customer_contacts` | Um contato principal (celular, senão telefone); os demais telefones vão para `notes`. |
| `aparelho` (`Aparelho`, `Marca`, `Modelo`, `Nº de Série`) | `equipment` | Um equipamento por (cliente, série) quando há série; sem série, um por OS. |
| `Aparelho` (402 valores) | `equipment_types` | Tabela de mapeamento `--type-map` (`valor_legado,tipo`). O que não estiver nela vai para o tipo "Outros". A simulação lista os valores com contagem para você montar a tabela. |
| `aparelho` | `service_orders` | Ver abaixo. |

### Ordens de serviço

- `sequence` e `number` = `CONTER`. Os 5 duplicados: o primeiro mantém o número, os demais ganham números
  acima do maior (31.579) e o relatório lista os pares. Ao final, o contador da filial (`branch_counters`)
  passa a `max + 1`.
- `created_at` = `Data de Entrada`, com o ano de dois dígitos interpretado pelo pivô do Access (00–29 →
  2000s, 30–99 → 1900s). Sem entrada, usa a saída; sem nenhuma das duas, usa a data da importação e a OS é
  tratada como antiga.
- **Status** (`Condição`, texto livre com 34 valores):

| Condição | Com data de saída | Sem data de saída |
|---|---|---|
| `5`, ENTREGUE, PAGO, ENTREGUE/PAGO, CORTESIA, RETORNO, RECEBER, A RECEBER, vazio | `delivered` (`delivered_at` = saída) | aberta, regra abaixo |
| RECUSADO e variações com erro de digitação | `delivered` (devolvido sem conserto; a recusa vai para `technical_report`) | aberta, `awaiting_pickup` |
| S.C.D.C. (sem conserto) | `delivered` (idem) | aberta, `awaiting_pickup` |
| PRONTO | `delivered` | aberta, `ready` |
| qualquer outro | `delivered` | aberta, `received` |

- **Aberta sem saída:** entrada nos últimos `--open-months` (padrão 12) → entra aberta, com o status da
  tabela acima; mais antiga → `abandoned`, só como histórico. Assim a fila do balcão nasce enxuta.
- `reported_defect` = `Defeito Reclamado` (vazio vira "Não informado"). `accessories` = `Acessórios`.
  `technical_report` = `Anotacoes` mais uma linha `Importado do sistema anterior` com técnico, condição
  original, `Controle` e `Posição`, para nada ficar sem rastro.
- `entry_checklist` fica vazio: o checklist é obrigatório só na abertura pela API (RN-05).
- Técnicos: texto no relatório da OS. Não cria usuários.
- **OS órfãs** (752 OS sem cliente no `Clientes`: código vazio ou `0`, sem dados em `Ap_*`): **não são
  importadas** e aparecem contadas no relatório (decisão de 2026-12-08). Visitas, chamados e orçamentos
  (VISITA, VISITA TÉCNICA, CHAMADO, ORÇAMENTO) entram como OS, com um tipo como "Visita técnica" no
  `--type-map`.
- Valores (`Valor Total`) não entram: sem financeiro, `open_balance_cents` fica 0. Os que existem aparecem
  no relatório.
- Cada OS ganha uma linha em `order_status_history` (`to_status` = o status final, motivo
  `importação do sistema anterior`, sem `from_status`).

### Identificadores e idempotência

Decisão de convenção de dados (**aprovada em 2026-12-08**): o id importado é um **UUIDv7 determinístico**.
Os 48 bits de tempo são a data original do registro, e os bits restantes vêm de um hash de
`(conta, tabela, chave legada)`. Clientes sem data usam a primeira OS deles, ou uma data fixa.

Por que, em ordem de peso:

1. **Idempotência sem tabela de mapeamento.** O mesmo registro do Access gera sempre o mesmo id, então
   rodar de novo (simulação, teste, virada, ajuste) é `INSERT ... ON CONFLICT DO NOTHING`. É o mesmo padrão
   do replay por `id` que a API já tem (`registry/catalog.go`, `serviceorder/closing.go`) e do sync
   offline (ADR-03). Qualquer UUID derivado da chave daria isso, inclusive um v5.
2. **Ordenação.** Toda listagem ordena por `id DESC` (`platform/paging`), então o id define a posição na
   tela. Um v5 embaralharia o histórico. Um v7 comum gerado na importação, varrendo em ordem cronológica,
   também ordenaria certo, porque todo o legado ficaria antes do que nasce depois da virada. A data
   histórica no id só faz diferença numa **importação incremental depois da virada**: sem ela, OS antigas
   importadas tarde apareceriam no topo da fila.

Custos aceitos:

- O tempo do v7 não é o da geração, como prevê a RFC 9562. O id continua válido e bate com o `created_at`
  gravado.
- O id é previsível por quem souber a conta e o código legado. Não é risco, porque o RLS isola as contas
  e ids nunca foram segredo.
- Colisão: 74 bits de hash por conta, chance desprezível.
- Rastreabilidade: o número da OS já é o original. Para clientes, o código do Access vai para `notes`
  ("Código no sistema anterior: N").

Alternativa descartada: tabela `legacy_import_map`, que é mais explícita e consultável, mas custa uma
migração com RLS e colunas de sync para algo que roda uma vez por cliente.

### Gravação, auditoria e relatório

- Grava em lotes por GORM, dentro de transação com `app.account_id`, reaproveitando as normalizações do
  `registry` (`normalizeDocument`, `onlyDigits`; exportar o que for preciso). Não passa pelos handlers,
  então não gera uma linha de auditoria por registro: **uma entrada de auditoria por execução**, com os
  totais.
- O relatório (texto e JSON, na pasta `--report`, fora do Git) traz: lidos / gravados / já existentes /
  pulados por motivo; vendas ignoradas; OS órfãs ignoradas; duplicados de número e de documento; documentos
  inválidos; valores de `Aparelho` sem mapeamento; OS sem data; contagem por status de destino.

### Testes

- Unidades: datas de dois dígitos, normalização de documento, tabela de status, regra de OS aberta ×
  abandonada, derivação do UUIDv7.
- Fixture **sintética** de CSV (nunca dados reais) cobrindo órfão, duplicado, VENDA, sem data e erro de
  digitação.
- Integração com testcontainers: roda duas vezes e confere que a segunda não muda nada; o contador sobe
  para `max + 1`; o RLS isola outra conta; o `--dry-run` não escreve.

## Decisões minhas a validar

- CSV como contrato entre as duas etapas, em vez de ler o `.mdb` do Go.
- VENDA fora do escopo; técnicos só como texto; um evento de auditoria por execução.
- Pivô de ano 30, janela de 12 meses e a tabela de status acima.

## Pendente com o cliente

- Confirmar que `5` significa entregue/encerrada (inferido: 24.188 das 24.295 têm data de saída).
- Confirmar o que `4`, `2` e `12` significam; hoje caem como "aberta, `received`".
- Escolher a conta e a filial onde vai a importação.
