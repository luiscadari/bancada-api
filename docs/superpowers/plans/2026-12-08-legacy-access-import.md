# Importador do sistema legado (Access) — plano de implementação

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Comando `api import-legacy` que lê os CSV exportados do `ControleData.mdb` e grava clientes, equipamentos e OS históricas no Bancada, de forma idempotente, com simulação por padrão.

**Architecture:** Duas etapas. `scripts/legacy-export.sh` converte o `.mdb` em CSV com mdbtools no Docker. O pacote `internal/legacyimport` lê os CSV, transforma tudo em memória numa função pura (`Build`), que serve à simulação e aos testes, e só no `--apply` grava (`Apply`) numa única transação de tenant como `bancada_app`. Os ids são UUIDv7 determinísticos, e a gravação é `INSERT … ON CONFLICT DO NOTHING`.

**Tech Stack:** Go (`encoding/csv`, `crypto/sha256`, GORM com `clause.OnConflict`), PostgreSQL com RLS, testcontainers via `internal/apptest`, mdbtools em `debian:stable-slim`.

**Spec:** `docs/superpowers/specs/2026-12-04-legacy-access-import-design.md`

## Global Constraints

- Gravações só com `cfg.DatabaseURL` (`bancada_app`), dentro de `database.TenantTx`. Nunca `SystemDatabaseURL` nem `MigrationDatabaseURL`.
- Não muda `api/openapi.yaml` nem `internal/api/gen`.
- Dados reais (`.mdb`, CSV, relatórios) nunca entram no Git: `legacy-import/` vai para o `.gitignore`. Fixtures de teste são **sintéticas**.
- Textos para pessoas em pt-BR; identificadores em inglês. Dinheiro, se aparecer, em centavos inteiros.
- `--dry-run` é o padrão; só `--apply` escreve.
- Datas: `MM/DD/AA HH:MM:SS` do mdb-export; pivô do ano: `00–29 → 2000+`, `30–99 → 1900+`; fuso `America/Sao_Paulo`.
- Janela de OS aberta: `--open-months`, padrão `12`.
- Auditoria: **uma** entrada por execução (entidade `legacy_import`, ação `import`). As linhas são gravadas com um `ctx` **sem ator**, que o callback de `internal/platform/audit` não audita. Por isso `AccountID` e `CreatedBy`/`UpdatedBy` são preenchidos explicitamente.
- O `ControleData` é a única origem suportada; os nomes de coluna do CSV são exatamente os do mdb-export (com acentos e espaços).

## Review Focus

1. **A conta já tem OS na filial** com `sequence` que coincide com um `CONTER` (por exemplo, testes feitos antes da virada). O `ON CONFLICT DO NOTHING` pularia a OS legada em silêncio. O esperado é o `Apply` abortar antes de gravar, com erro listando os números em conflito. Teste na Task 5.
2. **A conta já tem um cliente com o mesmo CPF/CNPJ** (índice único `customers_document_key`). O esperado é o cliente legado entrar com `document = null` e o original em `notes`, contado em `Report.DocumentConflicts`. Teste na Task 5.
3. **Segunda execução com o CSV atualizado** (o cliente continuou usando o Access depois do teste). O esperado é inserir só o que é novo e manter os ids dos já gravados. Teste na Task 5 (re-run com uma OS a mais).
4. **Várias OS no mesmo dia** (as datas do Access não têm hora). Precisam continuar em ordem de número na listagem por `id DESC`. Teste na Task 1 (`TestOrderIDsKeepNumberOrderWithinADay`).
5. **CSV com campo memo de várias linhas e acentos** em `Anotacoes`. O esperado é ler como um campo só, sem cortar o registro. Teste na Task 2 (a fixture tem um memo com quebra de linha).

---

### Task 1: Primitivas (datas, UUIDv7 determinístico, documento)

**Files:**
- Create: `internal/legacyimport/primitives.go`
- Create: `internal/legacyimport/primitives_test.go`
- Modify: `internal/registry/customers.go` (exportar `NormalizeDocument`)

**Interfaces:**
- Produces:
  - `func ParseDate(s string) (*time.Time, error)`: vazio → `nil, nil`; inválido → erro; resultado no fuso `America/Sao_Paulo`.
  - `func DeterministicID(at time.Time, accountID uuid.UUID, table, key string) uuid.UUID`
  - `func OrderTime(entry time.Time, sequence int64) time.Time`: `entry` truncado ao dia + `sequence` milissegundos.
  - `registry.NormalizeDocument(customerType string, doc *string) (*string, error)`: o atual `normalizeDocument`, renomeado e exportado (atualizar os chamadores no pacote).

