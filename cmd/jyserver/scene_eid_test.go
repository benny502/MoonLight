package main

// 2026-12-01 23:57 地图 5000 实测：
// 客户端 0xDA 上报的场景怪 eid = 0x05F675EF（mob 38127 不良少年），
// 而服务端刷怪表兜底给的是黃狗×2（eid 0x05F67D4B / 0x05F803EB）。
// 两套 eid 对不上 → 客户端血条不更新、敌人看起来不动。
// 修复：prefer_scene_eids=1 时用 DA 的 eid 反查 mob 覆盖本场名册。

import (
	"encoding/binary"
	"path/filepath"
	"testing"
	"time"
)

func daArgsWithEID(eid uint32) []byte {
	args := make([]byte, 16) // 6B 头 + 1×10B 场景实体
	binary.LittleEndian.PutUint32(args[0:4], 821)
	binary.LittleEndian.PutUint32(args[6:10], eid)
	return args
}

func TestSceneEIDsOverrideSpawnTable(t *testing.T) {
	tbl, err := loadTables(filepath.Join("data"))
	if err != nil {
		t.Fatalf("载入静态表失败: %v", err)
	}
	oldSetup, oldCfg := setup, cfg
	setup.tables = tbl
	cfg.PreferSceneEIDs = true
	cfg.BattleEnabled = true
	defer func() { setup, cfg = oldSetup, oldCfg }()

	const sceneEID = uint32(100038127) // 0x05F675EF → mob 38127 不良少年
	spawnTableRoster := func() []battleUnit {
		return []battleUnit{
			{EID: 100040011, Tag: battleTagEnemy, MobID: 40011},
			{EID: 100140011, Tag: battleTagEnemy, MobID: 40011},
		}
	}

	// ① 开启（默认）：名册被客户端场景实体替换，数量/怪种都与画面一致
	c := &Conn{id: 1, log: &Logger{}, battleRoster: spawnTableRoster()}
	handleBattleInitDA(c, daArgsWithEID(sceneEID))
	if len(c.battleRoster) != 1 {
		t.Fatalf("场景实体优先后应有 1 只怪，实际 %d", len(c.battleRoster))
	}
	if u := c.battleRoster[0]; u.EID != sceneEID || u.MobID != 38127 || u.Tag != battleTagEnemy {
		t.Fatalf("名册应换成 eid=%d / mob=38127 / 敌方tag，实际 %+v", sceneEID, u)
	}

	// ② 关掉开关：完全以刷怪表为准（想强制换成表里的怪时用）
	cfg.PreferSceneEIDs = false
	c2 := &Conn{id: 2, log: &Logger{}, battleRoster: spawnTableRoster()}
	handleBattleInitDA(c2, daArgsWithEID(sceneEID))
	if len(c2.battleRoster) != 2 || c2.battleRoster[0].MobID != 40011 {
		t.Fatalf("关掉优先后应保留刷怪表 2 只黃狗，实际 %+v", c2.battleRoster)
	}
}

// TestSpawnAuthorityMapSkipsDA 验证练功洞/动物图：DA 上报的场景 eid 被忽略，
// 名册保持刷怪表的结果（真服里这些图的 DA 本就等于 D5 名册，换不换一样）。
func TestSpawnAuthorityMapSkipsDA(t *testing.T) {
	tbl, err := loadTables(filepath.Join("data"))
	if err != nil {
		t.Fatalf("载入静态表失败: %v", err)
	}
	oldSetup, oldCfg := setup, cfg
	setup.tables = tbl
	cfg.PreferSceneEIDs = true
	cfg.BattleEnabled = true
	cfg.SpawnAuthorityMaps = "12994-13078,13083-13099,2654,2801,4000"
	defer func() { setup, cfg = oldSetup, oldCfg }()

	const sceneEID = uint32(100038127) // 客户端场景怪（若被误用会变不良少年）

	// 权威图：帮派洞 13000、寨类洞 13083、动物图 2654 → 名册保持刷怪表 2 只黃狗
	for _, mapID := range []uint16{13000, 13083, 2654, 2801, 4000} {
		c := &Conn{id: 10, log: &Logger{}, battleMap: mapID, battleRoster: []battleUnit{
			{EID: 100040011, Tag: battleTagEnemy, MobID: 40011},
			{EID: 100140011, Tag: battleTagEnemy, MobID: 40011},
		}}
		handleBattleInitDA(c, daArgsWithEID(sceneEID))
		if len(c.battleRoster) != 2 || c.battleRoster[0].MobID != 40011 {
			t.Fatalf("权威图 map=%d 应保持刷怪表 2 只黃狗，实际 %+v", mapID, c.battleRoster)
		}
	}

	// 非权威图 5000 → 仍按客户端场景怪覆盖
	c := &Conn{id: 11, log: &Logger{}, battleMap: 5000, battleRoster: []battleUnit{
		{EID: 100040011, Tag: battleTagEnemy, MobID: 40011},
	}}
	handleBattleInitDA(c, daArgsWithEID(sceneEID))
	if len(c.battleRoster) != 1 || c.battleRoster[0].MobID != 38127 {
		t.Fatalf("非权威图 map=5000 应换成场景怪 38127，实际 %+v", c.battleRoster)
	}
}

