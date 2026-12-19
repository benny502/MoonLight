package main

import (
	"encoding/binary"
	"os"
	"strings"
	"testing"

	"jyserver/internal/jyevents"
)

func TestSkillGrowthEffectiveAttr(t *testing.T) {
	st := jyevents.NewState()
	st.Attrs["臂力"] = 16
	st.Attrs["悟性"] = 20
	st.Attrs["机敏"] = 18
	st.Skills[skillIDFightGrowth] = 9  // 9 级不涨
	st.Skills[skillIDDodgeGrowth] = 10 // +1 机敏
	st.Skills[skillIDReadGrowth] = 29  // +2 悟性

	if got := effectiveAttr(st, "臂力"); got != 16 {
		t.Errorf("臂力(搏击格斗 9 级) = %d，期望 16", got)
	}
	if got := effectiveAttr(st, "机敏"); got != 19 {
		t.Errorf("机敏(闪躲纵跃 10 级) = %d，期望 18+1=19", got)
	}
	if got := effectiveAttr(st, "悟性"); got != 22 {
		t.Errorf("悟性(读书识字 29 级) = %d，期望 20+2=22", got)
	}

	// 满级 150 → +15。
	st.Skills[skillIDDodgeGrowth] = 150
	if got := effectiveAttr(st, "机敏"); got != 33 {
		t.Errorf("机敏(闪躲纵跃 150 级) = %d，期望 18+15=33", got)
	}
}

func TestWisdomUsesSkillGrowth(t *testing.T) {
	c := &Conn{log: &Logger{}, evState: jyevents.NewState()}
	c.evState.Attrs["悟性"] = 20
	c.evState.Skills[skillIDReadGrowth] = 20
	if got := c.wisdom(); got != 22 {
		t.Fatalf("wisdom() = %d，期望 20 + 20/10 = 22", got)
	}
}

func TestDodgePctFromAgility(t *testing.T) {
	cases := []struct {
		agi  int
		want int
	}{
		{-5, 0}, {0, 0}, {18, 7}, {25, 10}, {50, 20},
		{99, 39}, {100, 40}, {150, 40},
	}
	for _, tc := range cases {
		if got := dodgePctFromAgility(tc.agi); got != tc.want {
			t.Errorf("dodgePctFromAgility(%d) = %d，期望 %d", tc.agi, got, tc.want)
		}
	}
}

func TestTryPlayerDodgeFrames(t *testing.T) {
	oldRoll := battleDodgeRollFn
	defer func() { battleDodgeRollFn = oldRoll }()

	const account = 101750
	newConn := func(roll int) (*Conn, *captureSock) {
		sock := &captureSock{}
		c := &Conn{id: 1, log: &Logger{}, sock: sock, account: account, evState: jyevents.NewState()}
		c.evState.Attrs["机敏"] = 18
		c.evState.Skills[skillIDDodgeGrowth] = 10 // 有效机敏 19 → 闪避率 7%
		battleDodgeRollFn = func(n int) int {
			if n != 100 {
				t.Errorf("闪避 roll 应请求 rand.Intn(100)，实际 %d", n)
			}
			return roll
		}
		return c, sock
	}

	// 6 < 7 → 闪避：只发 0xEF <玩家eid> 0x0A，不发 0xD8。
	c, sock := newConn(6)
	if !c.tryPlayerDodge() {
		t.Fatal("roll=6 < 闪避率 7% 应判定闪避")
	}
	ef := framesByCmd(sock, cmdBattleFxEF)
	if len(ef) != 1 {
		t.Fatalf("闪避应发 1 帧 0xEF，实际 %d", len(ef))
	}
	if len(ef[0]) != 5 {
		t.Fatalf("0xEF 应 5 字节，实际 %d：% X", len(ef[0]), ef[0])
	}
	if got := binary.LittleEndian.Uint32(ef[0][0:4]); got != account {
		t.Errorf("0xEF eid = %d，期望玩家账号 %d", got, account)
	}
	if ef[0][4] != battleFxMiss {
		t.Errorf("0xEF 动作号 = 0x%02X，期望 Miss 0x%02X", ef[0][4], battleFxMiss)
	}
	if len(framesByCmd(sock, cmdCombatAckD8)) != 0 {
		t.Error("闪避时不该发 0xD8 血条")
	}

	// 7 >= 7 → 未闪避：不发任何帧。
	c2, sock2 := newConn(7)
	if c2.tryPlayerDodge() {
		t.Fatal("roll=7 >= 闪避率 7% 不应闪避")
	}
	if len(sock2.frames) != 0 {
		t.Errorf("未闪避时 tryPlayerDodge 不该发帧，实际 %d 帧", len(sock2.frames))
	}

	// 机敏 0 → 闪避率 0，不掷也不发帧。
	c3, sock3 := newConn(0)
	c3.evState.Attrs["机敏"] = 0
	c3.evState.Skills[skillIDDodgeGrowth] = 0
	if c3.tryPlayerDodge() {
		t.Fatal("有效机敏 0 时不应闪避")
	}
	if len(sock3.frames) != 0 {
		t.Errorf("闪避率 0 时不该发帧，实际 %d 帧", len(sock3.frames))
	}
}

