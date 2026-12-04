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

// 多敌人场：真服 srv.exe 反编译证明服务端按内部连接名定位玩家、句柄从不参与
// 目标查找（§14）。Go 服按「句柄首次出现顺序轮转分配名册 eid」兜底，
// 每只敌人独立计数，修复旧实现把所有伤害都记到 roster[0] 的缺陷。
func TestEnemyHitAckMultipleEnemies(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()
	cfg.PlayerHitRate = 100 // 排除闪避随机性
	cfg.DamageJitterPct = 0 // 固定伤害
	cfg.PlayerAtk = 14      // 打防 2 的怪 = 12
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
	// 0xD8 与 0xDF 现在共用同一本气血账：按击数回固定 100/0 的旧行为已废。
	// 14 攻 − 2 防 = 12，无浮动；e1 挨两下 100→88→76，e2 只挨一下 88。
	if hp := c.battleHP[e1]; hp != 76 {
		t.Errorf("句柄1 连击两次后气血 = %d，期望 76（差值型 12/击）", hp)
	}
	if hp := c.battleHP[e2]; hp != 88 {
		t.Errorf("句柄2 一次后气血 = %d，期望 88；不能把伤害都算到 e1 头上", hp)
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
