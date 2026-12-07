package main

// C1 战斗/结算单测：全部用抓包真值，改坏任何一处都会红。

import (
	"bytes"
	"encoding/hex"
	"testing"

	"jyserver/internal/jydata"
)

// testHex 把带空格的十六进制串转成字节，测试里写真值用。
// （save.go 里已有 mustHex，但它不接受空格，这里单独写一个。）
func testHex(t *testing.T, s string) []byte {
	t.Helper()
	clean := ""
	for _, r := range s {
		if r == ' ' || r == '\n' || r == '\t' {
			continue
		}
		clean += string(r)
	}
	b, err := hex.DecodeString(clean)
	if err != nil {
		t.Fatalf("十六进制串有误 %q: %v", s, err)
	}
	return b
}

// TestParseKillEIDs 用四条真实 0xDF 验证目标数与 eid 边界。
//
//	14B → 1 个（13:31:06 杀羊毛）
//	26B → 4 个（13:27:12 群攻）
//	30B → 5 个（13:30:43 群攻，掉落 5 件）
//	46B → 9 个（文档 42 记录的 AoE）
func TestParseKillEIDs(t *testing.T) {
	cases := []struct {
		name string
		hex  string
		want []uint32
	}{
		{
			name: "14字节_单目标",
			hex:  "76 d1 02 00 17 55 bd f1 05 3c 00 00 00 0a",
			want: []uint32{0x05f1bd55},
		},
		{
			name: "26字节_四目标",
			hex:  "40 8c 05 00 20 74 e0 f6 05 d4 99 f8 05 94 8c fb 05 54 83 fe 05 09 00 00 00 0a",
			want: []uint32{0x05f6e074, 0x05f899d4, 0x05fb8c94, 0x05fe8354},
		},
		{
			name: "30字节_五目标",
			hex:  "76 d1 02 00 13 f5 c4 ff 05 15 4a fe 05 b5 d1 fc 05 d5 58 fb 05 75 de f9 05 20 00 00 00 0a",
			want: []uint32{0x05ffc4f5, 0x05fe4a15, 0x05fcd1b5, 0x05fb58d5, 0x05f9de75},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseKillEIDs(testHex(t, tc.hex))
			if len(got) != len(tc.want) {
				t.Fatalf("目标数 = %d，want %d（got=%v）", len(got), len(tc.want), got)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Errorf("第 %d 个 eid = 0x%08x，want 0x%08x", i, got[i], tc.want[i])
				}
			}
		})
	}
}

// TestParseKillEIDsTooShort 长度不足 10 时返回空，调用方按“忽略”处理。
func TestParseKillEIDsTooShort(t *testing.T) {
	if got := parseKillEIDs([]byte{1, 2, 3}); got != nil {
		t.Fatalf("短包应返回 nil，got %v", got)
	}
}

// TestBuildCombatAck 对齐 13:30:43.385 的真值。
func TestBuildCombatAck(t *testing.T) {
	got := buildCombatAck(332211, 0xddef)
	want := testHex(t, "01 b3 11 05 00 ef dd 00 00")
	if !bytes.Equal(got, want) {
		t.Fatalf("ack\n got=% x\nwant=% x", got, want)
	}
}

// TestBuildMultiTargetAck 对齐 13:30:43.986 的 41 字节真值（5 个目标）。
func TestBuildMultiTargetAck(t *testing.T) {
	eids := []uint32{0x05ffc4f5, 0x05fe4a15, 0x05fcd1b5, 0x05fb58d5, 0x05f9de75}
	got := buildMultiTargetAck(eids)
	if len(got) != 1+8*len(eids) {
		t.Fatalf("长度 = %d，want %d", len(got), 1+8*len(eids))
	}
	if got[0] != 0x01 {
		t.Fatalf("首字节 = 0x%02x，want 0x01", got[0])
	}
	want := testHex(t,
		"01 f5 c4 ff 05 00 00 00 00 "+
			"15 4a fe 05 00 00 00 00 "+
			"b5 d1 fc 05 00 00 00 00 "+
			"d5 58 fb 05 00 00 00 00 "+
			"75 de f9 05 00 00 00 00")
	if !bytes.Equal(got, want) {
		t.Fatalf("多目标 ack\n got=% x\nwant=% x", got, want)
	}
}

