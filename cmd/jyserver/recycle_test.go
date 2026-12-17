package main

// 「回收（卖 NPC）→ 交易之道熟练度」回归。
//
// 私服没有实现交易之道自增，所以这里测的是本服自定义规则：
//   - 卖出的件数从背包账本扣掉，钱按装备表价格加；
//   - 熟练度 = 悟性 × 配置倍率 × 件数，达到阈值就升级；
//   - 不可交易 / 数量不足必须原样拒绝，不能扣物品也不能给钱；
//   - 登录 0x1E 的第 17 组生活技能槽要能写到交易之道。

import (
	"bytes"
	"encoding/binary"
	"testing"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
)

func recycleTestEnv(t *testing.T) (*Conn, *captureSock) {
	t.Helper()
	oldCfg, oldTables, oldStore := cfg, setup.tables, setup.store
	cfg = defaultServerConfig()
	cfg.RecycleEnabled = true
	cfg.TradeSkillExpMul = 1
	cfg.TradeSkillNeedBase = 10
	cfg.TradeSkillMaxLevel = 100
	setup.store = nil
	setup.tables = &jydata.Tables{Equipment: map[uint32]*jydata.Equipment{
		44201: {ItemID: 44201, Name: "稻米", Durability: 200, Price: 100, Trade: 1},
		99999: {ItemID: 99999, Name: "绑定物", Durability: 1, Price: 500, Trade: 0},
	}}
	t.Cleanup(func() {
		cfg, setup.tables, setup.store = oldCfg, oldTables, oldStore
	})

	sock := &captureSock{}
	c := &Conn{id: 1, log: &Logger{}, sock: sock, account: 1}
	c.evState = jyevents.NewState()
	c.evState.Attrs["悟性"] = 20
	c.evState.Attrs["金钱"] = 1000
	c.evState.Items[44201] = 3
	c.moneyNow = 1000
	c.moneyInit = true
	return c, sock
}

func recycleArgs(itemID uint32, dura, count byte) []byte {
	b := make([]byte, 7)
	b[0] = recycleSub
	binary.LittleEndian.PutUint32(b[1:5], itemID)
	b[5] = dura
	b[6] = count
	return b
}

// TestRecycle23SellsAndGainsTradeSkill 卖 2 件：扣账、加钱、涨熟练度、发移除帧。
func TestRecycle23SellsAndGainsTradeSkill(t *testing.T) {
	c, sock := recycleTestEnv(t)
	// 压到 4 点悟性，2 件只涨 8 点，不触发升级，方便单独核对「按件数累加」。
	c.evState.Attrs["悟性"] = 4

	handleRecycle23(c, recycleArgs(44201, 200, 2))

	if got := c.evState.Items[44201]; got != 1 {
		t.Fatalf("背包剩余 %d 件，期望 1", got)
	}
	if c.moneyNow != 1200 {
		t.Fatalf("金钱 %d，期望 1200", c.moneyNow)
	}
	if got := c.evState.Attrs[attrTradeSkillExp]; got != 8 {
		t.Fatalf("交易之道熟练度 %d，期望 8（悟性4 × 2件）", got)
	}
	if got := c.evState.Attrs[attrTradeSkillLevel]; got != 0 {
		t.Fatalf("交易之道等级 %d，期望 0", got)
	}

	remove := framesByCmd(sock, cmdUseItem0B)
	if len(remove) != 2 {
		t.Fatalf("应发 2 帧移除物品，实际 %d 帧", len(remove))
	}
	for i, p := range remove {
		if len(p) != 6 {
			t.Fatalf("第 %d 帧长度 %d，期望 6", i, len(p))
		}
		if got := binary.LittleEndian.Uint16(p[0:2]); got != 44201 {
			t.Fatalf("第 %d 帧物品 ID = %d，期望 44201", i, got)
		}
		if p[4] != 200 || p[5] != 1 {
			t.Fatalf("第 %d 帧耐久/数量 = %d/%d，期望 200/1", i, p[4], p[5])
		}
	}
	if got := len(framesByCmd(sock, 0x7B)); got != 1 {
		t.Fatalf("应发 1 帧金钱刷新 0x7B，实际 %d 帧", got)
	}
	// 私服回收的帧序：金钱 → 左上通知 → 删物品。
	if len(sock.frames) < 4 || sock.frames[0][3] != 0x7B || sock.frames[1][3] != 0x1A ||
		sock.frames[2][3] != cmdUseItem0B || sock.frames[3][3] != cmdUseItem0B {
		t.Fatalf("回收帧序不对：%+v", sock.frames)
	}
	for _, p := range framesByCmd(sock, 0x1A) {
		if bytes.Contains(p, []byte("%!")) {
			t.Fatalf("系统文本里有格式化错误：%q", p)
		}
	}
}

