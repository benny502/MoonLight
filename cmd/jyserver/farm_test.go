package main

// 「农夫」种地技能回归（照私服 农夫程序集.ecode 移植，见 farm.go）。
//
// 覆盖：
//   - 种下扣 1 个种子，发 0x66（回自己）+ 0x67（广播）+ 0x0B（移除帧）；
//   - 种子不足拒绝、不扣、不发确认；
//   - 锄地 01 开始发 0x66 阶段03 + 0x82 状态06；
//   - 锄地 02 收获：产物入包、0x64 带产物+等级+熟练度、涨熟练度、发 0x76；
//   - 收获失败（种子 0 / 不在映射表）补发 0x82=00 复位锄地图标，成功时不发；
//   - 收获成功但客户端静默退出循环时，兜底定时器补 0x82=00；循环继续时不补；
//   - 防加速：3 秒内二次收获被拒；
//   - 停止 0x5A 发 0x82 状态00（关图标），但**保留**地里那颗种子，之后继续锄地仍带真实种子；

import (
	"encoding/binary"
	"testing"
	"time"

	"jyserver/internal/jyevents"
)

func farmTestEnv(t *testing.T) (*Conn, *captureSock) {
	t.Helper()
	oldCfg := cfg
	cfg = defaultServerConfig()
	cfg.FarmEnabled = true
	cfg.FarmSkillExpMul = 1
	cfg.FarmSkillNeedBase = 10
	cfg.FarmRateCap = 99
	cfg.FarmRateLevelPerLevel = 2
	// 默认把兜底窗口拉长，避免定时器在断言中途插一脚；需要验证兜底的用例自己改小。
	oldDelay := farmIdleResetDelay
	farmIdleResetDelay = 10 * time.Second
	// 骰子固定为 0（必中），让「成功」用例可确定复现；验概率的用例自己改。
	oldRoll := farmRoll
	farmRoll = func() int { return 0 }
	t.Cleanup(func() { cfg = oldCfg; farmIdleResetDelay = oldDelay; farmRoll = oldRoll })

	sock := &captureSock{}
	c := &Conn{id: 1, log: &Logger{}, sock: sock, account: 7}
	c.evState = jyevents.NewState()
	c.evState.Attrs["悟性"] = 20
	return c, sock
}

// farmFramesOf 统计 sock 里某命令字的帧数。
func farmFramesOf(sock *captureSock, cmd byte) int {
	n := 0
	for _, f := range sock.snapshot() {
		// 帧 = F4 44 <len> <cmd> ...，cmd 在第 3 字节（0-based）。
		if len(f) >= 4 && f[3] == cmd {
			n++
		}
	}
	return n
}

// farmLastPayload 取某命令字最后一帧去掉 4 字节头后的载荷。
func farmLastPayload(sock *captureSock, cmd byte) []byte {
	var out []byte
	for _, f := range sock.snapshot() {
		if len(f) >= 4 && f[3] == cmd {
			out = f[4:]
		}
	}
	return out
}

func farmPlantArgs(plot byte, seed uint16) []byte {
	b := make([]byte, 3)
	b[0] = plot
	binary.LittleEndian.PutUint16(b[1:3], seed)
	return b
}

func farmHoeArgs(plot, sub byte) []byte {
	b := make([]byte, 6)
	b[4] = plot
	b[5] = sub
	return b
}

