package main

// 物品装备系统：C→S 0x15 穿 / 0x16 脱。
//
// 2026-12-07 官服客户端真帧（Go 服日志，用户实际穿了 3 件传家宝）：
//
//	C→S 0x15  01 06 27 2B 00 00 14   → pos=06 武器   itemID=11047 传家宝刀   耐久20
//	C→S 0x15  01 03 B2 69 00 00 C8   → pos=03 衣服   itemID=27058 传家宝衣   耐久200
//	C→S 0x15  01 09 AC 65 00 00 C8   → pos=09 鞋子   itemID=26028 传家宝鞋   耐久200
//
// 所以上行是 7 字节 `<01><pos><u16 itemID LE><00 00><耐久>`。
// 末尾是耐久，不是私服源码注释里的「装备状态」——传家宝耐久与 装备数据.csv 完全对上。
//
// 2026-12-07 16:28 实测补齐脱装备上行：
//
//	C→S 0x16 len=2: 01 09   → <01><pos>，pos=09 鞋子
//
// 应答照私服源码（窗口1程序集.ecode:4935 / 5525）：
//
//	S→C 0x17 <u32 账号><pos><u16 itemID LE><00 00><耐久>   穿
//	S→C 0x18 <u32 账号><pos>                              脱
//
// 这两条下行帧已在 Go 服实际发出且客户端没有再报错；官服下行真帧仍未抓到，
// 但 2026-12-07 已定位「纸娃娃不刷新 / 重登装备栏空」的真因：装备栏与外观都吃
// 0x1E 的装备区（0x7+物品条数*5 起，9 槽 × 5 字节），光发 0x17 只更新耐久不重画。
// 见 patchCharDataItemEquip。
//
// ⚠️ 绝不能在穿/脱之后重发整包 0x1E 来刷新外观：2026-12-07 17:42 实测，
// 登录时下发 1418 字节 0x1E 正常，但同一会话中途再发一次，客户端 262ms 后
// 直接崩溃（wsarecv: forcibly closed）。0x1E 是登录期的一次性角色重建帧。
//
// 与灯笼武功槽（0x61/0x6E，equip.go）是两套独立系统：灯笼只选武功，
// 这里的 8 个身体槽才产生「总共武器强度 / 总共防具强度」。

import (
	"encoding/binary"
	"fmt"
	"strings"

	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
)

const (
	cmdEquipItem15   = 0x15 // C→S 穿装备
	cmdEquipAck17    = 0x17 // S→C 穿装备应答
	cmdUnequipItem16 = 0x16 // C→S 脱装备
	cmdUnequipAck18  = 0x18 // S→C 脱装备应答

	itemEquipAttrPrefix     = "物品装备_"   // + pos → itemID
	itemEquipDuraAttrPrefix = "物品装备耐久_" // + pos → 耐久

	attrBareWeaponStrength  = "光身武器强度"
	attrBareArmorStrength   = "光身防具强度"
	attrTotalWeaponStrength = "总共武器强度"
	attrTotalArmorStrength  = "总共防具强度"

	// 0x1E 载荷里的装备区（2026-12-07 定案）。
	//
	// 证据链：
	//   - 官服 1413 模板 payload[0x1C9:0x1F6] 是 45 字节全 0，正好 9 槽 × 5 字节；
	//   - 紧接其后 0x1F6 是 u32 账号、0x1FA 是姓名长度 —— 与私服
	//     `窗口1程序集.ecode:3330` 的 `… + 物品加标记总封包 + 装备封包 + 账号 + 姓名长度 …`
	//     字段顺序逐项对上；
	//   - 私服 `:2583` 的 装备封包 = 头盔/项链/衣服/披风/武器/武器/护腕/戒指/鞋子
	//     各「装备名 4 字节 + 装备状态 1 字节」，9 条 × 5 字节 = 45，长度也吻合；
	//   - 起点不是硬编码：0x1C9 = 0x7 + 物品条数(0x5, u16=90) × 5，
	//     1358/1428 两份官服样本同样成立，见 markitem.go 的 charDataItemEquipOffset。
	//
	// 槽序与 C→S 0x15 的位置码一一对应（index = pos-1）：03=衣服、04=披风、
	// 06=武器、09=鞋子，实测真帧全部落在这一映射上。
	charItemEquipSlotStep  = 5
	charItemEquipSlotCount = 9 // 位置码 1..9；其中 5/6 都是武器槽
)

// itemEquipSlotNames 是 8 个身体槽。位置码与真帧/私服源码一致。
var itemEquipSlotNames = map[byte]string{
	0x01: "头盔",
	0x02: "项链",
	0x03: "衣服",
	0x04: "披风",
	0x06: "武器",
	0x07: "护腕",
	0x08: "戒指",
	0x09: "鞋子",
}

