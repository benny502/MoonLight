package main

// C→S 0xD8 攻击上报的阵营判定单测（2026-11-30 22:18 真服击杀样本）。
//
// 真服 5 场（11-29 三场 + 11-30 10:11 / 22:18）逐帧零例外：
// 攻击者句柄最高字节 05 → 敌打我 → ack 写玩家 eid；
// 00 → 我打敌 → ack 写敌人 eid。10B 帧真服不回包。
// Go 服旧实现不解析这个字节，一律写玩家 eid，导致客户端敌人血条不动。

import (
	"bytes"
	"testing"
)

func TestCombatAckSideTruths(t *testing.T) {
	cases := []struct {
		name string
		hex  string
		want int
	}{
		{"真服 22:18 敌打我", "A4 02 FE 05 01 86 C9 09 00 12 00 00 00 C8", 0},
		{"真服 22:18 我打敌#1", "86 C9 09 00 01 A4 02 FE 05 18 00 00 00 CA", 1},
		{"真服 22:18 我打敌#2(击杀)", "86 C9 09 00 01 A4 02 FE 05 23 00 00 00 41", 1},
		{"真服 22:18 收尾10B", "86 C9 09 00 00 28 00 00 00 7A", -1},
		{"真服 10:11 我打敌", "A8 C5 0D 00 43 8A 0E FA 05 0C 00 00 00 2A", 1},
		{"真服 10:11 敌打我", "8A 0E FA 05 43 A8 C5 0D 00 12 00 00 00 2A", 0},
		{"真服 22:23 敌打我", "0C 1E FF 05 15 30 72 0C 00 2C 00 00 00 C8", 0},
		{"Go服 22:20 敌打我", "04 5F F1 05 11 39 AF 06 00 05 00 00 00 CF", 0},
		{"Go服 22:20 我打敌", "39 AF 06 00 11 04 5F F1 05 0D 00 00 00 73", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := combatAckSide(testHex(t, tc.hex))
			if got != tc.want {
				t.Errorf("combatAckSide = %d，真值 %d（%s）", got, tc.want, tc.hex)
			}
		})
	}
}

// 多敌人场兜底路径：没有本场 arandseed（老包/截断）时，才按「句柄首次出现
// 顺序轮转分配名册 eid」记账，每只敌人独立计数。
// 有 seed 时走下面的真实解密路径，不再轮转。
func TestEnemyHitAckMultipleEnemies(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()
	cfg.SettleOnHPZero = false

	e1, e2 := uint32(0x05F67D4B), uint32(0x05F803EB)
	h1, h2 := uint32(0x05F1469E), uint32(0x05FF383E)
	c := &Conn{
		id:  1,
		log: &Logger{},
		battleRoster: []battleUnit{
			{EID: e1}, {EID: e2},
		},
	}
	c.sendEnemyHitAck(h1)
	c.sendEnemyHitAck(h2)
	c.sendEnemyHitAck(h1)

	st1, ok1 := c.battleEnemyHits[h1]
	st2, ok2 := c.battleEnemyHits[h2]
	if !ok1 || st1.eid != e1 || st1.hits != 2 {
		t.Errorf("句柄1 状态 = %+v (ok=%v)，期望 eid=0x%08X hits=2", st1, ok1, e1)
	}
	if !ok2 || st2.eid != e2 || st2.hits != 1 {
		t.Errorf("句柄2 状态 = %+v (ok=%v)，期望 eid=0x%08X hits=1", st2, ok2, e2)
	}
	// 0xD8 与 0xDF 共用同一本气血账。压制模型：空存档实战 0 vs 怪实战 300 ⇒ 每击 1；
	// 名册未带 MobID 时兜底 maxHP=100，故 h1 两击后 98、h2 一击后 99。
	// 核心断言是「伤害记在各自 eid 上，不串到 roster[0]」。
	if hp := c.battleHP[e1]; hp != 98 {
		t.Errorf("句柄1 连击两次后气血 = %d，期望 98（每击 1）", hp)
	}
	if hp := c.battleHP[e2]; hp != 99 {
		t.Errorf("句柄2 一次后气血 = %d，期望 99；不能把伤害都算到 e1 头上", hp)
	}
	if len(c.battleHP) != 2 {
		t.Errorf("气血账应有 2 只怪，实际 %d 条：%v", len(c.battleHP), c.battleHP)
	}
}