// TestFarmPlantDeductsSeedAndSendsFrames 种下扣种子并发 0x66/0x67。
// 0x67 是广播给「同图其他人」（私服也不发自己），所以注册一个同图旁观者来验证。
func TestFarmPlantDeductsSeedAndSendsFrames(t *testing.T) {
	c, sock := farmTestEnv(t)
	c.evState.Items[44201] = 2
	c.lastMap = 2802
	c.authed, c.entered = true, true

	// 同图旁观者：应收到 0x67。
	peerSock := &captureSock{}
	peer := &Conn{id: 2, log: &Logger{}, sock: peerSock, account: 8}
	peer.mu.Lock()
	peer.lastMap, peer.authed, peer.entered = 2802, true, true
	peer.mu.Unlock()
	onlineAdd(c)
	onlineAdd(peer)
	t.Cleanup(func() { onlineRemove(c); onlineRemove(peer) })

	handleFarm5B(c, farmPlantArgs(5, 44201))

	if got := c.evState.Items[44201]; got != 1 {
		t.Fatalf("种子应剩 1，实际 %d", got)
	}
	if c.farmSeed != 44201 {
		t.Fatalf("farmSeed 应为 44201，实际 %d", c.farmSeed)
	}
	if n := farmFramesOf(sock, cmdFarmAck66); n != 1 {
		t.Fatalf("应发 1 帧 0x66，实际 %d", n)
	}
	if n := farmFramesOf(peerSock, cmdFarmMark67); n != 1 {
		t.Fatalf("同图旁观者应收到 1 帧 0x67，实际 %d", n)
	}
	if n := farmFramesOf(sock, cmdUseItem0B); n != 1 {
		t.Fatalf("应发 1 帧 0x0B 移除种子，实际 %d", n)
	}
	// 0x66 载荷：<u32 账号><u8 地块><u16 种子><u8 01>
	p := farmLastPayload(sock, cmdFarmAck66)
	if len(p) != 8 {
		t.Fatalf("0x66 载荷应 8 字节，实际 %d", len(p))
	}
	if binary.LittleEndian.Uint32(p[0:4]) != 7 || p[4] != 5 || binary.LittleEndian.Uint16(p[5:7]) != 44201 || p[7] != 0x01 {
		t.Fatalf("0x66 载荷不符: %x", p)
	}
}

// TestFarmPlantRejectsWhenNoSeed 没种子不发确认、不记种子。
func TestFarmPlantRejectsWhenNoSeed(t *testing.T) {
	c, sock := farmTestEnv(t)

	handleFarm5B(c, farmPlantArgs(5, 44201))

	if c.farmSeed != 0 {
		t.Fatalf("没种子不该记 farmSeed，实际 %d", c.farmSeed)
	}
	if n := farmFramesOf(sock, cmdFarmAck66); n != 0 {
		t.Fatalf("没种子不该发 0x66，实际 %d", n)
	}
}

// TestFarmHoeStartSendsStage3AndState82 锄地 01 开始发 0x66 阶段03 + 0x82 状态06。
func TestFarmHoeStartSendsStage3AndState82(t *testing.T) {
	c, sock := farmTestEnv(t)
	c.farmSeed = 44201

	handleFarm5C(c, farmHoeArgs(5, 0x01))

	p := farmLastPayload(sock, cmdFarmAck66)
	if len(p) != 8 || p[7] != 0x03 {
		t.Fatalf("0x66 阶段应为 03，实际 %x", p)
	}
	// 0x82 载荷：<u32 账号><u16 06>
	a := farmLastPayload(sock, cmdAck82)
	if len(a) != 6 || binary.LittleEndian.Uint16(a[4:6]) != 0x0006 {
		t.Fatalf("0x82 状态应为 06，实际 %x", a)
	}
}

// TestFarmHarvestGivesProductAndGrows 收获：产物入包、0x64 带等级熟练度、发 0x76。
func TestFarmHarvestGivesProductAndGrows(t *testing.T) {
	c, sock := farmTestEnv(t)
	c.farmSeed = 44201 // → 44206

	handleFarm5C(c, farmHoeArgs(5, 0x02))

	if got := c.evState.Items[44206]; got < 1 {
		t.Fatalf("产物 44206 应入包，实际 %d", got)
	}
	p := farmLastPayload(sock, cmdFarmGain64)
	if len(p) != 9 {
		t.Fatalf("0x64 载荷应 9 字节，实际 %d", len(p))
	}
	if binary.LittleEndian.Uint16(p[0:2]) != 44206 || p[2] != 0x01 || p[3] != 0x08 {
		t.Fatalf("0x64 产物/成败/槽位不符: %x", p)
	}
	// 悟性 20 × 倍率 1 = 20 熟练度，need(1)=1²×10=10 → 升到 1 级余 10。
	if c.evState.Attrs[attrFarmLevel] != 1 {
		t.Fatalf("应升到 1 级，实际 %d", c.evState.Attrs[attrFarmLevel])
	}
	if c.evState.Attrs[attrFarmExp] != 10 {
		t.Fatalf("熟练度应余 10，实际 %d", c.evState.Attrs[attrFarmExp])
	}
	if n := farmFramesOf(sock, cmdFarmSkill76); n < 2 {
		t.Fatalf("应发 2 帧 0x76（等级+熟练度），实际 %d", n)
	}
	if c.farmSeed != 0 {
		t.Fatalf("收获后 farmSeed 应清空，实际 %d", c.farmSeed)
	}
	// 收获成功时**不能**发 0x82=00：客户端会立刻接着锄地，多发 00 会让图标闪一下。
	if n := farmFramesOf(sock, cmdAck82); n != 0 {
		t.Fatalf("收获成功不该发 0x82，实际 %d 帧", n)
	}
}