- [ ] **Step 1: Escrever os testes**

```go
func TestParseDate(t *testing.T) {
	// "MM/DD/AA HH:MM:SS"; pivô 30
	cases := map[string]string{
		"03/15/98 00:00:00": "1998-03-15",
		"12/31/29 00:00:00": "2029-12-31",
		"01/02/30 00:00:00": "1930-01-02",
		"07/04/05 14:30:00": "2005-07-04",
	}
	// para cada caso: ParseDate(in) sem erro e Format("2006-01-02") == want
	// ParseDate("") == nil, nil
	// ParseDate("01/00/00 00:00:00") retorna erro (dia zero)
}

func TestDeterministicIDIsStableAndV7(t *testing.T) {
	// mesmo (at, conta, tabela, chave) => mesmo id; chave diferente => id diferente
	// id.Version() == 7; id.Variant() == uuid.RFC4122
	// os 48 bits iniciais == at.UnixMilli()
}

func TestOrderIDsKeepNumberOrderWithinADay(t *testing.T) {
	// mesma data de entrada, sequences 100 e 101:
	// DeterministicID(OrderTime(d,101),…) > DeterministicID(OrderTime(d,100),…) em bytes.Compare
}
```

- [ ] **Step 2: Rodar e ver falhar**

Run: `go test ./internal/legacyimport -run 'TestParseDate|TestDeterministicID|TestOrderIDs' -count=1`
Expected: FAIL (pacote/funções inexistentes)

- [ ] **Step 3: Implementar**

`DeterministicID` (o algoritmo não é determinado pelos testes, então segue fixo):

```go
h := sha256.Sum256([]byte(accountID.String() + "|" + table + "|" + key))
var u uuid.UUID
ms := uint64(max(at.UnixMilli(), 0))
for i := 0; i < 6; i++ { u[i] = byte(ms >> (40 - 8*i)) }
copy(u[6:], h[:10])
u[6] = 0x70 | (u[6] & 0x0f) // versão 7
u[8] = 0x80 | (u[8] & 0x3f) // variante RFC 4122
```

`ParseDate`: `time.ParseInLocation("01/02/06 15:04:05", …)` aplica o pivô 69 do Go. Por isso, extraia o ano de dois dígitos e aplique o pivô 30 à mão.

- [ ] **Step 4: Rodar e ver passar** (mesmo comando, PASS; mais `go test ./internal/registry -count=1` verde)

- [ ] **Step 5: Commit**: `feat(legacyimport): dates, deterministic UUIDv7 and exported document check`

---

### Task 2: Leitura dos CSV

**Files:**
- Create: `internal/legacyimport/source.go`
- Create: `internal/legacyimport/source_test.go`
- Create: `internal/legacyimport/testdata/Clientes.csv`, `internal/legacyimport/testdata/aparelho.csv` (sintéticos)

**Interfaces:**
- Produces:
  - `type LegacyCustomer struct { Code, Name, ContactName, Address, Neighborhood, City, Region, CEP, Phone, Mobile, HomePhone, Email, Document, RG, BirthDate, Reference, Agreement, Limit, Restriction, Filiation string }`
  - `type LegacyOrder struct { CustomerCode, Conter, Kind, Brand, Model, Serial, Accessories, Defect, EntryDate, ExitDate, TotalValue, Condition, Technician, Control, Position, Notes, ApName, ApAddress, ApCity, ApPhone, ApDocument, ApContact string }` (tudo com `strings.TrimSpace`)
  - `func ReadCustomers(path string) ([]LegacyCustomer, error)`, `func ReadOrders(path string) ([]LegacyOrder, error)`

