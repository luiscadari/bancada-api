package legacyimport

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/luiscadari/bancada-api/internal/serviceorder"
)

func TestMapStatus(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, location)
	ago := func(months int) *time.Time { d := now.AddDate(0, -months, 0); return &d }
	exit := ago(1)
	cases := []struct {
		name      string
		condition string
		entry     *time.Time
		exit      *time.Time
		want      string
	}{
		{"closed code 5", "5", ago(2), exit, serviceorder.StatusDelivered},
		{"refused with exit", "RECUASDO", ago(2), exit, serviceorder.StatusDelivered},
		{"no repair with exit", "S.C.D.C", ago(30), exit, serviceorder.StatusDelivered},
		{"refused open recent", "RECUSADO", ago(2), nil, serviceorder.StatusAwaitingPickup},
		{"no repair open recent", "S.C.D.C", ago(2), nil, serviceorder.StatusAwaitingPickup},
		{"ready open recent", "pronto", ago(2), nil, serviceorder.StatusReady},
		{"other open recent", "4", ago(2), nil, serviceorder.StatusReceived},
		{"open older than window", "4", ago(13), nil, serviceorder.StatusAbandoned},
		{"no dates at all", "", nil, nil, serviceorder.StatusAbandoned},
	}
	for _, c := range cases {
		if got := MapStatus(c.condition, c.entry, c.exit, now, 12); got != c.want {
			t.Errorf("%s: MapStatus(%q) = %s, want %s", c.name, c.condition, got, c.want)
		}
	}
}

func TestTypeName(t *testing.T) {
	path := filepath.Join(t.TempDir(), "types.csv")
	if err := os.WriteFile(path, []byte("valor_legado,tipo\nIMPRESSORA,Impressora\n not book ,Notebook\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := LoadTypeMap(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := TypeName(" impressora", m); got != "Impressora" {
		t.Fatalf("mapped = %q", got)
	}
	if got := TypeName("NOT BOOK", m); got != "Notebook" {
		t.Fatalf("mapped with spaces = %q", got)
	}
	if got := TypeName("NOBREAK", m); got != "Outros" {
		t.Fatalf("unmapped = %q", got)
	}
	if empty, err := LoadTypeMap(""); err != nil || len(empty) != 0 {
		t.Fatalf("LoadTypeMap(\"\") = %v, %v", empty, err)
	}
	for _, kind := range []string{" venda ", "VALE", "haver", "CREDITO", "crédito"} {
		if !IsSale(kind) {
			t.Fatalf("IsSale(%q) = false; VENDA, VALE, HAVER and CREDITO are not service", kind)
		}
	}
	if IsSale("VENDAS DIVERSAS") || IsSale("VISITA") {
		t.Fatal("IsSale must match only VENDA, VALE, HAVER and CREDITO")
	}
}