// 怪打人 0xDF 真帧：闪避成立时不扣玩家气血、不发 0xD8，只回 0xEF Miss。
func TestMobAttackDFDodgeSkipsDamageAndAck(t *testing.T) {
	oldCfg, oldRoll := cfg, battleDodgeRollFn
	defer func() { cfg, battleDodgeRollFn = oldCfg, oldRoll }()
	cfg = defaultServerConfig()
	battleDodgeRollFn = func(int) int { return 0 } // 必闪

	const (
		account = 101750
		mobEID  = uint32(0x05FC906F)
		seed    = int32(795485)
	)
	df := testHex(t, "ED EC F4 05 02 F4 F1 09 00 81 00 00 00 CF")

	sock := &captureSock{}
	c := &Conn{
		id:                1,
		log:               &Logger{},
		sock:              sock,
		account:           account,
		battleRandSeed:    seed,
		battleRandSeedSet: true,
		battleRoster:      []battleUnit{{EID: mobEID, Tag: battleTagEnemy}},
		evState:           jyevents.NewState(),
	}
	c.evState.Attrs["机敏"] = 100 // 闪避率 40%，roll=0 必闪
	before := c.vSnapshot()

	handleKillReportDF(c, df)

	if len(framesByCmd(sock, cmdCombatAckD8)) != 0 {
		t.Error("闪避时怪打人 0xDF 不该回 0xD8 血条")
	}
	ef := framesByCmd(sock, cmdBattleFxEF)
	if len(ef) != 1 || len(ef[0]) != 5 || ef[0][4] != battleFxMiss {
		t.Fatalf("应发 1 帧 5B 0xEF Miss，实际 %d 帧：% X", len(ef), ef)
	}
	if got := binary.LittleEndian.Uint32(ef[0][0:4]); got != account {
		t.Errorf("0xEF eid = %d，期望 %d", got, account)
	}
	if after := c.vSnapshot(); after.Qi != before.Qi {
		t.Errorf("闪避时玩家气血不应变化：%d → %d", before.Qi, after.Qi)
	}
	if len(c.battleHP) != 0 {
		t.Errorf("怪打人被闪避时不该动怪血账本：%v", c.battleHP)
	}
}

func TestMaybeSendGrowthRefresh(t *testing.T) {
	newConn := func() (*Conn, *captureSock) {
		sock := &captureSock{}
		c := &Conn{id: 1, log: &Logger{}, sock: sock, evState: jyevents.NewState()}
		c.evState.Attrs["机敏"] = 18
		c.evState.Skills[skillIDDodgeGrowth] = 10
		return c, sock
	}

	// 9→10 跨整十：发 0x7B 0x23 机敏=19。
	c, sock := newConn()
	c.maybeSendGrowthRefresh(skillIDDodgeGrowth, 9, 10)
	frames := framesByCmd(sock, cmdAttr7B)
	if len(frames) != 1 {
		t.Fatalf("跨整十应发 1 帧 0x7B，实际 %d", len(frames))
	}
	want := buildAttrAck7B(AttrEntry{ID: AttrIDAgility, Value: 19})
	if string(frames[0]) != string(want) {
		t.Errorf("0x7B = % X，期望 % X", frames[0], want)
	}

	// 10→11 未跨整十：不发帧。
	c2, sock2 := newConn()
	c2.maybeSendGrowthRefresh(skillIDDodgeGrowth, 10, 11)
	if len(sock2.frames) != 0 {
		t.Errorf("未跨整十不该发帧，实际 %d 帧", len(sock2.frames))
	}

	// 非成长基本功 8006 9→10：不发帧。
	c3, sock3 := newConn()
	c3.maybeSendGrowthRefresh(8006, 9, 10)
	if len(sock3.frames) != 0 {
		t.Errorf("非成长基本功不该发帧，实际 %d 帧", len(sock3.frames))
	}
}

