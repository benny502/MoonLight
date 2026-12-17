package main

// 拜师标记的**真实协议载体**（2026-12-05 官服 L1 定案，文档 72 §34/§35）。
//
// 两条已证伪的旧认知，别再往回改：
//   - 门派/师承字段无关：付款后门派仍全「无」，对话树当场翻徒弟分支。
//   - 0x7D 改不了客户端本地对话树：选项数由事件表 type 决定，服务端只能少给，
//     不能凭空造出客户端没发过的选项。想让客户端换树，只能靠物品/标记进背包。
//
// 官服真帧（pay_snapshot.log 18:06:02.779，新号首次付款）：
//
//	S→C 0x77 len=6 payload=49 C5 00 00 C8 01
//	     = itemID 50505（京城武馆标记）<u16><u16 0><耐久 200><数量 1>
//
// 客户端把 50505 当**普通物品**放进本地持有物列表，据此实时翻对话树。
// 重登（relogin_snapshot.log 18:10:00.491）不再单发 0x77，而是在登录 S→C 0x1E
// 的 1493 字节物品区里带 50505（0x214，idx=105，最后一个有效槽）。

import (
	"fmt"
	"sort"

	"jyserver/internal/jyevents"
)

// markAsItemID 把「标记 id」映射成客户端持有物列表里代表它的 itemID。
// 目前只有 50505 有 L1 证据；其它标记没有抓到 0x77 入包帧，保持返回 0（不走本通道）。
func markAsItemID(markID uint32) uint16 {
	if markID == markJingchengWuguan {
		return uint16(markID)
	}
	return 0
}

// sendMarkItemIn 用 0x77 把标记当物品下发，帧格式与地面拾取完全一致。
// 这是官服付款成功后当场翻对话树的那一帧。
func (c *Conn) sendMarkItemIn(markID uint32) bool {
	itemID := markAsItemID(markID)
	if itemID == 0 {
		return false
	}
	// 京城武馆标记 durability=200（L1 真帧第 5 字节 C8）。
	// 与地面拾取共用 0x77 入口；stateDelta=0，标记状态由事件引擎按 mark 域落盘。
	if err := c.sendItemIn(itemID, 200, 1, 0); err != nil {
		c.log.Errorf("[#%d] 标记 %d 入包 0x77 下发失败: %v", c.id, markID, err)
		return false
	}
	c.log.Infof("[#%d] 标记 %d → 0x77 物品入包（itemID=%d 耐久=200 数量=1，文档72 §34）", c.id, markID, itemID)
	return true
}

// 私服 事件程序.ecode:477-500 证实：**所有标记都是物品**，不只是 50505。
//
//	增加标记：F5 B3 0B 00 77 <u32 标记ID><u8 属性><u8 01> + 下方通知「得到标记：…」
//	清除标记：F5 B3 0B 00 6B <u32 标记ID><u8 属性><u8 01> + 下方通知「失去标记：…」
//
// 客户端对话树按本地持有物列表翻枝，文字通知只负责显示。
// 50505 已有官服 L1 真帧（上面 sendMarkItemIn），这里处理其余标记。
func markItemIDForSync(markID uint32) uint16 {
	if markID == 0 || markID > 0xFFFF {
		return 0
	}
	if setup.tables == nil || setup.tables.Marks == nil {
		return 0
	}
	if setup.tables.Marks[markID] == nil {
		return 0
	}
	return uint16(markID)
}

func markItemDura(markID uint32) byte {
	if setup.tables != nil && setup.tables.Marks != nil {
		if m := setup.tables.Marks[markID]; m != nil && m.Type > 0 && m.Type <= 0xFF {
			return byte(m.Type)
		}
	}
	return 200
}

// sendMarkItemInForSync 给非 50505 标记补 0x77 入包；返回是否真的发了。
func (c *Conn) sendMarkItemInForSync(markID uint32) bool {
	itemID := markItemIDForSync(markID)
	if itemID == 0 || uint32(itemID) == markJingchengWuguan {
		return false
	}
	dura := markItemDura(markID)
	if err := c.sendItemIn(itemID, dura, 1, 0); err != nil {
		c.log.Errorf("[#%d] 标记 %d 入包 0x77 下发失败: %v", c.id, markID, err)
		return false
	}
	c.log.Infof("[#%d] 标记 %d → 0x77 物品入包（itemID=%d 耐久=%d）", c.id, markID, itemID, dura)
	return true
}

