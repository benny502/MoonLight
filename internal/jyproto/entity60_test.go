package jyproto

import (
	_ "embed"
	"testing"
)

// 0x60 的真实样本（来自 official_snap1）：
// 反编译 FUN_0066240c 显示它复用 0x40 的单实体解析器（FUN_007d0b18 → FUN_007d0684），
// 所以 0x40 的布局对 0x60 同样成立。
//
//go:embed testdata/entity_60.bin
var entity60Sample []byte

func TestParseEntitiesFrom0x60(t *testing.T) {
	ents, err := ParseEntities(entity60Sample)
	if err != nil {
		t.Fatalf("0x60 样本解析失败: %v", err)
	}
	if len(ents) != 1 {
		t.Fatalf("样本应是 1 个实体，实际 %d", len(ents))
	}
	e := ents[0]
	if e.ID != 287496 {
		t.Errorf("id 应为 287496，实际 %d", e.ID)
	}
	if e.Name != "A185" {
		t.Errorf("名字应为 A185，实际 %q", e.Name)
	}
	if e.Title != "111" {
		t.Errorf("称号应为 111，实际 %q", e.Title)
	}
	// 能原样拼回去
	out, err := BuildEntities(ents)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(entity60Sample) {
		t.Errorf("往返长度不一致: %d vs %d", len(out), len(entity60Sample))
	}
}
