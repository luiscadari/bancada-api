package legacyimport

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/luiscadari/bancada-api/internal/serviceorder"
)

// fixtureNow is "today" for the fixture: orders entered in Oct–Nov 2026 are recent.
var fixtureNow = time.Date(2026, 12, 1, 12, 0, 0, 0, location)

func buildFixture(t *testing.T, accountID uuid.UUID) Result {
	t.Helper()
	customers, err := ReadCustomers("testdata/Clientes.csv")
	if err != nil {
		t.Fatal(err)
	}
	orders, err := ReadOrders("testdata/aparelho.csv")
	if err != nil {
		t.Fatal(err)
	}
	return Build(customers, orders, Options{
		AccountID: accountID, BranchID: uuid.New(), Now: fixtureNow, OpenMonths: 12, TypeMap: map[string]string{},
	})
}

var testAccount = uuid.MustParse("01900000-0000-7000-8000-0000000000aa")

func TestBuildCountsMatchFixture(t *testing.T) {
	r := buildFixture(t, testAccount)
	rep := r.Report
	ints := map[string][2]int{
		"CustomersRead":      {rep.CustomersRead, 6},
		"OrdersRead":         {rep.OrdersRead, 13},
		"SalesSkipped":       {rep.SalesSkipped, 1},
		"OrphansRecreated":   {rep.OrphansRecreated, 1},
		"OrphansPlaceholder": {rep.OrphansPlaceholder, 1},
		"InvalidDocuments":   {rep.InvalidDocuments, 1},
		"DuplicateDocuments": {rep.DuplicateDocuments, 1},
		"MissingDates":       {rep.MissingDates, 1},
		"WithValue":          {rep.WithValue, 1},
		"customers":          {len(r.Customers), 8},
		"contacts":           {len(r.Contacts), 6},
		"equipment":          {len(r.Equipment), 11},
		"orders":             {len(r.Orders), 12},
		"history":            {len(r.History), 12},
	}
	for name, v := range ints {
		if v[0] != v[1] {
			t.Errorf("%s = %d, want %d", name, v[0], v[1])
		}
	}
	if rep.MaxSequence != 1013 {
		t.Errorf("MaxSequence = %d, want 1013", rep.MaxSequence)
	}
	if len(rep.DuplicateNumbers) != 1 || rep.DuplicateNumbers[0] != (Renumbered{Original: 1003, Assigned: 1013}) {
		t.Errorf("DuplicateNumbers = %+v", rep.DuplicateNumbers)
	}
	wantStatus := map[string]int{
		serviceorder.StatusDelivered: 7, serviceorder.StatusAwaitingPickup: 1, serviceorder.StatusReady: 1,
		serviceorder.StatusReceived: 1, serviceorder.StatusAbandoned: 2,
	}
	for s, n := range wantStatus {
		if rep.ByStatus[s] != n {
			t.Errorf("ByStatus[%s] = %d, want %d (all: %v)", s, rep.ByStatus[s], n, rep.ByStatus)
		}
	}
	if rep.UnmappedTypes["IMPRESSORA"] != 4 || rep.UnmappedTypes["NOBREAK"] != 2 || rep.UnmappedTypes["(vazio)"] != 1 {
		t.Errorf("UnmappedTypes = %v", rep.UnmappedTypes)
	}
	for _, o := range r.Orders {
		if o.AccountID != testAccount || o.ID == uuid.Nil || o.Number != "" {
			t.Fatalf("order %d: account %s id %s number %q", o.Sequence, o.AccountID, o.ID, o.Number)
		}
	}
}

func TestBuildIsDeterministic(t *testing.T) {
	a, b := buildFixture(t, testAccount), buildFixture(t, testAccount)
	for i := range a.Orders {
		if a.Orders[i].ID != b.Orders[i].ID || a.Orders[i].CustomerID != b.Orders[i].CustomerID || a.Orders[i].EquipmentID != b.Orders[i].EquipmentID {
			t.Fatalf("order %d differs between runs", a.Orders[i].Sequence)
		}
	}
	for i := range a.Customers {
		if a.Customers[i].ID != b.Customers[i].ID {
			t.Fatalf("customer %s differs between runs", a.Customers[i].Name)
		}
	}
}

