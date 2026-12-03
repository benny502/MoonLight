package main

import (
	"testing"

	"jyserver/internal/jydata"
)

// S2 golden：10 张新表从 UTF-8 副本加载后的有效行数。
// 与事件表口径一致：原表行数扣掉表头/空行，并按 id 去重（map 后写覆盖）。
// 重复 id 明细见 d3_tables_audit_report.md。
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
