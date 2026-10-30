package main

import "testing"

// -npcs-at 必须把 NPC 铺到锚点附近（第一只在锚点上，其余在周围）。
func TestApplyNpcAnchor(t *testing.T) {
	defs := []npcDef{
		{ID: 1, X: 1, Y: 1},
		{ID: 2, X: 1, Y: 1},
		{ID: 3, X: 1, Y: 1},
	}
	out, err := applyNpcAnchor(defs, "4670,1570")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if out[0].X != 4670 || out[0].Y != 1570 {
		t.Errorf("第 1 只应在锚点 (4670,1570)，实际 (%d,%d)", out[0].X, out[0].Y)
	}
	if out[1].X != 4590 || out[1].Y != 1570 {
		t.Errorf("第 2 只应在 (4590,1570)，实际 (%d,%d)", out[1].X, out[1].Y)
	}
	if out[2].X != 4750 || out[2].Y != 1570 {
		t.Errorf("第 3 只应在 (4750,1570)，实际 (%d,%d)", out[2].X, out[2].Y)
	}
	// 不能改动原切片
	if defs[0].X != 1 {
		t.Error("不应修改传入的切片")
	}

	for _, bad := range []string{"", "1", "a,b", "1,y"} {
		if _, err := applyNpcAnchor(defs, bad); err == nil {
			t.Errorf("%q 应当报错", bad)
		}
	}
}