func itemEquipSlotName(pos byte) string {
	if name, ok := itemEquipSlotNames[pos]; ok {
		return name
	}
	return fmt.Sprintf("槽%02X", pos)
}

func validItemEquipSlot(pos byte) bool {
	_, ok := itemEquipSlotNames[pos]
	return ok
}

func itemEquipAttrKey(pos byte) string     { return fmt.Sprintf("%s%d", itemEquipAttrPrefix, pos) }
func itemEquipDuraAttrKey(pos byte) string { return fmt.Sprintf("%s%d", itemEquipDuraAttrPrefix, pos) }

// itemEquipSlotState 是登录回填时的一份槽位快照。
type itemEquipSlotState struct {
	pos byte
	id  uint32
	dur byte
}

// parseEquipItemArgs 解析 C→S 0x15 的 7 字节真帧。
func parseEquipItemArgs(args []byte) (pos byte, itemID uint32, durability byte, ok bool) {
	if len(args) != 7 || args[0] != 0x01 {
		return 0, 0, 0, false
	}
	pos = args[1]
	if !validItemEquipSlot(pos) {
		return 0, 0, 0, false
	}
	if args[4] != 0 || args[5] != 0 {
		return 0, 0, 0, false
	}
	itemID = uint32(args[2]) | uint32(args[3])<<8
	if itemID == 0 {
		return 0, 0, 0, false
	}
	return pos, itemID, args[6], true
}

// buildEquipAck17 构造穿装备应答：账号4 + pos + itemID2 + 00 00 + 耐久。
func buildEquipAck17(account uint32, pos byte, itemID uint32, durability byte) []byte {
	out := make([]byte, 10)
	binary.LittleEndian.PutUint32(out[0:4], account)
	out[4] = pos
	binary.LittleEndian.PutUint16(out[5:7], uint16(itemID))
	out[7], out[8], out[9] = 0, 0, durability
	return out
}

// buildUnequipAck18 构造脱装备应答：账号4 + pos。
func buildUnequipAck18(account uint32, pos byte) []byte {
	out := make([]byte, 5)
	binary.LittleEndian.PutUint32(out[0:4], account)
	out[4] = pos
	return out
}

// equippedItemIDLocked 读某个槽当前穿的物品 ID，0 表示空。
func equippedItemIDLocked(c *Conn, pos byte) uint32 {
	if c == nil || c.evState == nil {
		return 0
	}
	return uint32(c.evState.Attrs[itemEquipAttrKey(pos)])
}

// recomputeItemEquipStrengthLocked 从 8 槽重算总强度。
// 光身值是永久加成（丹药/转生/事件），装备值来自 装备数据.csv 的攻/防列。
// 调用方必须持有 c.mu。
func recomputeItemEquipStrengthLocked(c *Conn) {
	if c == nil || c.evState == nil {
		return
	}
	bareW := c.evState.Attrs[attrBareWeaponStrength]
	bareA := c.evState.Attrs[attrBareArmorStrength]
	weapon, armor := bareW, bareA
	for pos := range itemEquipSlotNames {
		id := uint32(c.evState.Attrs[itemEquipAttrKey(pos)])
		if id == 0 {
			continue
		}
		if setup.tables == nil || setup.tables.Equipment == nil {
			continue
		}
		eq := setup.tables.Equipment[id]
		if eq == nil {
			continue
		}
		if pos == 0x06 {
			weapon += int(eq.Attack)
		} else {
			armor += int(eq.Defense)
		}
	}
	c.evState.Attrs[attrTotalWeaponStrength] = weapon
	c.evState.Attrs[attrTotalArmorStrength] = armor
}