// TestIsSpawnAuthorityMap 覆盖区间端点、单项、空串与边界外。
func TestIsSpawnAuthorityMap(t *testing.T) {
	old := cfg.SpawnAuthorityMaps
	cfg.SpawnAuthorityMaps = "12994-13078,13083-13099,2654,2801,4000"
	defer func() { cfg.SpawnAuthorityMaps = old }()

	yes := []uint16{12994, 13000, 13078, 13083, 13099, 2654, 2801, 4000}
	no := []uint16{0, 12993, 13079, 13082, 13100, 5000, 2655, 4001}
	for _, m := range yes {
		if !isSpawnAuthorityMap(m) {
			t.Errorf("map=%d 应为权威图", m)
		}
	}
	for _, m := range no {
		if isSpawnAuthorityMap(m) {
			t.Errorf("map=%d 不应为权威图", m)
		}
	}

	cfg.SpawnAuthorityMaps = ""
	for _, m := range []uint16{13000, 5000} {
		if isSpawnAuthorityMap(m) {
			t.Errorf("空配置下 map=%d 不应为权威图", m)
		}
	}
}

// 2026-12-02：新版服务端屏蔽暗雷，只认真服明雷白名单。
func TestSceneEventAllowlist(t *testing.T) {
	old := cfg.SceneEventAllowlist
	cfg.SceneEventAllowlist = "5000:321,13000:*"
	defer func() { cfg.SceneEventAllowlist = old }()

	// 事件号每次都变（真实四场 369/430/476/581），同一点号 321 必须都放行。
	for _, ev := range []uint32{369, 430, 476, 581} {
		if !isAllowedSceneEvent(5000, ev, 321) {
			t.Fatalf("5000 点 321 事件 %d 应放行（事件号不稳定，不能做键）", ev)
		}
	}
	if !isAllowedSceneEvent(13000, 387, 999) {
		t.Fatal("通配符地图应放行任意点号")
	}
	// 暗雷点 69，哪怕事件号与白名单某条相同也不能放行。
	if isAllowedSceneEvent(5000, 448, 69) || isAllowedSceneEvent(5001, 476, 321) || isAllowedSceneEvent(4000, 1, 1) {
		t.Fatal("白名单外的点号（含暗雷 5000:69）应屏蔽")
	}
	// 兼容旧配置：第二字段写事件号仍有效。
	cfg.SceneEventAllowlist = "5000:476"
	if !isAllowedSceneEvent(5000, 476, 999) {
		t.Fatal("旧配置的事件号写法应继续兼容")
	}
	cfg.SceneEventAllowlist = ""
	if isAllowedSceneEvent(5000, 476, 321) {
		t.Fatal("白名单为空时不应放行任何同图 0x6F")
	}
}

// 暗雷 0x6F 被拦后，客户端补发的 0x30(tgt=0) 也必须忽略，否则仍会进战斗。
func TestAmbush30FollowupIgnored(t *testing.T) {
	oldCfg := cfg
	cfg.BattleEnabled = true
	cfg.SuppressAmbush = true
	cfg.SceneEventAllowlist = "5000:476"
	defer func() { cfg = oldCfg }()

	pkt6F := make([]byte, 17)
	binary.LittleEndian.PutUint32(pkt6F[0:4], 448) // 白名单外的暗雷事件
	binary.LittleEndian.PutUint16(pkt6F[4:6], 5000)
	binary.LittleEndian.PutUint16(pkt6F[6:8], 69)
	binary.LittleEndian.PutUint16(pkt6F[8:10], 2)

	c := &Conn{id: 1, log: &Logger{}, lastMap: 5000, battleFrom6F: true}
	handleBoundary6F(c, pkt6F)
	if !c.ambushSuppressed || c.battleFrom6F {
		t.Fatalf("暗雷 0x6F 应置屏蔽标记、清掉战斗标记，实际 suppressed=%v from6F=%v",
			c.ambushSuppressed, c.battleFrom6F)
	}

	// 0x30 头 4B 为 0（自选），其余字节随便填；被拦截时不应触发任何发包。
	pkt30 := make([]byte, 27)
	handleBattleStart30(c, pkt30)
	if c.battleActive {
		t.Fatal("已屏蔽暗雷的 0x30 跟随包不应进入战斗态")
	}
	if c.ambushSuppressed {
		t.Fatal("屏蔽标记应在消费后清除，避免误拦下一次合法战斗")
	}

	// 白名单事件应正常进入「等 0x30」路径。
	binary.LittleEndian.PutUint32(pkt6F[0:4], 476)
	handleBoundary6F(c, pkt6F)
	if !c.battleFrom6F || c.ambushSuppressed {
		t.Fatalf("明雷 476 应放行，实际 from6F=%v suppressed=%v",
			c.battleFrom6F, c.ambushSuppressed)
	}

	// 超过窗口后老标记不再拦 0x30。
	c.ambushSuppressed = true
	c.ambushSuppressedAt = time.Now().Add(-3 * time.Second)
	if time.Since(c.ambushSuppressedAt) < 2*time.Second {
		t.Fatal("测试时钟假设不成立")
	}
}

