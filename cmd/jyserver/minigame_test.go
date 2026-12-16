package main

import (
	"encoding/binary"
	"testing"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
)

// levelExpOf 读月影舞步的等级与本级剩余熟练度。
func levelExpOf(c *Conn, skill uint32) (int, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.evState.Skills[int(skill)], c.evState.Attrs[skillExpKey(int(skill))]
}

// withMiniGameConn 造一个带抓帧 socket、含月影舞步(3604)表的连接。
func withMiniGameConn(t *testing.T) (*Conn, *captureSock, func()) {
	t.Helper()
	oldCfg, oldTables := cfg, setup.tables
	cfg = defaultServerConfig()
	setup.tables = &jydata.Tables{Skills: map[uint32]*jydata.SkillCoef{
		3604: {Name: "月影舞步", Proficiency: 1, MaxLevel: 200},
		8012: {Name: "搏击格斗", Proficiency: 1, MaxLevel: 150},
	}}
	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	return c, sock, func() { cfg, setup.tables = oldCfg, oldTables }
}

// TestMiniGame6EAddsExpAndRefreshes 用户抓包的 4 个真实样本各 +2 熟练度，
// 累计 8；每次回一帧 S→C 0x70，载荷含当前学点/当前精/3604/等级/本级剩余熟练度。
func TestMiniGame6EAddsExpAndRefreshes(t *testing.T) {
	c, sock, done := withMiniGameConn(t)
	defer done()

	const wantStudy = 45000
	c.evState.Attrs[attrStudyPoints] = wantStudy
	before := c.vSnapshot()
	samples := [][]byte{
		{0x6A, 0x00, 0x00, 0x00, 0x03, 0x00, 0x7D},
		{0x1E, 0x00, 0x00, 0x00, 0x03, 0x00, 0x4E},
		{0x25, 0x00, 0x00, 0x00, 0x03, 0x00, 0x0A},
		{0x33, 0x00, 0x00, 0x00, 0x03, 0x00, 0xA6},
	}
	for _, raw := range samples {
		handleMiniGameReport6E(c, raw)
	}

	// 4 次 × +2 = 8；按升级阈值判定（need(0)=8），累计正好升 1 级、剩余 0。
	wantLevel, wantExp := applyLearnExpFor(0, 0, 4*miniGameGainMoon, 200,
		skillCoefOf(miniGameSkillMoon), miniGameSkillMoon)
	level, exp := levelExpOf(c, miniGameSkillMoon)
	if level != wantLevel || exp != wantExp {
		t.Fatalf("月影舞步应为 %d 级/熟练度 %d，得到 %d 级/%d", wantLevel, wantExp, level, exp)
	}

	// 每次上报回一帧 0x70；末帧应是累计后的等级/剩余，且 @0/@2 为当前学点/当前精。
	frames := framesByCmd(sock, 0x70)
	if len(frames) != len(samples) {
		t.Fatalf("应回 %d 帧 0x70，实际 %d 帧", len(samples), len(frames))
	}
	last := frames[len(frames)-1]
	after := c.vSnapshot()
	wantJing := uint16(before.Jing - len(samples)*cfg.CostMiniGameJing)
	if int(wantJing) != after.Jing {
		t.Fatalf("扣精后应为 %d，得到 %d", wantJing, after.Jing)
	}
	want := buildSkill70(miniGameSkillMoon, wantStudy, wantJing, uint16(wantLevel), uint32(wantExp))
	if string(last) != string(want) {
		t.Fatalf("末帧 0x70 载荷应为 % X，实际 % X", want, last)
	}
	// @0 学点、@2 当前精不能为 0（填 0 会把客户端精清零）。
	if uint16(last[0])|uint16(last[1])<<8 != wantStudy {
		t.Fatalf("0x70 的 @0 应为当前学点 %d，实际 % X", wantStudy, last[:4])
	}
	if uint16(last[2])|uint16(last[3])<<8 != wantJing || wantJing == 0 {
		t.Fatalf("0x70 的 @2 应为当前精 %d，实际 % X", wantJing, last[:4])
	}
	// @4 应是 skillID 3604 = 0x0E14。
	if last[4] != 0x14 || last[5] != 0x0E {
		t.Fatalf("0x70 的 skillID 段应填 3604(0E14)，实际 % X", last)
	}
	// 上行 0x6E 不能被回成 3 字节装备确认帧。
	if echo := framesByCmd(sock, cmdEquipAck6E); len(echo) != 0 {
		t.Fatalf("小游戏上报不该回 0x6E 装备确认帧，实际 %d 帧", len(echo))
	}
}

