package main

// 群攻（多目标 0xDF / 0xD8）回归测试。
//
// 2026-12-15 13:40 群攻首测：客户端已按群攻发 18B(2 目标)/22B(3 目标) 的
// 0xDF 与 0xD8，但服务端旧实现只解 args[5:9] 一个目标，其余目标密文被丢掉，
// 且结算按名册头部顺序取，表现为「群攻时怪还是一只一只掉血/结算」。
//
// 真帧（账号 112233、seed 0x069DD835 ⇒ key 0x0BE2CD）：
//
//	0xDF 18B A4 54 0A 00 4C | 42 1E FC 05 | C2 F5 F5 05 | 79 05 00 00 | 61
//	     → 目标 0x05F7FC8F、0x05FE170F
//	0xDF 22B A4 54 0A 00 4D | E2 61 F2 05 | 02 EB F0 05 | C2 F5 F5 05 | 8C 05 00 00 | 0A
//	     → 目标 0x05F9832F、0x05FB09CF、0x05FE170F

import (
	"encoding/binary"
	"testing"

	"jyserver/internal/jydata"
)

const (
	groupTestAccount = 112233
	groupTestSeed    = 0x069DD835
)

// 13:40 群攻场 0xDA / 0xD5 的六只怪名册（顺序即 D5 名册顺序）。
var groupTestEIDs = []uint32{
	0x05F675EF, 0x05F7FC8F, 0x05F9832F,
	0x05FB09CF, 0x05FC906F, 0x05FE170F,
}

// newGroupBattleConn 造一个 6 只「不良少年」（HP 300）的战斗连接。
func newGroupBattleConn(t *testing.T, sock *captureSock) *Conn {
	t.Helper()
	oldTables := setup.tables
	setup.tables = &jydata.Tables{Mobs: map[uint32]*jydata.Mob{
		38127: {ID: 38127, HP: 300, Attack: 2, Defense: 2, Combat: 1200},
	}}
	t.Cleanup(func() { setup.tables = oldTables })

	units := make([]battleUnit, 0, len(groupTestEIDs))
	mobs := make(map[uint32]uint32, len(groupTestEIDs))
	for _, eid := range groupTestEIDs {
		units = append(units, battleUnit{EID: eid, Tag: battleTagEnemy, MobID: 38127})
		mobs[eid] = 38127
	}
	return &Conn{
		id:                1,
		log:               &Logger{},
		sock:              sock,
		account:           groupTestAccount,
		battleActive:      true,
		battleRandSeed:    groupTestSeed,
		battleRandSeedSet: true,
		battleRoster:      units,
		battleMob:         mobs,
	}
}

// TestParseAttackDFGroupTargets 钉住群攻帧的多目标解密：18B=2 只、22B=3 只。
func TestParseAttackDFGroupTargets(t *testing.T) {
	cases := []struct {
		name string
		hex  string
		want []uint32
		tail uint32
	}{
		{
			name: "18字节_两目标",
			hex:  "A4 54 0A 00 4C 42 1E FC 05 C2 F5 F5 05 79 05 00 00 61",
			want: []uint32{0x05F7FC8F, 0x05FE170F},
			tail: 0x579,
		},
		{
			name: "22字节_三目标",
			hex:  "A4 54 0A 00 4D E2 61 F2 05 02 EB F0 05 C2 F5 F5 05 8C 05 00 00 0A",
			want: []uint32{0x05F9832F, 0x05FB09CF, 0x05FE170F},
			tail: 0x58C,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, ok := parseAttackDF(testHex(t, tc.hex), groupTestAccount, groupTestSeed)
			if !ok {
				t.Fatal("群攻帧应能解析")
			}
			if a.Attacker != uint32(groupTestAccount) {
				t.Errorf("攻击者 = 0x%08X，期望玩家账号 0x%08X", a.Attacker, uint32(groupTestAccount))
			}
			if len(a.Targets) != len(tc.want) {
				t.Fatalf("目标数 = %d，期望 %d（%v）", len(a.Targets), len(tc.want), a.Targets)
			}
			for i, want := range tc.want {
				if a.Targets[i] != want {
					t.Errorf("第 %d 个目标 = 0x%08X，期望 0x%08X", i+1, a.Targets[i], want)
				}
			}
			if a.Target != tc.want[0] {
				t.Errorf("Target 应保留第 1 个目标 0x%08X，实际 0x%08X", tc.want[0], a.Target)
			}
			if a.Tail != tc.tail {
				t.Errorf("尾部计数 = %d，期望 %d", a.Tail, tc.tail)
			}
		})
	}
}

