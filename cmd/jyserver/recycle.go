package main

// 「交易之道」熟练度：卖东西给 NPC（私服叫「回收」）时增长。
//
// 关于规则来源，必须说清楚：**私服没有实现这一门**。
// 私服 `辅助.ecode:3033 变更技能等级和熟练度` 覆盖伐木/捕鱼/采矿等 11 门生活技能，
// 唯独没有交易之道；`jiaoyi`/`jiaoyiexp` 两个数据库列在私服里只有「读 DB → 下发」，
// 没有任何自增路径。老玩家传的「买清水卖回店小二」在私服源码里不存在。
// 所以这里的**增益公式是本服自定义**，全部走 config.ini，不冒充官服机制。
//
// 为什么要叫「回收」：私服 `窗口1程序集.ecode:8047` 里卖 NPC 就是 C→S 0x99 子命令 0x23，
// 载荷 `<u8 子命令><u32 物品ID><u8 状态><u8 数量>`。0x99 在本服已归飞天行空，
// 两个子命令靠首字节分流（见 feitian.go）。
//
// 私服回收只给 VIP 等级 > 4 的人折算金钱，普通人只删物品；本服统一给钱
// （否则「卖」这个动作没有收益，练熟练度也没有动机），价格取装备表价格。
//
// 交易之道的等级/熟练度存在 Attrs["交易之道"] / Attrs["交易之道熟练度"]，
// 登录时写进 0x1E 的「基本状态」第 17 组（jyproto.LifeSkillNames 最后一项「交易」）。
//
// 注意：1413/1358/1428 三份官服模板里，这一组的位置都**距包尾 556 字节**
// （17×6 基本状态区从 len-652 起，交易是最后一组，len-556）。
// 不能套 1199 旧布局的 offLifeSkill=0x1A4；物品区插记录会把中段整体推后，
// 只有「距包尾」不变，所以补丁必须按包尾定位。
//
// 尚未实现：熟练度变化后的即时刷新帧。私服用的是另一套 0x76 子格式
// （`0x76 BE <槽> 01 01 <u32 等级>`），槽号未确证，本服 0x76 又已被内功进度占用，
// 贸然照发有被误解析的风险。目前是**重登后生效**。

import (
	"encoding/binary"
	"fmt"
	"math"
	"sync/atomic"

	"jyserver/internal/jyevents"
)

const (
	recycleSub      = 0x23 // C→S 0x99 的子命令：回收（卖 NPC）
	recycleMoneyCap = 2000000000

	// 0x1E 新布局（1413/1358/1428）里「基本状态 17×6」从 len-652 起，
	// 交易之道是第 17 组，组头在 len-556。三份官服模板逐字节核对过。
	tradeLifeSkillTailOff = 556

	// 读书识字是「基本状态」第 16 组，紧挨在交易之道之前：len-562..len-556。
	// 客户端 0x1E 解析把这组写进角色 +0x5E（等级 u16）/+0x160（熟练度 u32）
	// （见 _re/out/1e_parse_u8.txt），属性栏与消点列表的「讀書識字」固定行就读它。
	readLifeSkillTailOff = 562
)

