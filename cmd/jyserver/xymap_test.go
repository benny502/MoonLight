package main

import (
	"os"
	"path/filepath"
	"testing"
)

// 真实板块表：1724 条，且两条实测样本必须命中。
func TestLoadXYMapRealData(t *testing.T) {
	p := filepath.Join("..", "..", "..", "out", "jyk", "xymap.tsv")
	if _, err := os.Stat(p); err != nil {
		t.Skipf("找不到板块表: %v", err)
	}
	xm, err := loadXYMap(p)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(xm) < 1200 {
		t.Fatalf("应至少 1200 组，实际 %d", len(xm))
	}
	// 实测样本 1：京城大街 → 布告栏，客户端发 (110,370)，落点应为 (4729,3697)
	cands, ok := xm[[2]uint16{2801, 2802}]
	if !ok || len(cands) == 0 {
		t.Fatal("缺少 2801→2802")
	}
	var ml mapLink
	for _, c := range cands {
		if c.HasTrigger && c.TrigX == 110 && c.TrigY == 370 {
			ml = c
		}
	}
	if ml.LandX != 4729 || ml.LandY != 3697 || ml.TrigX != 110 || ml.TrigY != 370 {
		t.Fatalf("2801→2802 解析错: %+v", ml)
	}
	// 实测样本 2：2801 → 2803 药店，触发 (110,390) 落点 (4779,1503)
	cands2, ok := xm[[2]uint16{2801, 2803}]
	if !ok || len(cands2) == 0 {
		t.Fatal("缺少 2801→2803")
	}
	var ml2 mapLink
	for _, c := range cands2 {
		if c.HasTrigger && c.TrigX == 110 && c.TrigY == 390 {
			ml2 = c
		}
	}
	if ml2.LandX != 4779 || ml2.LandY != 1503 || ml2.TrigX != 110 || ml2.TrigY != 390 {
		t.Fatalf("2801→2803 解析错: %+v", ml2)
	}
	t.Logf("载入 %d 条板块移动", len(xm))
}

// 触发点应被翻译成落点；非触发点保持原样。
func TestResolveLanding(t *testing.T) {
	setup.xymap = map[[2]uint16][]mapLink{
		{2801, 2802}: {{From: 2801, To: 2802, LandX: 4729, LandY: 3697, TrigX: 110, TrigY: 370, HasTrigger: true}},
	}
	defer func() { setup.xymap = nil }()

	// 正好触发点
	if x, y, ml := resolveLanding(2801, 2802, 110, 370); ml == nil || x != 4729 || y != 3697 {
		t.Fatalf("触发点应翻译为落点，实际 (%d,%d) ml=%v", x, y, ml)
	}
	// 容差内（±24）
	if x, y, ml := resolveLanding(2801, 2802, 120, 380); ml == nil || x != 4729 {
		t.Fatalf("容差内应翻译，实际 (%d,%d)", x, y)
	}
	// 差太远 → 原样
	if x, y, ml := resolveLanding(2801, 2802, 3000, 3000); ml != nil || x != 3000 || y != 3000 {
		t.Fatalf("非触发点应原样，实际 (%d,%d) ml=%v", x, y, ml)
	}
	// 表里没有的地图对 → 原样
	if x, y, ml := resolveLanding(9999, 8888, 5, 6); ml != nil || x != 5 || y != 6 {
		t.Fatalf("未命中应原样，实际 (%d,%d)", x, y)
	}
}