// 最大负重 = 60 + 5 × 臂力（用户 2026-12-17 定案）。
func TestMaxLoadForStrength(t *testing.T) {
	cases := []struct {
		strength int
		want     int
	}{
		{-3, 60},
		{0, 60},
		{16, 140},
		{17, 145}, // 1413 官方模板 & 用户实测 17 臂力=145
		{18, 150},
		{27, 195},
	}
	for _, tc := range cases {
		if got := maxLoadForStrength(tc.strength); got != tc.want {
			t.Errorf("maxLoadForStrength(%d) = %d，期望 %d", tc.strength, got, tc.want)
		}
	}

	st := jyevents.NewState()
	st.Attrs["臂力"] = 16
	st.Skills[skillIDFightGrowth] = 30 // +3 臂力 → 有效 19
	if got := effectiveMaxLoad(st); got != 60+5*19 {
		t.Errorf("effectiveMaxLoad = %d，期望 60+5×19=155", got)
	}
}

// 登录 0x1E 的七维必须写「账本 + 基本功成长」后的有效值。
func TestCharDataWritesGrowthAttrs(t *testing.T) {
	oldCfg, oldMoney := cfg, setup.money
	defer func() { cfg, setup.money = oldCfg, oldMoney }()
	cfg = defaultServerConfig()
	setup.money = 100000

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock, evState: jyevents.NewState()}
	c.evState.Attrs["臂力"] = 16
	c.evState.Attrs["胆识"] = 22
	c.evState.Attrs["悟性"] = 26
	c.evState.Attrs["富源"] = 30
	c.evState.Attrs["定力"] = 17
	c.evState.Attrs["机敏"] = 18
	c.evState.Attrs["根骨"] = 21
	c.evState.Skills[skillIDFightGrowth] = 30 // 臂力 +3
	c.evState.Skills[skillIDReadGrowth] = 20  // 悟性 +2
	c.evState.Skills[skillIDDodgeGrowth] = 40 // 机敏 +4

	c.sendCharData()
	frames := payloadByCmd(sock, cmdCharData)
	if len(frames) != 1 {
		t.Fatalf("应发 1 帧 0x1E，实际 %d", len(frames))
	}
	payload := frames[0]
	for _, tc := range []struct {
		name string
		want int
	}{
		{"臂力", 19}, {"悟性", 28}, {"机敏", 22}, {"胆识", 22},
		{"最大负重", 60 + 5*19},
	} {
		slot := attrSlots[tc.name]
		off := len(payload) - slot.FromEnd
		got := readAttrLE(payload[off:], slot.Width, slot.Signed)
		if got != tc.want {
			t.Errorf("0x1E %s = %d，期望 %d", tc.name, got, tc.want)
		}
	}
}

// 易筋經绝内：未学不掷不发，学了且触发才减伤 70% 并冒「易筋經」浮字。
// 回归 2026-12-19 的 bug：旧实现挂在玩家自己的 0xD7 上无条件发 0xEF 0x23，
// 没门派/没学易筋经的角色攻击时也会冒字。
func TestYiJinJingRatePct(t *testing.T) {
	for _, tc := range []struct {
		level int
		want  int
	}{
		{0, 0}, {1, 5}, {10, 7}, {50, 15}, {250, 50}, {999, 50},
	} {
		if got := yiJinJingRatePct(tc.level); got != tc.want {
			t.Errorf("易筋經 %d 级触发率 = %d%%，期望 %d%%", tc.level, got, tc.want)
		}
	}
}

