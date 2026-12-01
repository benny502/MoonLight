package main

// 刷怪表（本服自建怪物分布）的加载与选怪测试。
//
// 表是 data/刷怪表.csv，规则见 loadSpawns 注释；这里只钉四件事：
//  1. 原表能完整载入（帮派 85 图 × 3 档 已按公式填满）
//  2. 实测样本（13000 点3/4/5 等）能从表里原样选出来
//  3. 帮派洞任意点号都能落到「幫眾/頭目/首領」这三档里（公式 39192+3×(map−13000)+档）
//  4. 三级查找（精确 → 该图通配 → 全图通配）与权重抽取按预期工作

import (
	"path/filepath"
	"testing"

	"jyserver/internal/jydata"
)

// 帮派块边界：12994 = 青魚幫（39174），13078 = 烏鵰幫（39426）。
// 寨类块边界：13083 = 風魚寨（39429），13099 = 雷龍寨（39477）。
const (
	guildMapFirst  = 12994
	guildMapLast   = 13078
	guildMobFirst  = 39174
	castleMapFirst = 13083
	castleMapLast  = 13099
	castleMobFirst = 39429
)

func TestLoadSpawnTable(t *testing.T) {
	tbl, err := loadTables(filepath.Join("data"))
	if err != nil {
		t.Fatalf("载入静态表失败: %v", err)
	}
	// 帮派 255 + 寨类 51 + 实测精确 7 + 动物 6 + 兜底 1 = 320
	if len(tbl.Spawns) < 310 {
		t.Fatalf("刷怪表应载入 >=310 行（帮派 255 + 寨类 51 + 实测），实际 %d", len(tbl.Spawns))
	}
	cases := []struct {
		mapID uint16
		point uint32
		mob   uint32
		n     int
	}{
		{13000, 3, 39192, 6},
		{13000, 4, 39193, 6},
		{13000, 5, 39194, 6},
		{13020, 1, 39252, 8},
		{13020, 3, 39253, 8},
		{13020, 4, 39254, 8},
		{13021, 6, 39256, 9},
		{2654, 1, 40080, 6},
		{2801, 94, 40011, 2},
		{4000, 427, 40079, 6},
	}
	old := setup.tables
	setup.tables = tbl
	defer func() { setup.tables = old }()

	for _, c := range cases {
		mob, n, ok := pickSpawn(c.mapID, c.point)
		if !ok {
			t.Fatalf("map=%d point=%d 未命中刷怪表", c.mapID, c.point)
		}
		if mob != c.mob || n != c.n {
			t.Fatalf("map=%d point=%d 期望 %d×%d，实际 %d×%d",
				c.mapID, c.point, c.mob, c.n, mob, n)
		}
	}
}

// TestGuildFormula 校验帮派洞与寨类洞是否按公式全填：任意点号都必须落在该图的三档内。
func TestGuildFormula(t *testing.T) {
	tbl, err := loadTables(filepath.Join("data"))
	if err != nil {
		t.Fatalf("载入静态表失败: %v", err)
	}
	old := setup.tables
	setup.tables = tbl
	defer func() { setup.tables = old }()

	checkBlock(t, "帮派", guildMapFirst, guildMapLast, guildMobFirst)
	checkBlock(t, "寨类", castleMapFirst, castleMapLast, castleMobFirst)
}

// checkBlock 逐图抽样，断言三档齐出、数量落在 6~9。
func checkBlock(t *testing.T, tag string, mapFirst, mapLast, mobFirst int) {
	t.Helper()
	for i := 0; i < mapLast-mapFirst+1; i++ {
		mapID := uint16(mapFirst + i)
		base := uint32(mobFirst + 3*i)
		// 每张图至少刷 40 次，三档必须都出现过（等权重 1:1:1，概率上必覆盖）
		seen := map[uint32]bool{}
		for k := 0; k < 60; k++ {
			mob, n, ok := pickSpawn(mapID, uint32(k*7%50+1))
			if !ok {
				t.Fatalf("%s map=%d 未命中刷怪表（应全填）", tag, mapID)
			}
			if mob < base || mob > base+2 {
				t.Fatalf("%s map=%d 选出 mob=%d，应落在 %d~%d", tag, mapID, mob, base, base+2)
			}
			if n < 6 || n > 9 {
				t.Fatalf("%s map=%d 数量 %d 超出 6~9", tag, mapID, n)
			}
			seen[mob] = true
		}
		if len(seen) != 3 {
			t.Fatalf("%s map=%d 只出现 %d 档（应 3 档全部覆盖）", tag, mapID, len(seen))
		}
	}
}

// TestSpawnOutsideGuild 未配置的地图必须落到兜底行，而不是空怪。
func TestSpawnOutsideGuild(t *testing.T) {
	tbl, err := loadTables(filepath.Join("data"))
	if err != nil {
		t.Fatalf("载入静态表失败: %v", err)
	}
	old := setup.tables
	setup.tables = tbl
	defer func() { setup.tables = old }()

	if mob, n, ok := pickSpawn(13100, 1); !ok || mob != 40011 || n != 2 {
		t.Fatalf("未配置地图应命中兜底 40011×2，实际 %d×%d ok=%v", mob, n, ok)
	}
}

func TestPickSpawnTiers(t *testing.T) {
	old := setup.tables
	defer func() { setup.tables = old }()
	setup.tables = &jydata.Tables{Spawns: []*jydata.SpawnEntry{
		{Map: 13000, Point: 3, MobID: 1, CountMin: 6, CountMax: 6, Weight: 1},
		{Map: 13000, Point: -1, MobID: 2, CountMin: 4, CountMax: 6, Weight: 1},
		{Map: 0, Point: -1, MobID: 3, CountMin: 2, CountMax: 2, Weight: 1},
	}}
	if mob, n, ok := pickSpawn(13000, 3); !ok || mob != 1 || n != 6 {
		t.Fatalf("精确档应选中 mob=1×6，实际 %d×%d ok=%v", mob, n, ok)
	}
	for i := 0; i < 50; i++ {
		mob, n, ok := pickSpawn(13000, 77)
		if !ok || mob != 2 || n < 4 || n > 6 {
			t.Fatalf("该图通配档应给 mob=2×4~6，实际 %d×%d ok=%v", mob, n, ok)
		}
	}
	if mob, n, ok := pickSpawn(9999, 1); !ok || mob != 3 || n != 2 {
		t.Fatalf("全图兜底档应给 mob=3×2，实际 %d×%d ok=%v", mob, n, ok)
	}
}

func TestPickSpawnWeight(t *testing.T) {
	old := setup.tables
	defer func() { setup.tables = old }()
	// 同一 (地图,点号) 两行，权重 0 : 1 → 永远抽第二行
	setup.tables = &jydata.Tables{Spawns: []*jydata.SpawnEntry{
		{Map: 4000, Point: 1, MobID: 10, CountMin: 1, CountMax: 1, Weight: 0.0001},
		{Map: 4000, Point: 1, MobID: 20, CountMin: 3, CountMax: 3, Weight: 1},
	}}
	for i := 0; i < 100; i++ {
		mob, n, ok := pickSpawn(4000, 1)
		if !ok || mob != 20 || n != 3 {
			t.Fatalf("权重抽取应几乎总选 mob=20×3，实际 %d×%d", mob, n)
		}
	}
}