// TestGroupAttackDFKillsAllTargets 群攻 0xDF 一次打死 3 只：
// 三只全部归零、按 eid 一次结算 3 只、清怪帧里正是这 3 只；没被点名的怪不扣血。
// 随后紧跟的同目标 0xD8 不再重复结算（尸体只回 0 血）。
func TestGroupAttackDFKillsAllTargets(t *testing.T) {
	oldCfg := cfg
	defer func() { cfg = oldCfg }()
	cfg = defaultServerConfig()
	cfg.SettleOnHPZero = false

	sock := &captureSock{}
	c := newGroupBattleConn(t, sock)
	dead := []uint32{0x05F9832F, 0x05FB09CF, 0x05FE170F}
	c.battleHP = map[uint32]int32{dead[0]: 1, dead[1]: 1, dead[2]: 1}

	handleKillReportDF(c, testHex(t,
		"A4 54 0A 00 4D E2 61 F2 05 02 EB F0 05 C2 F5 F5 05 8C 05 00 00 0A"))

	for _, eid := range dead {
		if hp, ok := c.battleHP[eid]; !ok || hp != 0 {
			t.Errorf("目标 0x%08X 应被打到 0 血，实际 hp=%d (ok=%v)", eid, hp, ok)
		}
	}
	for _, eid := range groupTestEIDs {
		hit := false
		for _, d := range dead {
			if d == eid {
				hit = true
			}
		}
		if hit {
			continue
		}
		if _, ok := c.battleHP[eid]; ok {
			t.Errorf("未被点名的 0x%08X 不该掉血", eid)
		}
	}
	if c.battleSettled != 3 {
		t.Errorf("应一次结算 3 只，battleSettled=%d", c.battleSettled)
	}
	for _, eid := range dead {
		if !c.battleSettledEIDs[eid] {
			t.Errorf("0x%08X 应记入已结算集合", eid)
		}
	}

	// 清怪长帧：01 + 3×(eid + 4B 0)，顺序同 0xDF 目标顺序；本击全死不该再有单只 9B 血条。
	var multi []byte
	for _, p := range framesByCmd(sock, cmdCombatAckD8) {
		if len(p) == 9 {
			t.Errorf("全死的一击不该再发单只 9B 0xD8：% X", p)
		}
		if len(p) == 1+8*3 {
			multi = p
		}
	}
	if multi == nil {
		t.Fatal("缺少 3 目标清怪 0xD8 长帧")
	}
	for i, want := range dead {
		got := binary.LittleEndian.Uint32(multi[1+i*8:])
		if got != want {
			t.Errorf("清怪帧第 %d 个 eid = 0x%08X，期望 0x%08X", i+1, got, want)
		}
	}

	// 紧跟的 0xD8 22B（同一组 3 目标，攻击动画结束上报）：都是尸体，只回 0 血、不再结算。
	before := len(sock.frames)
	handleAtkReportD8(c, testHex(t,
		"A4 54 0A 00 4D E2 61 F2 05 02 EB F0 05 C2 F5 F5 05 8E 05 00 00 02"))
	if c.battleSettled != 3 {
		t.Errorf("尸体再挨打不该重复结算，battleSettled=%d", c.battleSettled)
	}
	zeroAcks := 0
	for _, p := range framesByCmd(&captureSock{frames: sock.frames[before:]}, cmdCombatAckD8) {
		if len(p) == 9 {
			if hp := binary.LittleEndian.Uint32(p[5:9]); hp != 0 {
				t.Errorf("尸体血条应为 0，实际 %d", hp)
			}
			zeroAcks++
		} else {
			t.Errorf("尸体上报不该再发清怪长帧（%d 字节）", len(p))
		}
	}
	if zeroAcks != 3 {
		t.Errorf("3 只尸体应各回一帧 0 血条，实际 %d 帧", zeroAcks)
	}
}