// 2026-12-07 21:31 六怪场一手真帧（用户实战抓包）：
//
//	C→S 0x30 len=27 ... args[14:18]=5E E4 3E 03  ⇒ arandseed=0x033EE45E
//	C→S 0xD8 8C B8 F4 05 15 75 C9 02 00 5A ...   ⇒ [5:9]=0x05F4B88C
//	C→S 0xDF 8C B8 F4 05 15 75 C9 02 00 6C ...   ⇒ args[0:4] 与上面同一密文
//	0xDF 服务端解出目标 0x05F7FC8F，0xD5 名册 6 只中确有此 eid。
//
// 密钥交叉验证：key = (101750 + 0x033EE45E + 0xA0DEF) % 1000000 = 0x34403，
// 0x05F4B88C ^ 0x34403 = 0x05F7FC8F；同场 0xD4 掩码 K = 48 也与日志一致。
// 旧实现把 0xD8 句柄按「首次出现顺序」绑到 roster[0]=0x05F675EF，
// 客户端打的是 0x05F7FC8F，服务端却扣第一只怪的血 —— 正是用户报的现象。
func TestEnemyTargetFromD8HandleOfficialSample(t *testing.T) {
	const (
		account = 101750
		seed    = 0x033EE45E
		handle  = 0x05F4B88C
		wantEID = 0x05F7FC8F
	)
	c := &Conn{
		account:           account,
		battleRandSeed:    seed,
		battleRandSeedSet: true,
	}
	for _, eid := range []uint32{
		0x05F675EF, 0x05F7FC8F, 0x05F9832F,
		0x05FB09CF, 0x05FC906F, 0x05FE170F,
	} {
		c.battleRoster = append(c.battleRoster, battleUnit{EID: eid})
	}

	got, ok := c.enemyTargetFromD8HandleLocked(handle)
	if !ok || got != wantEID {
		t.Fatalf("0xD8 句柄 0x%08X 解出 eid=0x%08X (ok=%v)，期望 0x%08X", handle, got, ok, wantEID)
	}

	// 同一场我方攻击的 0xDF：args[0:4]=玩家账号密文（攻击者），
	// args[5:9]=怪密文（被打者/target）。两条攻击上报链路必须解出同一目标。
	df := testHex(t, "75 C9 02 00 15 8C B8 F4 05 6C 00 00 00 73")
	atk, ok := parseAttackDF(df, account, seed)
	if !ok {
		t.Fatal("0xDF 真帧解析失败")
	}
	if atk.Attacker != uint32(account) {
		t.Errorf("0xDF 攻击者 = 0x%08X，期望玩家账号 0x%08X", atk.Attacker, uint32(account))
	}
	if atk.Target != wantEID {
		t.Errorf("0xDF 被打者 = 0x%08X，期望 0x%08X（应与 0xD8 句柄一致）", atk.Target, wantEID)
	}
	if side := combatAckSide(df); side != 1 {
		t.Errorf("combatAckSide = %d，我方攻击帧应为 1（敌人受击）", side)
	}

	// 另一只怪的句柄（21:31:35 0xDF 0C 53 FD 05 → 0x05FE170F）也应各自解对。
	got2, ok2 := c.enemyTargetFromD8HandleLocked(0x05FD530C)
	if !ok2 || got2 != 0x05FE170F {
		t.Errorf("第二只怪句柄解出 eid=0x%08X (ok=%v)，期望 0x05FE170F", got2, ok2)
	}
}