// handleRecycle23 处理 C→S 0x99 23：卖物品给 NPC 并涨交易之道熟练度。
func handleRecycle23(c *Conn, args []byte) {
	if !cfg.RecycleEnabled || len(args) < 7 || args[0] != recycleSub {
		return
	}
	itemID := binary.LittleEndian.Uint32(args[1:5])
	count := int(args[6])
	if itemID == 0 || itemID > 0xFFFF || count <= 0 || count > 255 {
		return
	}
	if setup.tables == nil || setup.tables.Equipment == nil {
		return
	}
	eq := setup.tables.Equipment[itemID]
	if eq == nil || eq.Trade == 0 {
		c.sendSysText("此物品不能回收。")
		return
	}

	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	have := c.evState.Items[int(itemID)]
	if have < count {
		c.mu.Unlock()
		c.sendSysText("物品不足。")
		return
	}
	if !c.moneyInit {
		c.moneyNow = int(setup.money)
		c.moneyInit = true
	}

	// 定价：装备表价格 × 数量，与私服 查询物品价格 同源。
	price := int(eq.Price) * count
	if c.moneyNow < 0 {
		c.moneyNow = 0
	}
	money := c.moneyNow + price
	if money > recycleMoneyCap {
		money = recycleMoneyCap
	}
	// 实际到账按封顶后的差额算，避免钱已满时还报一个负数。
	price = money - c.moneyNow

	c.evState.Items[int(itemID)] -= count
	left := c.evState.Items[int(itemID)]
	if left <= 0 {
		delete(c.evState.Items, int(itemID))
	}
	c.moneyNow = money
	c.evState.Attrs["金钱"] = money

	// 熟练度：悟性 × 倍率 × 件数。悟性取存档七维，缺字段时按 20 兜底。
	wit := effectiveAttr(c.evState, "悟性")
	if wit <= 0 {
		wit = 20
	}
	gain := wit * cfg.TradeSkillExpMul * count
	if gain < 0 {
		gain = 0
	}
	if gain > math.MaxInt32 {
		gain = math.MaxInt32
	}
	levelBefore := c.evState.Attrs[attrTradeSkillLevel]
	levelAfter, expAfter := tradeSkillAdd(levelBefore, c.evState.Attrs[attrTradeSkillExp], gain)
	c.evState.Attrs[attrTradeSkillLevel] = levelAfter
	c.evState.Attrs[attrTradeSkillExp] = expAfter
	c.mu.Unlock()

	// 增量落盘：物品 / 金钱 / 技能三个域各写各的。
	c.saveItem(int(itemID), left)
	c.saveAttr("金钱", money)
	c.saveAttrs(map[string]int{
		attrTradeSkillLevel: levelAfter,
		attrTradeSkillExp:   expAfter,
	})

	// 帧序照私服回收：先刷金钱 → 再提示 → 最后删物品。
	if err := c.sendAttrRefresh(map[string]int{"金钱": money}); err != nil {
		c.log.Errorf("[#%d] 回收后刷新金钱失败: %v", c.id, err)
	}

	if levelAfter > levelBefore {
		c.sendSysText(fmtSprintf("回收 %d 件，得到 %d 两，交易之道升至 %d 级。",
			count, price, levelAfter))
	} else {
		c.sendSysText(fmtSprintf("回收 %d 件，得到 %d 两。", count, price))
	}

	// 客户端背包里把卖掉的物品移走：私服 删除物品 发的就是这一帧。
	// 原型 `F4 44 0A 0B <u32 id><u8 耐久><u8 1>`，耐久同样取装备表，不采信上行字节。
	dura := c.itemDurability(uint32(itemID))
	remove := make([]byte, 6)
	binary.LittleEndian.PutUint16(remove[0:2], uint16(itemID))
	remove[4] = dura
	remove[5] = 1
	for i := 0; i < count; i++ {
		if err := c.send(cmdUseItem0B, remove); err != nil {
			c.log.Errorf("[#%d] 回收后移除物品帧发送失败: %v", c.id, err)
			break
		}
	}

	c.log.Infof("[#%d] 回收物品 %d×%d：+%d 两，交易之道 %d→%d 级（熟练度 %d，+%d）",
		c.id, itemID, count, price, levelBefore, levelAfter, expAfter, gain)
}

const (
	attrTradeSkillLevel = "交易之道"
	attrTradeSkillExp   = "交易之道熟练度"
)