Mapeamento de colunas (cabeçalho exato do mdb-export): `Clientes`: `CódigoDoCliente→Code, NomeDaEmpresa→Name, NomeDoContato→ContactName, Endereço, Bairro, Cidade, Região, CEP, Telefone→Phone, CELULAR→Mobile, TelResidencial→HomePhone, EMAIL, CFFouCNPJ→Document, RG, DataDeNascimento→BirthDate, Referencial→Reference, CONVENIO→Agreement, Limite, Restricao, FILIACAO`. `aparelho`: `CódigoDoCliente, CONTER, Aparelho→Kind, Marca, Modelo, Nº de Série→Serial, Acessórios, Defeito Reclamado→Defect, Data de Entrada, Data de Saída, Valor Total, Condição, Tecnico, Controle, Posição, Anotacoes→Notes, Ap_NomeDaEmpresa, Ap_Endereço, Ap_Cidade, Ap_Telefone, Ap_CFFouCNPJ, Ap_NomeDoContato`.

A fixture sintética (nomes fictícios, CPFs gerados válidos) precisa ter: 3 clientes (um PF com CPF válido, um PJ com CNPJ válido, um com documento inválido) e 2 clientes com o mesmo CPF; OS de cada status da tabela do spec; uma `VENDA`; um órfão com `Ap_NomeDaEmpresa`; um órfão sem `Ap_*`; um `CONTER` duplicado; uma OS sem nenhuma data; uma OS aberta recente e uma aberta antiga; um `Anotacoes` com quebra de linha e acentos.

- [ ] **Step 1: Teste** `TestReadFixture`: conta registros esperados da fixture; o `Notes` com quebra de linha volta inteiro (contém `"\n"` e `"ç"`); coluna ausente no cabeçalho → erro que cita o nome da coluna.
- [ ] **Step 2: Rodar e ver falhar**: `go test ./internal/legacyimport -run TestReadFixture -count=1`
- [ ] **Step 3: Implementar** com `csv.Reader` (`LazyQuotes = true`) e mapa cabeçalho→índice.
- [ ] **Step 4: Rodar e ver passar**
- [ ] **Step 5: Commit**: `feat(legacyimport): read ControleData CSV exports`

---

### Task 3: Regras de status e de tipo de equipamento

**Files:**
- Create: `internal/legacyimport/rules.go`
- Create: `internal/legacyimport/rules_test.go`

**Interfaces:**
- Produces:
  - `func MapStatus(condition string, entry, exit *time.Time, now time.Time, openMonths int) string`: devolve constantes `serviceorder.Status*`.
  - `func LoadTypeMap(path string) (map[string]string, error)`: CSV `valor_legado,tipo`, chave normalizada (`upper` + `trim`); `path == ""` → mapa vazio.
  - `func TypeName(kind string, typeMap map[string]string) string`: mapeado ou `"Outros"`.
  - `func IsSale(kind string) bool`: `upper(trim(kind)) == "VENDA"`.

Regras (normalizar `condition`: `upper`, `trim`, sem pontos):
- Com saída (`exit != nil`) → sempre `delivered`.
- Sem saída e entrada dentro de `openMonths` antes de `now` → `RECU*` ou `SCDC` vira `awaiting_pickup`; `PRONTO` vira `ready`; o resto vira `received`.
- Sem saída e (entrada mais antiga **ou** sem entrada) → `abandoned`.

- [ ] **Step 1: Teste** `TestMapStatus` tabelado: `("5", exit)→delivered`; `("RECUASDO", exit)→delivered`; `("RECUSADO", sem exit, entrada há 2 meses)→awaiting_pickup`; `("S.C.D.C", sem exit, recente)→awaiting_pickup`; `("PRONTO", sem exit, recente)→ready`; `("4", sem exit, recente)→received`; `("4", sem exit, entrada há 13 meses)→abandoned`; `("", sem exit, sem entrada)→abandoned`. Teste `TestTypeName`: mapeado, não mapeado → `Outros`, chave com caixa/espaço diferentes.
- [ ] **Step 2: Rodar e ver falhar**: `go test ./internal/legacyimport -run 'TestMapStatus|TestTypeName' -count=1`
- [ ] **Step 3: Implementar**
- [ ] **Step 4: Rodar e ver passar**
- [ ] **Step 5: Commit**: `feat(legacyimport): status and equipment type rules`

---

### Task 4: Transformação em memória (`Build`) e relatório

**Files:**
- Create: `internal/legacyimport/build.go`, `internal/legacyimport/report.go`
- Create: `internal/legacyimport/build_test.go`

**Interfaces:**
- Consumes: tudo das Tasks 1–3.
- Produces:

