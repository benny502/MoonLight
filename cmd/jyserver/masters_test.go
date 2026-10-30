package main

import (
	"os"
	"path/filepath"
	"testing"
)

// 真实师傅表：158 条，首条应为 寂灭爪精要本 @2402 (1081,3091) 事件 154
func TestLoadMastersRealData(t *testing.T) {
	p := filepath.Join("..", "..", "..", "out", "jyk", "masters_tech.tsv")
	if _, err := os.Stat(p); err != nil {
		t.Skipf("找不到师傅表: %v", err)
	}
	ms, err := loadMasters(p)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(ms) != 158 {
		t.Fatalf("应有 158 条，实际 %d", len(ms))
	}
	first := ms[0]
	if first.Name != "寂灭爪精要本" || first.Map != 2402 || first.X != 1081 || first.Y != 3091 || first.EventID != 154 {
		t.Fatalf("首条不符: %+v", first)
	}
	if first.Kind != 2 || first.ItemID != 57501 {
		t.Fatalf("类别/物品不符: kind=%d item=%d", first.Kind, first.ItemID)
	}
	maps := map[uint16]int{}
	for _, m := range ms {
		maps[m.Map]++
	}
	t.Logf("158 位师傅分布在 %d 张地图", len(maps))
}