// tradeSkillNeed 返回从 level 升到 level+1 所需熟练度。
//
// 本服自定义：need(L) = L² × trade_skill_need_base。
// 私服生活技能查的是一张等级阈值表（`_Lib0Cmd27(等级+1, 2)`），
// 那张表的来源没确证，所以这里用可配置的二次曲线，不冒充私服/官服公式。
func tradeSkillNeed(nextLevel int) int {
	if nextLevel <= 1 {
		nextLevel = 1
	}
	base := cfg.TradeSkillNeedBase
	if base <= 0 {
		base = 10
	}
	n := nextLevel
	if n > 100000 {
		return math.MaxInt32
	}
	v := n * n * base
	if v < 0 || v > math.MaxInt32 {
		return math.MaxInt32
	}
	return v
}

// tradeSkillAdd 把 gain 点熟练度加到当前等级/熟练度上，返回结算后的等级与余量。
func tradeSkillAdd(level, exp, gain int) (int, int) {
	maxLevel := cfg.TradeSkillMaxLevel
	if maxLevel <= 0 {
		maxLevel = 100
	}
	if level < 0 {
		level = 0
	}
	if exp < 0 {
		exp = 0
	}
	if level >= maxLevel {
		return maxLevel, 0
	}
	if gain > math.MaxInt32-exp {
		exp = math.MaxInt32
	} else {
		exp += gain
	}
	for level < maxLevel {
		need := tradeSkillNeed(level + 1)
		if exp < need {
			break
		}
		exp -= need
		level++
	}
	if level >= maxLevel {
		return maxLevel, 0
	}
	return level, exp
}

// patchCharDataTradeSkill 把交易之道的等级/熟练度写进 0x1E 的「基本状态」第 17 组。
//
// 必须在 patchCharDataMarks / patchCharDataItemEquip **之后**调用：
// 标记记录是从 0x7 处插入的，每插一条中段整体后移 5 字节；
// 这一组按距包尾定位，所以插入后仍然落在正确位置。
func patchCharDataTradeSkill(payload []byte, st *jyevents.State) ([]byte, error) {
	if st == nil || len(st.Attrs) == 0 {
		return payload, nil
	}
	level, exp := st.Attrs[attrTradeSkillLevel], st.Attrs[attrTradeSkillExp]
	if level <= 0 && exp <= 0 {
		return payload, nil
	}
	off := len(payload) - tradeLifeSkillTailOff
	if off < 0 || off+6 > len(payload) {
		// 模板变了就跳过这一项，绝不能让登录因为展示字段失败。
		return payload, nil
	}
	out := append([]byte(nil), payload...)
	binary.LittleEndian.PutUint16(out[off:off+2], uint16(clampTrade(level, 0, 0xFFFF)))
	binary.LittleEndian.PutUint32(out[off+2:off+6], uint32(clampTrade(exp, 0, math.MaxInt32)))
	return out, nil
}

