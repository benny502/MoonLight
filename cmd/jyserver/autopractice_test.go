package main

import (
	"bytes"
	"testing"
	"time"

	"jyserver/internal/jyevents"
)

// newAutoPracticeConn 构造一个已登录态的测试连接：内力 100/101、金钱 1000000。
func newAutoPracticeConn(t *testing.T) (*Conn, *captureSock) {
	t.Helper()
	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock, account: 112233}
	c.evState = jyevents.NewState()
	c.storeVitalsLocked(vitals{
		Jing: 260, JingMax: 260,
		Qi: 108, QiMax: 108,
		Shen: 308, ShenMax: 308,
		Nei: 100, NeiMax: 101,
		Food: 100, FoodMax: 100,
		Water: 100, WaterMax: 100,
	})
	c.evState.Attrs[attrStudyPoints] = 1000
	c.evState.Attrs["实战经验"] = 2000
	c.evState.Attrs["杀气"] = 50
	c.moneyNow = 1000000
	c.moneyInit = true
	c.evState.Attrs["金钱"] = c.moneyNow
	return c, sock
}

func withAutoPracticeCfg(t *testing.T, mutate func(*serverConfig)) {
	t.Helper()
	oldCfg, oldMoney := cfg, setup.money
	t.Cleanup(func() { cfg, setup.money = oldCfg, oldMoney })
	cfg = defaultServerConfig()
	if mutate != nil {
		mutate(&cfg)
	}
}

// TestIsAutoPracticeE5 区分自动练功心跳（2B 载荷 F5 00）与普通离场（6B 载荷）。
func TestIsAutoPracticeE5(t *testing.T) {
	if !isAutoPracticeE5([]byte{0xF5, 0x00}) {
		t.Error("2 字节载荷 F5 00 应识别为自动练功")
	}
	if isAutoPracticeE5(testHex(t, "0C 0A 00 00 00 29")) {
		t.Error("6 字节载荷的普通离场不应识别为自动练功")
	}
	if isAutoPracticeE5(nil) {
		t.Error("nil 不应识别为自动练功")
	}
}

// TestIsAutoPracticeControl30 用真机日志里的开始/停止帧验证 F5 32 控制包识别。
func TestIsAutoPracticeControl30(t *testing.T) {
	start := testHex(t, "00 00 00 00 05 02 00 01 00 01 6E D3 00 00 7D DE 16 00 00 00 F5 32 03 00 00 00 8A")
	stop := testHex(t, "00 00 00 00 05 02 00 01 00 01 6E D3 00 00 7D DE 16 00 01 00 F5 32 23 00 00 00 8A")
	if !isAutoPracticeControl30(start) {
		t.Error("开始帧（F5 32）应识别为自动练功控制包")
	}
	if isAutoPracticeStop30(start) {
		t.Error("args[18]=00 不是停止帧")
	}
	if !isAutoPracticeControl30(stop) {
		t.Error("停止帧（F5 32）应识别为自动练功控制包")
	}
	if !isAutoPracticeStop30(stop) {
		t.Error("args[18]=01 应识别为停止帧")
	}
	// 真实点怪 0x30：target != 0 且无 F5 32，绝不能误判。
	normal := testHex(t, "E8 03 00 00 01 00 00 00 02 00 00 00 00 00 00 00 00 00 00 00 00 00 00 00 00 00 00 00")
	if isAutoPracticeControl30(normal) {
		t.Error("普通进战斗 0x30 不应识别为练功控制包")
	}
}