// handleEquipItem15 穿装备。
//
// 顺序照源码：先校验（背包有、槽为空），再发 0x17 应答，最后改状态并存档。
// 穿上的物品仍留在 Items 账本里（私服也是只写 renwu.wuqi，不从物品表删除）。
func handleEquipItem15(c *Conn, args []byte) {
	pos, itemID, durability, ok := parseEquipItemArgs(args)
	if !ok {
		c.log.Printf("[#%d] 0x15 穿装备帧格式不对：%s", c.id, jyproto.Hex(args))
		return
	}

	c.mu.Lock()
	have := 0
	occupied := uint32(0)
	account := c.account
	if c.evState != nil {
		have = c.evState.Items[int(itemID)]
		occupied = equippedItemIDLocked(c, pos)
	}
	c.mu.Unlock()

	name := itemEquipSlotName(pos)
	if have <= 0 {
		c.log.Printf("[#%d] 拒绝穿装备：背包没有 %d（%s pos=%02X）", c.id, itemID, name, pos)
		return
	}
	// 同一件物品重穿：幂等处理，重发 0x17 而不是拒绝。
	//
	// 为什么不能拒绝（2026-12-07 用户实测）：客户端「装备栏」和「纸娃娃」是两个
	// 数据源 —— 装备栏吃 0x1E（本服模板没填装备槽，重登后是空的），纸娃娃吃
	// 0x17 的「新穿」分支。于是会出现「服务端认为穿着、客户端装备栏空」的错位，
	// 玩家再点穿上就撞到这里。拒绝只会把状态锁死，重发 0x17 才能让客户端
	// 重新走一次穿装备分支。
	if occupied == itemID {
		if err := c.send(cmdEquipAck17, buildEquipAck17(account, pos, itemID, durability)); err != nil {
			c.log.Printf("[#%d] 重发 0x17（同物品幂等）失败: %v", c.id, err)
			return
		}
		c.log.Printf("[#%d] 穿装备幂等：%s %d 已在槽内，重发 0x17 让客户端重新渲染", c.id, name, itemID)
		return
	}
	if occupied != 0 {
		c.log.Printf("[#%d] 拒绝穿装备：%s已有 %d，先脱再换（请求 %d）", c.id, name, occupied, itemID)
		return
	}

	if err := c.send(cmdEquipAck17, buildEquipAck17(account, pos, itemID, durability)); err != nil {
		c.log.Printf("[#%d] 穿装备 0x17 应答失败: %v", c.id, err)
		return
	}

	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	if equippedItemIDLocked(c, pos) != 0 {
		c.mu.Unlock()
		c.log.Printf("[#%d] 穿装备并发冲突：%s已被占用", c.id, name)
		return
	}
	c.evState.Attrs[itemEquipAttrKey(pos)] = int(itemID)
	c.evState.Attrs[itemEquipDuraAttrKey(pos)] = int(durability)
	recomputeItemEquipStrengthLocked(c)
	changes := map[string]int{
		itemEquipAttrKey(pos):     int(itemID),
		itemEquipDuraAttrKey(pos): int(durability),
		attrTotalWeaponStrength:   c.evState.Attrs[attrTotalWeaponStrength],
		attrTotalArmorStrength:    c.evState.Attrs[attrTotalArmorStrength],
	}
	weapon := c.evState.Attrs[attrTotalWeaponStrength]
	armor := c.evState.Attrs[attrTotalArmorStrength]
	c.mu.Unlock()
	c.saveAttrs(changes)

	c.log.Printf("[#%d] 穿装备：%s %d 耐久%d → 总武器强度 %d / 总防具强度 %d",
		c.id, name, itemID, durability, weapon, armor)
}

// handleUnequipItem16 脱装备。
//
// C→S 0x16 真帧已定案为 `<01><pos>`（2026-12-07 16:28 实测）。
// 兼容保留单字节 `<pos>`；两个字节都可能是槽位时，优先选当前已穿的那个，
// 避免把前导 01 当成头盔槽。
func handleUnequipItem16(c *Conn, args []byte) {
	if len(args) == 0 {
		c.log.Printf("[#%d] 0x16 脱装备空包", c.id)
		return
	}

	c.mu.Lock()
	account := c.account
	candidates := []byte{}
	if validItemEquipSlot(args[0]) {
		candidates = append(candidates, args[0])
	}
	if len(args) >= 2 && validItemEquipSlot(args[1]) {
		candidates = append(candidates, args[1])
	}
	pos := byte(0)
	for _, cand := range candidates {
		if equippedItemIDLocked(c, cand) != 0 {
			pos = cand
			break
		}
	}
	if pos == 0 && len(candidates) > 0 {
		pos = candidates[0]
	}
	itemID := equippedItemIDLocked(c, pos)
	c.mu.Unlock()

	if pos == 0 || itemID == 0 {
		c.log.Printf("[#%d] 0x16 未找到已穿装备的槽：%s", c.id, jyproto.Hex(args))
		return
	}

	if err := c.send(cmdUnequipAck18, buildUnequipAck18(account, pos)); err != nil {
		c.log.Printf("[#%d] 脱装备 0x18 应答失败: %v", c.id, err)
		return
	}

	c.mu.Lock()
	if c.evState != nil {
		c.evState.Attrs[itemEquipAttrKey(pos)] = 0
		c.evState.Attrs[itemEquipDuraAttrKey(pos)] = 0
		recomputeItemEquipStrengthLocked(c)
	}
	changes := map[string]int{
		itemEquipAttrKey(pos):     0,
		itemEquipDuraAttrKey(pos): 0,
	}
	if c.evState != nil {
		changes[attrTotalWeaponStrength] = c.evState.Attrs[attrTotalWeaponStrength]
		changes[attrTotalArmorStrength] = c.evState.Attrs[attrTotalArmorStrength]
	}
	weapon, armor := 0, 0
	if c.evState != nil {
		weapon = c.evState.Attrs[attrTotalWeaponStrength]
		armor = c.evState.Attrs[attrTotalArmorStrength]
	}
	c.mu.Unlock()
	c.saveAttrs(changes)

	c.log.Printf("[#%d] 脱装备：%s %d → 总武器强度 %d / 总防具强度 %d",
		c.id, itemEquipSlotName(pos), itemID, weapon, armor)
}

