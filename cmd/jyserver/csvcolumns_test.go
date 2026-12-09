package main

import (
	"encoding/csv"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
)

// writeTestCSV 在临时目录写一张表，返回完整路径。
func writeTestCSV(t *testing.T, name string, rows [][]string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := csv.NewWriter(f)
	if err := w.WriteAll(rows); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestNamedColumnsSurviveInsertedColumn 中间插一列不能让后面的字段整体错位。
//
// 旧实现按 cell(row, 7) 这种下标取列，插一列就会把「攻击」读成「防御」，
// 而且不会报错。改成按表头名称取值后，插入列对已有映射完全透明。
func TestNamedColumnsSurviveInsertedColumn(t *testing.T) {
	// 装备表 24 列的真实表头（itenae 是私服原表的拼写，不能改）
	header := []string{
		"itemID", "itemtype1", "itemtype2", "itenae", "weight", "specialtype",
		"effectivevalue", "攻击", "防御", "耐久", "价格", "流血",
		"臂力", "胆识", "悟性", "富源", "定力", "机敏", "根骨",
		"商品", "是否广播", "交易", "托镖", "存放",
	}
	row := make([]string, len(header))
	row[0], row[1], row[2], row[3] = "1", "2", "3", "测试装备"
	row[7], row[8] = "77", "88"

	// 在「名字」之前插一列，后面所有原列的下标都 +1
	header2 := append([]string{}, header[:3]...)
	header2 = append(header2, "插入列")
	header2 = append(header2, header[3:]...)
	row2 := append([]string{}, row[:3]...)
	row2 = append(row2, "新值")
	row2 = append(row2, row[3:]...)

	p := writeTestCSV(t, equipCSVName, [][]string{header2, row2})
	tbl := jydata.NewTables()
	if err := loadEquip(tbl, p); err != nil {
		t.Fatalf("插列后应仍能加载: %v", err)
	}
	e := tbl.Equipment[1]
	if e == nil {
		t.Fatal("没读到 itemID=1 的装备")
	}
	if e.Name != "测试装备" || e.Attack != 77 || e.Defense != 88 {
		t.Fatalf("字段错位：名字=%q 攻击=%d 防御=%d，应为 测试装备/77/88",
			e.Name, e.Attack, e.Defense)
	}
}

// TestColumnParseErrorHasLocation 坏数据必须带「文件:行号:列名」报出来，
// 而不是像以前那样 strconv.ParseUint 失败后静默变 0。
func TestColumnParseErrorHasLocation(t *testing.T) {
	p := writeTestCSV(t, mallCSVName, [][]string{
		{"ID", "中文名", "价格"},
		{"1", "测试", "abc"},
	})
	err := loadMall(jydata.NewTables(), p)
	if err == nil {
		t.Fatal("价格列不是数字时应报错")
	}
	msg := err.Error()
	for _, want := range []string{"商城.csv", ":2", "价格", "abc"} {
		if !strings.Contains(msg, want) {
			t.Errorf("错误 %q 缺少 %q", msg, want)
		}
	}
}

// TestDuplicateColumnNames 防挂验证表里「等级」出现三次，必须按出现次序取。
func TestDuplicateColumnNames(t *testing.T) {
	header := []string{
		"武功代码", "武学条件1", "等级", "武学条件2", "等级", "武学条件3", "等级",
		"臂力", "胆识", "悟性", "福源", "定力", "机敏", "根骨",
		"名声", "历练", "实战", "上线时间", "门派",
	}
	row := []string{
		"8012", "8001", "10", "8002", "20", "8003", "30",
		"1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11", "12",
	}
	p := writeTestCSV(t, anticheatCSVName, [][]string{header, row})
	tbl := jydata.NewTables()
	if err := loadAntiCheats(tbl, p); err != nil {
		t.Fatalf("重名列应能加载: %v", err)
	}
	a := tbl.AntiCheats[8012]
	if a == nil {
		t.Fatal("没读到 8012")
	}
	if a.Level != [3]uint32{10, 20, 30} {
		t.Fatalf("重名列取值 = %v，应为 [10 20 30]", a.Level)
	}
}

// TestEquipmentNegativeAttributesAreKept 装备表里的负数是设计上的减益，
// 不是脏数据：不能当 0 丢掉。真表里「(精九)噬天战甲」臂力 -2、
// 「大锅盖」悟性 -24、「强效护手」流血 -4 共 66 条。
func TestEquipmentNegativeAttributesAreKept(t *testing.T) {
	header := []string{
		"itemID", "itemtype1", "itemtype2", "itenae", "weight", "specialtype",
		"effectivevalue", "攻击", "防御", "耐久", "价格", "流血",
		"臂力", "胆识", "悟性", "富源", "定力", "机敏", "根骨",
		"商品", "是否广播", "交易", "托镖", "存放",
	}
	row := make([]string, len(header))
	row[0], row[3] = "1", "重甲"
	row[11], row[12], row[14] = "-4", "-2", "-24" // 流血 / 臂力 / 悟性
	p := writeTestCSV(t, equipCSVName, [][]string{header, row})

	tbl := jydata.NewTables()
	if err := loadEquip(tbl, p); err != nil {
		t.Fatalf("负数减益不该让启动失败: %v", err)
	}
	e := tbl.Equipment[1]
	if e == nil {
		t.Fatal("没读到 itemID=1 的装备")
	}
	if e.Bleed != -4 || e.Strength != -2 || e.Comprehension != -24 {
		t.Fatalf("负数减益被吞掉：流血=%d 臂力=%d 悟性=%d，应为 -4/-2/-24",
			e.Bleed, e.Strength, e.Comprehension)
	}
}

// TestUnsignedColumnNegativeIsError 无符号列若出现负数，应该带定位报解析错误，
// 而不是像旧 u32() 那样静默吞成 0。
func TestUnsignedColumnNegativeIsError(t *testing.T) {
	p := writeTestCSV(t, mallCSVName, [][]string{
		{"ID", "中文名", "价格"},
		{"1", "测试", "-5"},
	})
	err := loadMall(jydata.NewTables(), p)
	if err == nil {
		t.Fatal("无符号列出现负数时应报解析错误")
	}
	msg := err.Error()
	for _, want := range []string{"商城.csv", ":2", "价格", "-5"} {
		if !strings.Contains(msg, want) {
			t.Errorf("错误 %q 缺少 %q", msg, want)
		}
	}
}

// TestRealEquipTableKeepsNegativeDebuffs 钉住真实装备表里的负值减益。
// 这些是高防重甲/粗糙武器的设计代价，旧 u32() 会把它们吞成 0。
func TestRealEquipTableKeepsNegativeDebuffs(t *testing.T) {
	tbl, err := loadTables("data")
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	cases := []struct {
		id   uint32
		name string
		get  func(*jydata.Equipment) int32
		want int32
	}{
		{27246, "(精九)噬天战甲", func(e *jydata.Equipment) int32 { return e.Strength }, -2},
		{25092, "大锅盖", func(e *jydata.Equipment) int32 { return e.Comprehension }, -24},
		{22006, "强效护手", func(e *jydata.Equipment) int32 { return e.Bleed }, -4},
	}
	for _, c := range cases {
		e := tbl.Equipment[c.id]
		if e == nil {
			t.Errorf("没读到装备 %d（%s）", c.id, c.name)
			continue
		}
		if got := c.get(e); got != c.want {
			t.Errorf("装备 %d %s 的属性 = %d，期望 %d", c.id, c.name, got, c.want)
		}
	}
}

// TestBOMHeaderAndWildcardMap 刷怪表的表头带 BOM，地图列允许 `*`（任意图）。
func TestBOMHeaderAndWildcardMap(t *testing.T) {
	p := writeTestCSV(t, spawnCSVName, [][]string{
		{"\ufeff//地图", "点号", "怪物ID", "数量", "权重", "备注"},
		{"*", "*", "40011", "2", "1", "兜底"},
	})
	tbl := jydata.NewTables()
	if err := loadSpawns(tbl, p); err != nil {
		t.Fatalf("BOM + 通配符地图应能加载: %v", err)
	}
	if len(tbl.Spawns) != 1 {
		t.Fatalf("刷怪条目 = %d，应为 1", len(tbl.Spawns))
	}
	s := tbl.Spawns[0]
	if s.Map != 0 || s.Point != -1 || s.MobID != 40011 || s.CountMin != 2 {
		t.Fatalf("刷怪条目解析错：%v", s)
	}
}

// TestGiftBoxTableMatchesLegacyLists 回归：宝盒内容.csv 必须与原来的硬编码清单
// 逐字节一致（顺序也算）—— 2026-12-08 配置化改造不能改变任何既有礼盒行为。
func TestGiftBoxTableMatchesLegacyLists(t *testing.T) {
	tables, err := loadTables("data")
	if err != nil {
		t.Fatalf("加载数据表失败: %v", err)
	}
	repeat := func(id uint32, n int) []uint32 {
		out := make([]uint32, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, id)
		}
		return out
	}
	cases := []struct {
		boxID int
		want  []uint32
	}{
		{giftBoxHeirloom, heirloomGearIDs},
		{giftBoxBlessed, blessedGearIDs},
		// 技能工具包 37683：2026-12-08 用户按客户端描述录入，
		// 「开启后可获得钓竿、锅子、线轴、梭子、斧头、锯子、打铁锤、针线包、十字镐各 1」。
		{giftBoxSkillKit, []uint32{45001, 45003, 45005, 45009, 45010, 45011, 45013, 45006, 45007}},
		// 武学秘宝 37132：客户端描述「打开可获得20本武学秘本（满）」，
		// CSV 用一行 count=20 配置，展开后仍是 20 个 63576。
		{giftBoxMartialSecret, martialSecretBookIDs},
		// 2026-12-09 从私服 使用物品程序集.ecode 搬来的 5 个纯固定奖励分支。
		// 数量照私服 .计次循环首(N, ) 展开，不能按源码里的重复调用行数算。
		{48631, []uint32{28178, 28179, 28180, 28181, 28182, 28183, 28184}},
		{48629, append(repeat(28351, 20), repeat(28290, 2)...)},
		{37958, repeat(31255, 30)},
		{28290, repeat(58182, 120)},
		{37895, repeat(31252, 20)},
	}
	for _, tc := range cases {
		got := []uint32{}
		for _, item := range tables.GiftBoxes[uint32(tc.boxID)] {
			for i := 0; i < item.Count; i++ {
				got = append(got, item.ItemID)
			}
		}
		if len(got) != len(tc.want) {
			t.Fatalf("礼盒 %d 展开后条数 = %d，期望 %d", tc.boxID, len(got), len(tc.want))
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("礼盒 %d 第 %d 项 = %d，期望 %d", tc.boxID, i+1, got[i], tc.want[i])
			}
		}
	}
	// 表里不能意外多出别的 boxID（防止手滑把备注行当数据）
	if len(tables.GiftBoxes) != 9 {
		t.Errorf("宝盒种类 = %d，期望 9", len(tables.GiftBoxes))
	}
	// 私服 89 个分支里这些是随机福袋、带副作用（学点/武功/属性/金钱）
	// 或失败时返还自身的物品，不属于固定内容表。
	for _, id := range []uint32{
		58643, 58213, 31069, 37259, 37235, 37719, 37718, 37710,
		37699, 41119, 37207, 37782, 48875, 48876, 48877,
		58181, 58660, 58654,
	} {
		if len(tables.GiftBoxes[id]) != 0 {
			t.Errorf("不应接入固定内容表的物品 %d 出现了：%v", id, tables.GiftBoxes[id])
		}
	}
}

// TestGiftBoxTableSupportsCount 回归：count 列 >1 时按件展开下发。
func TestGiftBoxTableSupportsCount(t *testing.T) {
	oldTables := setup.tables
	defer func() { setup.tables = oldTables }()
	setup.tables = jydata.NewTables()
	setup.tables.GiftBoxes[99999] = []jydata.GiftBoxItem{
		{ItemID: 11047, Count: 2},
		{ItemID: 27058, Count: 1},
	}
	setup.tables.Equipment[11047] = &jydata.Equipment{ItemID: 11047, Durability: 20}
	setup.tables.Equipment[27058] = &jydata.Equipment{ItemID: 27058, Durability: 200}

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	handleGiftBoxUse(c, []byte{0x2F, 0x86, 0x01, 0x00, 0xC8, 0x01}, 99999)

	frames := framesByCmd(sock, cmdItemIn77)
	if len(frames) != 3 {
		t.Fatalf("count=2+1 应下发 3 个 0x77，得到 %d", len(frames))
	}
	if c.evState.Items[11047] != 2 {
		t.Errorf("物品 11047 账本 = %d，期望 2", c.evState.Items[11047])
	}
}
