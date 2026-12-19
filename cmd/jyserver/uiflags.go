package main

import "jyserver/internal/jyproto"

// C→S 0x24 有两种完全不同的载荷，必须按长度分流：
//
//   - 2 字节 `05 01` / `05 02`：打开/关闭对话框，handleUI24 回 0x82（既有逻辑）。
//   - 26 字节 `(槽位:u8, 开关:u8) × 13`：设置窗口点「储存」后的整表上报。
//     这条在本文件处理，服务端原来直接 return，客户端收不到任何回应。
//
// 26 字节帧的来源是 2026-12-19 本服真帧（jyserver.log 11:21:41 / 11:22:52 / 11:23:29）：
//
//	07 02 06 02 03 01 04 01 08 01 0A 01 0B 01 0C 02 11 01 0E 02 0F 02 10 01 12 02
//	07 02 06 02 03 01 04 01 08 01 0A 01 0B 01 0C 02 11 01 0E 02 0F 02 10 01 12 01
//
// 三次点击只有最后一对 0x12 在变，其余 12 对逐字节相同；那次操作只改了「VIP 光影」。
// 因此 0x12 = VIP 光影，值 01=开、02=关（与同命令的 `05 01=开 / 05 02=关` 一致）。
//
// 客户端 VIP 光影的绘制分支 `0x814495` 读实体 `+0x323`（0xA9 97 40 写入），
// 关闭设置后本地表现消失；重新打开时客户端不再自己重建表现，仍等服务端刷新等级。
// 所以这里在收到「VIP 光影 开」时补发一条 0xA9 等级帧，让 +0x323 重新落到实体上。
//
// 证据级别：本服 L1 真帧（上行帧）+ 官服客户端 L2 反汇编（读取点）；
// 「补发 0xA9 后特效恢复」仍需实机确认，不能当成官服已定案机制写进 docs 定案节。
const (
	uiSlotVipLight = 0x12
	uiFlagOn       = 0x01
	uiFlagOff      = 0x02

	// 13 对 = 26 字节。客户端版本不同会对出 14 对（见 jyrelay_sect_20261215.jsonl），
	// 所以只要求「偶数且至少 26」，不像旧代码那样按恰好 2 字节分流。
	uiFlagsMinLen = 26
)

// uiflagPair 是设置表里的一对 (槽位, 开关)。
type uiflagPair struct {
	slot  byte
	value byte
}

// parseUIFlags 解析 `(槽位, 开关)` 对。非法对直接丢弃，不让一条坏数据影响整表。
func parseUIFlags(args []byte) []uiflagPair {
	if len(args) < uiFlagsMinLen || len(args)%2 != 0 {
		return nil
	}
	out := make([]uiflagPair, 0, len(args)/2)
	for i := 0; i+1 < len(args); i += 2 {
		slot, value := args[i], args[i+1]
		if slot == 0 || value < uiFlagOn || value > uiFlagOff {
			continue
		}
		out = append(out, uiflagPair{slot: slot, value: value})
	}
	return out
}

// handleUIFlags24 处理设置窗口的整表上报。
//
// 只针对 VIP 光影做一件事：从「关」变「开」时补发当前 VIP 等级帧。
// 不回 0x82（设置窗口不是对话框），也不重发 0x1E（中途重发会崩客户端）。
func (c *Conn) handleUIFlags24(args []byte) {
	pairs := parseUIFlags(args)
	if len(pairs) == 0 {
		return
	}
	c.log.Infof("[#%d] 客户端设置保存 0x24（%d 对）：%s", c.id, len(pairs), jyproto.Hex(args))

	var lightValue byte
	found := false
	for _, p := range pairs {
		if p.slot == uiSlotVipLight {
			lightValue, found = p.value, true
		}
	}
	if !found || lightValue != uiFlagOn {
		return
	}

	// 没有 VIP 等级的角色无需刷实体等级；有等级才补发，避免给普通玩家多发无意义帧。
	if c.effectiveVipLevel() <= 0 {
		return
	}
	c.log.Infof("[#%d] VIP 光影重新开启（槽位 0x%02X），补发 0xA9 等级帧刷新实体表现", c.id, uiSlotVipLight)
	c.sendCurrentVipLevelFrame()
}
