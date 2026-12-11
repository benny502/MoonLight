package main

// 合成技能（打铁 / 烧炭 / 矿类 / 织布）回归：钉死私服 `合成物品.ecode` 的帧形与顺序。
//
// 只测机制，不测配方表具体内容——配方是数据，非专业人员可能来调，
// 所以这里按「表里每条」验证行为一致，不逐条锁死材料/产物 ID。

import (
	"encoding/binary"
	"testing"

	"jyserver/internal/jyevents"
)

// synthTestEnv 复用农夫的环境，额外把合成骰子钉死。
func synthTestEnv(t *testing.T, roll int) (*Conn, *captureSock) {
	t.Helper()
	c, sock := farmTestEnv(t)
	cfg.SynthEnabled = true
	cfg.CollectSkillExpMul = 1
	old := synthRoll
	synthRoll = func() int { return roll }
	t.Cleanup(func() { synthRoll = old })

	c.evState = jyevents.NewState()
	c.evState.Attrs["悟性"] = 20
	c.evState.Attrs["伐木"] = 30
	c.evState.Attrs["伐木熟练度"] = 1234
	c.evState.Attrs["采矿"] = 40
	c.evState.Attrs["采矿熟练度"] = 2222
	c.evState.Attrs["打铁"] = 50
	c.evState.Attrs["打铁熟练度"] = 3333
	c.evState.Attrs["富源"] = 19
	return c, sock
}

func synthArgs(id uint16) []byte {
	b := make([]byte, 12)
	binary.LittleEndian.PutUint16(b[0:2], id)
	// 其余字节私服不解析，这里照实机填几个非零值，确认实现不会误读。
	b[2], b[3] = 0x1A, 0x04
	b[6] = 0x61
	return b
}

// 材料不足：本服有意偏离私服——不扣神，回一帧 0x64 失败结果收尾。
// （私服是先扣神再查材料、静默返回；实机发现客户端会连续重发把神扣光，见 synth.go 注释。）
func TestSynth1BMaterialShortSendsFailFrame(t *testing.T) {
	c, sock := synthTestEnv(t, 1)
	c.evState.Items[44156] = 2 // 差 1 个

	before := c.vSnapshot().Shen
	handleSynth1B(c, synthArgs(0x0366))

	if got := c.vSnapshot().Shen; got != before {
		t.Fatalf("材料不足不应扣神：%d → %d", before, got)
	}
	if n := farmFramesOf(sock, cmdGather64); n != 1 {
		t.Fatalf("材料不足应回 1 帧 0x64 失败结果，得到 %d 帧", n)
	}
	p := farmLastPayload(sock, cmdGather64)
	if got := binary.LittleEndian.Uint16(p[0:2]); got != 0 {
		t.Fatalf("失败帧产物应为 0，实际 %d", got)
	}
	if p[2] != 0x00 {
		t.Fatalf("失败帧成败字节应 00，实际 %02X", p[2])
	}
	if p[3] != 0x00 {
		t.Fatalf("失败帧槽位应 00（伐木），实际 %02X", p[3])
	}
	if n := farmFramesOf(sock, cmdItemDel6B); n != 0 {
		t.Fatalf("材料不足不应发 0x6B，得到 %d 帧", n)
	}
	if c.evState.Items[44156] != 2 {
		t.Fatalf("材料不足不应扣材料，剩 %d", c.evState.Items[44156])
	}
}

