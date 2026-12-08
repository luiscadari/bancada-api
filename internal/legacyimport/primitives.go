// Package legacyimport moves the records of the legacy ControleData system (Visual
// Basic + Microsoft Access) into Bancada: customers, equipment and service orders,
// keeping the original order numbers and dates. The .mdb is first exported to CSV
// (scripts/legacy-export.sh); this package reads the CSV, builds every row in memory
// (Build, also used by the dry run) and writes them in one tenant transaction (Apply).
//
// Ids are deterministic UUIDv7: re-running the import inserts only what is new.
// See docs/superpowers/specs/2026-12-04-legacy-access-import-design.md.
package legacyimport

import (
	"crypto/sha256"
	"fmt"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // America/Sao_Paulo without system zoneinfo

	"github.com/google/uuid"
)

// location is the time zone of the legacy dates, which carry none.
var location = mustLocation("America/Sao_Paulo")

func mustLocation(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return loc
}

// ParseDate reads a date exported by mdb-export ("MM/DD/YY HH:MM:SS"). Two-digit
// years follow the Access pivot: 00–29 are 2000s, 30–99 are 1900s. Empty means no date.
func ParseDate(s string) (*time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	datePart, timePart, _ := strings.Cut(s, " ")
	p := strings.Split(datePart, "/")
	if len(p) != 3 || len(p[2]) != 2 {
		return nil, fmt.Errorf("data inválida %q", s)
	}
	month, err1 := strconv.Atoi(p[0])
	day, err2 := strconv.Atoi(p[1])
	yy, err3 := strconv.Atoi(p[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return nil, fmt.Errorf("data inválida %q", s)
	}
	year := 1900 + yy
	if yy < 30 {
		year = 2000 + yy
	}
	var hour, minute, sec int
	if timePart != "" {
		if _, err := fmt.Sscanf(timePart, "%d:%d:%d", &hour, &minute, &sec); err != nil {
			return nil, fmt.Errorf("hora inválida %q", s)
		}
	}
	t := time.Date(year, time.Month(month), day, hour, minute, sec, 0, location)
	if t.Year() != year || int(t.Month()) != month || t.Day() != day {
		return nil, fmt.Errorf("data inválida %q", s)
	}
	return &t, nil
}

// DeterministicID returns a UUIDv7 whose 48-bit timestamp is at and whose remaining
// bits come from a hash of (account, table, key): the same legacy record always gets
// the same id, and ids sort by the record's original time.
func DeterministicID(at time.Time, accountID uuid.UUID, table, key string) uuid.UUID {
	h := sha256.Sum256([]byte(accountID.String() + "|" + table + "|" + key))
	var u uuid.UUID
	ms := uint64(max(at.UnixMilli(), 0))
	for i := 0; i < 6; i++ {
		u[i] = byte(ms >> (40 - 8*i))
	}
	copy(u[6:], h[:10])
	u[6] = 0x70 | (u[6] & 0x0f) // version 7
	u[8] = 0x80 | (u[8] & 0x3f) // RFC 4122 variant
	return u
}

// OrderTime is the time used for an order's id: its entry day plus sequence
// milliseconds, so orders entered on the same day keep their number order.
func OrderTime(entry time.Time, sequence int64) time.Time {
	y, m, d := entry.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, entry.Location()).Add(time.Duration(sequence) * time.Millisecond)
}