// TestMiniGame6ELevelUp 预置熟练度到阈值前一格，+2 应跨过 1 级并回新等级。
func TestMiniGame6ELevelUp(t *testing.T) {
	c, sock, done := withMiniGameConn(t)
	defer done()

	coef := skillCoefOf(miniGameSkillMoon)
	need := skillNeedExpFor(miniGameSkillMoon, 0, coef) // 0 级升 1 级阈值
	c.evState.Skills[miniGameSkillMoon] = 0
	c.evState.Attrs[skillExpKey(miniGameSkillMoon)] = need - 1

	handleMiniGameReport6E(c, []byte{0x33, 0x00, 0x00, 0x00, 0x03, 0x00, 0xA6})

	wantLevel, wantExp := applyLearnExpFor(0, need-1, miniGameGainMoon, 200, coef, miniGameSkillMoon)
	level, exp := levelExpOf(c, miniGameSkillMoon)
	if level != wantLevel || exp != wantExp {
		t.Fatalf("升级后应为 %d 级/熟练度 %d，得到 %d 级/%d", wantLevel, wantExp, level, exp)
	}
	if level < 1 {
		t.Fatalf("预置 need-1 再加 +2 应升级，实际仍 %d 级（need=%d）", level, need)
	}
	frames := framesByCmd(sock, 0x70)
	if len(frames) != 1 {
		t.Fatalf("应回 1 帧 0x70，实际 %d 帧", len(frames))
	}
	after := c.vSnapshot()
	study, jing := c.skill70PanelState()
	if int(jing) != after.Jing {
		t.Fatalf("0x70 用的精 %d 与扣精后当前值 %d 不一致", jing, after.Jing)
	}
	want := buildSkill70(miniGameSkillMoon, study, jing, uint16(wantLevel), uint32(wantExp))
	if string(frames[0]) != string(want) {
		t.Fatalf("升级帧应为 % X，实际 % X", want, frames[0])
	}
}

// TestMiniGame6EIgnoresMalformed 长度不对或槽标记不是 3 的包不改状态、不回包。
func TestMiniGame6EIgnoresMalformed(t *testing.T) {
	c, sock, done := withMiniGameConn(t)
	defer done()

	bad := [][]byte{
		{0x33, 0x00, 0x00, 0x00, 0x03, 0x00},             // 6 字节
		{0x33, 0x00, 0x00, 0x00, 0x03, 0x00, 0xA6, 0x00}, // 8 字节
		{0x33, 0x00, 0x00, 0x00, 0x04, 0x00, 0xA6},       // 无匹配规则的类型 4
	}
	for _, raw := range bad {
		handleMiniGameReport6E(c, raw)
	}

	level, exp := levelExpOf(c, miniGameSkillMoon)
	if level != 0 || exp != 0 {
		t.Fatalf("非法包不该改状态，得到 %d 级/%d", level, exp)
	}
	if frames := framesByCmd(sock, 0x70); len(frames) != 0 {
		t.Fatalf("非法包不该回 0x70，实际 %d 帧", len(frames))
	}
	// 非法包同样不该扣精、不该发 0x7B（扣精挂在成功分支上）。
	if v := c.vSnapshot(); v.Jing != defaultVitals().Jing {
		t.Fatalf("非法包不该扣精，精应为 %d，得到 %d", defaultVitals().Jing, v.Jing)
	}
	if frames := framesByCmd(sock, cmdAttr7B); len(frames) != 0 {
		t.Fatalf("非法包不该发 0x7B，实际 %d 帧", len(frames))
	}
}

