package image

import "testing"

func TestReads(test *testing.T) {
	data := []byte{0x01, 0x02, 0x03, 0x04, 'i', 'p', '/', 'a', 0, 'B', 'a', 'd', 0, 0, 0, 0}
	le := New([]Segment{{Base: 0x1000, Data: data}}, false)
	be := New([]Segment{{Base: 0x1000, Data: data}}, true)
	if word, _ := le.U32(0x1000); word != 0x04030201 {
		test.Errorf("little-endian word %#x", word)
	}
	if word, _ := be.U32(0x1000); word != 0x01020304 {
		test.Errorf("big-endian word %#x", word)
	}
	if word, _ := be.LE32(0x1000); word != 0x04030201 {
		test.Errorf("LE32 on a big-endian build %#x", word)
	}
	if _, ok := le.U32(0x100d); ok {
		test.Error("read past the segment end")
	}
	if name, ok := le.Name(0x1004); !ok || name != "ip/a" {
		test.Errorf("name %q %v", name, ok)
	}
	if _, ok := le.Name(0x1009); ok {
		test.Error("upper-case name accepted")
	}
	if text, ok := le.Text(0x1009); !ok || text != "Bad" {
		test.Errorf("text %q %v", text, ok)
	}
	if le.In(0x0fff) || le.In(0x1010) || !le.In(0x100f) {
		test.Error("segment bounds")
	}
}