func clampTrade(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// patchCharDataReadSkill 把读书识字（存档键 8017）的等级/熟练度写进 0x1E 的
// 「基本状态」第 16 组（len-562）。客户端 0x1E 解析会把它落到角色 +0x5E/+0x160，
// 属性栏和消点窗口右侧列表的「讀書識字」行只读这两个字段。
//
// 同样必须在物品区插入（patchCharDataMarks 等）之后调用：按距包尾定位，
// 中段物品区变长时这一组整体后移，距尾不变。
func patchCharDataReadSkill(payload []byte, st *jyevents.State) ([]byte, error) {
	if st == nil || len(st.Skills) == 0 {
		return payload, nil
	}
	level := st.Skills[readSkillID]
	exp := st.Attrs[skillExpKey(readSkillID)]
	if level <= 0 && exp <= 0 {
		return payload, nil
	}
	off := len(payload) - readLifeSkillTailOff
	if off < 0 || off+6 > len(payload) {
		// 模板变了就跳过这一项，绝不能让登录因为展示字段失败。
		return payload, nil
	}
	out := append([]byte(nil), payload...)
	binary.LittleEndian.PutUint16(out[off:off+2], uint16(clampTrade(level, 0, 0xFFFF)))
	binary.LittleEndian.PutUint32(out[off+2:off+6], uint32(clampTrade(exp, 0, math.MaxInt32)))
	return out, nil
}

// fmtSprintf 只是把 fmt.Sprintf 收在一个地方，避免上面那句长消息反复折行。
func fmtSprintf(format string, args ...interface{}) string {
	return fmt.Sprintf(format, args...)
}

// ── 商店卖出（官服真帧 C→S 0x32）──────────────────────────────────────────
//
// 2026-12-10 官服抓包定案（shopsell_official_20261210.pcapng，两次卖出）：
//
//	C→S 0x32  N×<u32 物品id><u8 耐久><u32 卖出价>   ← 把 0x1B 卖出页条目原样回传
//	S→C 0x89  02                                   场景标记
//	S→C 0x34  N×<u8 01><u32 id><u8 耐久><u32 seq>   删物品（seq 递增）
//	S→C 0x7B  <u16 0xAC><u32 0><u16 0xAD><u32 增量> 金钱/收益刷新
//	C→S 0x0A 空 / 0x2B 空                          客户端确认
//	S→C 0x0A 空
//	S→C 0x1B  刷新后的卖出页背包列表
//
// 关键：0x32 曾在本服被误列进 noisyCmds（当心跳静默吞掉），客户端点了「卖出」
// 却拿不到任何应答，表现成界面卡住。0x32 与 0x99 23（私服回收）是两套协议，
// 官服客户端走前者；本服两套都收，互不干扰。
//
// 卖出价直接取客户端回传的 0x1B 条目（= 装备表价格 × 60%），与卖出页显示一致，
// 不采信客户端可能伪造的价格时以装备表为准。交易之道熟练度沿用卖 NPC 的规则。

// sellLine 是 C→S 0x32 里的一条物品记录。
type sellLine struct {
	ItemID uint32
	Dura   byte
	Price  uint32
}

// parseSell32 解析卖出请求：N×9 字节 <u32 id><u8 耐久><u32 价>。
func parseSell32(args []byte) []sellLine {
	var out []sellLine
	for i := 0; i+9 <= len(args); i += 9 {
		id := binary.LittleEndian.Uint32(args[i : i+4])
		if id == 0 || id > 0xFFFF {
			continue
		}
		out = append(out, sellLine{
			ItemID: id,
			Dura:   args[i+4],
			Price:  binary.LittleEndian.Uint32(args[i+5 : i+9]),
		})
	}
	return out
}

// sellSeq 是 0x34 删物品帧的递增序号；官服样本 0x30C0D/0x30C0F 一类的单调计数。
var sellSeq uint32 = 0x30C00

// handleSell32 处理 C→S 0x32 —— 商店卖出页点「卖出」。
func handleSell32(c *Conn, args []byte) {
	lines := parseSell32(args)
	if len(lines) == 0 {
		return
	}

	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	if !c.moneyInit {
		c.moneyNow = int(setup.money)
		c.moneyInit = true
	}
	// 先全量校验：任何一件不存在/不可交易/数量不足就整单拒绝，避免部分扣。
	for _, ln := range lines {
		eq := setup.tables.Equipment[ln.ItemID]
		if eq == nil || eq.Trade == 0 || c.evState.Items[int(ln.ItemID)] <= 0 {
			c.mu.Unlock()
			c.sendSysText("此物品不可卖出或数量不足。")
			return
		}
	}

	// 定价以装备表卖出价为准（客户端回传价应与之一致，不一致也不采信）。
	price := 0
	for _, ln := range lines {
		price += int(loginItemSellPrice(ln.ItemID))
	}
	money := c.moneyNow + price
	if money < 0 {
		money = 0
	}
	if money > recycleMoneyCap {
		money = recycleMoneyCap
	}
	price = money - c.moneyNow

	// 熟练度：沿用卖 NPC 规则，悟性 × 倍率 × 件数。
	wit := effectiveAttr(c.evState, "悟性")
	if wit <= 0 {
		wit = 20
	}
	gain := wit * cfg.TradeSkillExpMul * len(lines)
	if gain < 0 {
		gain = 0
	}
	if gain > math.MaxInt32 {
		gain = math.MaxInt32
	}
	levelBefore := c.evState.Attrs[attrTradeSkillLevel]
	levelAfter, expAfter := tradeSkillAdd(levelBefore, c.evState.Attrs[attrTradeSkillExp], gain)

	// 一次性提交：扣物品 / 加钱 / 涨熟练度。
	var del []sellLine
	for _, ln := range lines {
		if c.evState.Items[int(ln.ItemID)]--; c.evState.Items[int(ln.ItemID)] <= 0 {
			delete(c.evState.Items, int(ln.ItemID))
		}
		del = append(del, ln)
	}
	c.moneyNow = money
	c.evState.Attrs["金钱"] = money
	c.evState.Attrs[attrTradeSkillLevel] = levelAfter
	c.evState.Attrs[attrTradeSkillExp] = expAfter
	c.mu.Unlock()

	// 落盘：物品 / 金钱 / 技能三个域。
	changed := make(map[int]int, len(lines))
	for _, ln := range lines {
		changed[int(ln.ItemID)] = c.evState.Items[int(ln.ItemID)]
	}
	c.saveItems(changed)
	c.saveAttr("金钱", money)
	c.saveAttrs(map[string]int{
		attrTradeSkillLevel: levelAfter,
		attrTradeSkillExp:   expAfter,
	})

	// 应答帧序照官服：0x89 02 → 0x34 删物品 → 0x7B 收益 → 0x1B 刷新卖出页。
	_ = c.send(cmdSceneMark, []byte{0x02})

	delPay := make([]byte, 0, 10*len(del))
	for _, ln := range del {
		seq := atomic.AddUint32(&sellSeq, 2)
		rec := make([]byte, 10)
		rec[0] = 0x01
		binary.LittleEndian.PutUint32(rec[1:5], ln.ItemID)
		rec[5] = ln.Dura
		binary.LittleEndian.PutUint32(rec[6:10], seq)
		delPay = append(delPay, rec...)
	}
	if err := c.send(cmdItemDel34, delPay); err != nil {
		c.log.Errorf("[#%d] 卖出删物品帧 0x34 发送失败: %v", c.id, err)
	}

	// 0x7B：官服样本是两条 <u16 id><u32 值>（无 flag，6 字节/条）：
	//   AC 01 00 00 00 00  AD 01 05 00 00 00
	// 与本服 buildAttrAck7B 的 u8 id+u8 flag 不同，这里直接按官服字节构造。
	ack7B := make([]byte, 12)
	binary.LittleEndian.PutUint16(ack7B[0:2], 0x01AC)
	binary.LittleEndian.PutUint32(ack7B[2:6], 0)
	binary.LittleEndian.PutUint16(ack7B[6:8], 0x01AD)
	binary.LittleEndian.PutUint32(ack7B[8:12], uint32(price))
	if err := c.send(cmdAttr7B, ack7B); err != nil {
		c.log.Errorf("[#%d] 卖出收益帧 0x7B 发送失败: %v", c.id, err)
	}

	// 卖出页刷新：客户端确认后服务端重发带物品的 0x1B。
	c.sendShopSellList1B()

	if levelAfter > levelBefore {
		c.sendSysText(fmtSprintf("卖出 %d 件，得到 %d 两，交易之道升至 %d 级。",
			len(lines), price, levelAfter))
	} else {
		c.sendSysText(fmtSprintf("卖出 %d 件，得到 %d 两。", len(lines), price))
	}
	c.log.Infof("[#%d] 卖出 %d 件：+%d 两，交易之道 %d→%d 级（+%d 熟练度）",
		c.id, len(lines), price, levelBefore, levelAfter, gain)
}