// 真实句柄下，伤害必须记在解密出的目标身上，不能串到名册首只。
func TestEnemyHitAckUsesD8HandleDecryptedTarget(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()
	cfg.SettleOnHPZero = false

	const (
		rosterHead = uint32(0x05F675EF)
		targetA    = uint32(0x05F7FC8F)
		targetB    = uint32(0x05FE170F)
	)
	c := &Conn{
		id:                1,
		log:               &Logger{},
		account:           101750,
		battleRandSeed:    0x033EE45E,
		battleRandSeedSet: true,
		battleRoster: []battleUnit{
			{EID: rosterHead}, {EID: targetA},
			{EID: 0x05F9832F}, {EID: 0x05FB09CF},
			{EID: 0x05FC906F}, {EID: targetB},
		},
	}
	c.sendEnemyHitAck(0x05F4B88C) // → targetA
	c.sendEnemyHitAck(0x05FD530C) // → targetB
	c.sendEnemyHitAck(0x05F4B88C) // → targetA 第二击

	for handle, want := range map[uint32]struct {
		eid  uint32
		hits int
	}{
		0x05F4B88C: {targetA, 2},
		0x05FD530C: {targetB, 1},
	} {
		st, ok := c.battleEnemyHits[handle]
		if !ok || st.eid != want.eid || st.hits != want.hits {
			t.Errorf("句柄 0x%08X 状态 = %+v (ok=%v)，期望 eid=0x%08X hits=%d",
				handle, st, ok, want.eid, want.hits)
		}
	}
	if _, touched := c.battleHP[rosterHead]; touched {
		t.Errorf("名册首只 0x%08X 不该掉血，实际账本 %v", rosterHead, c.battleHP)
	}
	if _, touched := c.battleHP[targetA]; !touched {
		t.Error("真正被攻击的 0x05F7FC8F 没有气血记录")
	}
	if _, touched := c.battleHP[targetB]; !touched {
		t.Error("第二只被攻击的 0x05FE170F 没有气血记录")
	}
}

// seed 已同步但解出的目标不在名册（空挥/已结算/重复上报）：
// 必须与 0xDF 路径一致忽略，不能轮转扣到别的怪身上。
func TestEnemyHitAckIgnoresTargetOutsideRoster(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()
	cfg.SettleOnHPZero = false

	c := &Conn{
		id:                1,
		log:               &Logger{},
		account:           101750,
		battleRandSeed:    0x033EE45E,
		battleRandSeedSet: true,
		battleRoster:      []battleUnit{{EID: 0x05F7FC8F}, {EID: 0x05FE170F}},
	}
	// 句柄 0 在 key=0x34403 下解出 0x00034403，不在名册。
	c.sendEnemyHitAck(0)
	if len(c.battleEnemyHits) != 0 {
		t.Errorf("不在名册的目标仍被记账：%v", c.battleEnemyHits)
	}
	if len(c.battleHP) != 0 {
		t.Errorf("不在名册的目标仍被扣血：%v", c.battleHP)
	}
}

func TestBuildCombatAckEnemyHP(t *testing.T) {
	// 真服 11-30 10:11 L4184 / 22:18 L4184：01 4B 7D F6 05 64 00 00 00
	got := buildCombatAck(0x05F67D4B, 100)
	if want := testHex(t, "01 4B 7D F6 05 64 00 00 00"); !bytes.Equal(got, want) {
		t.Errorf("敌人受击 ack = %X，真值 %X", got, want)
	}
	// 22:18 L4191：击杀时第三个 u32 = 0
	got = buildCombatAck(0x05F67D4B, 0)
	if want := testHex(t, "01 4B 7D F6 05 00 00 00 00"); !bytes.Equal(got, want) {
		t.Errorf("击杀 ack = %X，真值 %X", got, want)
	}
}