// TestFarmHarvestFailureResetsState82 收获失败时服务端必须主动补 0x82=00。
//
// 2026-12-10 实机反馈：种植失败后客户端自动结束种植循环，但**不再发 0x5A**，
// 于是服务端先前发的 0x82=06 无人复位，锄地图标一直卡在头上。
func TestFarmHarvestFailureResetsState82(t *testing.T) {
	cases := []struct {
		name string
		seed uint16
	}{
		{"种子为0", 0},
		{"不在映射表", 44299},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, sock := farmTestEnv(t)
			c.farmSeed = tc.seed

			handleFarm5C(c, farmHoeArgs(5, 0x02))

			p := farmLastPayload(sock, cmdFarmGain64)
			if len(p) != 9 {
				t.Fatalf("0x64 载荷应 9 字节，实际 %d", len(p))
			}
			if binary.LittleEndian.Uint16(p[0:2]) != 0 || p[2] != 0x00 {
				t.Fatalf("失败应发空产物 0x64（产物 0 / 成败 0），实际 %x", p)
			}
			a := farmLastPayload(sock, cmdAck82)
			if len(a) != 6 || binary.LittleEndian.Uint16(a[4:6]) != 0x0000 {
				t.Fatalf("失败应补发 0x82=00 复位图标，实际 %x", a)
			}
		})
	}
}

// TestFarmHarvestAntiSpeed 3 秒内二次收获被拒。
func TestFarmHarvestAntiSpeed(t *testing.T) {
	c, sock := farmTestEnv(t)
	c.farmSeed = 44201
	handleFarm5C(c, farmHoeArgs(5, 0x02)) // 第一次成功

	before := farmFramesOf(sock, cmdFarmGain64)
	c.farmSeed = 44201
	handleFarm5C(c, farmHoeArgs(5, 0x02)) // 立刻第二次，应被防加速挡下
	after := farmFramesOf(sock, cmdFarmGain64)
	if after != before {
		t.Fatalf("防加速应拦下第二次收获，0x64 帧数 %d→%d", before, after)
	}
}

// TestFarmStopSendsState82Zero 停止发 0x82 状态00，但**保留**地里那颗种子。
//
// 真实客户端取消种地发的是 args[4]=03（不是私服源码假设的 00，见 2026-12-10 日志），
// 所以这里用 03 的帧验证：必须仍然回 0x82=00，锄地图标才会消失。
func TestFarmStopSendsState82Zero(t *testing.T) {
	c, sock := farmTestEnv(t)
	c.farmSeed = 44201
	args := make([]byte, 13)
	args[0] = 0x08
	args[4] = 0x03 // 实机取消帧的真实第 5 字节
	args[12] = 0x4E

	handleFarm5A(c, args)

	a := farmLastPayload(sock, cmdAck82)
	if len(a) != 6 || binary.LittleEndian.Uint16(a[4:6]) != 0x0000 {
		t.Fatalf("0x82 状态应为 00，实际 %x", a)
	}
	// 取消只关图标，不能忘掉地里那颗种子：客户端取消后不会再发 0x5B，
	// 直接接着锄地（22:29:05→22:29:17 实机）。这里清掉就会让收获必然失败。
	if c.farmSeed != 44201 {
		t.Fatalf("取消后 farmSeed 应保留 44201，实际 %d", c.farmSeed)
	}
}

