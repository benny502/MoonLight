package main

// 客栈休息：C→S 0x57 三步握手。
//
// 2026-11-28 21:49 真服抓包（_re/jyserver-go/cap_drug.log）定案：
// 住店不是「服务端推一段过场动画」，而是客户端发 0x57、服务端按步回包，
// 那 15 秒黑幕是客户端自己放的，服务端只管应答。原文（已解出明文）：
//
//	C→S 0x57 03 04 00 00 00 D5     询价
//	S→C 0x8B 01 00 00 00           «要休息吗 / 要花银两»
//	C→S 0x57 01 09 00 00 00 82     确认住店
//	S→C 0x5F 01 01 <u32 房钱>      «开始过夜»
//	--- 客户端黑幕 15 秒（纯客户端动画，服务端不参与）---
//	C→S 0x57 02 0D 00 00 00 0E     过场结束，请求结算
//	S→C 0x7B 16/18/1B              精 / 气 / 当前内力 补满
//	S→C 0x5F 02 01 <u32 余额>      «过夜结束»
//	S→C 0x7B 34 01 64… / 36 01 64… 饱食 = 100、饮水 = 100
//
// 0x57 的 6 字节参数里只有第 1 字节有语义（03/01/02 = 询价/开始/结算）。
// 后 5 字节每次都不一样：真服三帧是 04 0000 00 D5 / 09 …82 / 0D …0E，
// 我们抓到的客户端是 05 00 0000 73 —— 服务端从不当它有含义，这里也只认第 1 字节。
//
// 注：0x5F 的两个 u32 语义仍未定（真服样本 879459 / 98318875，与房钱量级不符，
// 更像客户端用来滚动显示的数字），这里按「房钱 → 付完后的余额」发，仅为显示。

import (
	"encoding/binary"
	"fmt"

	"jyserver/internal/jyevents"
)

const (
	cmdRestReq57   = 0x57 // C→S 客栈/服务请求
	cmdRestAsk8B   = 0x8B // S→C «要休息吗»
	cmdRestNight5F = 0x5F // S→C «过夜开始 / 结束»

	restStepAsk      = 0x03 // 商人附近（询价）
	restStepBegin    = 0x01 // 确认住店
	restStepEnd      = 0x02 // 过场结束，结算
	restStepSleepBag = 0x06 // 睡袋（对应服务端脚本 RestAction act=6）

	sleepBagItemID      = 48014
	sleepBagUsesAttr    = "物品使用次数_48014"
	sleepBagDefaultUses = 30
)

// 休息类型：0x57 02 结算时据此区分客栈（收房钱）与睡袋（不收费）。
const (
	restKindNone = iota
	restKindInn
	restKindSleepBag
)

// sleepBagMaxUses 取睡袋的初始使用次数：装备数据.csv 的耐久列（睡袋 = 30）。
func sleepBagMaxUses() int {
	if setup.tables != nil {
		if eq := setup.tables.Equipment[sleepBagItemID]; eq != nil && eq.Durability > 0 {
			return int(eq.Durability)
		}
	}
	return sleepBagDefaultUses
}

// sleepBagUsesFromAttrs 从属性账本里取睡袋剩余次数；未用过（键不存在或 0）退回满次数。
func sleepBagUsesFromAttrs(attrs map[string]int) int {
	left := attrs[sleepBagUsesAttr]
	if left <= 0 {
		return sleepBagMaxUses()
	}
	return left
}

// sleepBagRemainingUses 取睡袋剩余使用次数（调用方不得持有 c.mu）。
func (c *Conn) sleepBagRemainingUses() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sleepBagRemainingUsesLocked()
}

// sleepBagRemainingUsesLocked 取睡袋剩余使用次数（调用方必须持有 c.mu）。
func (c *Conn) sleepBagRemainingUsesLocked() int {
	if c.evState == nil {
		return sleepBagMaxUses()
	}
	return sleepBagUsesFromAttrs(c.evState.Attrs)
}