// patchCharDataItemEquip 把 8 个身体槽的装备写进 0x1E 载荷的装备区。
//
// 为什么必须写这里（2026-12-07 用户实测的两个反常现象）：
//
//	当场穿装备  → 装备栏正常、纸娃娃不变
//	退出重登    → 纸娃娃正常、装备栏空的
//
// 装备栏格子是 0x1E 装备区的投影，0x17 只负责「穿上/更新」这条渲染路径。
// 之前 0x1E 这段一直是全 0，所以重登后客户端根本不知道穿了什么。
//
// 反向证据（2026-12-07 之前的老行为）：标记 50505 曾被误写进 0x1C9，
// 客户端把它当头盔穿上，角色直接变成光头 —— 证明这一段确实是 9 个装备槽。
//
// 每条 5 字节：`<u16 itemID LE><00 00><u8 耐久>`，与 S→C 0x17 的
// `位置1 + 装备名4 + 状态1` 去掉位置字节后同构。
// 空槽写 0（模板本来就是 0，显式写一遍保证脱装备后能清干净）。
func patchCharDataItemEquip(payload []byte, st *jyevents.State) (int, error) {
	if st == nil {
		return 0, nil
	}
	start, err := charDataItemEquipOffset(payload)
	if err != nil {
		return 0, err
	}
	end := start + charItemEquipSlotCount*charItemEquipSlotStep
	if len(payload) < end {
		return 0, fmt.Errorf("0x1E 载荷 %d 字节，装备区需要到 0x%X", len(payload), end)
	}
	n := 0
	for pos := byte(1); pos <= charItemEquipSlotCount; pos++ {
		off := start + int(pos-1)*charItemEquipSlotStep
		id := uint32(st.Attrs[itemEquipAttrKey(pos)])
		dura := byte(st.Attrs[itemEquipDuraAttrKey(pos)])
		if id > 0xFFFF {
			return n, fmt.Errorf("槽 %02X 物品 %d 超出 u16", pos, id)
		}
		payload[off+0] = byte(id)
		payload[off+1] = byte(id >> 8)
		payload[off+2] = 0
		payload[off+3] = 0
		payload[off+4] = dura
		if id != 0 {
			n++
		}
	}
	return n, nil
}

// sendItemEquipOnLogin 用 0x17 把存档里的 8 槽装备补发回客户端。
// 装备栏格子由 0x1E 装备区承载（sendCharData 里已写），这里补 0x17 是为了
// 走一遍客户端的「穿上」渲染路径，让纸娃娃在登录时就是穿好的样子。
func (c *Conn) sendItemEquipOnLogin() {
	c.mu.Lock()
	account := c.account
	slots := make([]itemEquipSlotState, 0, len(itemEquipSlotNames))
	for pos := range itemEquipSlotNames {
		id := equippedItemIDLocked(c, pos)
		if id == 0 {
			continue
		}
		dur := byte(0)
		if c.evState != nil {
			dur = byte(c.evState.Attrs[itemEquipDuraAttrKey(pos)])
		}
		slots = append(slots, itemEquipSlotState{pos, id, dur})
	}
	c.mu.Unlock()

	for _, s := range slots {
		if err := c.send(cmdEquipAck17, buildEquipAck17(account, s.pos, s.id, s.dur)); err != nil {
			c.log.Printf("[#%d] 登录回填装备槽 %02X 物品 %d 失败: %v", c.id, s.pos, s.id, err)
		}
	}
	if len(slots) > 0 {
		c.log.Printf("[#%d] 登录回填物品装备：%d 槽（%s）", c.id, len(slots), formatItemEquipSlots(slots))
	}
}

func formatItemEquipSlots(slots []itemEquipSlotState) string {
	parts := make([]string, 0, len(slots))
	for _, s := range slots {
		parts = append(parts, fmt.Sprintf("%s=%d/%d", itemEquipSlotName(s.pos), s.id, s.dur))
	}
	return strings.Join(parts, " ")
}
