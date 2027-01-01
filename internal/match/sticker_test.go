package match

import "testing"

func TestStickerRelayCapsAndForwards(t *testing.T) {
	m := New()
	a, b := newFake(1, "KE", "sa"), newFake(2, "US", "sb")
	m.Connect(a)
	m.Connect(b)
	if err := m.Find(a.id); err != nil {
		t.Fatal(err)
	}
	if err := m.Find(b.id); err != nil {
		t.Fatal(err)
	}
	a.next(t, "matched")
	b.next(t, "matched")
	const sid = "0123456789abcdef"
	if err := m.StickerStart(a.id, sid, "image/webp", 2, "AAAAAAAAAAAAAAAA"); err != nil {
		t.Fatalf("start: %v", err)
	}
	b.next(t, "stk_start")
	if err := m.StickerChunk(a.id, sid, 0, "AQID"); err != nil {
		t.Fatalf("chunk 0: %v", err)
	}
	b.next(t, "stk_chunk")
	if err := m.StickerChunk(a.id, sid, 1, "BAUG"); err != nil {
		t.Fatalf("chunk 1: %v", err)
	}
	b.next(t, "stk_chunk")
	if err := m.StickerEnd(a.id, sid); err != nil {
		t.Fatalf("end: %v", err)
	}
	b.next(t, "stk_end")
	if err := m.StickerStart(a.id, sid, "application/octet-stream", 1, "AAAAAAAAAAAAAAAA"); err != ErrSignalInvalid {
		t.Fatalf("bad mime = %v, want ErrSignalInvalid", err)
	}
}