// TestSettlementByEIDNotRosterOrder 只打死名册第 6 只时，清怪帧必须写第 6 只，
// 不能像旧 takeBattleBatch 那样从名册头部取第 1 只。
func TestSettlementByEIDNotRosterOrder(t *testing.T) {
	oldCfg := cfg
	defer func() { cfg = oldCfg }()
	cfg = defaultServerConfig()
	cfg.SettleOnHPZero = false

	sock := &captureSock{}
	c := newGroupBattleConn(t, sock)
	const target = uint32(0x05FE170F) // 名册第 6 只
	c.battleHP = map[uint32]int32{target: 1}

	// 13:40:51.450 真帧：单目标 0xDF 打第 6 只。
	handleKillReportDF(c, testHex(t, "A4 54 0A 00 4F C2 F5 F5 05 C7 05 00 00 4E"))

	if c.battleSettled != 1 {
		t.Fatalf("应结算 1 只，battleSettled=%d", c.battleSettled)
	}
	if !c.battleSettledEIDs[target] {
		t.Errorf("0x%08X 应记入已结算集合", target)
	}
	if c.battleSettledEIDs[groupTestEIDs[0]] {
		t.Errorf("名册第 1 只 0x%08X 不该被结算", groupTestEIDs[0])
	}
	found := false
	for _, p := range framesByCmd(sock, cmdCombatAckD8) {
		if len(p) != 9 {
			continue
		}
		if eid := binary.LittleEndian.Uint32(p[1:5]); eid == target {
			found = true
		} else if eid == groupTestEIDs[0] {
			t.Errorf("清怪帧错误地写成了名册第 1 只 0x%08X", eid)
		}
	}
	if !found {
		t.Error("清怪帧里没有真正死亡的目标 0x05FE170F")
	}
}

// TestGroupAttackD8DamagesAllTargets 群攻 0xD8（18B，2 目标）同样要两只都扣血、
// 按 eid 一次结算 2 只，清怪帧顺序同帧内目标顺序。
func TestGroupAttackD8DamagesAllTargets(t *testing.T) {
	oldCfg := cfg
	defer func() { cfg = oldCfg }()
	cfg = defaultServerConfig()
	cfg.SettleOnHPZero = false

	sock := &captureSock{}
	c := newGroupBattleConn(t, sock)
	targets := []uint32{0x05F7FC8F, 0x05FE170F}
	c.battleHP = map[uint32]int32{targets[0]: 1, targets[1]: 1}

	// 13:40:39.269 真帧：C→S 0xD8 18B（两个目标密文）。
	handleAtkReportD8(c, testHex(t, "A4 54 0A 00 4C 42 1E FC 05 C2 F5 F5 05 7D 05 00 00 0A"))

	for _, eid := range targets {
		if hp, ok := c.battleHP[eid]; !ok || hp != 0 {
			t.Errorf("0xD8 群攻目标 0x%08X 应被打到 0 血，实际 hp=%d (ok=%v)", eid, hp, ok)
		}
	}
	if c.battleSettled != 2 {
		t.Errorf("应一次结算 2 只，battleSettled=%d", c.battleSettled)
	}
	var multi []byte
	for _, p := range framesByCmd(sock, cmdCombatAckD8) {
		if len(p) == 1+8*2 {
			multi = p
		}
	}
	if multi == nil {
		t.Fatal("缺少 2 目标清怪 0xD8 长帧")
	}
	for i, want := range targets {
		if got := binary.LittleEndian.Uint32(multi[1+i*8:]); got != want {
			t.Errorf("清怪帧第 %d 个 eid = 0x%08X，期望 0x%08X", i+1, got, want)
		}
	}
}

// TestGroupAttackPaysInnerOnce 同一次出手打 3 只，只扣 1 份内力/杀气，
// 每只目标都各自掉血。
func TestGroupAttackPaysInnerOnce(t *testing.T) {
	c := newSkillBattleConn(t, 393701, 0x03, 100, map[int]int{8012: 10, 3937: 10})
	e2, e3 := uint32(0x05F7FC8F), uint32(0x05FE170F)
	for _, e := range []uint32{e2, e3} {
		c.battleRoster = append(c.battleRoster, battleUnit{EID: e, Tag: battleTagEnemy, MobID: testSkillMob})
		c.battleMob[e] = testSkillMob
	}

	results := c.applyBattleHits([]uint32{0x05F675EF, e2, e3})
	if len(results) != 3 {
		t.Fatalf("结果数 = %d，期望 3", len(results))
	}
	paid := 0
	for i, r := range results {
		if !r.Hit {
			t.Errorf("第 %d 个目标应命中", i+1)
		}
		if r.MaxHP-r.HP <= 0 {
			t.Errorf("第 %d 个目标应掉血，实际 max=%d hp=%d", i+1, r.MaxHP, r.HP)
		}
		if r.VitalsChanged {
			paid++
		}
	}
	if paid != 1 {
		t.Errorf("同一次出手应只扣 1 份内力，实际 %d 个结果带 VitalsChanged", paid)
	}
	if results[0].NeiSpent != 1 {
		t.Errorf("门派武功应扣 1 点内力，实际 %d", results[0].NeiSpent)
	}
	if v := c.vSnapshot(); v.Nei != 99 {
		t.Errorf("内力应剩 99（只扣 1 份），实际 %d", v.Nei)
	}
}
