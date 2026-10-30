package main

import "testing"

// -self-id 应把自己插到列表首位，并沿用同一张地图与锚点坐标；支持多候选。
func TestWithSelfEntity(t *testing.T) {
	defs := []npcDef{{ID: 200001, Map: 4000, X: 10, Y: 20}}
	out := withSelfEntity(defs, []uint32{147124}, "4670,1570")
	if len(out) != 2 {
		t.Fatalf("应有 2 个实体，实际 %d", len(out))
	}
	self := out[0]
	if self.ID != 147124 {
		t.Errorf("自身 id 应为 147124，实际 %d", self.ID)
	}
	if self.Map != 4000 {
		t.Errorf("自身地图应沿用 4000，实际 %d", self.Map)
	}
	if self.X != 4670 || self.Y != 1570 {
		t.Errorf("自身坐标应取锚点 (4670,1570)，实际 (%d,%d)", self.X, self.Y)
	}
	if out[1].ID != 200001 {
		t.Errorf("原 NPC 应保留在第二位，实际 %d", out[1].ID)
	}

	// selfID=0 时原样返回
	if got := withSelfEntity(defs, nil, "1,2"); len(got) != 1 {
		t.Errorf("selfID=0 时不应插入，实际 %d 个", len(got))
	}
}

// 多候选：每个候选都插一个实体，按 x 方向错开 30。
func TestWithSelfEntityMulti(t *testing.T) {
	defs := []npcDef{{ID: 200001, Map: 4000, X: 10, Y: 20}}
	out := withSelfEntity(defs, []uint32{147124, 230460}, "1000,2000")
	if len(out) != 3 {
		t.Fatalf("应为 3 个实体，实际 %d", len(out))
	}
	if out[0].ID != 147124 || out[0].X != 1000 || out[0].Y != 2000 {
		t.Errorf("第 1 个候选位置不对: %+v", out[0])
	}
	if out[1].ID != 230460 || out[1].X != 1030 {
		t.Errorf("第 2 个候选应错开 30: %+v", out[1])
	}
}
