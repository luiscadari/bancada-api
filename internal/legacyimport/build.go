package legacyimport

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/luiscadari/bancada-api/internal/platform/database"
	"github.com/luiscadari/bancada-api/internal/registry"
	"github.com/luiscadari/bancada-api/internal/serviceorder"
)

// Options says where the import goes and how open orders are judged.
type Options struct {
	AccountID  uuid.UUID
	BranchID   uuid.UUID
	Now        time.Time
	OpenMonths int
	TypeMap    map[string]string
}

// EquipmentRow is an equipment to insert. Apply swaps TypeID for the id of the
// account's equipment type named TypeName.
type EquipmentRow struct {
	registry.Equipment
	TypeName string
}

// Result is everything an import would write, built in memory.
type Result struct {
	Customers []registry.Customer
	Contacts  []registry.Contact
	Equipment []EquipmentRow
	Orders    []serviceorder.Order // Number is filled by Apply with the branch prefix
	History   []serviceorder.StatusChange
	Report    Report
}

const (
	placeholderName  = "Cliente não identificado (legado)"
	importReason     = "importação do sistema anterior"
	noDefect         = "Não informado"
	emptyKindLabel   = "(vazio)"
	customersTable   = "customers"
	contactsTable    = "customer_contacts"
	equipmentTable   = "equipment"
	ordersTable      = "service_orders"
	historyTable     = "order_status_history"
	placeholderKey   = "placeholder"
	customerFallback = 1997
)

// pendingOrder is a legacy order row on its way to becoming a service order.
type pendingOrder struct {
	row         LegacyOrder
	key         string // Conter#occurrence
	sequence    int64
	renumbered  bool // the legacy number was taken or invalid
	entry, exit *time.Time
	at          time.Time // created_at: entry, else exit, else Now
	idTime      time.Time
	customerKey string
}

type builder struct {
	opt       Options
	res       Result
	customers map[string]uuid.UUID // customer key -> id
	firstAt   map[string]time.Time // customer key -> time of its first order id
	documents map[string]bool
	equipment map[string]uuid.UUID // equipment key -> id
}

// Build turns legacy rows into Bancada rows following the design's mapping. It is pure:
// the same input always gives the same rows and ids.
func Build(customers []LegacyCustomer, orders []LegacyOrder, opt Options) Result {
	b := &builder{
		opt: opt, customers: map[string]uuid.UUID{}, firstAt: map[string]time.Time{},
		documents: map[string]bool{}, equipment: map[string]uuid.UUID{},
	}
	b.res.Report = Report{
		CustomersRead: len(customers), OrdersRead: len(orders),
		UnmappedTypes: map[string]int{}, ByStatus: map[string]int{},
	}
	known := map[string]bool{}
	for _, c := range customers {
		known[c.Code] = true
	}
	pending := b.pendingOrders(orders, known)

	for _, c := range customers {
		b.addLegacyCustomer(c)
	}
	for _, p := range pending {
		if _, done := b.customers[p.customerKey]; !done {
			b.addOrphan(p)
		}
	}
	for _, p := range pending {
		b.addOrder(p)
	}
	return b.res
}

// pendingOrders drops sales, parses dates, settles numbers (duplicates and invalid
// numbers go above the highest one) and picks each order's customer key.
func (b *builder) pendingOrders(orders []LegacyOrder, known map[string]bool) []pendingOrder {
	rep := &b.res.Report
	occurrence := map[string]int{}
	used := map[int64]bool{}
	var out []pendingOrder
	var renumber []int
	for _, o := range orders {
		key := fmt.Sprintf("%s#%d", o.Conter, occurrence[o.Conter])
		occurrence[o.Conter]++
		if IsSale(o.Kind) {
			rep.SalesSkipped++
			continue
		}
		p := pendingOrder{row: o, key: key}
		p.entry, _ = ParseDate(o.EntryDate)
		p.exit, _ = ParseDate(o.ExitDate)
		if p.entry == nil {
			rep.MissingDates++
		}
		if n, err := strconv.ParseInt(o.Conter, 10, 64); err == nil && n > 0 && !used[n] {
			p.sequence = n
			used[n] = true
			rep.MaxSequence = max(rep.MaxSequence, n)
		} else {
			renumber = append(renumber, len(out))
		}
		switch {
		case known[o.CustomerCode]:
			p.customerKey = "code:" + o.CustomerCode
		case o.ApName != "":
			p.customerKey = "orphan:" + o.CustomerCode
		default:
			p.customerKey = placeholderKey
		}
		out = append(out, p)
	}
	for _, i := range renumber {
		rep.MaxSequence++
		original, _ := strconv.ParseInt(out[i].row.Conter, 10, 64)
		out[i].sequence = rep.MaxSequence
		out[i].renumbered = true
		rep.DuplicateNumbers = append(rep.DuplicateNumbers, Renumbered{Original: original, Assigned: rep.MaxSequence})
	}
	for i := range out {
		p := &out[i]
		switch {
		case p.entry != nil:
			p.at = *p.entry
		case p.exit != nil:
			p.at = *p.exit
		default:
			p.at = b.opt.Now
		}
		// A renumbered order's id must not depend on its assigned number, which moves
		// when a later run brings higher legacy numbers: use the original one.
		idSeq := p.sequence
		if p.renumbered {
			idSeq, _ = strconv.ParseInt(p.row.Conter, 10, 64)
			idSeq = max(idSeq, 0)
		}
		p.idTime = OrderTime(p.at, idSeq)
		if first, ok := b.firstAt[p.customerKey]; !ok || p.idTime.Before(first) {
			b.firstAt[p.customerKey] = p.idTime
		}
	}
	return out
}

