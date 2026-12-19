package main

import (
	"bytes"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
)

// TestVipGoldPlus 黄金 VIP = 等级 >= 1；通用自动拾取仍是 >1（白金）。
func TestVipGoldPlus(t *testing.T) {
	for _, tc := range []struct {
		level int
		gold  bool
		auto  bool
	}{{0, false, false}, {1, true, false}, {2, true, true}, {8, true, true}} {
		if got := vipGoldPlus(tc.level); got != tc.gold {
			t.Fatalf("等级 %d 黄金门槛 = %v，应为 %v", tc.level, got, tc.gold)
		}
		if got := autoPickupByVIP(tc.level); got != tc.auto {
			t.Fatalf("等级 %d 通用自动拾取 = %v，应为 %v", tc.level, got, tc.auto)
		}
	}
}

// TestVipCaveMaps 官网点名的两个旧洞与「任意练功山洞」范围。
func TestVipCaveMaps(t *testing.T) {
	for _, m := range []uint16{1870, 1875, 1889, 3651, 3655, 3660} {
		if !isSecretBookCave(m) {
			t.Fatalf("地图 %d 应属于秘本节旧洞", m)
		}
		if !isTrainingCave(m) {
			t.Fatalf("地图 %d 应属于练功山洞", m)
		}
	}
	for _, m := range []uint16{1869, 1890, 3650, 3661, 13017, 13090, 4751} {
		if isSecretBookCave(m) {
			t.Fatalf("地图 %d 不应属于秘本旧洞", m)
		}
	}
	if !isTrainingCave(13017) || !isTrainingCave(13090) || !isTrainingCave(4751) {
		t.Fatal("新洞/帮派洞/旧扬州洞应属于练功山洞")
	}
	if isTrainingCave(0) || isTrainingCave(4000) || isTrainingCave(2000) {
		t.Fatal("未配置地图/城镇入口不应算练功山洞")
	}
}

// TestParseVipDropMapRange 解析 CSV 的地图范围列。
func TestParseVipDropMapRange(t *testing.T) {
	for _, tc := range []struct {
		in     string
		lo, hi uint16
	}{
		{"*", 0, 0}, {"", 0, 0}, {"1870", 1870, 1870},
		{"1870-1889", 1870, 1889}, {" 3651 - 3660 ", 3651, 3660},
		{"bogus", 0, 0},
	} {
		lo, hi := parseVipDropMapRange(tc.in)
		if lo != tc.lo || hi != tc.hi {
			t.Fatalf("%q → (%d,%d)，应为 (%d,%d)", tc.in, lo, hi, tc.lo, tc.hi)
		}
	}
}

// TestLoadVipDrops 用真实 CSV 文件校验加载（秘本 2 行 + 特殊行）。
func TestLoadVipDrops(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "VIP掉落.csv")
	csvData := "类型,地图范围,物品ID,概率,备注\n" +
		"秘本,1870-1889,63575,100,旧丐帮洞\n" +
		"秘本,3651-3660,63575,5,旧梅庄洞\n" +
		"特殊,*,37164,1,檀木\n" +
		"其他,*,99999,100,忽略\n"
	if err := os.WriteFile(p, []byte(csvData), 0o644); err != nil {
		t.Fatal(err)
	}
	tbl := jydata.NewTables()
	if err := loadVipDrops(tbl, p); err != nil {
		t.Fatal(err)
	}
	if len(tbl.VipDrops) != 3 {
		t.Fatalf("应加载 3 行，实际 %d：%+v", len(tbl.VipDrops), tbl.VipDrops)
	}
	if tbl.VipDrops[0].Kind != "秘本" || tbl.VipDrops[0].MapMin != 1870 || tbl.VipDrops[0].MapMax != 1889 ||
		tbl.VipDrops[0].ItemID != 63575 || tbl.VipDrops[0].Chance != 100 {
		t.Fatalf("秘本行解析错：%+v", tbl.VipDrops[0])
	}
	if tbl.VipDrops[2].Kind != "特殊" || tbl.VipDrops[2].MapMin != 0 || tbl.VipDrops[2].ItemID != 37164 {
		t.Fatalf("特殊行解析错：%+v", tbl.VipDrops[2])
	}
}