// TestAutoPracticeStop30NotBattle 停止帧不能回进战斗三连，且要清掉头顶战斗标志。
func TestAutoPracticeStop30NotBattle(t *testing.T) {
	withAutoPracticeCfg(t, nil)
	c, sock := newAutoPracticeConn(t)
	stop := testHex(t, "00 00 00 00 05 02 00 01 00 01 6E D3 00 00 7D DE 16 00 01 00 F5 32 23 00 00 00 8A")

	handleBattleStart30(c, stop)

	if got := framesByCmd(sock, cmdBattleStartAckD1); len(got) != 0 {
		t.Errorf("停止帧不应回 0xD1，实际 %v", got)
	}
	if got := framesByCmd(sock, cmdBattleOpenDD); len(got) != 0 {
		t.Errorf("停止帧不应回 0xDD，实际 %v", got)
	}
	if got := framesByCmd(sock, cmdAck82); len(got) != 1 {
		t.Fatalf("停止帧应只回 1 帧 0x82 00，实际 %v", got)
	} else if want := testHex(t, "69 B6 01 00 00 00"); !bytes.Equal(got[0], want) {
		t.Errorf("0x82 应为 eid + 0000，got=% X want=% X", got[0], want)
	}
	if c.battleActive {
		t.Error("停止帧不应把连接置为战斗态")
	}
}

// TestAutoPracticePreRefillAvoidsZeroNei 扣内前预判补内：本次扣完会归零时先补满，
// 客户端不会收到 0 而本地停止（用户勾选「花钱回复」的真实诉求）。
func TestAutoPracticePreRefillAvoidsZeroNei(t *testing.T) {
	withAutoPracticeCfg(t, nil)
	c, sock := newAutoPracticeConn(t)

	c.mu.Lock()
	c.storeVitalsLocked(vitals{
		Jing: 260, JingMax: 260, Qi: 108, QiMax: 108, Shen: 308, ShenMax: 308,
		Nei: cfg.AutoPracticeNeiCost, NeiMax: 101,
		Food: 100, FoodMax: 100, Water: 100, WaterMax: 100,
	})
	c.moneyNow = 5000
	c.evState.Attrs["金钱"] = 5000
	c.mu.Unlock()

	handleBattleLeaveE5(c, []byte{0xF5, 0x00})

	// 5000 - 101*10 + 100 = 4090；内力补满后再扣 8 = 93，绝不回 0。
	if c.moneyNow != 4090 {
		t.Errorf("金钱 = %d，应为 4090", c.moneyNow)
	}
	if v := c.vSnapshot(); v.Nei != 93 {
		t.Errorf("当前内 = %d，应为 93（不能归零，否则客户端本地停）", v.Nei)
	}
	got7B := framesByCmd(sock, cmdAttr7B)
	if len(got7B) < 2 || !bytes.Equal(got7B[1], testHex(t, "1B 01 5D 00 00 00")) {
		t.Errorf("下发的当前内应 > 0（93 = 5D），实际 %v", got7B)
	}
}

// TestAutoPracticeNoMoneyClearsFightingFlag 钱不够补内、本轮扣完归零时，
// 回包状态直接给 00 而不是 02，避免头顶战斗标志残留。
func TestAutoPracticeNoMoneyClearsFightingFlag(t *testing.T) {
	withAutoPracticeCfg(t, nil)
	c, sock := newAutoPracticeConn(t)

	c.mu.Lock()
	c.storeVitalsLocked(vitals{
		Jing: 260, JingMax: 260, Qi: 108, QiMax: 108, Shen: 308, ShenMax: 308,
		Nei: cfg.AutoPracticeNeiCost, NeiMax: 101,
		Food: 100, FoodMax: 100, Water: 100, WaterMax: 100,
	})
	c.moneyNow = 1010 // 等于 101*10，私服判据「> 0」不成立
	c.evState.Attrs["金钱"] = 1010
	c.mu.Unlock()

	handleBattleLeaveE5(c, []byte{0xF5, 0x00})

	st := framesByCmd(sock, cmdAck82)
	if len(st) != 1 || !bytes.Equal(st[0], testHex(t, "69 B6 01 00 00 00")) {
		t.Fatalf("钱不够补内时应下发 0x82 00，实际 %v", st)
	}
	if got := framesByCmd(sock, cmdAutoPracticeAck32); len(got) != 1 {
		t.Errorf("本轮仍应结算，缺 0x32：%v", got)
	}
}

