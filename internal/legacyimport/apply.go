package legacyimport

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/luiscadari/bancada-api/internal/identity"
	"github.com/luiscadari/bancada-api/internal/platform/actor"
	"github.com/luiscadari/bancada-api/internal/platform/audit"
	"github.com/luiscadari/bancada-api/internal/platform/database"
	"github.com/luiscadari/bancada-api/internal/registry"
)

const batchSize = 500

// Apply writes r into the account in a single tenant transaction, as bancada_app.
// Rows already present (same id) are left alone, so running it again inserts only
// what is new. It refuses, writing nothing, when the branch already has a different
// order with one of the imported numbers. The rows are written with no actor in the
// context, so they are not audited one by one; the run gets one audit entry.
func Apply(ctx context.Context, db *gorm.DB, opt Options, ownerEmail string, r *Result) error {
	return database.TenantTx(ctx, db, opt.AccountID, func(ctx context.Context) error {
		tx := database.Conn(ctx)
		ownerID, err := findOwner(tx, ownerEmail)
		if err != nil {
			return err
		}
		var prefix string
		if err := tx.Raw(`SELECT os_prefix FROM branches WHERE id = ? AND deleted_at IS NULL`, opt.BranchID).Scan(&prefix).Error; err != nil {
			return err
		}
		if prefix == "" {
			return fmt.Errorf("filial não encontrada: %s", opt.BranchID)
		}
		if err := checkNumberConflicts(tx, opt.BranchID, r); err != nil {
			return err
		}
		if err := checkReservedBlocks(tx, opt.BranchID, r.Report.MaxSequence); err != nil {
			return err
		}
		if err := resolveDocumentConflicts(tx, r); err != nil {
			return err
		}
		equipment, err := resolveTypes(tx, opt.AccountID, ownerID, r.Equipment)
		if err != nil {
			return err
		}
		stampAuthors(r, ownerID, prefix)

		r.Report.Inserted, r.Report.AlreadyPresent = map[string]int{}, map[string]int{}
		steps := []struct {
			table string
			run   func() (int64, int, error)
		}{
			{customersTable, func() (int64, int, error) { return insert(tx, r.Customers) }},
			{contactsTable, func() (int64, int, error) { return insert(tx, r.Contacts) }},
			{equipmentTable, func() (int64, int, error) { return insert(tx, equipment) }},
			{ordersTable, func() (int64, int, error) { return insert(tx, r.Orders) }},
			{historyTable, func() (int64, int, error) { return insert(tx, r.History) }},
		}
		for _, s := range steps {
			n, total, err := s.run()
			if err != nil {
				return fmt.Errorf("gravando %s: %w", s.table, err)
			}
			r.Report.Inserted[s.table] = int(n)
			r.Report.AlreadyPresent[s.table] = total - int(n)
		}
		res := tx.Exec(`UPDATE branch_counters SET next_number = GREATEST(next_number, ?) WHERE branch_id = ?`,
			r.Report.MaxSequence+1, opt.BranchID)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return fmt.Errorf("contador de OS da filial não encontrado: %s", opt.BranchID)
		}
		a := &actor.Actor{AccountID: opt.AccountID, UserID: ownerID, BranchID: &opt.BranchID}
		return audit.Record(actor.With(ctx, a), "legacy_import", nil, "import", r.Report)
	})
}

// insert writes rows in batches, skipping ids that already exist. It returns how
// many were inserted and how many were given.
func insert[T any](tx *gorm.DB, rows []T) (int64, int, error) {
	if len(rows) == 0 {
		return 0, 0, nil
	}
	res := tx.Session(&gorm.Session{}).
		Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoNothing: true}).
		CreateInBatches(&rows, batchSize)
	return res.RowsAffected, len(rows), res.Error
}

func findOwner(tx *gorm.DB, email string) (uuid.UUID, error) {
	var ids []uuid.UUID
	err := tx.Raw(`SELECT u.id FROM users u JOIN user_branch_roles r ON r.user_id = u.id
		WHERE lower(u.email) = lower(?) AND r.role = ? AND u.deleted_at IS NULL LIMIT 1`,
		strings.TrimSpace(email), actor.RoleOwner).Scan(&ids).Error
	if err != nil {
		return uuid.Nil, err
	}
	if len(ids) == 0 {
		return uuid.Nil, fmt.Errorf("dono não encontrado: %s", email)
	}
	return ids[0], nil
}

// checkNumberConflicts refuses the import when the branch has an order, other than
// the imported ones, with an imported number: ON CONFLICT would skip it silently. It
// also lists, in StaleOrders, imported orders already stored with another status:
// they are not updated.
func checkNumberConflicts(tx *gorm.DB, branchID uuid.UUID, r *Result) error {
	type stored struct {
		ID       uuid.UUID
		Sequence int64
		Status   string
	}
	var existing []stored
	if err := tx.Raw(`SELECT id, sequence, status FROM service_orders WHERE branch_id = ?`, branchID).Scan(&existing).Error; err != nil {
		return err
	}
	bySeq := make(map[int64]stored, len(existing))
	for _, e := range existing {
		bySeq[e.Sequence] = e
	}
	var clash []int64
	r.Report.StaleOrders = nil
	for _, o := range r.Orders {
		e, ok := bySeq[o.Sequence]
		switch {
		case !ok:
		case e.ID != o.ID:
			clash = append(clash, o.Sequence)
		case e.Status != o.Status:
			r.Report.StaleOrders = append(r.Report.StaleOrders, o.Sequence)
		}
	}
	sort.Slice(r.Report.StaleOrders, func(i, j int) bool { return r.Report.StaleOrders[i] < r.Report.StaleOrders[j] })
	if len(clash) == 0 {
		return nil
	}
	sort.Slice(clash, func(i, j int) bool { return clash[i] < clash[j] })
	nums := make([]string, len(clash))
	for i, n := range clash {
		nums[i] = fmt.Sprint(n)
	}
	return fmt.Errorf("a filial já tem OS com estes números: %s", strings.Join(nums, ", "))
}

