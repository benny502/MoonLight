package main

// 采集技能「伐木/捕鱼/采矿」回归（照私服 窗口1程序集 采集技能 移植，见 gather.go）。
//
// 覆盖：
//   - 实机日志里的 sub=01 握手帧：回 0x82=04，不再误当农夫停止回 00；
//   - 0x82 帧字节逐字节核对（u32 账号 + u16 状态），伐木/采矿状态值；
//   - 5 字节农夫停止帧仍走 handleFarm5A，不受采集分流影响；
//   - sub=02 采集：扣 1 精、按分档出物品入包、0x64 载荷、0x76 两条；
//   - 精 < 2 不采集；防加速 3 秒内拒绝且不扣精；
//   - 捕鱼落空率随等级单调下降（20%→0%），分档表关键边界与 100 级稀有档；
//   - sub=03 停止回 0x82=00。

import (
	"encoding/binary"
	"testing"
	"time"

	"jyserver/internal/jyevents"
)

func gatherTestEnv(t *testing.T) (*Conn, *captureSock) {
	t.Helper()
	oldCfg := cfg
	cfg = defaultServerConfig()
	cfg.CollectEnabled = true
	cfg.CollectSkillExpMul = 1
	cfg.CollectSkillNeedBase = 1
	cfg.CollectMinGap = 3

	sock := &captureSock{}
	c := &Conn{id: 1, log: &Logger{}, sock: sock, account: 123456}
	c.evState = jyevents.NewState()
	c.evState.Attrs["悟性"] = 20
	c.initVitals()
	t.Cleanup(func() { cfg = oldCfg })
	return c, sock
}

func collectArgs(sub, kind byte) []byte {
	b := make([]byte, 13)
	binary.LittleEndian.PutUint32(b[0:4], 246)
	b[4] = sub
	b[5] = kind
	return b
}

// TestFishEnterModeAck 钉死用户 2026-12-11 日志：sub=01 kind=02 必须回 0x82=04。
// 原实现把它当农夫停止回 00，客户端每 180ms 无限重发。
func TestFishEnterModeAck(t *testing.T) {
	c, sock := gatherTestEnv(t)
	handleCollect5A(c, collectArgs(collectSubMode, collectKindFish))

	p := farmLastPayload(sock, cmdAck82)
	if len(p) != 6 {
		t.Fatalf("0x82 载荷应 6 字节，实际 %d", len(p))
	}
	if got := binary.LittleEndian.Uint32(p[0:4]); got != c.account {
		t.Fatalf("0x82 账号应 %d，实际 %d", c.account, got)
	}
	if got := binary.LittleEndian.Uint16(p[4:6]); got != collectStatusFish {
		t.Fatalf("0x82 状态应 %04X（捕鱼），实际 %04X", collectStatusFish, got)
	}
}

// TestGatherEnterModeStatusAllKinds 三套劳作状态的 0x82 值照私服。
func TestGatherEnterModeStatusAllKinds(t *testing.T) {
	cases := []struct {
		kind   byte
		status uint16
	}{
		{collectKindWood, collectStatusWood},
		{collectKindFish, collectStatusFish},
		{collectKindMine, collectStatusMine},
	}
	for _, tc := range cases {
		c, sock := gatherTestEnv(t)
		handleCollect5A(c, collectArgs(collectSubMode, tc.kind))
		p := farmLastPayload(sock, cmdAck82)
		if len(p) != 6 {
			t.Fatalf("kind=%d 0x82 载荷异常 %d 字节", tc.kind, len(p))
		}
		if got := binary.LittleEndian.Uint16(p[4:6]); got != tc.status {
			t.Fatalf("kind=%d 状态应 %04X，实际 %04X", tc.kind, tc.status, got)
		}
	}
}

