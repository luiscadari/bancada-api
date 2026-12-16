package legacyimport

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

// LegacyCustomer is a row of the Clientes table. All fields are trimmed text.
type LegacyCustomer struct {
	Code, Name, ContactName, Address, Neighborhood, City, Region, CEP string
	Phone, Mobile, HomePhone, Email, Document, RG, BirthDate          string
	Reference, Agreement, Limit, Restriction, Filiation               string
}

// LegacyOrder is a row of the aparelho table, where the legacy system keeps its
// service orders (and, with Aparelho = VENDA, counter sales). All fields are trimmed text.
type LegacyOrder struct {
	CustomerCode, Conter, Kind, Brand, Model, Serial, Accessories, Defect string
	EntryDate, ExitDate, TotalValue, Condition, Technician, Control       string
	Position, Notes                                                       string
	ApName, ApAddress, ApCity, ApPhone, ApDocument, ApContact             string
}

// ReadCustomers reads Clientes.csv as exported by mdb-export.
func ReadCustomers(path string) ([]LegacyCustomer, error) {
	return readCSV(path, func(c *LegacyCustomer) map[string]*string {
		return map[string]*string{
			"CódigoDoCliente": &c.Code, "NomeDaEmpresa": &c.Name, "NomeDoContato": &c.ContactName,
			"Endereço": &c.Address, "Bairro": &c.Neighborhood, "Cidade": &c.City, "Região": &c.Region,
			"CEP": &c.CEP, "Telefone": &c.Phone, "CELULAR": &c.Mobile, "TelResidencial": &c.HomePhone,
			"EMAIL": &c.Email, "CFFouCNPJ": &c.Document, "RG": &c.RG, "DataDeNascimento": &c.BirthDate,
			"Referencial": &c.Reference, "CONVENIO": &c.Agreement, "Limite": &c.Limit,
			"Restricao": &c.Restriction, "FILIACAO": &c.Filiation,
		}
	})
}

// ReadOrders reads aparelho.csv as exported by mdb-export.
func ReadOrders(path string) ([]LegacyOrder, error) {
	return readCSV(path, func(o *LegacyOrder) map[string]*string {
		return map[string]*string{
			"CódigoDoCliente": &o.CustomerCode, "CONTER": &o.Conter, "Aparelho": &o.Kind, "Marca": &o.Brand,
			"Modelo": &o.Model, "Nº de Série": &o.Serial, "Acessórios": &o.Accessories,
			"Defeito Reclamado": &o.Defect, "Data de Entrada": &o.EntryDate, "Data de Saída": &o.ExitDate,
			"Valor Total": &o.TotalValue, "Condição": &o.Condition, "Tecnico": &o.Technician,
			"Controle": &o.Control, "Posição": &o.Position, "Anotacoes": &o.Notes,
			"Ap_NomeDaEmpresa": &o.ApName, "Ap_Endereço": &o.ApAddress, "Ap_Cidade": &o.ApCity,
			"Ap_Telefone": &o.ApPhone, "Ap_CFFouCNPJ": &o.ApDocument, "Ap_NomeDoContato": &o.ApContact,
		}
	})
}

// readCSV maps each record onto a T through the column→field pointers fields returns.
func readCSV[T any](path string, fields func(*T) map[string]*string) ([]T, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.LazyQuotes = true
	r.FieldsPerRecord = -1
	header, err := r.Read()
	if err != nil {
		return nil, fmt.Errorf("%s: cabeçalho: %w", path, err)
	}
	index := map[string]int{}
	for i, h := range header {
		index[strings.TrimPrefix(strings.TrimSpace(h), "\ufeff")] = i
	}
	var zero T
	var missing []string
	for col := range fields(&zero) {
		if _, ok := index[col]; !ok {
			missing = append(missing, col)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, fmt.Errorf("%s: colunas ausentes: %s", path, strings.Join(missing, ", "))
	}
	var out []T
	for line := 2; ; line++ {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%s: registro %d: %w", path, line, err)
		}
		var row T
		for col, dst := range fields(&row) {
			if i := index[col]; i < len(rec) {
				*dst = strings.TrimSpace(rec[i])
			}
		}
		out = append(out, row)
	}
}