```go
type Options struct {
	AccountID  uuid.UUID
	BranchID   uuid.UUID
	Now        time.Time
	OpenMonths int
	TypeMap    map[string]string
}

type EquipmentRow struct {
	registry.Equipment
	TypeName string // o Apply troca TypeID pelo id do tipo existente com esse nome
}

type Result struct {
	Customers []registry.Customer
	Contacts  []registry.Contact
	Equipment []EquipmentRow
	Orders    []serviceorder.Order // Number vazio: o Apply preenche com identity.FormatNumber
	History   []serviceorder.StatusChange
	Report    Report
}

type Report struct {
	CustomersRead, OrdersRead, SalesSkipped           int
	OrphansRecreated, OrphansPlaceholder              int
	InvalidDocuments, DuplicateDocuments, DocumentConflicts int
	MissingDates, WithValue                           int
	DuplicateNumbers []Renumbered // {Original, Assigned int64}
	UnmappedTypes    map[string]int
	ByStatus         map[string]int
	MaxSequence      int64
	Inserted, AlreadyPresent map[string]int // preenchidos pelo Apply
}

func Build(customers []LegacyCustomer, orders []LegacyOrder, opt Options) Result
func (r Report) WriteFiles(dir string) error // report.txt (pt-BR legível) + report.json
```

Decisões que os testes fixam (todas do spec):
- **Chaves determinísticas** (`table`, `key`): cliente `("customers", "code:"+Code)`; órfão `("customers", "orphan:"+CustomerCode)`; placeholder `("customers", "placeholder")`; contato `("customer_contacts", key do cliente)`; equipamento com série `("equipment", custKey+"|sn:"+upper(Serial))`, sem série `("equipment", "os:"+orderKey)`; OS `("service_orders", orderKey)` com `orderKey = Conter+"#"+ocorrência` (`#0` para a primeira); histórico `("order_status_history", orderKey)`.
- **Tempos dos ids:** OS em `OrderTime(entrada, sequence)` (fallback: saída; sem nenhuma, `opt.Now`). Equipamento usa o tempo da primeira OS. Cliente usa o tempo da primeira OS dele, ou `1997-01-01` + `Code` em ms se não tiver OS.
- **Cliente:** `Type` = `company` se os dígitos do documento têm 14, senão `individual`. Documento por `registry.NormalizeDocument`: erro → `nil` e `InvalidDocuments++`; repetido (depois do primeiro) → `nil` e `DuplicateDocuments++`. Em ambos o original vai para `notes`. `notes` começa com `Código no sistema anterior: <Code>` e segue com uma linha por campo preenchido (`Endereço:`, `Bairro:`, `Cidade:`, `UF:`, `CEP:`, `RG:`, `Nascimento:`, `Filiação:`, `Referência:`, `Convênio:`, `Limite:`, `Restrição:`, `Outros telefones:`). `LegalBasis = "contract"`.
- **Contato:** um por cliente, `IsPrimary = true`, `Name` = `ContactName` ou o nome do cliente, `Phone` = `Mobile` ou `Phone`, `Email` em minúsculas ou `nil`.
- **Órfão:** cliente recriado de `Ap_*`, agrupado por `CustomerCode`; sem `ApName` → placeholder `"Cliente não identificado (legado)"` (um só).
- **OS:** `VENDA` pulada (`SalesSkipped++`). `CONTER` duplicado: a primeira ocorrência mantém, as demais recebem `max+1, max+2…` (`DuplicateNumbers`). `ReportedDefect` = `Defect` ou `"Não informado"`. `TechnicalReport` = `Notes` + bloco `Importado do sistema anterior — técnico: X; condição: Y; controle: Z; posição: W`. `CreatedAt` = tempo da OS; `DeliveredAt` = saída quando `delivered`; `ReadyAt` = entrada quando `ready`; `AbandonedAt` = entrada (ou `opt.Now`) quando `abandoned`. `Priority = "normal"`, `EntryChecklist = {}`. `TotalValue > 0` só conta em `WithValue`.
- **Histórico:** uma `StatusChange` por OS: `ToStatus` = status final, `Reason = "importação do sistema anterior"`, `CreatedAt` = tempo da OS.
- `AccountID` preenchido em todas as linhas (não há ator no `ctx`).