// TestKillReward 验证三条派生公式与门槛。
func TestKillReward(t *testing.T) {
	cases := []struct {
		name                string
		kills, mult         int
		gate                bool
		wantC, wantS, wantM int
		wantK               int
	}{
		{"单杀_倍数10_过门槛", 1, 10, true, 600, 300, 100, 10},
		{"双杀_倍数10", 2, 10, true, 1200, 600, 200, 20},
		{"三杀_倍数10", 3, 10, true, 1800, 900, 300, 30},
		{"单杀_倍数1", 1, 1, true, 60, 30, 10, 10},
		{"单杀_门槛未过_杀气照给", 1, 10, false, 0, 0, 0, 10},
		{"三杀_门槛未过", 3, 10, false, 0, 0, 0, 30},
		{"零击杀", 0, 10, true, 0, 0, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, s, m, k := killReward(tc.kills, tc.mult, tc.gate)
			if c != tc.wantC || s != tc.wantS || m != tc.wantM || k != tc.wantK {
				t.Fatalf("got 实战%d 学点%d 金钱%d 杀气%d，want %d/%d/%d/%d",
					c, s, m, k, tc.wantC, tc.wantS, tc.wantM, tc.wantK)
			}
		})
	}
}

// TestRewardGateOpen 验证门槛判定：比值过低关闭、拿不到怪或玩家实战时放行。
func TestRewardGateOpen(t *testing.T) {
	oldCfg, oldTables := cfg, setup.tables
	defer func() { cfg, setup.tables = oldCfg, oldTables }()

	// 怪实战 1,000,000，玩家 100,000,000 → 比值 0.01
	setup.tables = jydata.NewTables()
	setup.tables.Mobs[40071] = &jydata.Mob{ID: 40071, Combat: 1_000_000}
	cfg.DefaultMobID = 40071

	cfg.GateRatio = 0.05
	if (&Conn{}).rewardGateOpen(100_000_000) {
		t.Error("比值 0.01 < 0.05，应判定无收益")
	}
	cfg.GateRatio = 0.001
	if !(&Conn{}).rewardGateOpen(100_000_000) {
		t.Error("比值 0.01 > 0.001，应判定有收益")
	}
	// 玩家实战未知（新号）→ 放行
	cfg.GateRatio = 0.05
	if !(&Conn{}).rewardGateOpen(0) {
		t.Error("玩家实战为 0 时应放行")
	}
	// 没配默认怪 → 放行
	cfg.DefaultMobID = 0
	if !(&Conn{}).rewardGateOpen(100_000_000) {
		t.Error("拿不到怪实战时应放行")
	}
	// 门槛比为 0 → 一律放行
	cfg.DefaultMobID = 40071
	cfg.GateRatio = 0
	if !(&Conn{}).rewardGateOpen(1) {
		t.Error("门槛比为 0 时应放行")
	}
}

