package main

// 主动进战斗链路单测（文档 55）：全部用 2026-11-29 三份真服抓包的逐字节真值，
// 改坏任何一处帧格式都会红。真值来源见 _re/_cap-archive/pk_20261129_report*.txt。

import (
	"bytes"
	"testing"

	"jyserver/internal/jydata"
)

const playerJYID = 332211 // 0x000511B3，三场抓包的玩家 eid / jyid

func TestBuildBattleStartAckD1(t *testing.T) {
	// 样本① L671 的 0x30[4:22]：18B 参数块。
	params := testHex(t, "01 01 02 01 00 00 27 46 04 00 18 A8 19 02 65 00 01 00")
	got := buildBattleStartAckD1(0, params)
	if len(got) != 24 {
		t.Fatalf("0xD1 应为 24B，实际 %d", len(got))
	}
	if !bytes.Equal(got[:6], testHex(t, "01 00 00 00 00 00")) {
		t.Errorf("0xD1 头 6B = %X，应为 01 00 00 00 00 00", got[:6])
	}
	if !bytes.Equal(got[6:], params) {
		t.Errorf("0xD1 参数块应原样回显，得到 %X", got[6:])
	}
	// 真服 L672 只把块内偏移 10 的 2B 改成服务端时钟（18 A8→3D A8），
	// 其余 22B 与本实现一致；这里断言「除那 2B 外全等」。
	truth := testHex(t, "01 00 00 00 00 00 01 01 02 01 00 00 27 46 04 00 3D A8 19 02 65 00 01 00")
	masked := append([]byte(nil), got...)
	copy(masked[16:18], truth[16:18])
	if !bytes.Equal(masked, truth) {
		t.Errorf("与真值差异超出时钟 2B：\n got(masked)=%X\n truth    =%X", masked, truth)
	}

	// 样本② L925：0x30 头 4B 是目标怪 eid，原样进 0xD1 的 [2:6]。
	got2 := buildBattleStartAckD1(0x05F67784, params)
	if !bytes.Equal(got2[:6], testHex(t, "01 00 84 77 F6 05")) {
		t.Errorf("样本② 0xD1 头（真服 L926）= %X，应为 01 00 84 77 F6 05", got2[:6])
	}
	if len(got2) != 24 {
		t.Errorf("样本② 0xD1 应为 24B，实际 %d", len(got2))
	}
}

func TestBuildStatus82(t *testing.T) {
	truthFight := testHex(t, "B3 11 05 00 02 00")  // L673 / L927 进战斗
	truthNormal := testHex(t, "B3 11 05 00 00 00") // L690 / L945 离场
	if got := buildStatus82(playerJYID, battleStatusFighting); !bytes.Equal(got, truthFight) {
		t.Errorf("0x82(战斗中) = %X，应为 %X", got, truthFight)
	}
	if got := buildStatus82(playerJYID, battleStatusNormal); !bytes.Equal(got, truthNormal) {
		t.Errorf("0x82(常态) = %X，应为 %X", got, truthNormal)
	}
}

func TestBuildBattleOpenDC(t *testing.T) {
	// L674 / L928 / L1115 三场逐字节相同，第 4 个 u32 = 58000 当前气血。
	truth := testHex(t, "01 00 B3 11 05 00 01 00 00 00 90 E2 00 00 00 00 00 00 00 00 00 00 00")
	if got := buildBattleOpenDC(playerJYID, 58000); !bytes.Equal(got, truth) {
		t.Errorf("0xDC = %X，应为 %X", got, truth)
	}
	// 样本③离场是 57994，证明这里必须传实时血而不是写死 58000。
	if got := buildBattleOpenDC(playerJYID, 57994); !bytes.Equal(got[10:14], testHex(t, "8A E2 00 00")) {
		t.Errorf("0xDC 气血字段 = %X，应为 8A E2 00 00", got[10:14])
	}
}

func TestBuildBattleRoster(t *testing.T) {
	ally := []battleUnit{{EID: playerJYID, Tag: battleTagAlly}}
	if got, truth := buildBattleRoster(ally), testHex(t, "01 00 B3 11 05 00 40 09"); !bytes.Equal(got, truth) {
		t.Errorf("我方 0xD5 = %X，应为 %X", got, truth)
	}

	// 样本① L679：2 只黃狗 eid 100040011 / 100140011，tag 同为 0x0855。
	two := []battleUnit{
		{EID: 100040011, Tag: battleTagEnemy},
		{EID: 100140011, Tag: battleTagEnemy},
	}
	if got, truth := buildBattleRoster(two), testHex(t, "02 00 4B 7D F6 05 55 08 EB 03 F8 05 55 08"); !bytes.Equal(got, truth) {
		t.Errorf("敌方 N=2 0xD5 = %X，应为 %X", got, truth)
	}

	// 样本② L931：N=1 陶孟邪。
	one := []battleUnit{{EID: 100038532, Tag: battleTagEnemy}}
	if got, truth := buildBattleRoster(one), testHex(t, "01 00 84 77 F6 05 55 08"); !bytes.Equal(got, truth) {
		t.Errorf("敌方 N=1 0xD5 = %X，应为 %X", got, truth)
	}
}