// TestFarmStopShortFrameUnaffected 5 字节农夫停止帧仍被分流到旧逻辑，回 0x82=00。
func TestFarmStopShortFrameUnaffected(t *testing.T) {
	c, sock := gatherTestEnv(t)
	c.farmSeed = 44201
	handleCollect5A(c, []byte{0x08, 0x00, 0x00, 0x00, 0x03})

	p := farmLastPayload(sock, cmdAck82)
	if got := binary.LittleEndian.Uint16(p[4:6]); got != 0 {
		t.Fatalf("农夫停止应回 0x82=00，实际 %04X", got)
	}
	if c.farmSeed != 44201 {
		t.Fatalf("农夫停止不该清地里种子，实际 %d", c.farmSeed)
	}
}

// TestGatherTakeDeductsJingAndAwardsItem 捕鱼采集一次：扣精、入包、0x64、0x76。
func TestGatherTakeDeductsJingAndAwardsItem(t *testing.T) {
	c, sock := gatherTestEnv(t)
	before := c.vSnapshot().Jing

	// 0 级现在有 20% 落空，钉死 roll=100 走非落空分支再断言产物。
	oldRoll := gatherRoll
	gatherRoll = func() int { return 100 }
	defer func() { gatherRoll = oldRoll }()
	c.collectLastAt = time.Now().Add(-time.Hour)
	handleCollect5A(c, collectArgs(collectSubTake, collectKindFish))

	if after := c.vSnapshot().Jing; after != before-1 {
		t.Fatalf("采集应扣 1 精：%d → %d", before, after)
	}
	if c.evState.Items[44051] != 1 {
		t.Fatalf("0 级捕鱼应入包 44051×1，实际 %d", c.evState.Items[44051])
	}
	p := farmLastPayload(sock, cmdGather64)
	if len(p) != 9 {
		t.Fatalf("0x64 载荷应 9 字节，实际 %d", len(p))
	}
	if got := binary.LittleEndian.Uint16(p[0:2]); got != 44051 {
		t.Fatalf("0x64 产物应 44051，实际 %d", got)
	}
	if p[2] != 0x01 {
		t.Fatalf("0x64[2] 应 01，实际 %02X", p[2])
	}
	if p[3] != collectDefs[collectKindFish].slot {
		t.Fatalf("0x64 槽位应 %02X，实际 %02X", collectDefs[collectKindFish].slot, p[3])
	}
	// 0x76 两条：等级 + 熟练度
	if farmFramesOf(sock, cmdGather76) != 2 {
		t.Fatalf("应发 2 条 0x76，实际 %d", farmFramesOf(sock, cmdGather76))
	}
}

// TestGatherTakeNeedsJing 当前精 < 2 时私服 `当前精-1>0` 不成立，不采集。
func TestGatherTakeNeedsJing(t *testing.T) {
	c, sock := gatherTestEnv(t)
	c.mu.Lock()
	c.evState.Attrs[kVitJing] = 1
	c.storeVitalsLocked(c.vitalsLocked())
	c.mu.Unlock()
	c.collectLastAt = time.Now().Add(-time.Hour)

	handleCollect5A(c, collectArgs(collectSubTake, collectKindFish))
	if farmFramesOf(sock, cmdGather64) != 0 {
		t.Fatal("精不足不该发 0x64")
	}
	if c.evState.Items[44051] != 0 {
		t.Fatal("精不足不该入包")
	}
}

// TestGatherTakeAntiSpeed 3 秒内二次采集被拒，且不扣精、不发帧。
func TestGatherTakeAntiSpeed(t *testing.T) {
	c, sock := gatherTestEnv(t)
	c.collectLastAt = time.Now().Add(-time.Hour)
	handleCollect5A(c, collectArgs(collectSubTake, collectKindFish))
	before := c.vSnapshot().Jing
	n := farmFramesOf(sock, cmdGather64)

	handleCollect5A(c, collectArgs(collectSubTake, collectKindFish))
	if got := farmFramesOf(sock, cmdGather64); got != n {
		t.Fatalf("防加速不该再发 0x64，帧数 %d → %d", n, got)
	}
	if after := c.vSnapshot().Jing; after != before {
		t.Fatalf("防加速不该扣精：%d → %d", before, after)
	}
}