// TestMiniGame6ECostsJing 每次成功上报按 cost_minigame_jing（默认 10）扣精，
// 并下发一帧 0x7B 把精的**绝对值**刷回客户端。
//
// 依据：客户端在本地扣精但报文中没有消耗量（用户 2026-12-14 一手实测
// 「执行一次精就見底」），服务端不发 0x7B 面板就停在错误值。
func TestMiniGame6ECostsJing(t *testing.T) {
	c, sock, done := withMiniGameConn(t)
	defer done()

	if got := cfg.CostMiniGameJing; got != 10 {
		t.Fatalf("默认每次小游戏扣精应为 10，得到 %d", got)
	}
	before := c.vSnapshot()
	handleMiniGameReport6E(c, []byte{0x33, 0x00, 0x00, 0x00, 0x03, 0x00, 0xA6})

	after := c.vSnapshot()
	wantJing := before.Jing - cfg.CostMiniGameJing
	if after.Jing != wantJing {
		t.Fatalf("精应为 %d（%d-%d），得到 %d（上限 %d）",
			wantJing, before.Jing, cfg.CostMiniGameJing, after.Jing, after.JingMax)
	}

	frames := framesByCmd(sock, cmdAttr7B)
	if len(frames) != 1 {
		t.Fatalf("应下发 1 帧 0x7B，实际 %d 帧", len(frames))
	}
	// 0x7B 每条是 <u8 attrID><u8 1><u32 值>，精(0x16)排第一条。
	f := frames[0]
	if f[0] != AttrIDJing || f[1] != 1 {
		t.Fatalf("0x7B 首条应为精(16 01 …)，实际 % X", f)
	}
	if got := int(binary.LittleEndian.Uint32(f[2:6])); got != after.Jing {
		t.Fatalf("0x7B 里的精应为 %d，得到 %d（整帧 % X）", after.Jing, got, f)
	}
	// 扣精帧必须排在 0x70 之前：客户端先拿到正确的精，再刷新武学面板。
	if order := cmdsOf(sock); len(order) != 2 || order[0] != cmdAttr7B || order[1] != 0x70 {
		t.Fatalf("帧序应为 0x7B → 0x70，实际 % X", order)
	}
	// 0x70 的 @2 必须是扣精后的当前精（不能是 0），否则会把刚刷好的精再次清零。
	skillFrames := framesByCmd(sock, 0x70)
	if len(skillFrames) != 1 {
		t.Fatalf("应下发 1 帧 0x70，实际 %d", len(skillFrames))
	}
	sf := skillFrames[0]
	if got := int(binary.LittleEndian.Uint16(sf[2:4])); got != after.Jing || got == 0 {
		t.Fatalf("0x70 的 @2 应为当前精 %d，实际 %d（整帧 % X）", after.Jing, got, sf)
	}
}

// cmdsOf 按发送顺序列出短包头里的命令字（F4 xx xx cmd）。
func cmdsOf(s *captureSock) []byte {
	var out []byte
	for _, f := range s.snapshot() {
		if len(f) >= 4 && f[0] == 0xF4 {
			out = append(out, f[3])
		}
	}
	return out
}

// TestMiniGame6ECostZeroSkipsFrame cost_minigame_jing=0 时既不扣精也不发 0x7B，
// 与其它 cost_* 项的「0 = 关闭」语义一致。
func TestMiniGame6ECostZeroSkipsFrame(t *testing.T) {
	c, sock, done := withMiniGameConn(t)
	defer done()
	cfg.CostMiniGameJing = 0

	before := c.vSnapshot()
	handleMiniGameReport6E(c, []byte{0x33, 0x00, 0x00, 0x00, 0x03, 0x00, 0xA6})

	if v := c.vSnapshot(); v.Jing != before.Jing {
		t.Fatalf("关闭扣精后精应不变（%d），得到 %d", before.Jing, v.Jing)
	}
	if frames := framesByCmd(sock, cmdAttr7B); len(frames) != 0 {
		t.Fatalf("关闭扣精时不该发 0x7B，实际 %d 帧", len(frames))
	}
	if frames := framesByCmd(sock, 0x70); len(frames) != 1 {
		t.Fatalf("熟练度刷新不该受影响，应回 1 帧 0x70，实际 %d 帧", len(frames))
	}
}

// TestMiniGame6ERealSampleNoPanic 用户引用的那条原始帧（33 00 00 00 03 00 A6）
// 必须能直接喂给 handler：涨熟练度、回 0x70，且不 panic。
// 命令表注册由 main.go 的 setup.handlers 映射 + 编译期保证，见该文件注释。
func TestMiniGame6ERealSampleNoPanic(t *testing.T) {
	c, sock, done := withMiniGameConn(t)
	defer done()

	handleMiniGameReport6E(c, []byte{0x33, 0x00, 0x00, 0x00, 0x03, 0x00, 0xA6})

	level, exp := levelExpOf(c, miniGameSkillMoon)
	if level != 0 || exp != miniGameGainMoon {
		t.Fatalf("原始帧应为 0 级/%d，得到 %d 级/%d", miniGameGainMoon, level, exp)
	}
	if frames := framesByCmd(sock, 0x70); len(frames) != 1 {
		t.Fatalf("应回 1 帧 0x70，实际 %d 帧", len(frames))
	}
}