// sendMarkItemDel 清标记时按私服发 0x6B 删物品，客户端才会从本地持有物列表里摘掉。
func (c *Conn) sendMarkItemDel(markID uint32) {
	itemID := markItemIDForSync(markID)
	if itemID == 0 {
		// 50505 在表里可能缺失，但它有独立的 L1 证据，仍按 200 删。
		if markID == markJingchengWuguan && markID <= 0xFFFF {
			itemID = uint16(markID)
		} else {
			return
		}
	}
	dura := markItemDura(markID)
	if err := c.send(cmdItemDel6B, buildItemIn(itemID, dura, 1)); err != nil {
		c.log.Errorf("[#%d] 标记 %d 删除 0x6B 下发失败: %v", c.id, markID, err)
		return
	}
	c.log.Infof("[#%d] 标记 %d → 0x6B 删物品（itemID=%d 耐久=%d）", c.id, markID, itemID, dura)
}

// 0x1E 物品区布局（2026-12-07 由四份官服样本互证，含条数字段）：
//
//	[0x5:0x7]        u16 物品条数 N
//	[0x7:0x7+5N]     N × 5 字节 <u16 itemID><u8 0><u8 0><u8 耐久>
//	[0x7+5N:+45]     装备区 9 槽 × 5 字节（见 equipment.go patchCharDataItemEquip）
//	[+45:+4]         u32 账号，其后是姓名长度 + Big5 姓名
//
// 四份官服样本全部对得上（条数 / 物品区结束 / 其后 45 字节全 0）：
//
//	char_1e_1413.bin        N=90 → 0x1C9   装备区 0x1C9..0x1F6   账号 0x1F6
//	char_1e_official_1428   N=93 → 0x1D8   装备区 0x1D8..0x205
//	char_1e_official.bin    N=79 → 0x192   装备区 0x192..0x1BF
//
// 与私服 `窗口1程序集.ecode:3330` 的字段顺序逐项一致：
// `denglushijian + 物品加标记16 + 物品加标记总封包 + 装备封包 + 账号 + 姓名长度`。
const (
	charDataItemCountOff = 0x5 // u16 物品条数
	charItemSlotStart    = 0x7 // 物品记录起点
	charItemSlotStep     = 5   // <u16 id><00 00><u8 耐久>
)

// charDataItemCount 读 0x1E 载荷里的物品条数。
func charDataItemCount(payload []byte) (int, error) {
	if len(payload) < charItemSlotStart {
		return 0, fmt.Errorf("0x1E 载荷只有 %d 字节，读不到物品条数", len(payload))
	}
	n := int(payload[charDataItemCountOff]) | int(payload[charDataItemCountOff+1])<<8
	if charItemSlotStart+n*charItemSlotStep > len(payload) {
		return 0, fmt.Errorf("0x1E 载荷 %d 字节，物品条数 %d 越界", len(payload), n)
	}
	return n, nil
}

// charDataItemEquipOffset 返回装备区起点 = 0x7 + 物品条数*5。
// 必须动态算：写入标记会把物品区撑长，装备区随之整体后移。
func charDataItemEquipOffset(payload []byte) (int, error) {
	n, err := charDataItemCount(payload)
	if err != nil {
		return 0, err
	}
	return charItemSlotStart + n*charItemSlotStep, nil
}

// templateInitialItems 从 0x1E 模板物品区读出「新号初始物品」（itemID → 件数）。
//
// 模板是官服角色的抓包快照，物品区写满（1413 样本 90 条，含 5 瓶清水）。
// 按用户定下的边界：模板只在建角那一刻作为初始物品来源，必须一次性写进
// 新账号存档；此后该账号的物品完全由自己的存档决定，模板不再参与。
// 账本只记 itemID→数量，耐久在 0x77 补发时由装备表决定，与其余入包路径一致。
func templateInitialItems(payload []byte) map[int]int {
	out := map[int]int{}
	n, err := charDataItemCount(payload)
	if err != nil {
		return out
	}
	for i := 0; i < n; i++ {
		off := charItemSlotStart + i*charItemSlotStep
		id := uint16(payload[off]) | uint16(payload[off+1])<<8
		if id != 0 {
			out[int(id)]++
		}
	}
	return out
}

