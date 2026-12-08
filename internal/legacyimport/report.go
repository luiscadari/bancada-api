package legacyimport

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Renumbered is a legacy order number that was already taken (or not a number) and
// got a new one above the highest legacy number.
type Renumbered struct {
	Original int64 `json:"original"`
	Assigned int64 `json:"assigned"`
}

// Report says what an import read, wrote and set aside. Nothing is dropped without
// appearing here.
type Report struct {
	CustomersRead      int `json:"customers_read"`
	OrdersRead         int `json:"orders_read"`
	SalesSkipped       int `json:"sales_skipped"`
	OrphansSkipped     int `json:"orphans_skipped"`
	NoKindSkipped      int `json:"no_kind_skipped"`
	InvalidDocuments   int `json:"invalid_documents"`
	DuplicateDocuments int `json:"duplicate_documents"`
	DocumentConflicts  int `json:"document_conflicts"`
	MissingDates       int `json:"missing_dates"`
	WithValue          int `json:"with_value"`

	DuplicateNumbers []Renumbered   `json:"duplicate_numbers"`
	UnmappedTypes    map[string]int `json:"unmapped_types"`
	ByStatus         map[string]int `json:"by_status"`
	MaxSequence      int64          `json:"max_sequence"`

	StaleOrders    []int64        `json:"stale_orders,omitempty"`
	Inserted       map[string]int `json:"inserted,omitempty"`
	AlreadyPresent map[string]int `json:"already_present,omitempty"`
}

// WriteFiles writes report.txt (for people) and report.json into dir.
func (r Report) WriteFiles(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "report.json"), raw, 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "report.txt"), []byte(r.Text()), 0o600)
}

// Text is the report in Portuguese, for the person running the import.
func (r Report) Text() string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	line("Clientes lidos: %d", r.CustomersRead)
	line("OS lidas: %d", r.OrdersRead)
	line("Vendas ignoradas: %d (VENDA, VALE, HAVER e CREDITO)", r.SalesSkipped)
	line("OS sem aparelho informado, ignoradas por ora: %d", r.NoKindSkipped)
	line("OS sem cliente no sistema anterior, ignoradas: %d", r.OrphansSkipped)
	line("Documentos inválidos (guardados nas observações): %d", r.InvalidDocuments)
	line("Documentos repetidos (guardados nas observações): %d", r.DuplicateDocuments)
	line("Documentos já existentes na conta: %d", r.DocumentConflicts)
	line("OS sem data de entrada: %d", r.MissingDates)
	line("OS com valor no Access (não importado): %d", r.WithValue)
	line("Maior número de OS: %d", r.MaxSequence)
	section := func(title string, m map[string]int) {
		if len(m) == 0 {
			return
		}
		line("\n%s:", title)
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return m[keys[i]] > m[keys[j]] || (m[keys[i]] == m[keys[j]] && keys[i] < keys[j]) })
		for _, k := range keys {
			line("  %-40s %d", k, m[k])
		}
	}
	section("OS por status de destino", r.ByStatus)
	if len(r.DuplicateNumbers) > 0 {
		line("\nNúmeros de OS renumerados:")
		for _, d := range r.DuplicateNumbers {
			line("  %d -> %d", d.Original, d.Assigned)
		}
	}
	section("Tipos de aparelho sem mapeamento (vão para \"Outros\")", r.UnmappedTypes)
	if len(r.StaleOrders) > 0 {
		line("\nOS já importadas que mudaram de status no Access (não foram atualizadas): %d", len(r.StaleOrders))
		for _, n := range r.StaleOrders {
			line("  %d", n)
		}
	}
	section("Gravados", r.Inserted)
	section("Já existiam", r.AlreadyPresent)
	return b.String()
}
