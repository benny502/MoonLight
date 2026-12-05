package main

import (
	"testing"

	"jyserver/internal/jydata"
)

// S2 golden：10 张新表从 UTF-8 副本加载后的有效行数。
// 与事件表口径一致：原表行数扣掉表头/空行，并按 id 去重（map 后写覆盖）。
// 重复 id 明细见 d3_tables_audit_report.md。
// TestMedicineWaterFoodColumns 饮水/饱食必须按表头列读（22/23）。
// 2026-12-04 用户实测：清水 33001 原表把 50 记在饱食列，喝下去加了饱食而非饮水。
// 已把两列对调；本测试防止数据表再次录反、或 loadMedicine 的列索引被改错。
func TestMedicineWaterFoodColumns(t *testing.T) {
	tbl, err := loadTables("data")
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	water, ok := tbl.Medicine[33001]
	if !ok || water.Name != "清水" {
		t.Fatalf("33001 应为清水，得到 %+v", water)
	}
	if water.Water != 50 || water.Food != 0 {
		t.Fatalf("清水应饮水+50、饱食+0，实际 饮水=%d 饱食=%d", water.Water, water.Food)
	}
	beef, ok := tbl.Medicine[31001]
	if !ok || beef.Name != "熟牛肉" {
		t.Fatalf("31001 应为熟牛肉，得到 %+v", beef)
	}
	if beef.Food != 20 || beef.Water != 0 {
		t.Fatalf("熟牛肉应饱食+20、饮水+0，实际 饮水=%d 饱食=%d", beef.Water, beef.Food)
	}
}

func TestLoadTablesCounts(t *testing.T) {
	tbl, err := loadTables("data")
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	want := map[string]int{
		"装备数据":  17438, // 17443 行 - 表头 1 - 重复 id 4
		"武学系数":  846,   // 849 - 1 - 2
		"MOB数据": 6439,  // 6746 - 表头 1 - 空行 7 - 重复 id 299
		"NPC掉落": 6397,
		"药品":    936,  // 938 - 1 - 1
		"标记":    6119, // 6125 - 1 - 5
		"商城":    87,
		"答题":    324,
		"兑换":    7,
		"防挂验证":  144, // 146 - 1 - 1
	}
	got := tbl.Counts()
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: 载入 %d，期望 %d", k, got[k], v)
		}
	}
}

// 标记名尾空格是协议语义：0x14 sub=08「得到標記﹕<名> 」末字节必须是 0x20，
// 客户端按整串匹配本地标记表并翻转付费对话树（文档72 §25 真帧）。
// 2026-12-05 重登仍付款的根因就是 loadMarks 的 cell() 把尾空格 TrimSpace 掉了。
func TestLoadMarksKeepsTrailingSpace(t *testing.T) {
	tbl, err := loadTables("data")
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	for _, tc := range []struct {
		id   uint32
		want string
	}{
		{50058, "西夏武馆标记 "}, // 真帧对照项
		{50505, "京城武馆标记 "}, // 本账号拜师付费标记
	} {
		m := tbl.Marks[tc.id]
		if m == nil {
			t.Fatalf("标记 %d 未载入", tc.id)
		}
		if m.Name != tc.want {
			t.Errorf("标记 %d 名称 %q，期望 %q（尾空格必须保留）", tc.id, m.Name, tc.want)
		}
	}
}

// S1 审计结论：私服标记与物品共用 ID 池。
func TestItemExistsSharedIDPool(t *testing.T) {
	var tbl *jydata.Tables // nil 安全
	if tbl.ItemExists(1) {
		t.Fatal("空表应返回 false")
	}
	tbl = jydata.NewTables()
	tbl.Marks[62202] = &jydata.Mark{ID: 62202} // 标记.csv：宝石D
	if !tbl.ItemExists(62202) {
		t.Fatal("标记表中的 id 应视为物品存在（S1 审计结论）")
	}
	tbl.Equipment[40369] = &jydata.Equipment{ItemID: 40369} // 装备表：解情花毒线索
	if !tbl.ItemExists(40369) {
		t.Fatal("装备表中的 id 应视为物品存在")
	}
	if tbl.ItemExists(999999) {
		t.Fatal("不存在的 id 应返回 false")
	}
}