// TestRecycle23LevelsUp 熟练度达到阈值后升级并保留余量。
func TestRecycle23LevelsUp(t *testing.T) {
	c, _ := recycleTestEnv(t)
	c.evState.Items[44201] = 1

	// 悟性 20、1 件 = 20 点；1→2 级需要 10 点，余 10 点。
	handleRecycle23(c, recycleArgs(44201, 200, 1))

	if got := c.evState.Attrs[attrTradeSkillLevel]; got != 1 {
		t.Fatalf("交易之道等级 %d，期望 1", got)
	}
	if got := c.evState.Attrs[attrTradeSkillExp]; got != 10 {
		t.Fatalf("升级后余量 %d，期望 10", got)
	}
}

// TestRecycle23RejectsUntradable 绑定物不能回收，账本与金钱都不动。
func TestRecycle23RejectsUntradable(t *testing.T) {
	c, sock := recycleTestEnv(t)
	c.evState.Items[99999] = 1

	handleRecycle23(c, recycleArgs(99999, 1, 1))

	if got := c.evState.Items[99999]; got != 1 {
		t.Fatalf("绑定物被扣掉了：%d", got)
	}
	if c.moneyNow != 1000 {
		t.Fatalf("拒绝回收却加了钱：%d", c.moneyNow)
	}
	if got := len(framesByCmd(sock, cmdUseItem0B)); got != 0 {
		t.Fatalf("拒绝回收却发了移除帧：%d", got)
	}
}

// TestRecycle23RejectsShortage 数量不足不能扣一部分。
func TestRecycle23RejectsShortage(t *testing.T) {
	c, sock := recycleTestEnv(t)
	c.evState.Items[44201] = 1

	handleRecycle23(c, recycleArgs(44201, 200, 2))

	if got := c.evState.Items[44201]; got != 1 {
		t.Fatalf("数量不足却扣了物品：%d", got)
	}
	if c.moneyNow != 1000 {
		t.Fatalf("数量不足却加了钱：%d", c.moneyNow)
	}
	if got := len(framesByCmd(sock, cmdUseItem0B)); got != 0 {
		t.Fatalf("数量不足却发了移除帧：%d", got)
	}
}

// TestRecycle23Disabled 总开关关闭时完全不处理。
func TestRecycle23Disabled(t *testing.T) {
	c, sock := recycleTestEnv(t)
	cfg.RecycleEnabled = false

	handleRecycle23(c, recycleArgs(44201, 200, 1))

	if got := c.evState.Items[44201]; got != 3 {
		t.Fatalf("关闭回收却扣了物品：%d", got)
	}
	if len(sock.frames) != 0 {
		t.Fatalf("关闭回收却发了 %d 帧", len(sock.frames))
	}
}

// TestApplyConfigRecycle 回收/交易之道配置项能覆盖默认值，非法值不破坏默认。
func TestApplyConfigRecycle(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()

	applyConfig([]byte(`
[recycle]
recycle_enabled=0
trade_skill_exp_mul=3
trade_skill_need_base=25
trade_skill_max_level=80
`))
	if cfg.RecycleEnabled {
		t.Fatal("recycle_enabled=0 未生效")
	}
	if cfg.TradeSkillExpMul != 3 || cfg.TradeSkillNeedBase != 25 || cfg.TradeSkillMaxLevel != 80 {
		t.Fatalf("配置未生效：%+v", cfg)
	}

	cfg = defaultServerConfig()
	applyConfig([]byte(`
trade_skill_exp_mul=abc
trade_skill_need_base=0
trade_skill_max_level=-1
`))
	if cfg.TradeSkillExpMul != 1 || cfg.TradeSkillNeedBase != 10 || cfg.TradeSkillMaxLevel != 100 {
		t.Fatalf("非法值改坏了默认：%+v", cfg)
	}
}

// TestTradeSkillAdd 纯函数：升级、余量、封顶。
func TestTradeSkillAdd(t *testing.T) {
	old := cfg.TradeSkillNeedBase
	cfg.TradeSkillNeedBase = 10
	defer func() { cfg.TradeSkillNeedBase = old }()

	if lv, exp := tradeSkillAdd(0, 0, 10); lv != 1 || exp != 0 {
		t.Fatalf("10 点应升到 1 级余 0，得到 %d/%d", lv, exp)
	}
	if lv, exp := tradeSkillAdd(0, 0, 25); lv != 1 || exp != 15 {
		t.Fatalf("25 点应升到 1 级余 15，得到 %d/%d", lv, exp)
	}
	if lv, exp := tradeSkillAdd(99, 0, 1000000000); lv != 100 || exp != 0 {
		t.Fatalf("应封顶 100 级余 0，得到 %d/%d", lv, exp)
	}
}