// 烧炭成功：扣 3 材料 + 3 帧 0x6B，0x64 = <产物><01><00 伐木槽><等级><熟练度>，产物入包。
func TestSynth1BSuccessAddsProduct(t *testing.T) {
	c, sock := synthTestEnv(t, 1) // roll=1 → 几率 0 < 富源 19
	c.evState.Items[44156] = 5

	handleSynth1B(c, synthArgs(0x0366))

	if got := c.evState.Items[44156]; got != 2 {
		t.Fatalf("应扣 3 个相思木，剩 %d", got)
	}
	if n := farmFramesOf(sock, cmdItemDel6B); n != 3 {
		t.Fatalf("应发 3 帧 0x6B 删材料，得到 %d 帧", n)
	}
	// 私服帧：<u32 物品ID><u8 耐久><u8 01>，本服 buildItemIn 同形。
	del := farmLastPayload(sock, cmdItemDel6B)
	if len(del) != 6 {
		t.Fatalf("0x6B 载荷应为 6 字节，得到 %d", len(del))
	}
	if got := binary.LittleEndian.Uint16(del[0:2]); got != 44156 {
		t.Fatalf("0x6B 删除的物品应为 44156（相思木），实际 %d", got)
	}
	if del[2] != 0 || del[3] != 0 || del[5] != 0x01 {
		t.Fatalf("0x6B 载荷应为 7C AC 00 00 <耐久> 01，实际 % X", del)
	}
	if got := c.evState.Items[44157]; got != 1 {
		t.Fatalf("成功应入包木炭 1 个，实际 %d", got)
	}

	p := farmLastPayload(sock, cmdGather64)
	if len(p) != 9 {
		t.Fatalf("0x64 载荷应为 9 字节，得到 %d", len(p))
	}
	if got := binary.LittleEndian.Uint16(p[0:2]); got != 44157 {
		t.Fatalf("0x64 产物应 44157，实际 %d", got)
	}
	if p[2] != 0x01 {
		t.Fatalf("成功帧成败字节应 01，实际 %02X", p[2])
	}
	if p[3] != 0x00 {
		t.Fatalf("槽位应 00（伐木），实际 %02X", p[3])
	}
	if p[4] != 30 {
		t.Fatalf("等级应回显 30，实际 %d", p[4])
	}
	if got := binary.LittleEndian.Uint32(p[5:9]); got != 1234 {
		t.Fatalf("熟练度应回显 1234，实际 %d", got)
	}
	// 烧炭不涨熟练度。
	if n := farmFramesOf(sock, cmdGather76); n != 0 {
		t.Fatalf("烧炭不应发 0x76 涨熟练度，得到 %d 帧", n)
	}
}

// 烧炭失败：材料照样扣，0x64 首两字节清零、成败字节 00，不入包。
func TestSynth1BFailSendsZeroProduct(t *testing.T) {
	c, sock := synthTestEnv(t, 110) // roll=110 → 几率 22，不 < 富源 19
	c.evState.Items[44156] = 5

	handleSynth1B(c, synthArgs(0x0366))

	if got := c.evState.Items[44156]; got != 2 {
		t.Fatalf("失败也要扣 3 个材料，剩 %d", got)
	}
	if _, ok := c.evState.Items[44157]; ok {
		t.Fatalf("失败不应入包木炭")
	}

	p := farmLastPayload(sock, cmdGather64)
	if len(p) != 9 {
		t.Fatalf("0x64 载荷应为 9 字节，得到 %d", len(p))
	}
	if got := binary.LittleEndian.Uint16(p[0:2]); got != 0 {
		t.Fatalf("失败帧产物应为 0，实际 %d", got)
	}
	if p[2] != 0x00 {
		t.Fatalf("失败帧成败字节应 00，实际 %02X", p[2])
	}
	if p[3] != 0x00 {
		t.Fatalf("槽位应 00（伐木），实际 %02X", p[3])
	}
}