// 2026-12-07 方向 bug 回归：怪打人的 0xDF 帧绝不能给怪扣血。
//
// Go 服 21:49:31 真帧 `ED EC F4 05 02 F4 F1 09 00 81 00 00 00 CF`
// （userid 101750 / key 0x87C82）：args[0:4] 解出怪 0x05FC906F（攻击者），
// args[5:9] 解出玩家账号 0x00018D76（被打者）。旧实现把 args[0:4] 当目标，
// 于是这只怪被自己打玩家的一击打死 —— 用户实测「对着空地挥，怪却一个个死」。
func TestDFMobAttackNeverDamagesMob(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()
	cfg.BattleEnabled = true

	const (
		account = 101750
		mobEID  = uint32(0x05FC906F) // 攻击者（怪），旧实现误当目标
	)
	// Go 服 21:49:31 原帧：key = (101750 + seed + 0xA0DEF) % 1e6 = 0x87C82
	// ⇒ seed = 795485。用该 key 解原帧得 attacker=0x05FC906F（怪）、target=0x18D76（玩家账号）。
	seed := int32(795485)
	df := testHex(t, "ED EC F4 05 02 F4 F1 09 00 81 00 00 00 CF")

	atk, ok := parseAttackDF(df, account, seed)
	if !ok {
		t.Fatal("0xDF 怪打人帧解析失败")
	}
	if atk.Attacker != mobEID {
		t.Fatalf("攻击者 = 0x%08X，期望怪 0x%08X", atk.Attacker, mobEID)
	}
	if atk.Target != uint32(account) {
		t.Fatalf("被打者 = 0x%08X，期望玩家账号 0x%08X", atk.Target, uint32(account))
	}
	if side := combatAckSide(df); side != 0 {
		t.Fatalf("combatAckSide = %d，怪打人帧应为 0（玩家受击）", side)
	}

	c := &Conn{
		id:                1,
		log:               &Logger{},
		account:           account,
		battleRandSeed:    seed,
		battleRandSeedSet: true,
		battleRoster:      []battleUnit{{EID: mobEID, Tag: battleTagEnemy}},
	}
	handleKillReportDF(c, df)
	// 怪血账本必须完全没动：这是「不扣怪血」的核心断言。
	if len(c.battleHP) != 0 {
		t.Errorf("怪打人帧给怪扣血了：账本 %v（应为空）", c.battleHP)
	}
	if _, settled := c.battleHP[mobEID]; settled {
		t.Error("怪被怪打人帧打掉血，方向判定回归")
	}
}

// 私服 22:17:07.545 唯一一条「人打怪」真帧：args[0:4]=玩家账号、
// args[5:9]=怪，必须判为我方攻击并解出正确的目标怪。
func TestDFPlayerAttackResolvesMobTarget(t *testing.T) {
	// userid 332211=0x511B3, seed 0x230EF46 ⇒ key 0xB7BA8。
	// 玩家侧密文 0x000E6A68 解出 0x000511C0（私服客户端使用的战斗账号编码，
	// 与登录包账号 0x000511B3 差 0xD；以真帧解出值为准）。
	const (
		account   = 332211
		seed      = 0x230EF46
		playerEID = uint32(0x000511C0)
		mobEID    = uint32(0x05F9835C)
	)
	df := testHex(t, "68 6A 0E 00 2D F4 F8 F2 05 1C 00 00 00 0A")
	atk, ok := parseAttackDF(df, account, seed)
	if !ok {
		t.Fatal("0xDF 人打怪帧解析失败")
	}
	if atk.Attacker != playerEID {
		t.Errorf("攻击者 = 0x%08X，期望玩家战斗账号 0x%08X", atk.Attacker, playerEID)
	}
	if atk.Target != mobEID {
		t.Errorf("被打者 = 0x%08X，期望怪 0x%08X", atk.Target, mobEID)
	}
	if side := combatAckSide(df); side != 1 {
		t.Errorf("combatAckSide = %d，我方攻击帧应为 1（敌人受击）", side)
	}
}
