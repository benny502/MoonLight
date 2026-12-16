package main

// 名册始终以客户端 0xDA 上报的场景怪 eid 为准（2026-12-15 起所有地图统一）。
// 2026-12-15 17:36 / 17:40 两场 map=4000 实测暴露旧「服务端权威图」例外的错误：
//   · 17:36 DA 报 7 只白羊，服务端只预置了 6 只 → 第 7 只不在名册、打不到；
//   · 17:40 DA 报 6 只流氓(38124)，服务端预置的是 6 只白羊(40079) → 全都打不到。
// E3 阶段的预置名单只是占位，必须能被 0xDA 完整覆盖（含数量与怪种）。

import (
	"encoding/binary"
	"path/filepath"
	"testing"
)

func daArgsWithEID(eid uint32) []byte {
	args := make([]byte, 16) // 6B 头 + 1×10B 场景实体
	binary.LittleEndian.PutUint32(args[0:4], 821)
	binary.LittleEndian.PutUint32(args[6:10], eid)
	return args
}

// daArgsWithEIDs 造一条 0xDA，含 n 个场景怪 eid（6B 头 + n×10B）。
func daArgsWithEIDs(eids ...uint32) []byte {
	args := make([]byte, 6+len(eids)*10)
	binary.LittleEndian.PutUint32(args[0:4], 821)
	for i, eid := range eids {
		binary.LittleEndian.PutUint32(args[6+i*10:10+i*10], eid)
	}
	return args
}

func loadDAFixtures(t *testing.T) {
	t.Helper()
	tbl, err := loadTables(filepath.Join("data"))
	if err != nil {
		t.Fatalf("载入静态表失败: %v", err)
	}
	setup.tables = tbl
}

// ① 场景实体定稿名册：数量、怪种、eid 都按 DA 定稿（原 5000 京城样本）。
func TestSceneEIDsFinalizeRoster(t *testing.T) {
	oldSetup := setup
	loadDAFixtures(t)
	defer func() { setup = oldSetup }()

	const sceneEID = uint32(100038127) // 0x05F675EF → mob 38127 不良少年
	c := &Conn{id: 1, log: &Logger{}, battleRoster: []battleUnit{
		{EID: 100040011, Tag: battleTagEnemy, MobID: 40011},
		{EID: 100140011, Tag: battleTagEnemy, MobID: 40011},
	}}
	handleBattleInitDA(c, daArgsWithEID(sceneEID))
	if len(c.battleRoster) != 1 {
		t.Fatalf("场景实体优先后应有 1 只怪，实际 %d", len(c.battleRoster))
	}
	if u := c.battleRoster[0]; u.EID != sceneEID || u.MobID != 38127 || u.Tag != battleTagEnemy {
		t.Fatalf("名册应换成 eid=%d / mob=38127 / 敌方tag，实际 %+v", sceneEID, u)
	}
	if u := c.battleRoster[0]; u.EID != sceneEID {
		t.Fatalf("battleMob 应按新名册重建")
	}
	if got := c.battleMob[sceneEID]; got != 38127 {
		t.Fatalf("battleMob[%d] = %d，应为 38127（掉落结算靠它反查怪种）", sceneEID, got)
	}
}

// ② 17:36 动物图 4000：DA 报 7 只白羊，预置只有 6 只，名册必须跟着变 7 只。
func TestSceneEIDsAllCount_WhiteSheep7(t *testing.T) {
	oldSetup := setup
	loadDAFixtures(t)
	defer func() { setup = oldSetup }()

	// 7 只白羊：eid = 1e8 + slot*1e5 + 40079。
	eids := []uint32{
		100040079, 100140079, 100240079, 100340079,
		100440079, 100540079, 100640079, // 第 7 只（旧实现打不到）
	}
	c := &Conn{id: 2, log: &Logger{}, battleMap: 4000, battleRoster: []battleUnit{
		{EID: 100040079, Tag: battleTagEnemy, MobID: 40079},
		{EID: 100140079, Tag: battleTagEnemy, MobID: 40079},
		{EID: 100240079, Tag: battleTagEnemy, MobID: 40079},
		{EID: 100340079, Tag: battleTagEnemy, MobID: 40079},
		{EID: 100440079, Tag: battleTagEnemy, MobID: 40079},
		{EID: 100540079, Tag: battleTagEnemy, MobID: 40079},
	}}
	handleBattleInitDA(c, daArgsWithEIDs(eids...))
	if len(c.battleRoster) != 7 {
		t.Fatalf("应有 7 只白羊，实际 %d（第 7 只掉了就又打不到）", len(c.battleRoster))
	}
	for i, u := range c.battleRoster {
		if u.EID != eids[i] || u.MobID != 40079 {
			t.Errorf("第 %d 只 = %+v，应为 eid=%d mob=40079", i+1, u, eids[i])
		}
	}
}

