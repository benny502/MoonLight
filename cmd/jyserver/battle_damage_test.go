package main

import (
	"testing"

	"jyserver/internal/jydata"
)

// 2026-12-03 官方客户端实测帧（文档 55 §28.1 / §22）。
//
//	3C 8C FA 05 | 45 | A5 74 0D 00 | 09 00 00 00 | CF
//
// userid 101750，`0x30` arandseed = 0x00B8796E。
// args[0:4] 解密后必须等于 0x05F675EF —— 那场战斗名册里唯一一只黄狗。
//
// 这条断言的价值：它同时验证了
//  1. 解密常量 0xA0DEF / 1000000 正确；
//  2. arandseed 取自 0x30 args[14:18] 正确；
//  3. 「args[0:4] 是目标 eid」而不是「攻击者」。
//
// 任何一项写错，结果都不会是那只狗的 eid。
func TestParseAttackDFRealFrame(t *testing.T) {
	args := []byte{
		0x3C, 0x8C, 0xFA, 0x05, // 目标 eid 密文
		0x45,                   // 明文 type
		0xA5, 0x74, 0x0D, 0x00, // 特效 eid
		0x09, 0x00, 0x00, 0x00, // 计数
		0xCF, // 校验
	}
	a, ok := parseAttackDF(args, 101750, 0x00B8796E)
	if !ok {
		t.Fatal("14B 真帧应能解析")
	}
	if a.Target != 0x05F675EF {
		t.Fatalf("目标 eid 解出 0x%08X，应为 0x05F675EF（名册里的黄狗）", a.Target)
	}
	if a.Type != 0x45 {
		t.Errorf("type 应为明文 0x45，实际 0x%02X", a.Type)
	}
	if a.Tail != 9 {
		t.Errorf("尾部计数应为 9，实际 %d", a.Tail)
	}
}

// 解密常量本身的自洽性：同一帧换一个 seed 就必须解出别的东西（防常量写死凑对）。
func TestDecodeEIDDependsOnSeed(t *testing.T) {
	const cipher = 0x05FA8C3C
	a := battleDecodeEID(cipher, 101750, 0x00B8796E)
	b := battleDecodeEID(cipher, 101750, 0x00B8796F)
	if a == b {
		t.Errorf("seed 差 1 时解密结果应不同，都是 0x%08X", a)
	}
	if a != 0x05F675EF {
		t.Errorf("seed 0x00B8796E 应解出 0x05F675EF，实际 0x%08X", a)
	}
}

// 扣血节奏（divide 旧模型）：enemy_hits_to_kill=2 时两下必须打死，且第一下不能死。
//
// 默认已是 diff 模型（14 攻 / 300 血要打 20 多下），这条测试显式切回 divide 才能
// 继续守「等分 + 向上取整」这个曾经出过 bug 的地方。
func TestApplyBattleHitKillsInConfiguredHits(t *testing.T) {
	oldCfg := cfg
	defer func() { cfg = oldCfg }()
	cfg = defaultServerConfig()
	cfg.DamageModel = "divide"
	cfg.EnemyHitsToKill = 2

	const eid = 0x05F675EF
	c := &Conn{
		battleRoster: []battleUnit{{EID: eid, Tag: battleTagEnemy, MobID: 38127}},
		battleMob:    map[uint32]uint32{eid: 38127},
		log:          &Logger{},
	}

	hp1, max1, dead1, hit1 := c.applyBattleHit(eid)
	if max1 <= 0 {
		t.Fatalf("最大气血应被初始化，实际 %d", max1)
	}
	if !hit1 {
		t.Fatal("divide 模型不应做命中判定")
	}
	if dead1 {
		t.Fatalf("第 1 下就死了（maxHP=%d hp=%d），enemy_hits_to_kill=2 不成立", max1, hp1)
	}
	if hp1 >= max1 || hp1 <= 0 {
		t.Fatalf("第 1 下后气血应介于 0 与 max 之间，实际 %d/%d", hp1, max1)
	}

	hp2, _, dead2, _ := c.applyBattleHit(eid)
	if !dead2 || hp2 != 0 {
		t.Fatalf("第 2 下应归零死亡，实际 hp=%d dead=%v", hp2, dead2)
	}
}

// 不在名册里的 eid 一律不扣血：已结算的怪、别的连接的 eid 都不能被误伤。
func TestApplyBattleHitIgnoresNonRoster(t *testing.T) {
	oldCfg := cfg
	defer func() { cfg = oldCfg }()
	cfg = defaultServerConfig()

	c := &Conn{
		battleRoster: []battleUnit{{EID: 0x05F675EF, Tag: battleTagEnemy, MobID: 38127}},
		battleMob:    map[uint32]uint32{0x05F675EF: 38127},
		log:          &Logger{},
	}
	if _, _, dead, hit := c.applyBattleHit(0xDEADBEEF); dead || hit {
		t.Error("名册外的 eid 不应被判定命中/死亡")
	}
	if _, has := c.battleHP[0xDEADBEEF]; has {
		t.Error("名册外的 eid 不应在 battleHP 里留下记录")
	}
}

