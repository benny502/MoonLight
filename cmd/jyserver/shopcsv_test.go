package main

import (
	"os"
	"path/filepath"
	"testing"
)

// 真实 商人.csv：2026-12-16 全量同步后应有 95 个 NPC 编号，且各店商品不同。
func TestLoadShopCSVRealData(t *testing.T) {
	path := filepath.Join("..", "..", "..", "out", "jy_data", "商人.csv")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("找不到真实商人表（%v），跳过", err)
	}
	shops, names, err := loadShopCSV(path)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(shops) < 50 {
		t.Fatalf("应解析出至少 50 个商人，实际 %d", len(shops))
	}
	// 京城药店（ID=53）应该有商品，且名字对得上
	if len(shops[53]) == 0 {
		t.Fatalf("ID=53（京城药店）应有商品")
	}
	if names[53] != "京城药店" {
		t.Errorf("ID=53 名字应为「京城药店」，实际 %q", names[53])
	}
	// 武器店与药店商品必须不同（证明按 id 取不同表）
	if len(shops[48]) == 0 {
		t.Fatalf("ID=48（京城武器店）应有商品")
	}
	if shops[48][0].ID == shops[53][0].ID {
		t.Errorf("不同商人应有不同商品：48 首件=%d，53 首件=%d", shops[48][0].ID, shops[53][0].ID)
	}
	t.Logf("解析出 %d 个商人，京城药店 %d 件，京城武器店 %d 件",
		len(shops), len(shops[53]), len(shops[48]))
}

// 找不到商人时退回默认目录，保证客户端总有东西可买。
func TestShopForFallback(t *testing.T) {
	list, who := shopFor(65535)
	if len(list) == 0 {
		t.Fatal("未命中时应退回默认目录")
	}
	if who != "" {
		t.Fatalf("未命中时不该有商人名，实际 %q", who)
	}
}
