package legacyimport

import (
	"encoding/csv"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/luiscadari/bancada-api/internal/serviceorder"
)

// OtherTypeName is the equipment type of legacy kinds missing from the type map.
const OtherTypeName = "Outros"

// normalize upper-cases and trims a legacy text and drops its dots ("S.C.D.C" → "SCDC").
func normalize(s string) string {
	return strings.ReplaceAll(strings.ToUpper(strings.TrimSpace(s)), ".", "")
}

// MapStatus turns the free-text Condição of a legacy order into a Bancada status
// (spec, "Ordens de serviço"). An order with an exit date left the shop: delivered.
// Without one, it stays open only if it entered within openMonths before now.
func MapStatus(condition string, entry, exit *time.Time, now time.Time, openMonths int) string {
	if exit != nil {
		return serviceorder.StatusDelivered
	}
	if entry == nil || entry.Before(now.AddDate(0, -openMonths, 0)) {
		return serviceorder.StatusAbandoned
	}
	c := normalize(condition)
	switch {
	case strings.HasPrefix(c, "RECU"), c == "SCDC":
		return serviceorder.StatusAwaitingPickup
	case c == "PRONTO":
		return serviceorder.StatusReady
	default:
		return serviceorder.StatusReceived
	}
}

// LoadTypeMap reads a "valor_legado,tipo" CSV mapping legacy Aparelho values to
// equipment type names. An empty path means no mapping.
func LoadTypeMap(path string) (map[string]string, error) {
	m := map[string]string{}
	if path == "" {
		return m, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.FieldsPerRecord = 2
	rows, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("mapa de tipos %s: %w", path, err)
	}
	for i, row := range rows {
		if i == 0 && normalize(row[0]) == "VALOR_LEGADO" {
			continue
		}
		if name := strings.TrimSpace(row[1]); name != "" {
			m[normalize(row[0])] = name
		}
	}
	return m, nil
}

// TypeName is the equipment type name of a legacy Aparelho value.
func TypeName(kind string, typeMap map[string]string) string {
	if name, ok := typeMap[normalize(kind)]; ok {
		return name
	}
	return OtherTypeName
}

// IsSale reports whether a legacy order row is not a service: a counter sale (VENDA)
// or a money entry (VALE, HAVER, CREDITO). Such rows are not imported.
func IsSale(kind string) bool {
	switch normalize(kind) {
	case "VENDA", "VALE", "HAVER", "CREDITO", "CRÉDITO":
		return true
	}
	return false
}