// TestAutoPracticeGainAndFrames 验证一次练功的收益、上限与回包帧序（照私服）：
//
//	0x32 79 00 → 0x7B 金钱 → 0x7B 当前内 → 0x7B 学点/实战/杀气 → 0x82(eid,02)
func TestAutoPracticeGainAndFrames(t *testing.T) {
	withAutoPracticeCfg(t, nil)
	c, sock := newAutoPracticeConn(t)

	// 走真实入口：C→S 0xE5 2 字节心跳。
	handleBattleLeaveE5(c, []byte{0xF5, 0x00})

	// 不能按离场收尾。
	if got := framesByCmd(sock, cmdBattleResult81); len(got) != 0 {
		t.Fatalf("自动练功不应回 0x81，实际 %d 帧", len(got))
	}
	if got := framesByCmd(sock, cmdBattleLeaveE6); len(got) != 0 {
		t.Fatalf("自动练功不应回 0xE6，实际 %d 帧", len(got))
	}

	// 0x32 79 00
	ack := framesByCmd(sock, cmdAutoPracticeAck32)
	if len(ack) != 1 || !bytes.Equal(ack[0], []byte{0x79, 0x00}) {
		t.Fatalf("0x32 应为 1 帧 payload 79 00，实际 %v", ack)
	}

	// 0x7B：金钱 / 当前内 / 学点+实战+杀气
	want7B := [][]byte{
		testHex(t, "3C 01 A4 42 0F 00"),                                     // 金钱 1000000+100 = 1000100
		testHex(t, "1B 01 5C 00 00 00"),                                     // 当前内 100-8 = 92
		testHex(t, "28 01 AC 0D 00 00 2B 01 58 1B 00 00 37 01 50 00 00 00"), // 学点 3500 / 实战 7000 / 杀气 80
	}
	got7B := framesByCmd(sock, cmdAttr7B)
	if len(got7B) != len(want7B) {
		t.Fatalf("0x7B 帧数 = %d，应为 %d", len(got7B), len(want7B))
	}
	for i := range want7B {
		if !bytes.Equal(got7B[i], want7B[i]) {
			t.Errorf("第 %d 帧 0x7B\n got=% X\nwant=% X", i, got7B[i], want7B[i])
		}
	}

	// 0x82 状态=战斗中
	st := framesByCmd(sock, cmdAck82)
	if len(st) != 1 || !bytes.Equal(st[0], testHex(t, "69 B6 01 00 02 00")) {
		t.Fatalf("0x82 应为 eid + 0200，实际 %v", st)
	}

	// 账本
	if c.evState.Attrs[attrStudyPoints] != 3500 {
		t.Errorf("学点 = %d，应为 3500", c.evState.Attrs[attrStudyPoints])
	}
	if c.evState.Attrs["实战经验"] != 7000 {
		t.Errorf("实战 = %d，应为 7000", c.evState.Attrs["实战经验"])
	}
	if c.evState.Attrs["杀气"] != 80 {
		t.Errorf("杀气 = %d，应为 80", c.evState.Attrs["杀气"])
	}
	if c.moneyNow != 1000100 || c.evState.Attrs["金钱"] != 1000100 {
		t.Errorf("金钱 = %d / attrs %d，应为 1000100", c.moneyNow, c.evState.Attrs["金钱"])
	}
	if v := c.vSnapshot(); v.Nei != 92 {
		t.Errorf("当前内 = %d，应为 92", v.Nei)
	}
}

// TestAutoPracticeAntiSpeed 验证 7 秒防加速：间隔不足只回 0x1A 提示、不发收益。
func TestAutoPracticeAntiSpeed(t *testing.T) {
	withAutoPracticeCfg(t, nil)
	c, sock := newAutoPracticeConn(t)

	handleBattleLeaveE5(c, []byte{0xF5, 0x00}) // 第 1 次成功
	before := len(sock.snapshot())

	// 立刻再发：被拦。
	handleBattleLeaveE5(c, []byte{0xF5, 0x00})
	if got := len(sock.snapshot()) - before; got != 1 {
		t.Fatalf("防加速拦截应只回 1 帧 0x1A，实际 %d 帧", got)
	}
	if got := framesByCmd(sock, cmdSysText1A); len(got) != 1 {
		t.Fatalf("应回 1 帧 0x1A，实际 %d", len(got))
	}
	if c.evState.Attrs[attrStudyPoints] != 3500 {
		t.Fatalf("被拦截不应发收益，学点=%d", c.evState.Attrs[attrStudyPoints])
	}

	// 把基准拨回 8 秒前：放行。
	c.mu.Lock()
	c.autoPracticeAt = time.Now().Add(-8 * time.Second)
	c.mu.Unlock()
	handleBattleLeaveE5(c, []byte{0xF5, 0x00})
	if c.evState.Attrs[attrStudyPoints] != 6000 {
		t.Fatalf("8 秒后应再结算一次，学点=%d", c.evState.Attrs[attrStudyPoints])
	}
}

