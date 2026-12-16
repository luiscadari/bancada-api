package legacyimport

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/luiscadari/bancada-api/internal/apptest"
	"github.com/luiscadari/bancada-api/internal/platform/actor"
	"github.com/luiscadari/bancada-api/internal/platform/database"
	"github.com/luiscadari/bancada-api/internal/serviceorder"
)

var env *apptest.Env

func TestMain(m *testing.M) { apptest.Main(m, &env) }

// fixtureFor builds the fixture for a freshly signed-up tenant. mutate, if not nil,
// changes the legacy orders before building.
func fixtureFor(t *testing.T, tn apptest.Tenant, mutate func([]LegacyOrder) []LegacyOrder) (Options, Result) {
	t.Helper()
	customers, err := ReadCustomers("testdata/Clientes.csv")
	if err != nil {
		t.Fatal(err)
	}
	orders, err := ReadOrders("testdata/aparelho.csv")
	if err != nil {
		t.Fatal(err)
	}
	if mutate != nil {
		orders = mutate(orders)
	}
	opt := Options{
		AccountID: uuid.MustParse(tn.AccountID), BranchID: uuid.MustParse(tn.BranchID),
		Now: fixtureNow, OpenMonths: 12, TypeMap: map[string]string{"IMPRESSORA": "Impressora"},
	}
	return opt, Build(customers, orders, opt)
}

func applyFixture(t *testing.T, tn apptest.Tenant) (Options, Result) {
	t.Helper()
	opt, r := fixtureFor(t, tn, nil)
	if err := Apply(context.Background(), env.App.AppDB, opt, tn.Email, &r); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	return opt, r
}