// itemDurability 返回某个物品要下发给客户端的耐久字节。
// 睡袋用持久化的剩余使用次数，其余物品仍取装备表/药品表。
func (c *Conn) itemDurability(id uint32) byte {
	if id != sleepBagItemID {
		return loginItemDurability(id)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return clampByte(c.sleepBagRemainingUsesLocked())
}

// itemDurabilityLocked 与 itemDurability 相同，供已经持有 c.mu 的调用方使用。
func (c *Conn) itemDurabilityLocked(id uint32) byte {
	if id != sleepBagItemID {
		return loginItemDurability(id)
	}
	return clampByte(c.sleepBagRemainingUsesLocked())
}

// tryUseSleepBag 原子地校验背包有睡袋并扣 1 次使用次数。
// 次数耗尽时把背包里的睡袋删掉 1 个（账本数量-1），返回 depleted=true。
func (c *Conn) tryUseSleepBag() (left int, depleted, ok bool) {
	max := sleepBagMaxUses()
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	if c.evState.Items[sleepBagItemID] <= 0 {
		c.mu.Unlock()
		return 0, false, false
	}
	left = c.evState.Attrs[sleepBagUsesAttr]
	if left <= 0 {
		left = max
	}
	left--
	depleted = left <= 0
	itemLeft := c.evState.Items[sleepBagItemID]
	if depleted {
		delete(c.evState.Attrs, sleepBagUsesAttr)
		itemLeft--
		if itemLeft <= 0 {
			delete(c.evState.Items, sleepBagItemID)
			itemLeft = 0
		} else {
			c.evState.Items[sleepBagItemID] = itemLeft
		}
	} else {
		c.evState.Attrs[sleepBagUsesAttr] = left
	}
	c.mu.Unlock()

	if depleted {
		c.saveItem(sleepBagItemID, itemLeft)
		// 通用属性不支持 Delete，落 0；读取时 <=0 视为下一只睡袋重新满次数。
		c.saveAttr(sleepBagUsesAttr, 0)
	} else {
		c.saveAttr(sleepBagUsesAttr, left)
	}
	return left, depleted, true
}

// restStage5F 组一条 0x5F：<u8 阶段><u8 0x01><u32 金额>。
func restStage5F(stage byte, money int) []byte {
	b := make([]byte, 6)
	b[0] = stage
	b[1] = 0x01
	binary.LittleEndian.PutUint32(b[2:], uint32(int32(money)))
	return b
}

// handleRest57 处理 C→S 0x57 —— 客栈住店的三步请求。
func handleRest57(c *Conn, args []byte) {
	if len(args) < 1 {
		c.log.Debugf("[#%d] 0x57 空包，忽略", c.id)
		return
	}
	switch args[0] {
	case restStepAsk:
		c.restAsk()
	case restStepBegin:
		c.restBegin()
	case restStepSleepBag:
		c.restSleepBag()
	case restStepEnd:
		c.restSettle()
	default:
		// 不当成询价兜底：0x57 大概是个通用的「NPC 服务请求」，
		// 未知步骤乱回 0x8B 会让客户端弹错误的对话框，只记日志。
		c.log.Debugf("[#%d] 0x57 未知步骤 %02X（%d 字节），忽略", c.id, args[0], len(args))
	}
}

// restAsk 第一步：回 0x8B，客户端据此弹出「要住店吗」。
func (c *Conn) restAsk() {
	c.log.Infof("[#%d] 客栈询价：房钱 %d，现有 %d", c.id, cfg.RestFee, c.curMoney())
	_ = c.send(cmdRestAsk8B, []byte{0x01, 0x00, 0x00, 0x00})
}

// restBegin 第二步：回 0x5F 01，客户端据此放黑幕过场。
func (c *Conn) restBegin() {
	c.setRestKind(restKindInn)
	c.log.Infof("[#%d] 客栈开始过夜（房钱 %d）", c.id, cfg.RestFee)
	_ = c.send(cmdRestNight5F, restStage5F(1, cfg.RestFee))
}

func (c *Conn) setRestKind(kind int) {
	c.mu.Lock()
	c.restKind = kind
	c.mu.Unlock()
}

// takeRestKind 取走当前休息类型并清零；没有经过开始步骤时默认按客栈处理。
func (c *Conn) takeRestKind() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	kind := c.restKind
	c.restKind = restKindNone
	if kind == restKindNone {
		return restKindInn
	}
	return kind
}

// sendSleepBagRemove 发一条 S→C 0x0B 删掉一件睡袋（按客户端当前显示的耐久匹配）。
func (c *Conn) sendSleepBagRemove(dura byte) {
	p := make([]byte, 6)
	binary.LittleEndian.PutUint16(p[0:2], sleepBagItemID)
	p[4] = dura
	p[5] = 1
	if err := c.send(cmdUseItem0B, p); err != nil {
		c.log.Errorf("[#%d] 睡袋移除帧发送失败: %v", c.id, err)
	}
}