- [ ] **Step 1: Testes** sobre a fixture: `TestBuildCountsMatchFixture` (vendas, órfãos, placeholder, documentos inválidos e duplicados, duplicado renumerado `{Original: n, Assigned: max+1}`, `ByStatus` esperado, `MaxSequence`); `TestBuildIsDeterministic` (duas chamadas → ids idênticos); `TestBuildCustomerNotes` (começa com `Código no sistema anterior:`); `TestBuildOpenVsAbandoned` (`Now` fixo: recente em `received`, antiga em `abandoned`); `TestReportWriteFiles` (gera os dois arquivos, e o `.txt` cita "Vendas ignoradas").
- [ ] **Step 2: Rodar e ver falhar**: `go test ./internal/legacyimport -run 'TestBuild|TestReport' -count=1`
- [ ] **Step 3: Implementar**
- [ ] **Step 4: Rodar e ver passar**
- [ ] **Step 5: Commit**: `feat(legacyimport): build customers, equipment and orders from legacy rows`

---

### Task 5: Gravação (`Apply`) com testcontainers

**Files:**
- Create: `internal/legacyimport/apply.go`
- Create: `internal/legacyimport/apply_test.go` (com `TestMain` → `apptest.Main(m, &env)`)

**Interfaces:**
- Consumes: `Result`, `Options` (Task 4); `database.TenantTx`, `database.Conn`; `identity.FormatNumber`; `audit.Record`; `actor.With`.
- Produces: `func Apply(ctx context.Context, db *gorm.DB, opt Options, ownerEmail string, r *Result) error`. Preenche `r.Report.Inserted` e `r.Report.AlreadyPresent` por tabela.

Ordem dentro de **um** `database.TenantTx(ctx, db, opt.AccountID, …)`, com `ctx` sem ator:
1. Dono: `users` com `lower(email) = lower(?)` e papel `owner` em `user_branch_roles` → `ownerID`; ausente → erro `"dono não encontrado: <email>"`. Preencher `CreatedBy`/`UpdatedBy = ownerID` em todas as linhas.
2. Filial: ler `os_prefix` de `branches` por `opt.BranchID`; preencher `Order.Number = identity.FormatNumber(prefix, Sequence)` e `BranchID`.
3. **Guarda de conflito de número:** `SELECT sequence FROM service_orders WHERE branch_id = ? AND sequence IN ? AND id NOT IN ?` → se houver, erro `"a filial já tem OS com estes números: …"` e nada é gravado.
4. **Conflito de documento:** documentos do `Result` que já existem em `customers` com outro id → `Document = nil`, original para `notes`, `DocumentConflicts++`.
5. Tipos: para cada `TypeName` distinto, usar o `equipment_types` existente com `lower(name)` igual; senão, criar com `DeterministicID(time.Unix(0,0), conta, "equipment_types", lower(nome))`, `Active = true`, `FieldSchema = {}`. Trocar `TypeID` das `EquipmentRow`.
6. Inserir em lotes de 500 com `clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoNothing: true}`, na ordem customers → contacts → equipment → service_orders → order_status_history; contar `RowsAffected` em `Inserted`, e o restante em `AlreadyPresent`.
7. Contador: `UPDATE branch_counters SET next_number = GREATEST(next_number, ?) WHERE branch_id = ?` com `MaxSequence + 1` (o `MaxSequence` já inclui os renumerados).
8. Auditoria: `audit.Record(actor.With(ctx, &actor.Actor{AccountID: opt.AccountID, UserID: ownerID, BranchID: &opt.BranchID}), "legacy_import", nil, "import", r.Report)`.

- [ ] **Step 1: Testes** (cada um com `apptest.SignupWith(t, env, true)`, que já traz os tipos Impressora/Notebook/Desktop):
  - `TestApplyImportsFixture`: depois do `Apply`, `GET /v1/service-orders?q=<número legado>` acha a OS com o status esperado; `GET /v1/customers/{id}/history` lista em ordem de número; a equipe enxerga as OS abertas na fila.
  - `TestApplyIsIdempotent`: segundo `Apply` → `Inserted` zerado em todas as tabelas; contagens no banco iguais.
  - `TestApplyIncrementalRun`: segundo `Build` com uma OS a mais → só ela é inserida, e os ids das demais não mudam.
  - `TestApplyBumpsCounter`: abrir uma OS nova pela API depois do `Apply` recebe `MaxSequence + 1`.
  - `TestApplyRefusesNumberConflict`: abrir uma OS pela API antes (sequence 1) e ter `CONTER=1` na fixture → erro citando o número, e nenhum cliente gravado.
  - `TestApplyDocumentConflict`: criar pela API um cliente com o CPF da fixture → o legado entra com `document` nulo, e `DocumentConflicts == 1`.
  - `TestApplyIsTenantScoped`: outra conta (`apptest.Signup`) não enxerga nenhum cliente importado.
  - `TestApplyAuditsOnce`: exatamente uma linha em `audit_log` com `entity = 'legacy_import'`, e nenhuma com `entity = 'service_orders'` para a conta.