// TestMiniGame6EBasicFight 2026-12-15 用户实测的 3 帧搏击格斗练习上报：
//
//	15 00 00 00 01 01 8A → 子项 1，熟练度 +3
//	1D 00 00 00 01 01 8A → 子项 1，熟练度 +3
//	25 00 00 00 01 02 61 → 子项 2，熟练度 +8
//
// 累计 +14 → 8012 按系数 1 的阈值（need(0)=8, need(1)=8）升到 1 级、剩 6。
// 每次回一帧 0x70（skillID=8012），并扣 cost_minigame_jing。
func TestMiniGame6EBasicFight(t *testing.T) {
	c, sock, done := withMiniGameConn(t)
	defer done()
	c.lastMap = miniGameMapLingJiu
	c.evState.Attrs[attrStudyPoints] = 45000

	samples := [][]byte{
		{0x15, 0x00, 0x00, 0x00, 0x01, 0x01, 0x8A},
		{0x1D, 0x00, 0x00, 0x00, 0x01, 0x01, 0x8A},
		{0x25, 0x00, 0x00, 0x00, 0x01, 0x02, 0x61},
	}
	for _, raw := range samples {
		handleMiniGameReport6E(c, raw)
	}

	wantLevel, wantExp := applyLearnExpFor(0, 0, 3+3+8, 150,
		skillCoefOf(miniGameSkillFight), miniGameSkillFight)
	level, exp := levelExpOf(c, miniGameSkillFight)
	if level != wantLevel || exp != wantExp {
		t.Fatalf("搏击格斗应为 %d 级/熟练度 %d，得到 %d 级/%d", wantLevel, wantExp, level, exp)
	}
	if level != 1 || exp != 6 {
		t.Fatalf("搏击格斗应为 1 级/熟练度 6（3+3+8=14），得到 %d 级/%d", level, exp)
	}

	frames := framesByCmd(sock, 0x70)
	if len(frames) != len(samples) {
		t.Fatalf("应回 %d 帧 0x70，实际 %d 帧", len(samples), len(frames))
	}
	for i, f := range frames {
		if len(f) != 12 {
			t.Fatalf("第 %d 帧 0x70 应 12 字节，实际 %d：% X", i, len(f), f)
		}
		id := uint16(f[4]) | uint16(f[5])<<8
		if id != miniGameSkillFight {
			t.Fatalf("第 %d 帧 0x70 的武功应为 %d，实际 %d", i, miniGameSkillFight, id)
		}
	}
	// 三帧分别回 0/3、0/6、1/6。
	wantLv := []uint16{0, 0, 1}
	wantEx := []uint32{3, 6, 6}
	for i, f := range frames {
		lv := uint16(f[6]) | uint16(f[7])<<8
		ex := uint32(f[8]) | uint32(f[9])<<8 | uint32(f[10])<<16 | uint32(f[11])<<24
		if lv != wantLv[i] || ex != wantEx[i] {
			t.Fatalf("第 %d 帧 0x70 = %d 级/%d，期望 %d 级/%d", i, lv, ex, wantLv[i], wantEx[i])
		}
	}
	// 月影舞步不应被这次上报影响。
	if lv, ex := levelExpOf(c, miniGameSkillMoon); lv != 0 || ex != 0 {
		t.Fatalf("搏击格斗上报不应改月影舞步，得到 %d 级/%d", lv, ex)
	}
	// 3 次成功各扣 10 精。
	after := c.vSnapshot()
	if want := defaultVitals().Jing - len(samples)*cfg.CostMiniGameJing; after.Jing != want {
		t.Fatalf("扣精后应为 %d，得到 %d", want, after.Jing)
	}
}

// TestMiniGame6EBasicFightMapGate 类型 1 的规则限定灵鹫宫 5101：
// 其它地图上同一包只记日志，不加熟练度、不回包、不扣精。
func TestMiniGame6EBasicFightMapGate(t *testing.T) {
	c, sock, done := withMiniGameConn(t)
	defer done()
	c.lastMap = 2801 // 非灵鹫宫

	handleMiniGameReport6E(c, []byte{0x15, 0x00, 0x00, 0x00, 0x01, 0x01, 0x8A})

	if lv, ex := levelExpOf(c, miniGameSkillFight); lv != 0 || ex != 0 {
		t.Fatalf("非灵鹫宫地图不该加搏击格斗熟练度，得到 %d 级/%d", lv, ex)
	}
	if frames := framesByCmd(sock, 0x70); len(frames) != 0 {
		t.Fatalf("无匹配规则不该回 0x70，实际 %d 帧", len(frames))
	}
	if v := c.vSnapshot(); v.Jing != defaultVitals().Jing {
		t.Fatalf("无匹配规则不该扣精，精应为 %d，得到 %d", defaultVitals().Jing, v.Jing)
	}
}