// customerInput is what the three kinds of customer (legacy, orphan, placeholder) share.
type customerInput struct {
	key, name, contactName, email, document string
	phones                                  []string // in preference order for the contact
	notes                                   []string
}

func (b *builder) addLegacyCustomer(c LegacyCustomer) {
	notes := []string{"Código no sistema anterior: " + c.Code}
	notes = appendLabeled(notes,
		"Endereço", c.Address, "Bairro", c.Neighborhood, "Cidade", c.City, "UF", c.Region, "CEP", c.CEP,
		"RG", c.RG, "Nascimento", c.BirthDate, "Filiação", c.Filiation, "Referência", c.Reference,
		"Convênio", c.Agreement, "Limite", c.Limit, "Restrição", c.Restriction)
	b.addCustomer(customerInput{
		key: "code:" + c.Code, name: c.Name, contactName: c.ContactName, email: c.Email, document: c.Document,
		phones: []string{c.Mobile, c.Phone, c.HomePhone}, notes: notes,
	})
}

func (b *builder) addOrphan(p pendingOrder) {
	if p.customerKey == placeholderKey {
		b.res.Report.OrphansPlaceholder++
		b.addCustomer(customerInput{key: placeholderKey, name: placeholderName,
			notes: []string{"Reúne as OS do sistema anterior sem cliente identificado."}})
		return
	}
	b.res.Report.OrphansRecreated++
	o := p.row
	notes := []string{"Recriado a partir das OS do sistema anterior (código " + o.CustomerCode + ")"}
	notes = appendLabeled(notes, "Endereço", o.ApAddress, "Cidade", o.ApCity)
	b.addCustomer(customerInput{
		key: p.customerKey, name: o.ApName, contactName: o.ApContact, document: o.ApDocument,
		phones: []string{o.ApPhone}, notes: notes,
	})
}

func (b *builder) addCustomer(in customerInput) {
	at, ok := b.firstAt[in.key]
	if !ok {
		code, _ := strconv.ParseInt(strings.TrimPrefix(in.key, "code:"), 10, 64)
		at = time.Date(customerFallback, 1, 1, 0, 0, 0, 0, location).Add(time.Duration(code) * time.Millisecond)
	}
	id := DeterministicID(at, b.opt.AccountID, customersTable, in.key)
	b.customers[in.key] = id

	typ, doc, docNote := b.document(in.document)
	notes := in.notes
	if docNote != "" {
		notes = append(notes, docNote)
	}
	var contactPhone string
	var otherPhones []string
	for _, ph := range in.phones {
		switch {
		case ph == "":
		case contactPhone == "":
			contactPhone = ph
		case ph != contactPhone:
			otherPhones = append(otherPhones, ph)
		}
	}
	if len(otherPhones) > 0 {
		notes = append(notes, "Outros telefones: "+strings.Join(otherPhones, ", "))
	}
	c := registry.Customer{
		Type: typ, Name: in.name, Document: doc, Notes: joinNotes(notes), LegalBasis: "contract",
	}
	c.ID, c.AccountID, c.CreatedAt, c.UpdatedAt = id, b.opt.AccountID, at, at
	b.res.Customers = append(b.res.Customers, c)

	email := strings.ToLower(strings.TrimSpace(in.email))
	if contactPhone == "" && email == "" {
		return
	}
	name := in.contactName
	if name == "" {
		name = in.name
	}
	ct := registry.Contact{CustomerID: id, Name: name, Phone: ptr(contactPhone), Email: ptr(email), IsPrimary: true}
	ct.ID = DeterministicID(at, b.opt.AccountID, contactsTable, in.key)
	ct.AccountID, ct.CreatedAt, ct.UpdatedAt = b.opt.AccountID, at, at
	b.res.Contacts = append(b.res.Contacts, ct)
}