// charItemEntry 是 0x1E 物品区的一条 5 字节记录（与官方模板同格式）。
type charItemEntry struct {
	ID   uint16
	Dura byte
}

// rebuildCharDataItemArea 用 entries 替换 0x1E 载荷里的物品区，返回新载荷。
//
// 物品区是变长的：[0x5:0x7] u16 条数 N，[0x7:0x7+5N] N 条记录，其后是装备区。
// 替换后包长会变，但名字/称号/坐标/金钱都是按距包尾定位（jyproto/chardata_patch.go），
// 装备区起点按条数动态算（charDataItemEquipOffset），交易之道按包尾算，全部安全。
func rebuildCharDataItemArea(payload []byte, entries []charItemEntry) ([]byte, error) {
	oldN, err := charDataItemCount(payload)
	if err != nil {
		return payload, err
	}
	if len(entries) > 0xFFFF {
		return payload, fmt.Errorf("0x1E 物品条数 %d 超过 u16 上限", len(entries))
	}
	oldEnd := charItemSlotStart + oldN*charItemSlotStep
	if oldEnd > len(payload) {
		return payload, fmt.Errorf("0x1E 物品区 0x7..0x%X 越界（包长 %d）", oldEnd, len(payload))
	}

	out := make([]byte, 0, len(payload)-oldN*charItemSlotStep+len(entries)*charItemSlotStep)
	out = append(out, payload[:charDataItemCountOff]...)
	out = append(out, byte(len(entries)), byte(len(entries)>>8))
	for _, e := range entries {
		out = append(out, byte(e.ID), byte(e.ID>>8), 0, 0, e.Dura)
	}
	out = append(out, payload[oldEnd:]...)
	return out, nil
}

// patchCharDataBackpack 按账号类型构造 0x1E 物品区（背包数据来源）。
//
// 新账号：模板物品区就是第一次背包，保留原样；applyBuildChar 已把这批物品 seed 进存档，
// 下次登录走老号分支，数据来源就变成自己的存档。
// 老账号：把存档 st.Items 按「一条记录 = 一件」展开，整段替换模板物品区；
// 客户端直接从 0x1E 拿到背包，不用再靠 0x31 之后的 0x77 补发。
// 标记仍由 patchCharDataMarks 在本函数之后插入。
func patchCharDataBackpack(payload []byte, st *jyevents.State, newAccount bool) ([]byte, error) {
	if newAccount {
		return payload, nil
	}
	// 没有存档状态也必须清掉模板物品区，否则会出现「卖不掉、喝完又回来」的幽灵物品。
	if st == nil || len(st.Items) == 0 {
		return clearTemplateBagItems(payload)
	}

	type stack struct {
		id    int
		count int
	}
	stacks := make([]stack, 0, len(st.Items))
	for id, n := range st.Items {
		if id <= 0 || id > 0xFFFF || n <= 0 {
			continue
		}
		stacks = append(stacks, stack{id, n})
	}
	sort.Slice(stacks, func(i, j int) bool { return stacks[i].id < stacks[j].id })

	entries := make([]charItemEntry, 0, len(stacks))
	for _, s := range stacks {
		dura := loginItemDurability(uint32(s.id))
		if s.id == sleepBagItemID {
			dura = clampByte(sleepBagUsesFromAttrs(st.Attrs))
		}
		for i := 0; i < s.count; i++ {
			entries = append(entries, charItemEntry{ID: uint16(s.id), Dura: dura})
		}
	}
	if len(entries) > 0xFFFF {
		return payload, fmt.Errorf("存档物品展开后 %d 条，超过 0x1E 上限", len(entries))
	}
	return rebuildCharDataItemArea(payload, entries)
}