func TestTryYiJinJingMitigation(t *testing.T) {
	oldRoll := battleYiJinJingRollFn
	defer func() { battleYiJinJingRollFn = oldRoll }()

	const account = 101750
	newConn := func(level int) (*Conn, *captureSock) {
		sock := &captureSock{}
		c := &Conn{id: 1, log: &Logger{}, sock: sock, account: account, evState: jyevents.NewState()}
		c.evState.Skills[skillIDYiJinJing] = level
		return c, sock
	}

	// 未学易筋經：不掷随机数、不减伤、不发任何帧。
	c0, sock0 := newConn(0)
	battleYiJinJingRollFn = func(int) int {
		t.Error("未学易筋經时不应掷触发率")
		return 0
	}
	if got, triggered := c0.tryYiJinJingMitigation(100); triggered || got != 100 {
		t.Fatalf("未学易筋經伤害应原样返回，实际 %d 触发=%v", got, triggered)
	}
	if len(sock0.frames) != 0 {
		t.Errorf("未学易筋經不该发帧，实际 %d 帧", len(sock0.frames))
	}

	// 已学 100 级（触发率 25%），roll=24 命中：伤害 100 → 30，发 1 帧 5B 0xEF。
	c1, sock1 := newConn(100)
	battleYiJinJingRollFn = func(n int) int {
		if n != 100 {
			t.Errorf("触发率 roll 应请求 rand.Intn(100)，实际 %d", n)
		}
		return 24
	}
	got, triggered := c1.tryYiJinJingMitigation(100)
	if !triggered || got != 30 {
		t.Fatalf("易筋經触发应承伤 30，实际 %d 触发=%v", got, triggered)
	}
	ef := framesByCmd(sock1, cmdBattleFxEF)
	if len(ef) != 1 {
		t.Fatalf("易筋經触发应发 1 帧 0xEF，实际 %d", len(ef))
	}
	if len(ef[0]) != 5 {
		t.Fatalf("0xEF 应 5 字节，实际 %d：% X", len(ef[0]), ef[0])
	}
	if eid := binary.LittleEndian.Uint32(ef[0][0:4]); eid != account {
		t.Errorf("0xEF eid = %d，期望玩家账号 %d", eid, account)
	}
	if ef[0][4] != battleFxYiJinJing {
		t.Errorf("0xEF 动作号 = 0x%02X，期望易筋經 0x%02X", ef[0][4], battleFxYiJinJing)
	}

	// roll 未中：伤害原样，不发帧。
	c2, sock2 := newConn(100)
	battleYiJinJingRollFn = func(int) int { return 25 }
	if got, triggered := c2.tryYiJinJingMitigation(100); triggered || got != 100 {
		t.Fatalf("未触发时伤害应原样返回，实际 %d 触发=%v", got, triggered)
	}
	if len(sock2.frames) != 0 {
		t.Errorf("未触发不该发帧，实际 %d 帧", len(sock2.frames))
	}
}

// 源码级守护：0xD7 处理函数不得再无条件回 0xEF 易筋經浮字。
func TestUnitStateD7DoesNotSendBattleFx(t *testing.T) {
	src, err := os.ReadFile("battle.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	start := strings.Index(s, "func handleUnitStateD7(")
	if start < 0 {
		t.Fatal("找不到 handleUnitStateD7")
	}
	rest := s[start:]
	end := strings.Index(rest[1:], "\nfunc ")
	if end < 0 {
		t.Fatal("找不到 handleUnitStateD7 函数末尾")
	}
	body := rest[:end+1]
	if strings.Contains(body, "buildBattleFxEF") || strings.Contains(body, "cmdBattleFxEF") {
		t.Fatal("handleUnitStateD7 不应再发 0xEF：易筋經浮字只能在受击路径绝内触发时发")
	}
}

// 行为回归：C1 场次（有 0xD9 站位池）里玩家自己的 0xD7 不再回任何 0xEF 浮字。
// 这是用户实测 bug 的直接触发场景：没学易筋经、攻击时冒「易筋經」。
func TestUnitStateD7C1PathSendsNoFx(t *testing.T) {
	const account = 101750
	sock := &captureSock{}
	c := &Conn{
		id:             1,
		log:            &Logger{},
		sock:           sock,
		account:        account,
		evState:        jyevents.NewState(),
		battleGridPool: [][2]byte{{10, 10}, {12, 12}}, // C1 路径
	}
	// 玩家自己的 28B 0xD7：<u32 eid><u8 type><u8 style><u32 招式编号>...
	d7 := make([]byte, 28)
	binary.LittleEndian.PutUint32(d7[0:4], account)
	d7[4] = 0x02
	binary.LittleEndian.PutUint32(d7[6:10], 801201)

	handleUnitStateD7(c, d7)

	if ef := framesByCmd(sock, cmdBattleFxEF); len(ef) != 0 {
		t.Fatalf("0xD7 不应回 0xEF 浮字，实际 %d 帧：% X", len(ef), ef)
	}
	if c.battleSkillNo != 801201 || c.battleSkillType != 0x02 {
		t.Fatalf("0xD7 仍应记录当前招式：no=%d type=%02X", c.battleSkillNo, c.battleSkillType)
	}
}
