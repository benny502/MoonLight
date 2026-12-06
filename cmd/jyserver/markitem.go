package main

// 拜师标记的**真实协议载体**（2026-12-05 官服 L1 定案，文档 72 §34/§35）。
//
// 推翻的旧结论：
//   - 0x14 sub=08「得到標記﹕京城武館標記 」只是提示文本，不写客户端状态。
//     16:50 登录期两轮补发实测仍走付款树。
//   - 门派/师承字段无关：付款后门派仍全「无」，对话树当场翻徒弟分支。
//   - 0x7D 只能改当前显示文本，改不了客户端本地对话树；paidBranchPage/stage 是 workaround。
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
		c.log.Printf("[#%d] 标记 %d 入包 0x77 下发失败: %v", c.id, markID, err)
		return false
	}
	c.log.Printf("[#%d] 标记 %d → 0x77 物品入包（itemID=%d 耐久=200 数量=1，文档72 §34）", c.id, markID, itemID)
	return true
}

// 0x1E 物品区布局（官服 1493 与 Go 1413 模板完全一致，均已用真帧逐字节核对）：
//
//	起点    0x7（载荷内，cmd 字节之后）
//	步长    5 字节
//	槽格式  <u16 itemID><u8 0><u8 0><u8 耐久>
//	空槽    itemID==0 && 两字节 0 && 耐久==0
//
// 官服 1493：有效槽 idx=0..105，50505 在 idx=105（0x214），0x219 起全 0。
// Go 1413 ：有效槽 idx=0..89（0x1C4 结束），0x1C9 起全 0，0x1F6 之后是别的字段。
const (
	charItemSlotStart = 0x7
	charItemSlotStep  = 5
)

// patchCharDataMarks 在 0x1E 载荷的物品区写入已有标记。
//
// 用「扫描找空槽」而不是硬编码 idx：官服 1493 与 Go 1413 模板槽数不同，
// 且模板一旦更新，绝对偏移会失效。已存在的 itemID 不重复写。
// 返回写入的槽数（通常为 1）。
func patchCharDataMarks(payload []byte, st *jyevents.State) (int, error) {
	if st == nil {
		return 0, nil
	}
	// 只写有 L1 证据的标记，按 id 排序保证确定性。
	ids := make([]uint32, 0, len(st.Marks))
	for id, v := range st.Marks {
		if v != 0 && markAsItemID(uint32(id)) != 0 {
			ids = append(ids, uint32(id))
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	if len(ids) == 0 {
		return 0, nil
	}

	// 扫一遍现有槽，建 itemID → 是否已存在的集合。
	existing := map[uint16]bool{}
	firstEmpty := -1
	for off := charItemSlotStart; off+charItemSlotStep <= len(payload); off += charItemSlotStep {
		id := uint16(payload[off]) | uint16(payload[off+1])<<8
		z1, z2, dura := payload[off+2], payload[off+3], payload[off+4]
		if id == 0 && z1 == 0 && z2 == 0 && dura == 0 {
			if firstEmpty < 0 {
				firstEmpty = off
			}
			continue
		}
		// 有效槽必须是 <id><0><0><dura>；名字等其它数据落在这段时 z 非 0，跳过。
		if z1 == 0 && z2 == 0 {
			existing[id] = true
		}
	}
	if firstEmpty < 0 {
		return 0, fmt.Errorf("0x1E 载荷 %d 字节物品区没有空槽，无法写入标记", len(payload))
	}

	n := 0
	writeAt := firstEmpty
	for _, id := range ids {
		itemID := markAsItemID(id)
		if existing[itemID] {
			continue
		}
		if writeAt+charItemSlotStep > len(payload) {
			return n, fmt.Errorf("0x1E 载荷 %d 字节，标记 %d 写入越界", len(payload), id)
		}
		payload[writeAt+0] = byte(itemID)
		payload[writeAt+1] = byte(itemID >> 8)
		payload[writeAt+2] = 0
		payload[writeAt+3] = 0
		payload[writeAt+4] = 200
		existing[itemID] = true
		n++
		writeAt += charItemSlotStep
	}
	return n, nil
}
