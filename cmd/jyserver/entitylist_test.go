package main

import "testing"

// 0xBA 实体列表：首字节沿用官服样本的 0x52，后面每个实体 5 字节（u32 id + 0x02）。
func TestBuildEntityListBA(t *testing.T) {
	defs := []npcDef{
		{ID: 200001}, {ID: 200002}, {ID: 200003},
	}
	got := buildEntityListBA(defs)
	want := []byte{
		0x52,
		0x41, 0x0D, 0x03, 0x00, 0x02, // 200001 = 0x00030D41
		0x42, 0x0D, 0x03, 0x00, 0x02, // 200002
		0x43, 0x0D, 0x03, 0x00, 0x02, // 200003
	}
	if len(got) != len(want) {
		t.Fatalf("长度应为 %d，实际 %d: %x", len(want), len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("第 %d 字节应为 0x%02X，实际 0x%02X (%x)", i, want[i], got[i], got)
		}
	}
}

// 没有实体时也要能构造（只有首字节）。
func TestBuildEntityListBAEmpty(t *testing.T) {
	got := buildEntityListBA(nil)
	if len(got) != 1 || got[0] != 0x52 {
		t.Fatalf("空列表应只有 0x52，实际 %x", got)
	}
}