// checkReservedBlocks refuses the import when a device holds a reserved block of
// numbers that overlaps the imported ones: orders it opens offline would collide.
func checkReservedBlocks(tx *gorm.DB, branchID uuid.UUID, maxSequence int64) error {
	var blocks []struct{ RangeStart, RangeEnd int64 }
	if err := tx.Raw(`SELECT range_start, range_end FROM number_blocks
		WHERE branch_id = ? AND deleted_at IS NULL AND range_start <= ? ORDER BY range_start`,
		branchID, maxSequence).Scan(&blocks).Error; err != nil {
		return err
	}
	if len(blocks) == 0 {
		return nil
	}
	ranges := make([]string, len(blocks))
	for i, b := range blocks {
		ranges[i] = fmt.Sprintf("%d–%d", b.RangeStart, b.RangeEnd)
	}
	return fmt.Errorf("a filial tem bloco de numeração reservado por dispositivo que coincide com números importados (%s): "+
		"importe antes de conectar dispositivos à filial", strings.Join(ranges, ", "))
}

// resolveDocumentConflicts drops the document of imported customers whose CPF/CNPJ
// already belongs to another customer of the account, keeping it in the notes.
func resolveDocumentConflicts(tx *gorm.DB, r *Result) error {
	var existing []struct {
		ID       uuid.UUID
		Document string
	}
	if err := tx.Raw(`SELECT id, document FROM customers WHERE document IS NOT NULL`).Scan(&existing).Error; err != nil {
		return err
	}
	byDoc := make(map[string]uuid.UUID, len(existing))
	for _, e := range existing {
		byDoc[e.Document] = e.ID
	}
	for i := range r.Customers {
		c := &r.Customers[i]
		if c.Document == nil {
			continue
		}
		if id, ok := byDoc[*c.Document]; ok && id != c.ID {
			note := "Documento original: " + *c.Document + " (já cadastrado em outro cliente da conta)"
			if c.Notes != nil {
				note = *c.Notes + "\n" + note
			}
			c.Notes, c.Document = &note, nil
			r.Report.DocumentConflicts++
		}
	}
	return nil
}

// resolveTypes points each equipment at the account's type with its TypeName,
// creating the types that do not exist yet.
func resolveTypes(tx *gorm.DB, accountID, ownerID uuid.UUID, rows []EquipmentRow) ([]registry.Equipment, error) {
	var types []struct {
		ID   uuid.UUID
		Name string
	}
	if err := tx.Raw(`SELECT id, name FROM equipment_types WHERE deleted_at IS NULL ORDER BY id`).Scan(&types).Error; err != nil {
		return nil, err
	}
	byName := map[string]uuid.UUID{}
	for _, t := range types {
		if _, ok := byName[strings.ToLower(t.Name)]; !ok {
			byName[strings.ToLower(t.Name)] = t.ID
		}
	}
	out := make([]registry.Equipment, len(rows))
	for i, row := range rows {
		key := strings.ToLower(row.TypeName)
		id, ok := byName[key]
		if !ok {
			t := registry.EquipmentType{Name: row.TypeName, Active: true, FieldSchema: database.NewJSON(map[string]any{})}
			t.ID = DeterministicID(time.Unix(0, 0), accountID, "equipment_types", key)
			t.AccountID, t.CreatedBy, t.UpdatedBy = accountID, &ownerID, &ownerID
			if _, _, err := insert(tx, []registry.EquipmentType{t}); err != nil {
				return nil, fmt.Errorf("criando tipo %q: %w", row.TypeName, err)
			}
			id = t.ID
			byName[key] = id
		}
		out[i] = row.Equipment
		out[i].TypeID = id
		out[i].CreatedBy, out[i].UpdatedBy = &ownerID, &ownerID
	}
	return out, nil
}

// stampAuthors sets the owner as author of every row and the branch number format.
func stampAuthors(r *Result, ownerID uuid.UUID, prefix string) {
	for i := range r.Customers {
		r.Customers[i].CreatedBy, r.Customers[i].UpdatedBy = &ownerID, &ownerID
	}
	for i := range r.Contacts {
		r.Contacts[i].CreatedBy, r.Contacts[i].UpdatedBy = &ownerID, &ownerID
	}
	for i := range r.Orders {
		o := &r.Orders[i]
		o.CreatedBy, o.UpdatedBy = &ownerID, &ownerID
		o.Number = identity.FormatNumber(prefix, o.Sequence)
	}
	for i := range r.History {
		r.History[i].UserID = &ownerID
	}
}
