package legacyimport

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestParseDate(t *testing.T) {
	cases := map[string]string{
		"03/15/98 00:00:00": "1998-03-15",
		"12/31/29 00:00:00": "2029-12-31",
		"01/02/30 00:00:00": "1930-01-02",
		"07/04/05 14:30:00": "2005-07-04",
	}
	for in, want := range cases {
		got, err := ParseDate(in)
		if err != nil {
			t.Fatalf("ParseDate(%q): %v", in, err)
		}
		if got == nil || got.Format("2006-01-02") != want {
			t.Fatalf("ParseDate(%q) = %v, want %s", in, got, want)
		}
		if got.Location().String() != "America/Sao_Paulo" {
			t.Fatalf("ParseDate(%q) location = %s", in, got.Location())
		}
	}
	if got, err := ParseDate(""); got != nil || err != nil {
		t.Fatalf(`ParseDate("") = %v, %v; want nil, nil`, got, err)
	}
	if _, err := ParseDate("01/00/00 00:00:00"); err == nil {
		t.Fatal("ParseDate with day zero must fail")
	}
}

func TestDeterministicIDIsStableAndV7(t *testing.T) {
	at := time.Date(2010, 5, 6, 0, 0, 0, 0, time.UTC)
	acc := uuid.MustParse("01900000-0000-7000-8000-000000000001")
	a := DeterministicID(at, acc, "service_orders", "123#0")
	b := DeterministicID(at, acc, "service_orders", "123#0")
	c := DeterministicID(at, acc, "service_orders", "124#0")
	if a != b {
		t.Fatalf("same input gave %s and %s", a, b)
	}
	if a == c {
		t.Fatal("different keys gave the same id")
	}
	if a.Version() != 7 || a.Variant() != uuid.RFC4122 {
		t.Fatalf("id %s is version %d variant %v", a, a.Version(), a.Variant())
	}
	var ms [8]byte
	copy(ms[2:], a[:6])
	if got := int64(binary.BigEndian.Uint64(ms[:])); got != at.UnixMilli() {
		t.Fatalf("timestamp bits = %d, want %d", got, at.UnixMilli())
	}
	other := DeterministicID(at, uuid.MustParse("01900000-0000-7000-8000-000000000002"), "service_orders", "123#0")
	if other == a {
		t.Fatal("different accounts gave the same id")
	}
}

func TestOrderIDsKeepNumberOrderWithinADay(t *testing.T) {
	d := time.Date(2015, 8, 20, 0, 0, 0, 0, time.UTC)
	acc := uuid.MustParse("01900000-0000-7000-8000-000000000001")
	first := DeterministicID(OrderTime(d, 100), acc, "service_orders", "100#0")
	second := DeterministicID(OrderTime(d, 101), acc, "service_orders", "101#0")
	if bytes.Compare(second[:], first[:]) <= 0 {
		t.Fatalf("order 101 (%s) must sort after order 100 (%s)", second, first)
	}
}
