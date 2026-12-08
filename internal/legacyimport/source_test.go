package legacyimport

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadFixture(t *testing.T) {
	customers, err := ReadCustomers("testdata/Clientes.csv")
	if err != nil {
		t.Fatal(err)
	}
	if len(customers) != 6 {
		t.Fatalf("customers = %d, want 6", len(customers))
	}
	if c := customers[0]; c.Code != "1" || c.Name != "Maria Exemplo" || c.Mobile != "(19) 99999-0001" || c.Document != "529.982.247-25" {
		t.Fatalf("first customer = %+v", c)
	}

	orders, err := ReadOrders("testdata/aparelho.csv")
	if err != nil {
		t.Fatal(err)
	}
	if len(orders) != 13 {
		t.Fatalf("orders = %d, want 13", len(orders))
	}
	o := orders[1]
	if o.Conter != "1002" || o.Kind != "impressora" || o.Serial != "sn-a" {
		t.Fatalf("second order = %+v", o)
	}
	if !strings.Contains(o.Notes, "\n") || !strings.Contains(o.Notes, "ção") {
		t.Fatalf("multi-line memo lost: %q", o.Notes)
	}
}

func TestReadMissingColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aparelho.csv")
	if err := os.WriteFile(path, []byte("CódigoDoCliente,Aparelho\n1,X\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := ReadOrders(path)
	if err == nil || !strings.Contains(err.Error(), "CONTER") {
		t.Fatalf("want an error naming CONTER, got %v", err)
	}
}