// 打铁成功：槽位 06、先涨打铁熟练度（两条 0x76）、再发 0x64。
func TestSynth1BSmithGrowsSkill(t *testing.T) {
	c, sock := synthTestEnv(t, 1)
	c.evState.Attrs["打铁熟练度"] = 0
	c.evState.Items[44014] = 3 // 青铜矿

	handleSynth1B(c, synthArgs(0x034C)) // 合成青铜

	// 悟性 20 × 倍数 1 = +20 熟练度，50 级 need(51)=2601 远未到，不升级。
	if got := c.evState.Attrs["打铁熟练度"]; got != 20 {
		t.Fatalf("打铁熟练度应为 20，实际 %d", got)
	}
	if got := c.evState.Attrs["打铁"]; got != 50 {
		t.Fatalf("打铁等级应仍为 50，实际 %d", got)
	}
	if n := farmFramesOf(sock, cmdGather76); n != 2 {
		t.Fatalf("应发 2 帧 0x76（等级+熟练度），得到 %d 帧", n)
	}
	p := farmLastPayload(sock, cmdGather64)
	if p[3] != 0x06 {
		t.Fatalf("槽位应 06（打铁），实际 %02X", p[3])
	}
	if got := binary.LittleEndian.Uint16(p[0:2]); got != 44021 {
		t.Fatalf("产物应 44021（青铜），实际 %d", got)
	}
	if got := binary.LittleEndian.Uint32(p[5:9]); got != 20 {
		t.Fatalf("0x64 熟练度应是涨完后的 20，实际 %d", got)
	}
}

// 打铁跨级：50 级熟练度 2590 + 20 = 2610 ≥ need(51)=2601，升到 51 级剩 9。
func TestSynth1BSmithLevelsUp(t *testing.T) {
	c, sock := synthTestEnv(t, 1)
	c.evState.Attrs["打铁熟练度"] = 2590
	c.evState.Items[44014] = 3

	handleSynth1B(c, synthArgs(0x034C))

	if got := c.evState.Attrs["打铁"]; got != 51 {
		t.Fatalf("应升到 51 级，实际 %d", got)
	}
	if got := c.evState.Attrs["打铁熟练度"]; got != 9 {
		t.Fatalf("升级后熟练度应为 9，实际 %d", got)
	}
	p := farmLastPayload(sock, cmdGather64)
	if p[4] != 51 {
		t.Fatalf("0x64 等级应是涨完后的 51，实际 %d", p[4])
	}
}

// 打铁失败也涨熟练度：私服 `变更技能等级和熟练度` 在判定之前。
func TestSynth1BSmithGrowsEvenOnFail(t *testing.T) {
	c, _ := synthTestEnv(t, 110) // 必失败
	c.evState.Attrs["打铁熟练度"] = 0
	c.evState.Items[44014] = 3

	handleSynth1B(c, synthArgs(0x034C))

	if got := c.evState.Attrs["打铁熟练度"]; got != 20 {
		t.Fatalf("失败也要涨打铁熟练度到 20，实际 %d", got)
	}
	if _, ok := c.evState.Items[44021]; ok {
		t.Fatalf("失败不应入包青铜")
	}
}

// 矿类不涨采矿熟练度，槽位 05。
func TestSynth1BOreDoesNotGrow(t *testing.T) {
	c, sock := synthTestEnv(t, 1)
	c.evState.Items[44007] = 3 // 青铜矿原石

	handleSynth1B(c, synthArgs(0x0345)) // 45 03 青铜矿

	if got := c.evState.Attrs["采矿熟练度"]; got != 2222 {
		t.Fatalf("矿类不应涨采矿熟练度，实际 %d", got)
	}
	if n := farmFramesOf(sock, cmdGather76); n != 0 {
		t.Fatalf("矿类不应发 0x76，得到 %d 帧", n)
	}
	p := farmLastPayload(sock, cmdGather64)
	if p[3] != 0x05 {
		t.Fatalf("槽位应 05（采矿），实际 %02X", p[3])
	}
	if got := binary.LittleEndian.Uint16(p[0:2]); got != 44014 {
		t.Fatalf("产物应 44014，实际 %d", got)
	}
}