// ---- 官服真帧（文档 72 §2，kill_window_full.log 22:00:15–22:01:47）----
//
// 13 条 C→S 0xDF 的 args 尾部（args[9:13]），官方不良少年战：
//
//	9E 00 00 00 = 158 → AF 00 = 175 → BF = 191 → E2 = 226 → 0A 01 = 266
//	→ 21 01 = 289 → 5B 01 = 347 → 81 01 = 385 → BD 01 = 445 → F5 01 = 501
//	→ 0B 02 = 523 → 2B 02 = 555 → 43 02 = 579
//
// 【⚠️ 这条序列的含义在文档 72 被改写】它确实单调递增，但**不是伤害累计**：
// 把同场 70 条 0xD8 也接进来看，两者共用同一条序列（144→…→592），
// 且与时间强线性（4.79 tick/s，R²=0.9943），敌我双方共用同一个值 ——
// 所以它是**客户端本地时钟**。断言留下来守「字段偏移没写歪」这件事。
func TestParseAttackDFOfficialCountsMonotonic(t *testing.T) {
	frames := [][]byte{
		{0xB3, 0xA0, 0xFA, 0x05, 0x0C, 0x2A, 0x58, 0x0D, 0x00, 0x9E, 0x00, 0x00, 0x00, 0x62},
		{0xB3, 0xA0, 0xFA, 0x05, 0x0C, 0x2A, 0x58, 0x0D, 0x00, 0xAF, 0x00, 0x00, 0x00, 0x6E},
		{0xB3, 0xA0, 0xFA, 0x05, 0x0C, 0x2A, 0x58, 0x0D, 0x00, 0xBF, 0x00, 0x00, 0x00, 0x62},
		{0xB3, 0xA0, 0xFA, 0x05, 0x0C, 0x2A, 0x58, 0x0D, 0x00, 0xE2, 0x00, 0x00, 0x00, 0x4E},
		{0xB3, 0xA0, 0xFA, 0x05, 0x0C, 0x2A, 0x58, 0x0D, 0x00, 0x0A, 0x01, 0x00, 0x00, 0x61},
		{0xB3, 0xA0, 0xFA, 0x05, 0x0C, 0x2A, 0x58, 0x0D, 0x00, 0x21, 0x01, 0x00, 0x00, 0x89},
		{0xB3, 0xA0, 0xFA, 0x05, 0x0C, 0x2A, 0x58, 0x0D, 0x00, 0x5B, 0x01, 0x00, 0x00, 0x7D},
		{0xB3, 0xA0, 0xFA, 0x05, 0x0C, 0x2A, 0x58, 0x0D, 0x00, 0x81, 0x01, 0x00, 0x00, 0x78},
		{0xB3, 0xA0, 0xFA, 0x05, 0x0C, 0x2A, 0x58, 0x0D, 0x00, 0xBD, 0x01, 0x00, 0x00, 0x4E},
		{0xB3, 0xA0, 0xFA, 0x05, 0x0C, 0x2A, 0x58, 0x0D, 0x00, 0xF5, 0x01, 0x00, 0x00, 0x4E},
		{0xB3, 0xA0, 0xFA, 0x05, 0x0C, 0x2A, 0x58, 0x0D, 0x00, 0x0B, 0x02, 0x00, 0x00, 0x7D},
		{0xB3, 0xA0, 0xFA, 0x05, 0x0C, 0x2A, 0x58, 0x0D, 0x00, 0x2B, 0x02, 0x00, 0x00, 0x7D},
		{0xB3, 0xA0, 0xFA, 0x05, 0x0C, 0x2A, 0x58, 0x0D, 0x00, 0x43, 0x02, 0x00, 0x00, 0x7D},
	}
	prev := uint32(0)
	for i, f := range frames {
		a, ok := parseAttackDF(f, 0, 0)
		if !ok {
			t.Fatalf("第 %d 帧应能解析", i+1)
		}
		if a.Tail <= prev {
			t.Fatalf("第 %d 帧累计值 %d 未递增（上一帧 %d）", i+1, a.Tail, prev)
		}
		if a.Type != 0x0C {
			t.Errorf("第 %d 帧 type 应为 0x0C，实际 0x%02X", i+1, a.Type)
		}
		prev = a.Tail
	}
	if prev != 579 {
		t.Errorf("末帧累计值应为 579，实际 %d", prev)
	}
}