// TestAutoPracticeNeiRefill 当前内 ≤ 0：金钱 > 最大内×10 时扣钱补满再扣 8。
func TestAutoPracticeNeiRefill(t *testing.T) {
	withAutoPracticeCfg(t, nil)
	c, sock := newAutoPracticeConn(t)

	c.mu.Lock()
	c.storeVitalsLocked(vitals{
		Jing: 260, JingMax: 260, Qi: 108, QiMax: 108, Shen: 308, ShenMax: 308,
		Nei: 0, NeiMax: 101, Food: 100, FoodMax: 100, Water: 100, WaterMax: 100,
	})
	c.moneyNow = 5000
	c.evState.Attrs["金钱"] = 5000
	c.mu.Unlock()

	handleBattleLeaveE5(c, []byte{0xF5, 0x00})

	// 5000 - 101*10 = 3990，再 +100 收益 = 4090；内力 101-8 = 93。
	if c.moneyNow != 4090 {
		t.Errorf("金钱 = %d，应为 4090", c.moneyNow)
	}
	if v := c.vSnapshot(); v.Nei != 93 {
		t.Errorf("当前内 = %d，应为 93", v.Nei)
	}
	got := framesByCmd(sock, cmdAttr7B)
	if len(got) != 3 || !bytes.Equal(got[0], testHex(t, "3C 01 FA 0F 00 00")) {
		t.Errorf("金钱 0x7B 应为 4090（FA 0F 00 00），实际 %v", got)
	}
	if !bytes.Equal(got[1], testHex(t, "1B 01 5D 00 00 00")) {
		t.Errorf("当前内 0x7B 应为 93（5D），实际 % X", got[1])
	}
}

// TestAutoPracticeNeiInsufficient 金钱不足以补内：回 0x1A「金钱不足，无法补充内力」，不发收益。
func TestAutoPracticeNeiInsufficient(t *testing.T) {
	withAutoPracticeCfg(t, nil)
	c, sock := newAutoPracticeConn(t)

	c.mu.Lock()
	c.storeVitalsLocked(vitals{
		Jing: 260, JingMax: 260, Qi: 108, QiMax: 108, Shen: 308, ShenMax: 308,
		Nei: 0, NeiMax: 101, Food: 100, FoodMax: 100, Water: 100, WaterMax: 100,
	})
	c.moneyNow = 1010 // 101*10 = 1010，私服判据是「> 0 才补」，等于也不行
	c.evState.Attrs["金钱"] = 1010
	c.mu.Unlock()

	handleBattleLeaveE5(c, []byte{0xF5, 0x00})

	if got := framesByCmd(sock, cmdAutoPracticeAck32); len(got) != 0 {
		t.Fatalf("补内失败不应回 0x32，实际 %v", got)
	}
	if got := framesByCmd(sock, cmdSysText1A); len(got) != 1 {
		t.Fatalf("应回 1 帧 0x1A 提示，实际 %d", len(got))
	}
	if c.moneyNow != 1010 {
		t.Errorf("金钱不应变化，实际 %d", c.moneyNow)
	}
	if c.evState.Attrs[attrStudyPoints] != 1000 {
		t.Errorf("学点不应变化，实际 %d", c.evState.Attrs[attrStudyPoints])
	}
}