// ③ 17:40 同图 4000：DA 报 6 只流氓(38124)，预置的是 6 只白羊(40079)，
//
//	名册怪种必须整体换成流氓，否则攻击者 eid 不在名册、全部忽略。
func TestSceneEIDsReplaceMob_AnimalMap4000(t *testing.T) {
	oldSetup := setup
	loadDAFixtures(t)
	defer func() { setup = oldSetup }()

	eids := []uint32{
		100038124, 100138124, 100238124, 100338124, 100438124, 100538124,
	}
	c := &Conn{id: 3, log: &Logger{}, battleMap: 4000, battleRoster: []battleUnit{
		{EID: 100040079, Tag: battleTagEnemy, MobID: 40079},
		{EID: 100140079, Tag: battleTagEnemy, MobID: 40079},
		{EID: 100240079, Tag: battleTagEnemy, MobID: 40079},
		{EID: 100340079, Tag: battleTagEnemy, MobID: 40079},
		{EID: 100440079, Tag: battleTagEnemy, MobID: 40079},
		{EID: 100540079, Tag: battleTagEnemy, MobID: 40079},
	}}
	handleBattleInitDA(c, daArgsWithEIDs(eids...))
	if len(c.battleRoster) != 6 {
		t.Fatalf("应有 6 只怪，实际 %d", len(c.battleRoster))
	}
	for _, u := range c.battleRoster {
		if u.MobID != 38124 {
			t.Fatalf("名册应换成流氓 38124，实际 mob=%d eid=%d", u.MobID, u.EID)
		}
	}
	if got := c.battleMob[eids[0]]; got != 38124 {
		t.Fatalf("battleMob 应同步换成 38124，实际 %d", got)
	}
}

// ④ eid 非法（低于 EIDBase / mob 不在 MOB 表）时不覆盖，保留预置名册由 0xDB 兜底。
func TestSceneEIDsIgnoreNonMob(t *testing.T) {
	oldSetup := setup
	loadDAFixtures(t)
	defer func() { setup = oldSetup }()

	for _, bad := range []uint32{12345, 100000000 + 999999} {
		c := &Conn{id: 4, log: &Logger{}, battleRoster: []battleUnit{
			{EID: 100040011, Tag: battleTagEnemy, MobID: 40011},
		}}
		handleBattleInitDA(c, daArgsWithEID(bad))
		if len(c.battleRoster) != 1 || c.battleRoster[0].MobID != 40011 {
			t.Fatalf("eid=%d 不应覆盖名册，实际 %+v", bad, c.battleRoster)
		}
	}
}

// ⑤ 所有地图（含旧权威图 4000/13000）在 0xE3 都必须延后敌方 D5，等 0xDA 定稿后只发一次。
func TestSceneMapDefersEnemyRoster(t *testing.T) {
	for _, mapID := range []uint16{4000, 13000, 2654, 5000, 0} {
		c := &Conn{id: 10, log: &Logger{}, account: 112233, battleMap: mapID,
			battleActive: true, battleRoster: []battleUnit{
				{EID: 100040079, Tag: battleTagEnemy, MobID: 40079},
			},
		}
		handleBattleRosterE3(c, nil)
		if !c.battleEnemyD5Pend {
			t.Errorf("map=%d 的敌方 D5 应延后到 0xDA，标记未置位", mapID)
		}
	}
}