// 血条广播必须与官服 0xD8 逐字节一致：`01 | eid | hp`（9B，不是 0xEF 的 8B）。
//
// 真帧：22:01:47.021 `01 EF 75 F6 05 10 00 00 00`（敌方剩 16）
// 真帧：22:01:47.146 `01 76 8D 01 00 A2 01 00 00`（我方剩 418）
func TestBuildBattleHpAckMatchesOfficialD8(t *testing.T) {
	got := buildBattleHpAck(0x05F675EF, 16)
	want := []byte{0x01, 0xEF, 0x75, 0xF6, 0x05, 0x10, 0x00, 0x00, 0x00}
	if len(got) != len(want) {
		t.Fatalf("载荷长度 %d，官服为 %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("第 %d 字节 0x%02X，应为 0x%02X（整包 % X）", i, got[i], want[i], got)
		}
	}

	// 我方那条同布局，只是 eid/hp 不同 —— 防止把「01」当成固定 eid 前缀。
	me := buildBattleHpAck(0x00018D76, 418)
	wantMe := []byte{0x01, 0x76, 0x8D, 0x01, 0x00, 0xA2, 0x01, 0x00, 0x00}
	for i := range wantMe {
		if me[i] != wantMe[i] {
			t.Fatalf("我方帧第 %d 字节 0x%02X，应为 0x%02X（整包 % X）", i, me[i], wantMe[i], me)
		}
	}
}

// ---- 差值型伤害模型（文档 72 §3）：用官服实测值把这个模型钉住 ----

// 玩家打「不良少年」（防 2）：总攻 14 ⇒ 基准 12，正向浮动 0~25% ⇒ 12..15。
// 官服 24 次有效伤害的实际取值是 12/14/15（含少量 2/3/4/10 的格挡档），
// 本测试保证「不会掉到 12 以下、也不会超过 15」。
func TestBattleDamageDiffMatchesOfficialRange(t *testing.T) {
	const atk, def, jitter = 14, 2, 25
	const lo, hi = 12, 15
	for i := 0; i < 2000; i++ {
		d := battleDamageDiff(atk, def, jitter)
		if d < lo || d > hi {
			t.Fatalf("第 %d 次伤害 %d 越出官服区间 [%d,%d]", i+1, d, lo, hi)
		}
	}
	// 边界：无浮动时必须正好是 12（不能是 13 或 11）
	if d := battleDamageDiff(atk, def, 0); d != 12 {
		t.Fatalf("无浮动应为 14−2=12，实际 %d", d)
	}
}

// 差值型的核心价值：防御 ≥ 攻击时钳在下限 1，而不是「打不动」。
//
// 官服铁证：MOB 表「不良少年」攻=2，玩家一整场 32 次受击，每次**恰好 1 点**
// （449→417），从不波动。比率型模型在这里会算出 0，与观测不符。
func TestBattleDamageDiffLowerBoundIsOne(t *testing.T) {
	cases := [][2]int32{{2, 1}, {2, 2}, {2, 5}, {0, 99}, {1, 100}}
	for _, c := range cases {
		for i := 0; i < 200; i++ {
			if d := battleDamageDiff(c[0], c[1], 25); d != 1 {
				t.Fatalf("攻%d 防%d 应恒为下限 1，实际 %d", c[0], c[1], d)
			}
		}
	}
}

// 命中率 62%：45 次「我→敌」上报里 28 次紧跟掉血（官服真帧统计）。
func TestBattleHitRollRate(t *testing.T) {
	const want = 62
	const n = 20000
	hit := 0
	for i := 0; i < n; i++ {
		if battleHitRoll(want) {
			hit++
		}
	}
	got := float64(hit) * 100 / n
	if got < want-3 || got > want+3 {
		t.Fatalf("命中率 %.1f%% 偏离配置 %d%% 超过 3 个点", got, want)
	}
	// 0 / 100 视为必中，不能因为「未命中」把战斗卡死
	for i := 0; i < 100; i++ {
		if !battleHitRoll(0) || !battleHitRoll(100) {
			t.Fatal("命中率 0/100 应视为必中")
		}
	}
}

// MOB 表的攻防要真的被读出来：不良少年 38127 = 攻 2 / 防 2。
// 这张表是「服务端算伤害」的物理依据 —— 客户端不可能知道这些数值。
func TestMobCombatStatsFromTable(t *testing.T) {
	tbl := &jydata.Tables{Mobs: map[uint32]*jydata.Mob{
		38127: {ID: 38127, HP: 300, Attack: 2, Defense: 2, Dodge: 100, Hit: 1000, Gather: 50},
	}}
	if got := mobAttack(tbl, 38127); got != 2 {
		t.Errorf("mobAttack(38127) = %d，应为 2", got)
	}
	if got := mobDefense(tbl, 38127); got != 2 {
		t.Errorf("mobDefense(38127) = %d，应为 2", got)
	}
	if got := mobMaxHP(tbl, 38127); got != 300 {
		t.Errorf("mobMaxHP(38127) = %d，应为 300", got)
	}
	// 缺表/缺 ID 时不能返回 0，否则一击必杀
	if got := mobAttack(nil, 38127); got <= 0 {
		t.Errorf("缺表时 mobAttack 应给兜底值，实际 %d", got)
	}
	if got := mobMaxHP(nil, 38127); got <= 0 {
		t.Errorf("缺表时 mobMaxHP 应给兜底值，实际 %d", got)
	}
}