// 多材料配方（C6 04）：三种材料各自不足都要整条拒绝。
func TestSynth1BMultiMaterialNeedsAll(t *testing.T) {
	cases := []struct {
		name string
		set  map[int]int
	}{
		{"缺玄铁", map[int]int{44015: 4, 44170: 5, 44025: 3}},
		{"缺千年桃花木炭", map[int]int{44015: 5, 44170: 4, 44025: 3}},
		{"缺玄冰离火晶", map[int]int{44015: 5, 44170: 5, 44025: 2}},
	}
	for _, tc := range cases {
		c, sock := synthTestEnv(t, 1)
		for id, n := range tc.set {
			c.evState.Items[id] = n
		}
		handleSynth1B(c, synthArgs(0x04C6))
		if n := farmFramesOf(sock, cmdItemDel6B); n != 0 {
			t.Errorf("%s：应整条拒绝，却发了 %d 帧 0x6B", tc.name, n)
		}
		// 整条拒绝只回一帧 0x64 失败结果（产物 0），不扣任何材料。
		if n := farmFramesOf(sock, cmdGather64); n != 1 {
			t.Errorf("%s：应只回 1 帧失败 0x64，得到 %d 帧", tc.name, n)
		} else if p := farmLastPayload(sock, cmdGather64); binary.LittleEndian.Uint16(p[0:2]) != 0 {
			t.Errorf("%s：失败帧产物应为 0", tc.name)
		}
	}
}

// 多材料配方材料齐全：三种材料按各自数量扣，产物 61221。
func TestSynth1BMultiMaterialSucceeds(t *testing.T) {
	c, sock := synthTestEnv(t, 1)
	c.evState.Items[44015] = 6
	c.evState.Items[44170] = 5
	c.evState.Items[44025] = 4

	handleSynth1B(c, synthArgs(0x04C6))

	if got := c.evState.Items[44015]; got != 1 {
		t.Fatalf("玄铁应剩 1，实际 %d", got)
	}
	if _, ok := c.evState.Items[44170]; ok {
		t.Fatalf("千年桃花木炭应恰好扣光")
	}
	if got := c.evState.Items[44025]; got != 1 {
		t.Fatalf("玄冰离火晶应剩 1，实际 %d", got)
	}
	if n := farmFramesOf(sock, cmdItemDel6B); n != 13 {
		t.Fatalf("应发 13 帧 0x6B（5+5+3），得到 %d 帧", n)
	}
	if got := c.evState.Items[61221]; got != 1 {
		t.Fatalf("应入包玄冰离火晶钢 1 个，实际 %d", got)
	}
	p := farmLastPayload(sock, cmdGather64)
	if got := binary.LittleEndian.Uint16(p[0:2]); got != 61221 {
		t.Fatalf("产物应 61221，实际 %d", got)
	}
}

// 神不足（当前神 < 2）：不扣材料、不发 0x6B，只回一帧 0x64 失败结果。
func TestSynth1BNoShenSendsFailFrame(t *testing.T) {
	c, sock := synthTestEnv(t, 1)
	c.evState.Items[44156] = 5
	c.mu.Lock()
	c.storeVitalsLocked(vitals{Shen: 1, ShenMax: 308})
	c.mu.Unlock()

	handleSynth1B(c, synthArgs(0x0366))

	if n := farmFramesOf(sock, cmdGather64); n != 1 {
		t.Fatalf("神不足应回 1 帧失败 0x64，得到 %d 帧", n)
	} else if p := farmLastPayload(sock, cmdGather64); binary.LittleEndian.Uint16(p[0:2]) != 0 || p[2] != 0x00 {
		t.Fatalf("失败帧应为产物 0 + 成败 00")
	}
	if n := farmFramesOf(sock, cmdItemDel6B); n != 0 {
		t.Fatalf("神不足不应发 0x6B，得到 %d 帧", n)
	}
	if got := c.evState.Items[44156]; got != 5 {
		t.Fatalf("神不足不应扣材料，剩 %d", got)
	}
}

// 未实现的配方（工匠等）：静默丢弃，不扣神不扣材料。
func TestSynth1BUnknownRecipeIgnored(t *testing.T) {
	c, sock := synthTestEnv(t, 1)
	c.evState.Items[44021] = 5

	before := c.vSnapshot().Shen
	handleSynth1B(c, synthArgs(0xFFFF)) // 私服没有这个配方号

	if got := c.vSnapshot().Shen; got != before {
		t.Fatalf("未实现配方不应扣神：%d → %d", before, got)
	}
	if n := len(sock.snapshot()); n != 0 {
		t.Fatalf("未实现配方不应发帧，得到 %d 帧", n)
	}
}

