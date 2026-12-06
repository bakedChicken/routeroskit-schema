package decode

import "testing"

func TestTables(t *testing.T) {
	if len(layouts) != 9 {
		t.Fatalf("%d layouts", len(layouts))
	}
	for kind, as := range anchors {
		if len(as) == 0 {
			t.Errorf("%s: no anchors", kind)
		}
	}
}

// A big-endian build stores the flags word byte-swapped relative to the layout tables.
func TestBigEndianLayout(t *testing.T) {
	le, be := makeLayout(8, false), makeLayout(8, true)
	for bit := 0; bit < 32; bit++ {
		swapped := (3-bit/8)*8 + bit%8
		if le.flags.tr(1<<bit) != be.flags.tr(1<<swapped) {
			t.Errorf("bit %d", bit)
		}
	}
}