// TestFarmStopKeepsPlantedSeed 取消后继续锄地，0x66 必须带真实种子（不是 0）。
//
// 对应实机 22:29:05 取消 → 22:29:17 直接 0x5C 01 → 服务端回「种子 0」→ 收获失败。
func TestFarmStopKeepsPlantedSeed(t *testing.T) {
	c, sock := farmTestEnv(t)
	c.farmSeed = 44201

	handleFarm5A(c, []byte{0x08, 0x00, 0x00, 0x00, 0x03})
	handleFarm5C(c, farmHoeArgs(5, 0x01)) // 取消后接着锄地，不再种下

	p := farmLastPayload(sock, cmdFarmAck66)
	if len(p) != 8 {
		t.Fatalf("0x66 载荷应 8 字节，实际 %d", len(p))
	}
	if got := binary.LittleEndian.Uint16(p[5:7]); got != 44201 {
		t.Fatalf("取消后继续锄地，0x66 种子应为 44201，实际 %d", got)
	}
	if p[7] != 0x03 {
		t.Fatalf("0x66 阶段应为 03，实际 %02x", p[7])
	}
}

// TestFarmIdleResetClearsState82 收获成功后客户端静默退出循环时，兜底定时器要补 0x82=00。
//
// 2026-12-10 实机：背包没种子时客户端一个包都不发（连 0x5A 都没有），
// 服务端先前发的 0x82=06 无人复位，锄地图标卡在头上。
func TestFarmIdleResetClearsState82(t *testing.T) {
	c, sock := farmTestEnv(t)
	farmIdleResetDelay = 30 * time.Millisecond
	c.farmSeed = 44201

	handleFarm5C(c, farmHoeArgs(5, 0x02)) // 收获成功，挂兜底
	time.Sleep(120 * time.Millisecond)    // 等兜底触发

	a := farmLastPayload(sock, cmdAck82)
	if len(a) != 6 || binary.LittleEndian.Uint16(a[4:6]) != 0x0000 {
		t.Fatalf("兜底应补发 0x82=00，实际 %x", a)
	}
}

// TestFarmIdleResetSkippedWhenLoopContinues 客户端继续锄地（0x5C 01）时兜底不能清图标。
func TestFarmIdleResetSkippedWhenLoopContinues(t *testing.T) {
	c, sock := farmTestEnv(t)
	farmIdleResetDelay = 30 * time.Millisecond
	c.farmSeed = 44201

	handleFarm5C(c, farmHoeArgs(5, 0x02)) // 收获成功
	handleFarm5C(c, farmHoeArgs(5, 0x01)) // 客户端立刻继续锄地 → 0x82=06
	time.Sleep(120 * time.Millisecond)

	a := farmLastPayload(sock, cmdAck82)
	if len(a) != 6 || binary.LittleEndian.Uint16(a[4:6]) != 0x0006 {
		t.Fatalf("循环还在跑时不该被兜底清成 00，实际 %x", a)
	}
}

// TestFarmSuccessRateZeroAlwaysFails 成功率上限配 0 时，合法种子也走失败分支（空 0x64 + 复位 0x82）。
func TestFarmSuccessRateZeroAlwaysFails(t *testing.T) {
	c, sock := farmTestEnv(t)
	cfg.FarmRateCap = 0
	c.farmSeed = 44201 // 有映射，但成功率被压到 0

	handleFarm5C(c, farmHoeArgs(5, 0x02))

	p := farmLastPayload(sock, cmdFarmGain64)
	if len(p) != 9 || binary.LittleEndian.Uint16(p[0:2]) != 0 || p[2] != 0x00 {
		t.Fatalf("成功率 0 应发空产物 0x64，实际 %x", p)
	}
	if got := c.evState.Items[44206]; got != 0 {
		t.Fatalf("失败不该给产物 44206，实际 %d", got)
	}
	a := farmLastPayload(sock, cmdAck82)
	if len(a) != 6 || binary.LittleEndian.Uint16(a[4:6]) != 0x0000 {
		t.Fatalf("失败应补发 0x82=00，实际 %x", a)
	}
}

