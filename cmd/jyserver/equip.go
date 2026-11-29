package main

// 0x61 —— 武功灯笼「指定使用 / 切换武功」（2026-11-29 实测定案，见逆向分析-51）
//
// 真实样本（用户 2026-11-29 的 Go 服日志）：
//
//	11:36:07  C->S cmd=0x61 len=3 args=05 51 0F
//	12:00:00  C->S cmd=0x61 len=3 args=00 54 0F
//	12:00:04  C->S cmd=0x61 len=3 args=05 51 0F
//	12:00:08  C->S cmd=0x61 len=3 args=0D 54 0F
//
//	<第 1 字节> = 装备槽索引（0..15）
//	<后 2 字节> = u16 小端武功 id
//	  51 0F = 0x0F51 = 3921 = 蔣家心法（武学系数.csv EquipPos={心;}）
//	  54 0F = 0x0F54 = 3924 = 中鋒刀法（EquipPos={刀;格;}）
//
// 槽位语义（2026-11-29 二次实测，高置信）：
//   - 私服登录 SQL `SELECT eq_kf_0,eq_kf_1,...,eq_kf_15 FROM char_equip`
//     （D:/JY 服务端/MySQL5.5/data/mysql/general_log.CSV:66）——**正好 16 个槽**；
//   - 实测首字节 00 / 05 / 0D 全落在 0..15；
//   - 同一门 3924 分别出现在槽 0 与槽 13 → 首字节是「位置」而非「武功类别」，
//     也不是子命令码（三个包都是有效武功 id，没有 id=0 的取消包）。
// 仍待真服抓包最终确认，但按 16 槽记账已不会再有歧义。
//
// 截图互证：灯笼「内」页勾选「✓ 蔣家心法 2級」，与登录时 0xAA 下发的
// `51 0F 02 00 17 00 00 00`（id=3921 / 等级 2 / 熟练度 23）完全对应。
//
// 静态互证：
//   - `_re/out/jy_cmdrefs.csv:751`  `61,2,610F,FUN_0065c7b0` —— 客户端硬编码 0x61 发包模板
//   - `逆向分析-06-静态接口清单.md` §命令 0x61 —— 标注「抓包未出现」，本次是首次实测
//   - `_re/out/decomp2/s2c_61_FUN_00661afc.c` —— S→C 0x61 是**实体外观/装备块**，
//     循环读 `u32 实体id + u16 值` 并查名字表；它不是 3 字节回声，
//     所以绝不能把上行 args 原样当服务端确认帧的正式实现（echo 仅供实验）。
//
// ⚠️ 尚未定案：① 服务端 S→C 确认帧；② 登录回填用的 0x1E 装备槽偏移
// （客户端 `s2c_1e_FUN_00661734.c` 显示前段是 `u16 n + n*5` 字节变长物品区，
// 1199/1358/1413/1428 四个官服样本的长度差严格等于 Δn×5，所以同布局内
// 「距包尾偏移」恒定，但旧布局 0x186 的 end-relative 值从未实测）。
//
// 因此本 handler 默认**只解析 + 记账 + 落库，不下发任何帧**：
// 客户端重开灯笼时读不到服务端确认，勾选状态回退是**预期行为**，不是存档失败。

import (
	"encoding/binary"
	"fmt"
	"strings"

	"jyserver/internal/jyevents"
)

const (
	cmdEquip61      = 0x61
	equipSlotCount  = 16      // 私服 char_equip.eq_kf_0..15，实测首字节 00/05/0D
	equipAttrPrefix = "装备武功_" // evState.Attrs 键前缀 → player_kv(kind='attr')
)

// equipAttrKey 把槽位字节转成存档键。沿用原有键名，避免升级后旧存档丢失。
func equipAttrKey(slot byte) string {
	return fmt.Sprintf("%s%d", equipAttrPrefix, slot)
}

// equippedSkillOf 读回某个槽位当前指定的武功（供登录回填/测试用）。
// 返回 0 表示该槽为空。
func equippedSkillOf(c *Conn, slot byte) uint16 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return equippedSkillLocked(c, slot)
}