// TestVipDropSecretBookWire 黄金 VIP 勾选秘本后，在旧丐帮洞击杀走完整四连：
// 0xE4 地面出现 → 0x77 入包 → 0xE8 消失 → 0x1A 提示，逐字节断言。
func TestVipDropSecretBookWire(t *testing.T) {
	oldSetup, oldCfg := setup, cfg
	defer func() { setup, cfg = oldSetup, oldCfg }()
	cfg = defaultServerConfig()
	cfg.DropRate = 100
	setup.tables = jydata.NewTables()
	setup.tables.VipDrops = []jydata.VipDrop{
		{Kind: "秘本", MapMin: 1870, MapMax: 1889, ItemID: 63575, Chance: 100},
		{Kind: "秘本", MapMin: 3651, MapMax: 3660, ItemID: 63575, Chance: 100},
		{Kind: "特殊", ItemID: 37164, Chance: 0},
	}

	sock := &captureSock{}
	c := &Conn{
		log: &Logger{}, sock: sock, account: 123456,
		evState: jyevents.NewState(), ground: map[uint16]uint16{},
		vipEnabled: true, vipLevel: 1, vipSecretBook: true,
		battleMap: 1875, battlePlayerGrid: [2]byte{23, 26}, battlePlayerGridSet: true,
	}
	c.dropVipBonus(1)

	show := framesByCmd(sock, cmdDropShowE4)
	in := framesByCmd(sock, cmdItemIn77)
	gone := framesByCmd(sock, cmdDropGoneE8)
	txt := framesByCmd(sock, cmdSysText1A)
	if len(show) != 1 || len(in) != 1 || len(gone) != 1 || len(txt) != 1 {
		t.Fatalf("四连帧数不对：E4=%d 77=%d E8=%d 1A=%d", len(show), len(in), len(gone), len(txt))
	}
	// 63575 = 0xF857，小端写 itemID 低 16 位。
	if len(show[0]) != 4 || show[0][2] != 0x57 || show[0][3] != 0xF8 {
		t.Fatalf("0xE4 载荷 = % X，itemID 应为 63575(0xF857)", show[0])
	}
	// 测试表未加载装备数据 → 耐久退回 1；真实部署从装备数据.csv 取 200。
	wantIn := []byte{0x57, 0xF8, 0x00, 0x00, 0x01, 0x01}
	if !bytes.Equal(in[0], wantIn) {
		t.Fatalf("0x77 载荷 = % X，应为 % X", in[0], wantIn)
	}
	if len(gone[0]) != 6 || !bytes.Equal(gone[0][:4], []byte{0x40, 0xE2, 0x01, 0x00}) {
		t.Fatalf("0xE8 载荷 = % X，账号应小端写在头 4 字节", gone[0])
	}
	// 0x1A 载荷前缀 0x64 + Big5「VIP自動撿寶！」（SanitizeForBig5 把 ﹗ 归一成 ！）。
	wantText := testHex(t, "64 56 49 50 A6 DB B0 CA BE DF C4 5F A1 54")
	if !bytes.Equal(txt[0], wantText) {
		t.Fatalf("0x1A 文本 = % X，应为 % X", txt[0], wantText)
	}
}