// TestFarmRateByCropTierAndLevel 成功率 = 作物档位基础值 + 等级/斜率，封顶 farm_rate_cap。
func TestFarmRateByCropTierAndLevel(t *testing.T) {
	_, _ = farmTestEnv(t) // 只为拿默认配置

	cases := []struct {
		seed  uint16
		level int
		want  int
	}{
		{44201, 0, 95},   // 低阶，无等级
		{44211, 0, 95},   // 低阶边界
		{55001, 0, 90},   // 中阶
		{55003, 0, 90},   // 中阶边界
		{44218, 0, 85},   // 高阶
		{44229, 0, 85},   // 高阶边界
		{55028, 0, 70},   // 草药链
		{55048, 0, 70},   // 草药链边界
		{44201, 4, 97},   // 低阶 + 4 级（每 2 级 +1%）
		{55028, 10, 75},  // 草药链 + 10 级
		{55028, 100, 99}, // 满级也封到 cap 99
		{44201, 100, 99}, // 低阶满级同样封顶
		{55028, -5, 70},  // 负数等级按 0 处理
	}
	for _, tc := range cases {
		if got := farmHarvestRate(tc.seed, tc.level); got != tc.want {
			t.Fatalf("种子 %d 等级 %d：成功率应 %d，实际 %d", tc.seed, tc.level, tc.want, got)
		}
	}
}

// TestFarmRateCapRespected farm_rate_cap 能压住等级加成。
func TestFarmRateCapRespected(t *testing.T) {
	_, _ = farmTestEnv(t)
	cfg.FarmRateCap = 60
	if got := farmHarvestRate(44201, 100); got != 60 {
		t.Fatalf("cap=60 时应封到 60，实际 %d", got)
	}
	cfg.FarmRateCap = 0
	if got := farmHarvestRate(44201, 0); got != 0 {
		t.Fatalf("cap=0 时应为 0，实际 %d", got)
	}
}

// TestFarmRollBoundary 骰子恰好等于成功率时算失败（判断是 `< rate`）。
func TestFarmRollBoundary(t *testing.T) {
	// 44201 无等级 = 95%：掷 94 成功，掷 95 失败。
	for _, tc := range []struct {
		roll int
		want bool // 是否应拿到产物
	}{
		{94, true},
		{95, false},
	} {
		c, sock := farmTestEnv(t)
		farmRoll = func() int { return tc.roll }
		c.farmSeed = 44201

		handleFarm5C(c, farmHoeArgs(5, 0x02))

		p := farmLastPayload(sock, cmdFarmGain64)
		if len(p) != 9 {
			t.Fatalf("roll=%d：0x64 载荷应 9 字节，实际 %d", tc.roll, len(p))
		}
		gotProduct := binary.LittleEndian.Uint16(p[0:2]) != 0
		if gotProduct != tc.want {
			t.Fatalf("roll=%d（成功率 95）应%s产物，实际载荷 %x",
				tc.roll, map[bool]string{true: "拿到", false: "拿不到"}[tc.want], p)
		}
	}
}

// TestFarmSkillAddLevels 熟练度逐级扣阈值。
func TestFarmSkillAddLevels(t *testing.T) {
	// need(1)=10, need(2)=40 → 一次给 60，升到 2 级余 10。
	level, exp := farmSkillAdd(0, 0, 60)
	if level != 2 || exp != 10 {
		t.Fatalf("应升到 2 级余 10，实际 %d 级 %d", level, exp)
	}
	// 封顶。
	level, exp = farmSkillAdd(farmMaxLevel, 0, 9999)
	if level != farmMaxLevel || exp != 0 {
		t.Fatalf("满级应封顶 %d，实际 %d 级 %d", farmMaxLevel, level, exp)
	}
}

// TestFarmDisabledNoop 关闭时三个命令都不动作。
func TestFarmDisabledNoop(t *testing.T) {
	c, sock := farmTestEnv(t)
	cfg.FarmEnabled = false
	c.evState.Items[44201] = 2

	handleFarm5B(c, farmPlantArgs(5, 44201))
	handleFarm5C(c, farmHoeArgs(5, 0x02))
	handleFarm5A(c, make([]byte, 5))

	if len(sock.frames) != 0 {
		t.Fatalf("关闭时不该发帧，实际 %d", len(sock.frames))
	}
	if c.evState.Items[44201] != 2 {
		t.Fatalf("关闭时不该扣种子，实际 %d", c.evState.Items[44201])
	}
}

// TestFarmSeedProductMapping 抽查种子→产物映射表。
func TestFarmSeedProductMapping(t *testing.T) {
	cases := map[uint16]uint16{44201: 44206, 44205: 44210, 55001: 55004, 55048: 55027, 44229: 44230}
	for seed, want := range cases {
		if got := farmSeedProduct[seed]; got != want {
			t.Fatalf("种子 %d 应产 %d，实际 %d", seed, want, got)
		}
	}
}