// restSleepBag 处理 C→S 0x57 06：使用睡袋休息。
//
// 睡袋与客栈共用 0x5F 01 / 0x57 02 / 0x5F 02 / 0x7B 流程，只是不收费；
// 每次使用扣 1 次使用次数（装备数据.csv 耐久列 = 30），耗尽后从背包移除。
// 战斗中拒绝（官服字符串「战斗中不得用睡袋」）。
func (c *Conn) restSleepBag() {
	if c.battleIsActive() {
		c.sendSysMsg("战斗中不得用睡袋。")
		c.log.Infof("[#%d] 睡袋被拒：战斗中", c.id)
		return
	}
	before := c.sleepBagRemainingUses()
	left, depleted, ok := c.tryUseSleepBag()
	if !ok {
		c.sendSysMsg("你没有睡袋。")
		c.log.Infof("[#%d] 睡袋被拒：背包没有睡袋", c.id)
		return
	}

	c.setRestKind(restKindSleepBag)
	_ = c.send(cmdRestNight5F, restStage5F(1, 0))

	// 同步客户端显示的剩余次数：先按旧耐久移除，未耗尽再用新耐久重新入包。
	c.sendSleepBagRemove(clampByte(before))
	if !depleted {
		if err := c.sendItemIn(sleepBagItemID, clampByte(left), 1, 0); err != nil {
			c.log.Errorf("[#%d] 睡袋刷新耐久失败: %v", c.id, err)
		}
	} else {
		// 背包里还有备用睡袋时，剩余那只恢复满次数显示。
		c.mu.Lock()
		more := c.evState != nil && c.evState.Items[sleepBagItemID] > 0
		c.mu.Unlock()
		if more {
			if err := c.sendItemIn(sleepBagItemID, clampByte(sleepBagMaxUses()), 1, 0); err != nil {
				c.log.Errorf("[#%d] 睡袋补充显示失败: %v", c.id, err)
			}
		}
	}
	c.log.Infof("[#%d] 使用睡袋：剩余使用次数 %d（耗尽=%v）", c.id, left, depleted)
}

// refillFoodWater 把饱食/饮水补满：真服过夜最后一帧发 0x34/0x36 = 100。
func (c *Conn) refillFoodWater() {
	c.mu.Lock()
	v := c.vitalsLocked()
	v.Food, v.Water = v.FoodMax, v.WaterMax
	c.storeVitalsLocked(v)
	c.mu.Unlock()
	c.saveVitals(v)
}

// restSettle 第三步：客栈扣房钱 / 睡袋免费，补满精气神内力与饱食饮水，回 0x5F 02。
func (c *Conn) restSettle() {
	kind := c.takeRestKind()
	left := c.curMoney()

	if kind == restKindSleepBag {
		c.refillFoodWater()
		nv, _ := c.setVitalsFull()
		if err := c.sendVitals(nv); err != nil {
			c.log.Errorf("[#%d] 睡袋休息下发 0x7B 失败: %v", c.id, err)
		}
		_ = c.send(cmdRestNight5F, restStage5F(2, left))
		c.sendSysMsg("你在睡袋里睡了一觉，精神全恢复了。")
		c.log.Infof("[#%d] 睡袋休息：余 %d，%s", c.id, left, describeVitals(nv))
		return
	}

	if !cfg.RestEnabled {
		_ = c.send(cmdRestNight5F, restStage5F(2, left))
		c.sendSysMsg("客栈还没开门，改日再来。")
		c.log.Infof("[#%d] 客栈休息被拒：配置未开启", c.id)
		return
	}

	if cfg.RestFee > 0 {
		if left < cfg.RestFee {
			_ = c.send(cmdRestNight5F, restStage5F(2, left))
			c.sendSysMsg(fmt.Sprintf("住一晚要 %d 两，你的钱不够。", cfg.RestFee))
			c.log.Infof("[#%d] 客栈休息被拒：钱不足（%d < %d）", c.id, left, cfg.RestFee)
			return
		}
		left = c.spendMoney(cfg.RestFee)
		c.saveAttr("金钱", left)
		_ = c.sendAttrRefresh(map[string]int{"金钱": left})
	}

	c.refillFoodWater()
	nv, _ := c.setVitalsFull()
	if err := c.sendVitals(nv); err != nil {
		c.log.Errorf("[#%d] 客栈休息下发 0x7B 失败: %v", c.id, err)
	}
	_ = c.send(cmdRestNight5F, restStage5F(2, left))

	c.sendSysMsg("你在客栈歇了一晚，精神全恢复了。")
	c.log.Infof("[#%d] 客栈休息：房钱 %d，余 %d，%s", c.id, cfg.RestFee, left, describeVitals(nv))
}