// TestAutoPracticeCaps 四项收益各自夹上限。
func TestAutoPracticeCaps(t *testing.T) {
	withAutoPracticeCfg(t, nil)
	c, sock := newAutoPracticeConn(t)

	c.mu.Lock()
	c.evState.Attrs[attrStudyPoints] = 65000 // +2500 → 夹 65200
	c.evState.Attrs["实战经验"] = autoCombatCap - 100
	c.evState.Attrs["杀气"] = autoKillCap - 10
	c.moneyNow = autoMoneyCap - 50
	c.evState.Attrs["金钱"] = c.moneyNow
	c.mu.Unlock()

	handleBattleLeaveE5(c, []byte{0xF5, 0x00})

	if got := c.evState.Attrs[attrStudyPoints]; got != studyPointsCap {
		t.Errorf("学点 = %d，应为 %d", got, studyPointsCap)
	}
	if got := c.evState.Attrs["实战经验"]; got != autoCombatCap {
		t.Errorf("实战 = %d，应为 %d", got, autoCombatCap)
	}
	if got := c.evState.Attrs["杀气"]; got != autoKillCap {
		t.Errorf("杀气 = %d，应为 %d", got, autoKillCap)
	}
	if c.moneyNow != autoMoneyCap || c.evState.Attrs["金钱"] != autoMoneyCap {
		t.Errorf("金钱 = %d / %d，应为 %d", c.moneyNow, c.evState.Attrs["金钱"], autoMoneyCap)
	}
	if got := framesByCmd(sock, cmdAutoPracticeAck32); len(got) != 1 {
		t.Errorf("应正常回 0x32，实际 %v", got)
	}
}

// TestAutoPracticeDisabledFallsBackToLeave 开关关闭时 2B 0xE5 按旧行为走离场四连。
func TestAutoPracticeDisabledFallsBackToLeave(t *testing.T) {
	withAutoPracticeCfg(t, func(c *serverConfig) { c.AutoPracticeEnabled = false })
	c, sock := newAutoPracticeConn(t)
	c.battleActive = true

	handleBattleLeaveE5(c, []byte{0xF5, 0x00})

	if got := framesByCmd(sock, cmdBattleResult81); len(got) != 1 || !bytes.Equal(got[0], []byte{0x01}) {
		t.Fatalf("关闭开关后应按离场回 0x81 01，实际 %v", got)
	}
	if got := framesByCmd(sock, cmdAutoPracticeAck32); len(got) != 0 {
		t.Fatalf("关闭开关后不应回 0x32，实际 %v", got)
	}
}

// TestAutoPracticeZeroGap 防加速填 0 时每秒心跳都结算（用于调试）。
func TestAutoPracticeZeroGap(t *testing.T) {
	withAutoPracticeCfg(t, func(c *serverConfig) { c.AutoPracticeMinGap = 0 })
	c, sock := newAutoPracticeConn(t)

	handleBattleLeaveE5(c, []byte{0xF5, 0x00})
	handleBattleLeaveE5(c, []byte{0xF5, 0x00})

	if got := framesByCmd(sock, cmdAutoPracticeAck32); len(got) != 2 {
		t.Fatalf("关闭防加速应回 2 帧 0x32，实际 %d", len(got))
	}
	if got := c.evState.Attrs[attrStudyPoints]; got != 6000 {
		t.Errorf("学点 = %d，应为 6000", got)
	}
}

// TestAutoPracticeConfigParse 验证 config.ini 的 [autopractice] 键能解析生效。
func TestAutoPracticeConfigParse(t *testing.T) {
	withAutoPracticeCfg(t, nil)
	applyConfig([]byte("[autopractice]\n" +
		"autopractice_enabled=0\n" +
		"autopractice_study=100\n" +
		"autopractice_combat=200\n" +
		"autopractice_kill=3\n" +
		"autopractice_money=7\n" +
		"autopractice_nei_cost=2\n" +
		"autopractice_min_gap=0\n"))
	if cfg.AutoPracticeEnabled {
		t.Error("autopractice_enabled=0 应关闭")
	}
	if cfg.AutoPracticeStudy != 100 || cfg.AutoPracticeCombat != 200 ||
		cfg.AutoPracticeKill != 3 || cfg.AutoPracticeMoney != 7 ||
		cfg.AutoPracticeNeiCost != 2 || cfg.AutoPracticeMinGap != 0 {
		t.Errorf("配置解析不符：%+v", cfg)
	}
}