func count(t *testing.T, accountID uuid.UUID, table, where string, args ...any) int64 {
	t.Helper()
	var n int64
	err := database.TenantTx(context.Background(), env.App.AppDB, accountID, func(ctx context.Context) error {
		q := database.Conn(ctx).Table(table)
		if where != "" {
			q = q.Where(where, args...)
		}
		return q.Count(&n).Error
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestApplyImportsFixture(t *testing.T) {
	tn := apptest.SignupWith(t, env, true)
	_, r := applyFixture(t, tn)

	res := tn.Client.Do(t, http.MethodGet, "/v1/service-orders?q=MAT-001001", nil)
	items := res.Items(t)
	if res.Status != http.StatusOK || len(items) != 1 || items[0]["status"] != serviceorder.StatusDelivered {
		t.Fatalf("search 1001: %d %s", res.Status, res.Body)
	}
	open := tn.Client.Do(t, http.MethodGet, "/v1/service-orders?q=MAT-001006", nil).Items(t)
	if len(open) != 1 || open[0]["status"] != serviceorder.StatusReceived {
		t.Fatalf("open order 1006 = %v", open)
	}

	var maria uuid.UUID
	for _, c := range r.Customers {
		if c.Name == "Maria Exemplo" {
			maria = c.ID
		}
	}
	hist := tn.Client.Do(t, http.MethodGet, "/v1/customers/"+maria.String()+"/history", nil)
	var numbers []string
	for _, it := range hist.Items(t) {
		numbers = append(numbers, it["number"].(string))
	}
	if strings.Join(numbers, ",") != "MAT-900001,MAT-001002,MAT-001001" {
		t.Fatalf("history order = %v (%s)", numbers, hist.Body)
	}
}

func TestApplyIsIdempotent(t *testing.T) {
	tn := apptest.SignupWith(t, env, true)
	opt, _ := applyFixture(t, tn)
	before := count(t, opt.AccountID, "service_orders", "")

	_, again := fixtureFor(t, tn, nil)
	if err := Apply(context.Background(), env.App.AppDB, opt, tn.Email, &again); err != nil {
		t.Fatal(err)
	}
	for table, n := range again.Report.Inserted {
		if n != 0 {
			t.Errorf("second run inserted %d rows into %s", n, table)
		}
	}
	if after := count(t, opt.AccountID, "service_orders", ""); after != before || before != 9 {
		t.Fatalf("orders before %d after %d, want 9", before, after)
	}
}

func TestApplyIncrementalRun(t *testing.T) {
	tn := apptest.SignupWith(t, env, true)
	opt, first := applyFixture(t, tn)

	_, second := fixtureFor(t, tn, func(o []LegacyOrder) []LegacyOrder {
		return append(o, LegacyOrder{CustomerCode: "1", Conter: "1014", Kind: "IMPRESSORA",
			Defect: "Nova", EntryDate: "11/28/26 00:00:00", Condition: "4"})
	})
	for i := range first.Orders {
		if first.Orders[i].ID != second.Orders[i].ID {
			t.Fatalf("order %d changed id", first.Orders[i].Sequence)
		}
	}
	if err := Apply(context.Background(), env.App.AppDB, opt, tn.Email, &second); err != nil {
		t.Fatal(err)
	}
	if n := second.Report.Inserted["service_orders"]; n != 1 {
		t.Fatalf("incremental run inserted %d orders, want 1", n)
	}
}

func TestApplyBumpsCounter(t *testing.T) {
	tn := apptest.SignupWith(t, env, true)
	opt, r := applyFixture(t, tn)
	var next int64
	a := &actor.Actor{AccountID: opt.AccountID, UserID: uuid.MustParse(tn.UserID), Grants: []actor.Grant{{Role: actor.RoleOwner}}}
	err := database.TenantTx(context.Background(), env.App.AppDB, opt.AccountID, func(ctx context.Context) error {
		_, n, err := env.App.Identity.NextNumber(actor.With(ctx, a), opt.BranchID)
		next = n
		return err
	})
	if err != nil || next != r.Report.MaxSequence+1 {
		t.Fatalf("next number = %d (%v), want %d", next, err, r.Report.MaxSequence+1)
	}
}

func TestApplyRefusesNumberConflict(t *testing.T) {
	tn := apptest.SignupWith(t, env, true)
	opt, _ := applyFixture(t, tn)
	// Same number 1001, different record (another entry date gives another id).
	_, other := fixtureFor(t, tn, func(o []LegacyOrder) []LegacyOrder {
		o[0].EntryDate = "01/01/04 00:00:00"
		return o
	})
	customersBefore := count(t, opt.AccountID, "customers", "")
	err := Apply(context.Background(), env.App.AppDB, opt, tn.Email, &other)
	if err == nil || !strings.Contains(err.Error(), "1001") {
		t.Fatalf("want a conflict naming 1001, got %v", err)
	}
	if after := count(t, opt.AccountID, "customers", ""); after != customersBefore {
		t.Fatalf("customers changed from %d to %d after a refused import", customersBefore, after)
	}
}

func TestApplyDocumentConflict(t *testing.T) {
	tn := apptest.SignupWith(t, env, true)
	res := tn.Client.Do(t, http.MethodPost, "/v1/customers", map[string]any{
		"type": "individual", "name": "Já Cadastrada", "document": "52998224725",
	})
	if res.Status != http.StatusCreated {
		t.Fatalf("create customer: %d %s", res.Status, res.Body)
	}
	opt, r := applyFixture(t, tn)
	if r.Report.DocumentConflicts != 1 {
		t.Fatalf("DocumentConflicts = %d, want 1", r.Report.DocumentConflicts)
	}
	if n := count(t, opt.AccountID, "customers", "name = ? AND document IS NULL", "Maria Exemplo"); n != 1 {
		t.Fatalf("Maria imported with document kept (%d rows without document)", n)
	}
}

func TestApplyIsTenantScoped(t *testing.T) {
	tn := apptest.SignupWith(t, env, true)
	applyFixture(t, tn)
	other := apptest.Signup(t, env)
	if n := count(t, uuid.MustParse(other.AccountID), "customers", "name = ?", "Maria Exemplo"); n != 0 {
		t.Fatalf("another account sees %d imported customers", n)
	}
}

func TestApplyAuditsOnce(t *testing.T) {
	tn := apptest.SignupWith(t, env, true)
	opt, _ := applyFixture(t, tn)
	if n := count(t, opt.AccountID, "audit_log", "entity = ?", "legacy_import"); n != 1 {
		t.Fatalf("legacy_import audit entries = %d, want 1", n)
	}
	if n := count(t, opt.AccountID, "audit_log", "entity = ?", "service_orders"); n != 0 {
		t.Fatalf("per-row audit entries for service_orders = %d, want 0", n)
	}
}

// Numbers a device reserved before the import would collide with imported ones.
func TestApplyRefusesReservedNumberBlock(t *testing.T) {
	tn := apptest.SignupWith(t, env, true)
	deviceID := uuid.Must(uuid.NewV7()).String()
	res := apptest.Client{Env: env}.Do(t, http.MethodPost, "/v1/auth/login", map[string]any{
		"email": tn.Email, "password": tn.Password,
		"device": map[string]any{"id": deviceID, "branch_id": tn.BranchID, "name": "Balcão 1", "platform": "windows"},
	})
	if res.Status != http.StatusOK {
		t.Fatalf("device login: %d %s", res.Status, res.Body)
	}
	device := apptest.Client{Env: env, Token: res.JSON(t)["access_token"].(string)}
	if block := device.Do(t, http.MethodPost, "/v1/devices/"+deviceID+"/number-blocks", nil); block.Status != http.StatusCreated {
		t.Fatalf("reserve block: %d %s", block.Status, block.Body)
	}
	opt, r := fixtureFor(t, tn, nil)
	err := Apply(context.Background(), env.App.AppDB, opt, tn.Email, &r)
	if err == nil || !strings.Contains(err.Error(), "bloco") {
		t.Fatalf("want a refusal naming the reserved block, got %v", err)
	}
	if n := count(t, opt.AccountID, "customers", "name = ?", "Maria Exemplo"); n != 0 {
		t.Fatalf("refused import wrote %d customers", n)
	}
}

// An order that changed in Access after the test run is not updated: the report must say so.
func TestApplyReportsStaleOrders(t *testing.T) {
	tn := apptest.SignupWith(t, env, true)
	opt, _ := applyFixture(t, tn)
	_, later := fixtureFor(t, tn, func(o []LegacyOrder) []LegacyOrder {
		for i := range o {
			if o[i].Conter == "1006" {
				o[i].ExitDate = "11/30/26 00:00:00"
			}
		}
		return o
	})
	if err := Apply(context.Background(), env.App.AppDB, opt, tn.Email, &later); err != nil {
		t.Fatal(err)
	}
	if got := later.Report.StaleOrders; len(got) != 1 || got[0] != 1006 {
		t.Fatalf("StaleOrders = %v, want [1006]", got)
	}
}