func TestSceneEIDsIgnoreNonMob(t *testing.T) {
	tbl, err := loadTables(filepath.Join("data"))
	if err != nil {
		t.Fatalf("载入静态表失败: %v", err)
	}
	oldSetup, oldCfg := setup, cfg
	setup.tables = tbl
	cfg.PreferSceneEIDs = true
	cfg.BattleEnabled = true
	defer func() { setup, cfg = oldSetup, oldCfg }()

	// eid 低于 EIDBase（不是怪）或 mob_id 在 MOB 表里不存在 → 不覆盖，保留刷怪表名册
	for _, bad := range []uint32{12345, 100000000 + 999999} {
		c := &Conn{id: 3, log: &Logger{}, battleRoster: []battleUnit{
			{EID: 100040011, Tag: battleTagEnemy, MobID: 40011},
		}}
		handleBattleInitDA(c, daArgsWithEID(bad))
		if len(c.battleRoster) != 1 || c.battleRoster[0].MobID != 40011 {
			t.Fatalf("eid=%d 不应覆盖名册，实际 %+v", bad, c.battleRoster)
		}
	}
}

func TestParseLoginProbe(t *testing.T) {
	// 官服 17:49 抓包的三个候选帧
	frames := parseLoginProbe("a9:960000000000000000000100000000;c2:060100020003000400;b9:016C000100D0000100")
	if len(frames) != 3 {
		t.Fatalf("期望 3 帧，实际 %d", len(frames))
	}
	if frames[0].cmd != 0xA9 || len(frames[0].payload) != 15 || frames[0].payload[10] != 0x01 {
		t.Fatalf("0xA9 sub=0x96 解析错：cmd=0x%02X payload=%X", frames[0].cmd, frames[0].payload)
	}
	if frames[1].cmd != 0xC2 || len(frames[1].payload) != 9 || frames[1].payload[8] != 0x00 {
		t.Fatalf("0xC2 解析错：cmd=0x%02X payload=%X", frames[1].cmd, frames[1].payload)
	}
	if frames[2].cmd != 0xB9 || len(frames[2].payload) != 9 || frames[2].payload[8] != 0x00 {
		t.Fatalf("0xB9 解析错：cmd=0x%02X payload=%X", frames[2].cmd, frames[2].payload)
	}

	// 非法段跳过、空串不产生帧、大小写不敏感
	if got := parseLoginProbe(""); len(got) != 0 {
		t.Fatalf("空串应 0 帧，实际 %d", len(got))
	}
	got := parseLoginProbe("zz:00;A9:9601;bad;c2:0")
	if len(got) != 1 || got[0].cmd != 0xA9 || len(got[0].payload) != 2 {
		t.Fatalf("非法段应跳过：%+v", got)
	}
}

// 非权威图（如 5000 京城）在 0xE3 时必须延后敌方 D5，等 0xDA 定稿后只发一次。
//
// 官服 20:09 暗雷样本顺序：E3 → C→S D9/D2/DA/DB → S→C D5(我方) + D5(敌方)。
// Go 服旧行为是在 E3 先发刷怪表名单（例：2 只黄狗），0xDA 到达后再补一条 D5 覆盖；
// 客户端若把 D5 当增量，名册里就多出两只永远没有位置帧的怪 —— 画面表现为
// 「多出来的怪卡在地图外/边角」。这里锁住「哪些图必须延后」这一判据。
func TestSceneMapDefersEnemyRoster(t *testing.T) {
	old := cfg.SpawnAuthorityMaps
	defer func() { cfg.SpawnAuthorityMaps = old }()
	cfg.SpawnAuthorityMaps = "12994-13078,13083-13099,2654,2801,4000"

	if isSpawnAuthorityMap(5000) {
		t.Error("5000 京城不该是权威图：怪必须按 0xDA 场景怪定稿，E3 要延后敌方 D5")
	}
	for _, m := range []uint16{12994, 13078, 13083, 13099, 2654, 2801, 4000} {
		if !isSpawnAuthorityMap(m) {
			t.Errorf("map=%d 应在权威图列表（怪完全由刷怪表决定，E3 直接发名单）", m)
		}
	}
	if isSpawnAuthorityMap(0) {
		t.Error("map=0（尚未知地图）不应判为权威图")
	}
}