// TestVipDropGates 门槛：未勾选 / 非秘本旧洞 / 未开 VIP 都不掉秘本。
func TestVipDropGates(t *testing.T) {
	oldSetup, oldCfg := setup, cfg
	defer func() { setup, cfg = oldSetup, oldCfg }()
	cfg = defaultServerConfig()
	cfg.DropRate = 100
	setup.tables = jydata.NewTables()
	setup.tables.VipDrops = []jydata.VipDrop{
		{Kind: "秘本", MapMin: 1870, MapMax: 1889, ItemID: 63575, Chance: 100},
		{Kind: "秘本", MapMin: 3651, MapMax: 3660, ItemID: 63575, Chance: 100},
		{Kind: "特殊", ItemID: 37164, Chance: 100},
	}

	type tc struct {
		name       string
		level      int
		enabled    bool
		secretBook bool
		mapID      uint16
		wantE4     int
	}
	for _, x := range []tc{
		{"勾选+黄金+旧丐帮洞", 1, true, true, 1875, 2}, // 秘本 + 特殊
		{"勾选+黄金+旧梅庄洞", 1, true, true, 3655, 2},
		{"勾选+黄金+新洞：只有特殊", 1, true, true, 13017, 1},
		{"未勾选：只有特殊", 1, true, false, 1875, 1},
		{"等级0：都不掉", 0, false, true, 1875, 0},
		{"未勾+非山洞：都不掉", 1, true, false, 4000, 0},
	} {
		t.Run(x.name, func(t *testing.T) {
			sock := &captureSock{}
			c := &Conn{
				log: &Logger{}, sock: sock, account: 123456,
				evState: jyevents.NewState(), ground: map[uint16]uint16{},
				vipEnabled: x.enabled, vipLevel: x.level, vipSecretBook: x.secretBook,
				battleMap: x.mapID, battlePlayerGrid: [2]byte{23, 26}, battlePlayerGridSet: true,
			}
			c.dropVipBonus(1)
			if got := len(framesByCmd(sock, cmdDropShowE4)); got != x.wantE4 {
				t.Fatalf("0xE4 帧数 = %d，应为 %d", got, x.wantE4)
			}
		})
	}
}

// TestVipStateSecretBookStore 秘本勾选位随角色存档，不串号，关 VIP 时仍保留勾选值。
func TestVipStateSecretBookStore(t *testing.T) {
	withWebTestStore(t)
	const acc, other = uint32(777111), uint32(777112)
	if err := writeVipState(acc, vipState{Enabled: true, Level: 1, SecretBook: true}); err != nil {
		t.Fatal(err)
	}
	if err := writeVipState(other, vipState{Enabled: true, Level: 1}); err != nil {
		t.Fatal(err)
	}
	st, err := readVipState(acc)
	if err != nil || !st.SecretBook {
		t.Fatalf("秘本勾选未落盘：%+v err=%v", st, err)
	}
	st2, err := readVipState(other)
	if err != nil || st2.SecretBook {
		t.Fatalf("另一个角色被串改：%+v err=%v", st2, err)
	}
	p, _, err := setup.store.Load(acc)
	if err != nil {
		t.Fatal(err)
	}
	if p.Attrs[attrVipSecretBook] != 1 {
		t.Fatalf("属性键写错：%v", p.Attrs)
	}

	c := &Conn{evState: jyevents.NewState()}
	c.applyVipStateLocked(st)
	if !c.vipSecretBook {
		t.Fatal("在线会话未同步秘本勾选")
	}
	c.applyVipStateLocked(vipState{Enabled: false, Level: 1, SecretBook: true})
	if c.effectiveVipLevel() != 0 || c.vipState().SecretBook != true {
		t.Fatalf("关 VIP 应清等级但保留勾选：%+v", c.vipState())
	}
}

// TestRollVipDropChance 概率边界可复现，不依赖全局 rand。
func TestRollVipDropChance(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	if rollVipDropChance(r, 0) || !rollVipDropChance(r, 100) {
		t.Fatal("0 必不掉、100 必掉")
	}
	hit := 0
	for i := 0; i < 1000; i++ {
		if rollVipDropChance(r, 50) {
			hit++
		}
	}
	if hit < 400 || hit > 600 {
		t.Fatalf("50%% 命中 %d/1000，偏差过大", hit)
	}
}