// TestPatchCharDataTradeSkill 登录包第 17 组生活技能槽写入。
func TestPatchCharDataTradeSkill(t *testing.T) {
	payload := jyproto.CharTemplateNew()
	if len(payload) != 1413 {
		t.Fatalf("模板长度 %d，期望 1413", len(payload))
	}
	// 锚点：17 组基本状态之后紧跟 0x0A 分隔符。三份官服模板都在 len-550 命中。
	if got := payload[len(payload)-tradeLifeSkillTailOff+6]; got != 0x0A {
		t.Fatalf("交易之道组后的分隔符 = 0x%02X，期望 0x0A（尾偏移 %d 可能错了）",
			got, tradeLifeSkillTailOff)
	}
	// 模拟标记插入：物品区每条记录 5 字节，插入 2 条后全包 +10。
	// 这一组必须按距包尾定位，所以插入后偏移也跟着后移。
	inserted := make([]byte, len(payload)+10)
	copy(inserted, payload[:charItemSlotStart])
	copy(inserted[charItemSlotStart+10:], payload[charItemSlotStart:])
	payload = inserted

	st := jyevents.NewState()
	st.Attrs[attrTradeSkillLevel] = 7
	st.Attrs[attrTradeSkillExp] = 1234

	out, err := patchCharDataTradeSkill(payload, st)
	if err != nil {
		t.Fatalf("写入交易之道失败: %v", err)
	}
	off := len(out) - tradeLifeSkillTailOff
	if got := binary.LittleEndian.Uint16(out[off : off+2]); got != 7 {
		t.Fatalf("等级 = %d，期望 7", got)
	}
	if got := binary.LittleEndian.Uint32(out[off+2 : off+6]); got != 1234 {
		t.Fatalf("熟练度 = %d，期望 1234", got)
	}
}

// TestPatchCharDataReadSkillSkipsEmpty 没有读书识字数据时不动包。
func TestPatchCharDataReadSkillSkipsEmpty(t *testing.T) {
	payload := jyproto.CharTemplateNew()
	out, err := patchCharDataReadSkill(payload, jyevents.NewState())
	if err != nil {
		t.Fatalf("空数据不应报错: %v", err)
	}
	if len(out) != len(payload) {
		t.Fatalf("空数据改了包长：%d → %d", len(payload), len(out))
	}
}

// TestPatchCharDataReadSkill 登录包基本状态第 16 组写入（len-562，紧挨交易之道前）。
func TestPatchCharDataReadSkill(t *testing.T) {
	payload := jyproto.CharTemplateNew()
	if len(payload) != 1413 {
		t.Fatalf("模板长度 %d，期望 1413", len(payload))
	}
	// 三个已知基本状态分组：第 17 组交易在 len-556，组后 len-550 是 0x0A；
	// 第 16 组读书识字应紧挨其前，且模板里为 0。
	if got := payload[len(payload)-readLifeSkillTailOff : len(payload)-readLifeSkillTailOff+6]; !bytes.Equal(got, []byte{0, 0, 0, 0, 0, 0}) {
		t.Fatalf("模板第 16 组应为全 0，实际 % X", got)
	}
	if payload[len(payload)-readLifeSkillTailOff+6] != payload[len(payload)-tradeLifeSkillTailOff] {
		t.Fatal("第 16 组与第 17 组位置不连续，尾偏移可能错了")
	}

	// 模拟标记插入：物品区每条记录 5 字节，插入 2 条后全包 +10，仍须按距尾定位。
	inserted := make([]byte, len(payload)+10)
	copy(inserted, payload[:charItemSlotStart])
	copy(inserted[charItemSlotStart+10:], payload[charItemSlotStart:])
	payload = inserted

	st := jyevents.NewState()
	st.Skills[readSkillID] = 22
	st.Attrs[skillExpKey(readSkillID)] = 2521

	out, err := patchCharDataReadSkill(payload, st)
	if err != nil {
		t.Fatalf("写入读书识字失败: %v", err)
	}
	off := len(out) - readLifeSkillTailOff
	if got := binary.LittleEndian.Uint16(out[off : off+2]); got != 22 {
		t.Fatalf("等级 = %d，期望 22", got)
	}
	if got := binary.LittleEndian.Uint32(out[off+2 : off+6]); got != 2521 {
		t.Fatalf("熟练度 = %d，期望 2521", got)
	}
}

// TestPatchCharDataTradeSkillSkipsEmpty 没有交易之道数据时不动包。
func TestPatchCharDataTradeSkillSkipsEmpty(t *testing.T) {
	payload := jyproto.CharTemplateNew()
	out, err := patchCharDataTradeSkill(payload, jyevents.NewState())
	if err != nil {
		t.Fatalf("空数据不应报错: %v", err)
	}
	if len(out) != len(payload) {
		t.Fatalf("空数据改了包长：%d → %d", len(payload), len(out))
	}
}