// 2026-12-03 18:00 官方客户端实测：0xDF 不都是击杀上报。
//
// 那一场怪刚贴身攻击，客户端发来 14B 的 type=0x45；旧代码一律结算，
// 于是名册唯一一只怪被 0xD8 清掉，画面表现为「敌人攻击完把自己杀了」。
func TestKillReportTypeFilter(t *testing.T) {
	oldCfg := cfg
	defer func() { cfg = oldCfg }()
	cfg = defaultServerConfig()
	cfg.BattleEnabled = true

	newConn := func() (*Conn, *captureSock) {
		s := &captureSock{}
		return &Conn{
			battleActive: true,
			battleRoster: []battleUnit{{EID: 0x05F675EF, Tag: battleTagEnemy, MobID: 38127}},
			sock:         s,
			log:          &Logger{},
		}, s
	}

	// 实测原帧：攻击者 0x05FA8C3C | type=0x45 | 被打者 0x000D74A5 | 计数 9 | 尾 CF。
	// 2026-12-07 方向定案后，args[3]=0x05 ⇒ 这是「怪打人」帧：玩家受击、怪绝不结算。
	attack := []byte{0x3C, 0x8C, 0xFA, 0x05, 0x45, 0xA5, 0x74, 0x0D, 0x00, 0x09, 0x00, 0x00, 0x00, 0xCF}
	c, sock := newConn()
	handleKillReportDF(c, attack)
	if c.battleSettled != 0 {
		t.Fatalf("怪打人帧不应结算任何怪：settled=%d", c.battleSettled)
	}
	if len(sock.frames) == 0 {
		t.Error("怪打人帧应回一条玩家血条 0xD8")
	}

	// 我方攻击方向的帧（args[3]=0x00）：account=0 时 key=0xA0DEF，
	// 被攻击者密文 0x05FC7800 解出 0x05F675EF（名册里那只怪）。
	// 默认白名单为空：type=0x13 不结算（它只是命中上报，不是击杀 type）。
	kill := []byte{0x09, 0xB8, 0x0B, 0x00, 0x13, 0x00, 0xC7, 0x5F, 0x05, 0x17, 0x00, 0x00, 0x00, 0xCF}
	c2, _ := newConn()
	c2.battleRandSeedSet = false // 无 seed ⇒ 走旧的 type 过滤路径
	handleKillReportDF(c2, kill)
	if c2.battleSettled != 0 {
		t.Fatalf("默认不应按 0xDF 结算：settled=%d", c2.battleSettled)
	}

	// 显式配置才回到旧行为（A/B 对照用）。
	cfg.KillReportTypes = []byte{0x13}
	c3, sock3 := newConn()
	c3.battleRandSeedSet = false
	handleKillReportDF(c3, kill)
	if len(sock3.frames) == 0 || c3.battleSettled == 0 {
		t.Fatalf("显式配置 0x13 后应结算：发了 %d 帧、settled=%d", len(sock3.frames), c3.battleSettled)
	}
}

// TestSettleKillsDoesNotSpendJing 击杀结算不得扣精（2026-12-04 用户一手资料）。
//
// 官服 / 正统怀旧服规则：单纯打怪、杀死怪物本身不扣精。
// 精用于消点（找师父学武）、读书识字、部分生活技能；
// 出招消耗内力，挨打受伤消耗气血，自修/读宝典消耗精神。
// 原 JingPerKill=5 是 Go 服自造规则，已删除；本测试防止它复活。
func TestSettleKillsDoesNotSpendJing(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()

	c := newVitalsConn()
	c.sock = &captureSock{}
	c.initVitals()
	before := c.vSnapshot()
	c.settleKills(3) // 连杀 3 只
	after := c.vSnapshot()
	if after.Jing != before.Jing {
		t.Fatalf("击杀 3 只怪不应扣精：%d → %d", before.Jing, after.Jing)
	}
	if after.Nei != before.Nei {
		t.Fatalf("击杀结算不应扣内力：%d → %d", before.Nei, after.Nei)
	}
	if after.Shen != before.Shen {
		t.Fatalf("击杀结算不应扣精神：%d → %d", before.Shen, after.Shen)
	}
}

// 击杀结算只写权威学点账本，0x7B 里 0x28 只能出现一次。
func TestSettleKillsUsesSingleStudyLedger(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()

	c := newVitalsConn()
	c.initVitals()
	c.sock = &captureSock{} // 只统计结算本身发的帧
	c.evState.Attrs[attrStudyPoints] = 45000
	c.evState.Attrs[attrStudyLegacy] = 300 // 模拟旧键还没被迁移掉

	c.settleKills(1)
	if got := c.evState.Attrs[attrStudyPoints]; got <= 45000 {
		t.Fatalf("战斗学点应加到权威账本，实际 %d", got)
	}
	if _, ok := c.evState.Attrs[attrStudyLegacy]; ok {
		t.Fatal("结算不应继续写旧学点键")
	}

	studyEntries := 0
	for _, p := range framesByCmd(c.sock.(*captureSock), cmdAttr7B) {
		for i := 0; i+6 <= len(p); i += 6 {
			if p[i] == AttrIDStudy {
				studyEntries++
			}
		}
	}
	if studyEntries != 1 {
		t.Fatalf("一次结算应只发一条 0x28，实际 %d 条", studyEntries)
	}
}