- [ ] **Step 2: Rodar e ver falhar**: `go test -race ./internal/legacyimport -run TestApply -count=1`
- [ ] **Step 3: Implementar**
- [ ] **Step 4: Rodar e ver passar**
- [ ] **Step 5: Commit**: `feat(legacyimport): idempotent apply under tenant RLS`

---

### Task 6: Comando, script de exportação e documentação

**Files:**
- Create: `internal/legacyimport/run.go`, `internal/legacyimport/run_test.go`
- Create: `scripts/legacy-export.sh`
- Modify: `cmd/api/main.go` (subcomando `import-legacy` e texto de uso), `.gitignore` (`legacy-import/`), `README.md` (seção "Importação do sistema legado")

**Interfaces:**
- Produces: `func Run(ctx context.Context, cfg config.Config, args []string, stdout io.Writer) error`. Flags (`flag.NewFlagSet`): `--dir` (obrigatório), `--account`, `--branch`, `--owner-email` (obrigatórios no `--apply`), `--apply` (bool), `--open-months` (12), `--type-map`, `--report` (padrão `<dir>/report`). Sem `--apply`: lê, chama `Build`, grava o relatório e imprime o resumo, **sem abrir o banco**. Com `--apply`: `database.Open(cfg.DatabaseURL)` e `audit.Register` (como o `app.New`), e então `Apply`, que regrava o relatório já com `Inserted`.
- `scripts/legacy-export.sh <arquivo.mdb> <pasta-saida>`: `docker run --rm` em `debian:stable-slim`, monta o `.mdb` `:ro` e a saída, instala `mdbtools` e roda `mdb-export` para `Clientes` e `aparelho` em `<pasta-saida>/Clientes.csv` e `aparelho.csv`; sai com código ≠ 0 se algum CSV ficar vazio.

- [ ] **Step 1: Teste** `TestRunDryRunWritesNothing`: `Run` sem `--apply` sobre `testdata/` com `DatabaseURL` vazio → sem erro, `report.json` criado, stdout contém `"Simulação"`. `TestRunApplyRequiresFlags`: `--apply` sem `--account` → erro que cita `--account`.
- [ ] **Step 2: Rodar e ver falhar**: `go test ./internal/legacyimport -run TestRun -count=1`
- [ ] **Step 3: Implementar** `Run`, o `case "import-legacy"` em `cmd/api/main.go`, o script (`chmod +x`), o `.gitignore` e o README (passo a passo: exportar → simular → montar `--type-map` a partir de `UnmappedTypes` → aplicar).
- [ ] **Step 4: Verificar**: `make lint` sem saída; `make test` verde.
- [ ] **Step 5: Commit**: `feat(legacyimport): import-legacy command, export script and docs`

---

### Task 7: Simulação com o banco real do cliente (verificação manual, nada commitado)

- [ ] **Step 1:** `scripts/legacy-export.sh ~/Downloads/"ControleData - Copia.mdb" legacy-import/controledata`
- [ ] **Step 2:** `go run ./cmd/api import-legacy --dir legacy-import/controledata`
- [ ] **Step 3:** Conferir o relatório com o perfil conhecido: cerca de 30.509 OS lidas, 3.573 vendas ignoradas, cerca de 752 OS de clientes órfãos, 5 números renumerados, `MaxSequence ≥ 31.579`, e `ByStatus` com a grande maioria em `delivered`. Qualquer divergência grande vira pergunta ao usuário antes de seguir.
- [ ] **Step 4:** Levar ao usuário a lista `UnmappedTypes` (os 402 valores de `Aparelho`) para montar o `--type-map`, e as pendências do spec (`5`, `4`/`2`/`12`, conta e filial de destino). O `--apply` em ambiente real só com o aval dele.