func equippedSkillLocked(c *Conn, slot byte) uint16 {
	if c.evState == nil {
		return 0
	}
	return uint16(c.evState.Attrs[equipAttrKey(slot)])
}

// equippedSlots 返回 16 槽整表，供日志与将来的 0x1E 回填使用。
// 索引即 0x61 首字节，值 0 = 空槽。
func equippedSlots(c *Conn) [equipSlotCount]uint16 {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out [equipSlotCount]uint16
	for i := range out {
		out[i] = equippedSkillLocked(c, byte(i))
	}
	return out
}

// formatEquipSlots 把 16 槽整表打成「0:3924 5:3921 13:3924」这种紧凑形式。
func formatEquipSlots(slots [equipSlotCount]uint16) string {
	parts := make([]string, 0, equipSlotCount)
	for i, id := range slots {
		if id != 0 {
			parts = append(parts, fmt.Sprintf("%d:%d", i, id))
		}
	}
	if len(parts) == 0 {
		return "(全空)"
	}
	return strings.Join(parts, " ")
}

// handleEquip61 处理灯笼勾选 / 取消 / 切换。
//
// 上行形态目前只见过 3 字节；更长的包也照样解析前 3 字节并把多余部分打进日志，
// 方便后续定案「切换」「取消」的参数差异。
func handleEquip61(c *Conn, args []byte) {
	raw := fmt.Sprintf("% X", args)

	if len(args) < 3 {
		c.log.Printf("[#%d] 0x61 灯笼请求（短包 %d 字节）：%s —— 疑似取消选择 UnSelectWu(0,0)，待定案",
			c.id, len(args), raw)
		return
	}

	slot := args[0]
	id := binary.LittleEndian.Uint16(args[1:3])
	extra := ""
	if len(args) > 3 {
		extra = fmt.Sprintf(" 额外=% X", args[3:])
	}

	name := skillNameOf(uint32(id))
	equipPos := ""
	if id != 0 && setup.tables != nil {
		if sc, ok := setup.tables.Skill(uint32(id)); ok && sc != nil {
			equipPos = sc.EquipPos
		}
	}

	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	if c.evState.Attrs == nil {
		c.evState.Attrs = map[string]int{}
	}
	level := c.evState.Skills[int(id)]
	if id == 0 {
		delete(c.evState.Attrs, equipAttrKey(slot))
	} else {
		c.evState.Attrs[equipAttrKey(slot)] = int(id)
	}
	c.mu.Unlock()

	c.log.Printf("[#%d] 0x61 指定使用武功：槽位=0x%02X 武功=%d(%s) 装备位置=%s 已学等级=%d%s 原始=%s",
		c.id, slot, id, name, equipPos, level, extra, raw)
	if slot >= equipSlotCount {
		c.log.Printf("[#%d] 0x61 警告：槽位 0x%02X 超出 16 槽约定（char_equip.eq_kf_0..15），原样记账待定案",
			c.id, slot)
	}
	c.log.Printf("[#%d] 当前灯笼装备表（16 槽）：%s", c.id, formatEquipSlots(equippedSlots(c)))

	// 立刻落库：与学武/消点同一套 player_kv 事务（文档 50）。
	c.saveNow("灯笼装备")

	switch cfg.EquipReplyMode {
	case "echo":
		// 实验模式：把上行载荷原样回一条 S→C 0x61。
		// 未经真服抓包验证，客户端可能不认甚至解析异常；默认关闭。
		if err := c.send(cmdEquip61, append([]byte(nil), args...)); err != nil {
			c.log.Printf("[#%d] 0x61 实验回声下发失败: %v", c.id, err)
		} else {
			c.log.Printf("[#%d] 0x61 实验模式 echo：已回 %d 字节原样载荷（未验证，客户端可能不认）",
				c.id, len(args))
		}
	default:
		c.log.Printf("[#%d] 0x61 已落库但**未下发确认帧**（equip_reply_mode=none）："+
			"客户端重开灯笼会回退，这是定案前的预期行为", c.id)
	}
}