// 短包（<2 字节）不应越界，也不应发帧。
func TestSynth1BShortPacketIgnored(t *testing.T) {
	c, sock := synthTestEnv(t, 1)
	handleSynth1B(c, []byte{0x66})
	if n := len(sock.snapshot()); n != 0 {
		t.Fatalf("短包不应发帧，得到 %d 帧", n)
	}
}

// 成功率边界：几率 = roll/5，`几率 < 富源` 才成功。
// 富源 19 时，roll 94 → 18 成功，roll 95 → 19 失败。
func TestSynth1BChanceBoundary(t *testing.T) {
	cases := []struct {
		roll int
		want uint16
	}{
		{94, 44157}, // 18 < 19
		{95, 0},     // 19 < 19 false
		{99, 0},     // 19
		{100, 0},    // 20
	}
	for _, tc := range cases {
		c, sock := synthTestEnv(t, tc.roll)
		c.evState.Items[44156] = 3
		handleSynth1B(c, synthArgs(0x0366))

		p := farmLastPayload(sock, cmdGather64)
		if len(p) != 9 {
			t.Fatalf("roll=%d: 0x64 载荷长度 %d", tc.roll, len(p))
		}
		if got := binary.LittleEndian.Uint16(p[0:2]); got != tc.want {
			t.Errorf("roll=%d（几率 %d）产物应为 %d，实际 %d", tc.roll, tc.roll/5, tc.want, got)
		}
	}
}

// 精几率配方：基准固定 8，roll 39 → 7 成功，roll 40 → 8 失败。
func TestSynth1BJingChanceBoundary(t *testing.T) {
	for _, tc := range []struct {
		roll int
		want uint16
	}{
		{39, 44015}, // 7 < 8
		{40, 0},     // 8 < 8 false
	} {
		c, sock := synthTestEnv(t, tc.roll)
		c.evState.Attrs["富源"] = 100 // 富源再高也不该影响精几率配方
		c.evState.Items[44008] = 3
		handleSynth1B(c, synthArgs(0x0346)) // 46 03 玄铁，精几率

		p := farmLastPayload(sock, cmdGather64)
		if got := binary.LittleEndian.Uint16(p[0:2]); got != tc.want {
			t.Errorf("roll=%d（几率 %d，基准 8）产物应为 %d，实际 %d", tc.roll, tc.roll/5, tc.want, got)
		}
	}
}

// 表里每条配方都要能识别，且材料恰好扣光时键被删除。
func TestSynth1BAllRecipes(t *testing.T) {
	for id, rc := range synthRecipes {
		c, sock := synthTestEnv(t, 1)
		for _, m := range rc.mats {
			c.evState.Items[int(m.id)] = m.n
		}

		handleSynth1B(c, synthArgs(id))

		for _, m := range rc.mats {
			if _, ok := c.evState.Items[int(m.id)]; ok {
				t.Errorf("配方 %04X（%s）：材料 %d 应恰好扣光并删键，仍剩 %d",
					id, rc.name, m.id, c.evState.Items[int(m.id)])
			}
		}
		p := farmLastPayload(sock, cmdGather64)
		if got := binary.LittleEndian.Uint16(p[0:2]); got != rc.prod {
			t.Errorf("配方 %04X（%s）：产物应为 %d，实际 %d", id, rc.name, rc.prod, got)
		}
		if p[3] != rc.skill.slot {
			t.Errorf("配方 %04X（%s）：槽位应为 %02X，实际 %02X", id, rc.name, rc.skill.slot, p[3])
		}
		if got := c.evState.Items[int(rc.prod)]; got != 1 {
			t.Errorf("配方 %04X（%s）：产物应入包 1 个，实际 %d", id, rc.name, got)
		}
	}
}
