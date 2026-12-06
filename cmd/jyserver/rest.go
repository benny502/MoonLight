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
)

const (
	cmdRestReq57   = 0x57 // C→S 客栈/服务请求
	cmdRestAsk8B   = 0x8B // S→C «要休息吗»
	cmdRestNight5F = 0x5F // S→C «过夜开始 / 结束»

	restStepAsk   = 0x03 // 询价
	restStepBegin = 0x01 // 确认住店
	restStepEnd   = 0x02 // 过场结束，结算
)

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
		c.log.Printf("[#%d] 0x57 空包，忽略", c.id)
		return
	}
	switch args[0] {
	case restStepAsk:
		c.restAsk()
	case restStepBegin:
		c.restBegin()
	case restStepEnd:
		c.restSettle()
	default:
		// 不当成询价兜底：0x57 大概是个通用的「NPC 服务请求」，
		// 未知步骤乱回 0x8B 会让客户端弹错误的对话框，只记日志。
		c.log.Printf("[#%d] 0x57 未知步骤 %02X（%d 字节），忽略", c.id, args[0], len(args))
	}
}

// restAsk 第一步：回 0x8B，客户端据此弹出「要住店吗」。
func (c *Conn) restAsk() {
	c.log.Printf("[#%d] 客栈询价：房钱 %d，现有 %d", c.id, cfg.RestFee, c.curMoney())
	_ = c.send(cmdRestAsk8B, []byte{0x01, 0x00, 0x00, 0x00})
}

// restBegin 第二步：回 0x5F 01，客户端据此放黑幕过场。
func (c *Conn) restBegin() {
	c.log.Printf("[#%d] 客栈开始过夜（房钱 %d）", c.id, cfg.RestFee)
	_ = c.send(cmdRestNight5F, restStage5F(1, cfg.RestFee))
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

// restSettle 第三步：扣房钱、补满精气神内力与饱食饮水，回 0x5F 02。
func (c *Conn) restSettle() {
	left := c.curMoney()

	if !cfg.RestEnabled {
		_ = c.send(cmdRestNight5F, restStage5F(2, left))
		c.sendSysMsg("客栈还没开门，改日再来。")
		c.log.Printf("[#%d] 客栈休息被拒：配置未开启", c.id)
		return
	}

	if cfg.RestFee > 0 {
		if left < cfg.RestFee {
			_ = c.send(cmdRestNight5F, restStage5F(2, left))
			c.sendSysMsg(fmt.Sprintf("住一晚要 %d 两，你的钱不够。", cfg.RestFee))
			c.log.Printf("[#%d] 客栈休息被拒：钱不足（%d < %d）", c.id, left, cfg.RestFee)
			return
		}
		left = c.spendMoney(cfg.RestFee)
		c.saveAttr("金钱", left)
		_ = c.sendAttrRefresh(map[string]int{"金钱": left})
	}

	c.refillFoodWater()
	nv, _ := c.setVitalsFull()
	if err := c.sendVitals(nv); err != nil {
		c.log.Printf("[#%d] 客栈休息下发 0x7B 失败: %v", c.id, err)
	}
	_ = c.send(cmdRestNight5F, restStage5F(2, left))

	c.sendSysMsg("你在客栈歇了一晚，精神全恢复了。")
	c.log.Printf("[#%d] 客栈休息：房钱 %d，余 %d，%s", c.id, cfg.RestFee, left, describeVitals(nv))
}