// document returns the customer type, the document to store (nil when absent,
// invalid or repeated) and a note keeping the original when it was dropped.
func (b *builder) document(raw string) (string, *string, string) {
	digits := onlyDigits(raw)
	typ := registry.CustomerIndividual
	if len(digits) == 14 {
		typ = registry.CustomerCompany
	}
	if digits == "" {
		return typ, nil, ""
	}
	doc, err := registry.NormalizeDocument(typ, &raw)
	switch {
	case err != nil:
		b.res.Report.InvalidDocuments++
		return typ, nil, "Documento original: " + raw + " (inválido)"
	case b.documents[*doc]:
		b.res.Report.DuplicateDocuments++
		return typ, nil, "Documento original: " + raw + " (repetido em outro cliente)"
	}
	b.documents[*doc] = true
	return typ, doc, ""
}

func (b *builder) addOrder(p pendingOrder) {
	o := p.row
	rep := &b.res.Report
	status := MapStatus(o.Condition, p.entry, p.exit, b.opt.Now, b.opt.OpenMonths)
	rep.ByStatus[status]++
	if v, err := strconv.ParseFloat(strings.ReplaceAll(o.TotalValue, ",", "."), 64); err == nil && v > 0 {
		rep.WithValue++
	}
	if _, mapped := b.opt.TypeMap[normalize(o.Kind)]; !mapped {
		label := normalize(o.Kind)
		if label == "" {
			label = emptyKindLabel
		}
		b.res.Report.UnmappedTypes[label]++
	}
	customerID := b.customers[p.customerKey]
	equipmentID := b.addEquipment(p, customerID)

	order := serviceorder.Order{
		BranchID: b.opt.BranchID, Sequence: p.sequence, CustomerID: customerID, EquipmentID: equipmentID,
		Priority: "normal", Status: status, ReportedDefect: o.Defect,
		TechnicalReport: technicalReport(o), Accessories: ptr(o.Accessories),
		EntryChecklist: database.NewJSON(map[string]any{}),
	}
	if order.ReportedDefect == "" {
		order.ReportedDefect = noDefect
	}
	switch status {
	case serviceorder.StatusDelivered:
		order.DeliveredAt = p.exit
	case serviceorder.StatusReady:
		order.ReadyAt = &p.at
	case serviceorder.StatusAbandoned:
		order.AbandonedAt = &p.at
	}
	order.ID = DeterministicID(p.idTime, b.opt.AccountID, ordersTable, p.key)
	order.AccountID, order.CreatedAt, order.UpdatedAt = b.opt.AccountID, p.at, p.at
	b.res.Orders = append(b.res.Orders, order)

	reason := importReason
	b.res.History = append(b.res.History, serviceorder.StatusChange{
		ID:        DeterministicID(p.idTime, b.opt.AccountID, historyTable, p.key),
		AccountID: b.opt.AccountID, OrderID: order.ID, ToStatus: status, Reason: &reason, CreatedAt: p.at,
	})
}

// addEquipment returns the equipment of an order: shared by the customer's orders
// with the same serial number, otherwise one per order.
func (b *builder) addEquipment(p pendingOrder, customerID uuid.UUID) uuid.UUID {
	o := p.row
	key := "os:" + p.key
	if serial := normalize(o.Serial); serial != "" {
		key = p.customerKey + "|sn:" + serial
	}
	if id, ok := b.equipment[key]; ok {
		return id
	}
	e := EquipmentRow{TypeName: TypeName(o.Kind, b.opt.TypeMap)}
	e.CustomerID, e.Brand, e.Model, e.SerialNumber = customerID, ptr(o.Brand), ptr(o.Model), ptr(o.Serial)
	e.Attributes = database.NewJSON(map[string]any{})
	e.ID = DeterministicID(p.idTime, b.opt.AccountID, equipmentTable, key)
	e.AccountID, e.CreatedAt, e.UpdatedAt = b.opt.AccountID, p.at, p.at
	b.equipment[key] = e.ID
	b.res.Equipment = append(b.res.Equipment, e)
	return e.ID
}

// technicalReport keeps the legacy notes plus the fields Bancada has no column for.
func technicalReport(o LegacyOrder) *string {
	var parts []string
	for _, f := range [][2]string{
		{"técnico", o.Technician}, {"condição", o.Condition}, {"controle", o.Control}, {"posição", o.Position},
	} {
		if f[1] != "" {
			parts = append(parts, f[0]+": "+f[1])
		}
	}
	text := "Importado do sistema anterior"
	if len(parts) > 0 {
		text += " — " + strings.Join(parts, "; ")
	}
	if o.Notes != "" {
		text = o.Notes + "\n\n" + text
	}
	return &text
}

// appendLabeled appends "Label: value" for each non-empty value of label/value pairs.
func appendLabeled(lines []string, pairs ...string) []string {
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			lines = append(lines, pairs[i]+": "+pairs[i+1])
		}
	}
	return lines
}

func joinNotes(lines []string) *string {
	if len(lines) == 0 {
		return nil
	}
	s := strings.Join(lines, "\n")
	return &s
}

func ptr(s string) *string {
	if s = strings.TrimSpace(s); s == "" {
		return nil
	}
	return &s
}

func onlyDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