// TestGatherStopResetsStatus sub=03 回 0x82=00。
func TestGatherStopResetsStatus(t *testing.T) {
	c, sock := gatherTestEnv(t)
	handleCollect5A(c, collectArgs(collectSubStop, collectKindFish))
	p := farmLastPayload(sock, cmdAck82)
	if got := binary.LittleEndian.Uint16(p[4:6]); got != collectStatusIdle {
		t.Fatalf("停止应回 0x82=00，实际 %04X", got)
	}
}

// TestFishMissRateDecreases 落空率随等级单调下降：1~10 级 20%，每 10 级 −2%，100 级 0%。
func TestFishMissRateDecreases(t *testing.T) {
	cases := []struct{ level, want int }{
		{-1, 20}, {0, 20}, {1, 20}, {10, 20},
		{11, 18}, {20, 18}, {21, 16}, {30, 16},
		{31, 14}, {40, 14}, {41, 12}, {50, 12},
		{51, 10}, {60, 10}, {61, 8}, {70, 8},
		{71, 6}, {80, 6}, {81, 4}, {90, 4},
		{91, 2}, {99, 2}, {100, 0}, {101, 0},
	}
	for _, tc := range cases {
		if got := fishMissRate(tc.level); got != tc.want {
			t.Errorf("level=%d 落空率 = %d%%，期望 %d%%", tc.level, got, tc.want)
		}
	}
}

// TestFishItemTiers 钉死新落空曲线下的分档边界：
// 低等级空手多、高等级空手少，且私服原表的高等级落空缺口已补成正常鱼。
func TestFishItemTiers(t *testing.T) {
	cases := []struct {
		level, roll int
		want        uint16
	}{
		// 0~10：20% 落空，其余保底鲤鱼。
		{0, 1, 0}, {0, 20, 0}, {0, 21, 44051}, {10, 100, 44051},
		// 11~20：18% 落空；原 r=100 落空已补成鲢鱼。
		{15, 18, 0}, {15, 19, 44051}, {15, 50, 44052}, {15, 100, 44052},
		// 21~30：16% 落空。
		{25, 16, 0}, {25, 17, 44051}, {25, 50, 44052}, {25, 100, 44053},
		// 71~80：6% 落空；原 r=31..40 落空已补成鳗鱼。
		{75, 6, 0}, {75, 7, 44051}, {75, 50, 44054}, {75, 100, 44058},
		// 91~99：2% 落空；原 r=31..40 落空已补成鳗鱼。
		{95, 2, 0}, {95, 3, 44060}, {95, 50, 44054}, {95, 100, 44059},
		// 100 级不再落空，稀有档照私服。
		{100, 1, 44054}, {100, 8, 44063}, {100, 9, 44058},
		{100, 11, 44061}, {100, 21, 28197}, {100, 27, 44064}, {100, 91, 58249},
	}
	for _, tc := range cases {
		if got := fishItem(tc.level, tc.roll); got != tc.want {
			t.Errorf("level=%d roll=%d: 得 %d，期望 %d", tc.level, tc.roll, got, tc.want)
		}
	}
}

// TestCollectSkillAdd 升级曲线与封顶。
func TestCollectSkillAdd(t *testing.T) {
	// need(1)=1, need(2)=4：gain=5 → 2 级余 0
	if lv, ex := collectSkillAdd(0, 0, 5); lv != 2 || ex != 0 {
		t.Fatalf("gain=5 应到 2 级余 0，实际 %d/%d", lv, ex)
	}
	if lv, ex := collectSkillAdd(99, 0, 1<<20); lv != 100 || ex != 0 {
		t.Fatalf("应封顶 100 级，实际 %d/%d", lv, ex)
	}
}
