package main

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"jyserver/internal/jydata"
	"jyserver/internal/jyproto"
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
		"药品":    936, // 938 - 1 - 1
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
	// 标记表会随官服抓包持续补录（2026-12-12 一次补了 8 条），属于可由
	// 非专业人员维护的数据文件，不锁死行数；只守住加载量级，防止整表加载失败。
	if n := got["标记"]; n < 6000 {
		t.Errorf("标记: 只载入 %d 条，疑似整表加载退化", n)
	}
}

// 标记名尾空格是协议语义：0x14 sub=08「得到標記﹕<名> 」末字节必须是 0x20，
// 与真帧逐字节对齐（文档72 §25）。cell() 会 TrimSpace 整格，所以 loadMarks
// 直接取 row[1]，只对 id 部分做 trim。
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

// TestMarkNamesBig5Safe 守简繁转换这条链：标记名必须能被 Big5 编出来。
//
// 背景（2026-12-06）：internal/jyproto 原来只有 432 条手工 s2t 表，标记表 6124 条里
// 有 1535 条（25%）含 '?'（乐/顽/赢/兰/买 这些常用字全缺）。换成 zhconv 生成的
// 2612 条完整表 + big5Variant 异体归一表后，全表 6124 条**零例外**。
//
// 原先有两条源数据损坏，已按原表订正，所以这里不放任何白名单：
//
//	33615「商家堡-找到苗人?」→「商家堡-找到苗人鳳」（NPC 表可查证）
//	51601「大闸蟹六小时时间标记」→ 删掉尾部 GBK 私用区残留 U+E54F
//
// 这条测试的作用是：一旦有人把手写表改回去、删掉 big5Variant、或往标记表里
// 塞进 Big5 编不出的字，这里立刻炸。
func TestMarkNamesBig5Safe(t *testing.T) {
	tbl, err := loadTables("data")
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}

	var bad []string
	for id, m := range tbl.Marks {
		if m == nil {
			continue
		}
		if got := jyproto.SanitizeForBig5(m.Name); strings.ContainsRune(got, '?') {
			bad = append(bad, fmt.Sprintf("%d %q -> %q", id, m.Name, got))
		}
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		t.Fatalf("有 %d 条标记名 Big5 编不出来（简繁表退化了？）:\n%s",
			len(bad), strings.Join(bad, "\n"))
	}

	// 上面的循环只能证明「能编码」，证明不了「转换对」——万一 s2t 表退化成
	// 恒等映射，纯繁体名照样编得过。这里钉几条精确输出：
	//   简→繁  乐→樂 顽→頑 赢→贏 兰→蘭 买→買（老手写表全缺这几个）
	//   异体归一 啓→啟 僞→偽 爲→為（zhconv 选的异体 Big5 没有）
	for _, tc := range []struct{ in, want string }{
		{"长乐标记A", "長樂標記A"},
		{"回答小顽童时间标记", "回答小頑童時間標記"},
		{"风月夷光一B跳赢", "風月夷光一B跳贏"},
		{"风月兰儿一A看女", "風月蘭兒一A看女"},
		{"风月芳儿一A买糖", "風月芳兒一A買糖"},
		{"开启射鵰故事1标记", "開啟射鵰故事1標記"}, // 启→啓→啟，两级都要过
		{"绝内C伪装", "絕內C偽裝"},         // 伪→僞→偽
	} {
		if got := jyproto.ToTraditional(tc.in); got != tc.want {
			t.Errorf("ToTraditional(%q) = %q，期望 %q", tc.in, got, tc.want)
		}
	}

	// 两条已订正的源数据要真的落到表里。
	if m := tbl.Marks[33615]; m == nil || m.Name != "商家堡-找到苗人鳳" {
		t.Errorf("33615 应为「商家堡-找到苗人鳳」，得到 %+v", m)
	}
	if m := tbl.Marks[51601]; m == nil || m.Name != "大闸蟹六小时时间标记" {
		t.Errorf("51601 应为「大闸蟹六小时时间标记」，得到 %+v", m)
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
