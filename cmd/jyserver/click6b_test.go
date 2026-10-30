package main

import "testing"

// 0x6B 的 NPC 编号在 @8，用它查表（实测三例）
func TestClickNpcIDParsing(t *testing.T) {
	cases := []struct {
		hex   string
		ent   uint32
		npcID uint32
	}{
		{"27 02 00 00 08 0B 0C 00 05 00 00 00 36 01 DB D3 00 00 01 0A 00 13 00 00 00", 551, 5},
		{"80 03 00 00 08 0B 2E 00 06 00 00 00 73 00 14 43 FD FF 01 25 00 4D 00 00 00", 896, 6},
		{"83 00 00 00 08 0B 31 00 08 00 00 00 36 01 00 00 00 00 00 00 00", 131, 8},
	}
	for _, c := range cases {
		b := parseHexArgs2(c.hex)
		ent := uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
		npc := uint32(b[8]) | uint32(b[9])<<8 | uint32(b[10])<<16 | uint32(b[11])<<24
		if ent != c.ent || npc != c.npcID {
			t.Errorf("%s: 期望 ent=%d npc=%d，实际 ent=%d npc=%d", c.hex[:8], c.ent, c.npcID, ent, npc)
		}
	}
}

// 师傅表按「地图 + 事件号」对齐：2824 的事件 5 应是王虎
func TestMasterAtEvent(t *testing.T) {
	setup.masters = []master{
		{Name: "王虎", Map: 2824, X: 566, Y: 484, EventID: 5, ItemID: 39023, Kind: 1},
		{Name: "京城武官医失调", Map: 2824, X: 463, Y: 407, EventID: 9, ItemID: 119, Kind: 3},
		{Name: "别人", Map: 2825, X: 1, Y: 1, EventID: 5, ItemID: 1},
	}
	defer func() { setup.masters = nil }()

	m := masterAtEvent(2824, 5)
	if m == nil || m.Name != "王虎" || m.ItemID != 39023 {
		t.Fatalf("(2824,5) 应命中王虎，实际 %+v", m)
	}
	if m := masterAtEvent(2824, 9); m == nil || m.Kind != 3 {
		t.Fatalf("(2824,9) 应命中医失调，实际 %+v", m)
	}
	if m := masterAtEvent(2824, 6); m != nil {
		t.Fatalf("(2824,6) 不该命中任何人，实际 %+v", m)
	}
	if m := masterAtEvent(2825, 5); m == nil || m.Name != "别人" {
		t.Fatalf("地图要参与匹配，实际 %+v", m)
	}
}

func parseHexArgs2(s string) []byte {
	b, err := parseHexArgs(s)
	if err != nil {
		panic(err)
	}
	return b
}