// clearTemplateBagItems 把 0x1E 模板自带的物品记录全部清零（保留条数与槽位）。
//
// 模板是官服角色的抓包快照，物品区写满了 90 条，其中固定含 5 瓶清水。
// 服务端账本里并没有这些东西，但客户端会把它们当成持有物：
//   - 卖出页查服务端账本，所以看不见；
//   - 喝掉只是客户端本地扣，重登时下一包 0x1E 又把它们写回来。
//
// 普通物品统一由 sendBackpackOnLogin 的 0x77 补发，标记由 patchCharDataMarks 写，
// 所以这里只留空槽。旧布局（1199 模板）本来就带 0 槽，客户端能正常忽略全 0 记录；
// 清槽不改变包长、条数和装备区起点，距包尾字段的位置也完全不变。
func clearTemplateBagItems(payload []byte) ([]byte, error) {
	n, err := charDataItemCount(payload)
	if err != nil {
		return payload, err
	}
	out := append([]byte(nil), payload...)
	for i := 0; i < n; i++ {
		off := charItemSlotStart + i*charItemSlotStep
		for j := 0; j < charItemSlotStep; j++ {
			out[off+j] = 0
		}
	}
	return out, nil
}

// patchCharDataMarks 把存档里已有的标记补进 0x1E 物品区，返回新载荷与写入条数。
//
// 为什么是「插记录 + 加条数」而不是「找空槽覆盖」（2026-12-07 修正）：
// 旧实现扫空槽，但官服模板的物品区是**写满的**（1413 样本 90/90、1428 样本
// 93/93、1358 样本 79/79），扫不到空槽就一路扫进装备区，把 50505 写到了
// 0x1C9 —— 那正好是装备区第一槽（头盔）。客户端按条数只读 90 条物品，
// 所以标记其实从来没进过背包，反而污染了装备。
//
// 插入点之后的装备区/账号/姓名/金钱/坐标整体后移 5 字节；这些字段除了装备区
// 之外全部按「距包尾」定位（jyproto/chardata_patch.go），距尾距离不变，
// 所以插入是安全的。装备区由 charDataItemEquipOffset 动态定位，同样安全。
func patchCharDataMarks(payload []byte, st *jyevents.State) ([]byte, int, error) {
	if st == nil {
		return payload, 0, nil
	}
	// 标记在客户端就是物品（私服 事件程序.ecode:477-500），所以所有在标记表里
	// 有名字的持有标记都要写进 0x1E，否则重登后客户端本地列表为空，对话树回退。
	// 50505 仍有官服 L1 真帧兜底，即使标记表没加载也能写。
	ids := make([]uint32, 0, len(st.Marks))
	for id, v := range st.Marks {
		if v != 0 && (markAsItemID(uint32(id)) != 0 || markItemIDForSync(uint32(id)) != 0) {
			ids = append(ids, uint32(id))
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	if len(ids) == 0 {
		return payload, 0, nil
	}

	count, err := charDataItemCount(payload)
	if err != nil {
		return payload, 0, err
	}
	existing := map[uint16]bool{}
	for i := 0; i < count; i++ {
		off := charItemSlotStart + i*charItemSlotStep
		id := uint16(payload[off]) | uint16(payload[off+1])<<8
		if id != 0 {
			existing[id] = true
		}
	}

	out := payload
	n := 0
	for _, id := range ids {
		itemID := markAsItemID(id)
		if itemID == 0 {
			itemID = markItemIDForSync(id)
		}
		if existing[itemID] {
			continue
		}
		if count >= 0xFFFF {
			return out, n, fmt.Errorf("0x1E 物品条数已达上限，标记 %d 无法写入", id)
		}
		pos := charItemSlotStart + count*charItemSlotStep
		rec := []byte{byte(itemID), byte(itemID >> 8), 0, 0, markItemDura(id)}
		next := make([]byte, 0, len(out)+charItemSlotStep)
		next = append(next, out[:pos]...)
		next = append(next, rec...)
		next = append(next, out[pos:]...)
		out = next
		count++
		out[charDataItemCountOff] = byte(count)
		out[charDataItemCountOff+1] = byte(count >> 8)
		existing[itemID] = true
		n++
	}
	return out, n, nil
}