func TestBuildBattleActAckAndLeaveE6(t *testing.T) {
	// L681：EB 03 F8 05 + 尾 2B（语义未定，本实现填玩家当前坐标低字节）。
	got := buildBattleActAck(0x05F803EB, 0x0B, 0x0B)
	if !bytes.Equal(got[:4], testHex(t, "EB 03 F8 05")) {
		t.Errorf("0xD4 ack 头 = %X，应为 EB 03 F8 05", got[:4])
	}
	if len(got) != 6 {
		t.Errorf("0xD4 ack 应为 6B，实际 %d", len(got))
	}
	if got, truth := buildBattleLeaveE6(playerJYID), testHex(t, "B3 11 05 00"); !bytes.Equal(got, truth) {
		t.Errorf("0xE6 = %X，应为 %X", got, truth)
	}
	// 离场 0x7B 18 01 <当前气血>：样本① 58000 / 样本③ 57994。
	if got, truth := buildAttrAck7B(AttrEntry{ID: AttrIDQi, Value: 58000}), testHex(t, "18 01 90 E2 00 00"); !bytes.Equal(got, truth) {
		t.Errorf("离场 0x7B = %X，应为 %X", got, truth)
	}
}

// TestSpawnBattleUnitsEIDRule 复核文档 55 §4 的编码公式，并逐一对齐三场实测 eid。
func TestSpawnBattleUnitsEIDRule(t *testing.T) {
	savedCfg, savedSetup := cfg, setup
	defer func() { cfg, setup = savedCfg, savedSetup }()

	tbl := jydata.NewTables()
	tbl.Mobs[38532] = &jydata.Mob{} // 样本② 陶孟邪，供 0x30 头 eid 反查
	setup.tables = tbl
	cfg.EIDBase, cfg.EIDStep = 100000000, 100000

	cases := []struct {
		name   string
		mob    uint32
		count  int
		target uint32
		want   []uint32
	}{
		{"① 2 只黃狗", 40011, 2, 0, []uint32{100040011, 100140011}},
		{"② 1 只陶孟邪（头 eid 反查）", 40011, 1, 0x05F67784, []uint32{100038532}},
		{"③ 7 只白羊", 40079, 7, 0, []uint32{
			100040079, 100140079, 100240079, 100340079, 100440079, 100540079, 100640079,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg.SpawnMobID, cfg.SpawnCount = tc.mob, tc.count
			c := &Conn{battleTargetEid: tc.target}
			units := c.spawnBattleUnits()
			if len(units) != len(tc.want) {
				t.Fatalf("生成 %d 只，应为 %d", len(units), len(tc.want))
			}
			for i, u := range units {
				if u.EID != tc.want[i] {
					t.Errorf("第 %d 只 eid = %d，应为 %d", i, u.EID, tc.want[i])
				}
				if u.Tag != battleTagEnemy {
					t.Errorf("第 %d 只 tag = 0x%04X，应为 0x0855", i, u.Tag)
				}
				if u.MobID != units[0].MobID {
					t.Errorf("同场怪种应一致")
				}
			}
		})
	}
	// 0x30 头 eid 指向已知怪时，怪种应被反查覆盖成 38532。
	cfg.SpawnMobID, cfg.SpawnCount = 40011, 1
	c := &Conn{battleTargetEid: 0x05F67784}
	if got := c.spawnBattleUnits()[0].MobID; got != 38532 {
		t.Errorf("头 eid 反查怪种 = %d，应为 38532", got)
	}
}

func TestTakeBattleBatch(t *testing.T) {
	roster := make([]battleUnit, 7)
	for i := range roster {
		roster[i] = battleUnit{EID: uint32(100040079 + i*100000), Tag: battleTagEnemy, MobID: 40079}
	}
	c := &Conn{battleActive: true, battleRoster: roster}

	first := c.takeBattleBatch(4)
	if len(first) != 4 || first[0] != 100040079 || first[3] != 100340079 {
		t.Errorf("第一批 = %v，应为 4 只（100040079..100340079）", first)
	}
	second := c.takeBattleBatch(3)
	if len(second) != 3 || second[0] != 100440079 || second[2] != 100640079 {
		t.Errorf("第二批 = %v，应为 3 只（100440079..100640079）", second)
	}
	if rest := c.takeBattleBatch(1); rest != nil {
		t.Errorf("名册已结算完，应返回 nil，得到 %v", rest)
	}
}

func TestMobForEIDUsesRosterNotDFTails(t *testing.T) {
	savedCfg, savedSetup := cfg, setup
	defer func() { cfg, setup = savedCfg, savedSetup }()

	tbl := jydata.NewTables()
	tbl.Mobs[40079] = &jydata.Mob{}
	setup.tables = tbl
	cfg.EIDBase, cfg.EIDStep = 100000000, 100000
	cfg.DefaultMobID = 40071

	c := &Conn{battleMob: map[uint32]uint32{100040079: 40079}}
	if got := c.mobForEID(100040079); got != 40079 {
		t.Errorf("名册 eid 反查 = %d，应为 40079", got)
	}
	// 不在名册但符合编码公式、且怪表里确有此 id 时也可用。
	if got := c.mobForEID(100140079); got != 40079 {
		t.Errorf("公式反查 = %d，应为 40079", got)
	}
	// 文档 55 §6.3：0xDF 载荷里那套特效实体 eid 尾数怪表里没有，必须回落 default_mob。
	if got := c.mobForEID(0x05F4BEB5); got != 40071 {
		t.Errorf("0xDF 特效 eid 应回落 default_mob，得到 %d", got)
	}
	if got := c.mobForEID(playerJYID); got != 40071 {
		t.Errorf("玩家 eid 不应套怪公式，得到 %d", got)
	}
}