func TestBuildCustomerNotes(t *testing.T) {
	r := buildFixture(t, testAccount)
	byName := map[string]int{}
	for i, c := range r.Customers {
		byName[c.Name] = i
		if c.Notes == nil && !strings.Contains(c.Name, "não identificado") {
			t.Fatalf("customer %s has no notes", c.Name)
		}
	}
	maria := r.Customers[byName["Maria Exemplo"]]
	if !strings.HasPrefix(*maria.Notes, "Código no sistema anterior: 1") || !strings.Contains(*maria.Notes, "Bairro: Centro") {
		t.Fatalf("notes = %q", *maria.Notes)
	}
	if maria.Document == nil || *maria.Document != "52998224725" || maria.Type != "individual" {
		t.Fatalf("maria = %+v", maria)
	}
	company := r.Customers[byName["Oficina Exemplo Ltda"]]
	if company.Type != "company" || company.Document == nil || *company.Document != "11222333000181" {
		t.Fatalf("company = %+v", company)
	}
	invalid := r.Customers[byName["João Documento Inválido"]]
	if invalid.Document != nil || !strings.Contains(*invalid.Notes, "123.456.789-00") {
		t.Fatalf("invalid document kept: %+v", invalid)
	}
	dup := r.Customers[byName["Ana Repetida"]]
	if dup.Document != nil || !strings.Contains(*dup.Notes, "11144477735") {
		t.Fatalf("duplicate document kept: %+v", dup)
	}
	if _, ok := byName["Cliente Órfão"]; !ok {
		t.Fatal("orphan customer not recreated from Ap_* columns")
	}
}

func TestBuildOpenVsAbandoned(t *testing.T) {
	r := buildFixture(t, testAccount)
	status := map[int64]serviceorder.Order{}
	for _, o := range r.Orders {
		status[o.Sequence] = o
	}
	checks := map[int64]string{
		1004: serviceorder.StatusAwaitingPickup, 1005: serviceorder.StatusReady, 1006: serviceorder.StatusReceived,
		1007: serviceorder.StatusAbandoned, 1008: serviceorder.StatusAbandoned, 1003: serviceorder.StatusDelivered,
	}
	for seq, want := range checks {
		if got := status[seq].Status; got != want {
			t.Errorf("order %d = %s, want %s", seq, got, want)
		}
	}
	if o := status[1001]; o.DeliveredAt == nil || o.DeliveredAt.Format("2006-01-02") != "2005-03-20" || o.CreatedAt.Format("2006-01-02") != "2005-03-10" {
		t.Errorf("order 1001 dates: created %v delivered %v", o.CreatedAt, o.DeliveredAt)
	}
	if o := status[1005]; o.ReadyAt == nil {
		t.Error("ready order without ready_at")
	}
	if o := status[1007]; o.AbandonedAt == nil {
		t.Error("abandoned order without abandoned_at")
	}
	if o := status[1003]; o.TechnicalReport == nil || !strings.Contains(*o.TechnicalReport, "Importado do sistema anterior") ||
		!strings.Contains(*o.TechnicalReport, "RECUSADO") {
		t.Errorf("order 1003 report = %v", o.TechnicalReport)
	}
	if status[1001].EquipmentID != status[1002].EquipmentID {
		t.Error("same customer and serial must share the equipment")
	}
	if o := status[1008]; o.ReportedDefect != "Não informado" {
		t.Errorf("empty defect = %q", o.ReportedDefect)
	}
	if status[1010].CustomerID != status[1011].CustomerID {
		t.Error("orders of the same orphan code must share the recreated customer")
	}
}

func TestReportWriteFiles(t *testing.T) {
	r := buildFixture(t, testAccount)
	dir := filepath.Join(t.TempDir(), "report")
	if err := r.Report.WriteFiles(dir); err != nil {
		t.Fatal(err)
	}
	txt, err := os.ReadFile(filepath.Join(dir, "report.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(txt), "Vendas ignoradas: 1") {
		t.Fatalf("report.txt = %s", txt)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var back Report
	if err := json.Unmarshal(raw, &back); err != nil || back.OrdersRead != 13 {
		t.Fatalf("report.json: %v %+v", err, back)
	}
}
