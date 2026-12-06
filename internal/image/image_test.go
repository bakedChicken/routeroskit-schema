package image

import "testing"

func TestReads(t *testing.T) {
	data := []byte{0x01, 0x02, 0x03, 0x04, 'i', 'p', '/', 'a', 0, 'B', 'a', 'd', 0, 0, 0, 0}
	le := New([]Segment{{Base: 0x1000, Data: data}}, false)
	be := New([]Segment{{Base: 0x1000, Data: data}}, true)
	if v, _ := le.U32(0x1000); v != 0x04030201 {
		t.Errorf("little-endian word %#x", v)
	}
	if v, _ := be.U32(0x1000); v != 0x01020304 {
		t.Errorf("big-endian word %#x", v)
	}
	if v, _ := be.LE32(0x1000); v != 0x04030201 {
		t.Errorf("LE32 on a big-endian build %#x", v)
	}
	if _, ok := le.U32(0x100d); ok {
		t.Error("read past the segment end")
	}
	if n, ok := le.Name(0x1004); !ok || n != "ip/a" {
		t.Errorf("name %q %v", n, ok)
	}
	if _, ok := le.Name(0x1009); ok {
		t.Error("upper-case name accepted")
	}
	if s, ok := le.Text(0x1009); !ok || s != "Bad" {
		t.Errorf("text %q %v", s, ok)
	}
	if le.In(0x0fff) || le.In(0x1010) || !le.In(0x100f) {
		t.Error("segment bounds")
	}
}
