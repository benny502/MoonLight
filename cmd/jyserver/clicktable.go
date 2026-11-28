package main

// D0 定案 · 功能 NPC 交互识别（2026-11-27 跨四图抓包）。
//
// 早期 D2/D3 把 0x6B 的 @8（载荷偏移 8，u32）当成 "NPC/事件编号"，
// 但跨京城 2824 / 西夏 1311 / 大理 3311 / 扬州 8118 共 25 帧抓包证明：
//
//   - @8 是会话内单调递增的点击序号（5/10/13/15/18/... 跨图不重置），
//     不是身份键；京城 "@8=5 命中蒋从良 event_id=5" 只是会话早期撞号。
//   - 末级 @6（偏移 6，u16）才是本次选中项的事件编号：
//     京城 @6=7/8/9 → 事件 2824/7/8/9 = -300/-500/-800（外伤/内伤/气血）
//     西夏 @6=6 → 1311/6 拜师 -300；@6=10 → 1311/10 外伤 -300
//     大理 @6=24 → 3311/24 拜师 -300；@6=18 → 3311/18 外伤 -300
//   - u16@16（偏移 16，有符号 i16）== 0 表示"这是末级选项"：
//     25 帧里为 0 的 8 帧中，7 帧事件表命中 → 回 0x7B 扣钱；1 帧（扬州
//     "算了" @6=16）事件表无此 id → 只回 0x7D 不扣钱。其余 17 帧
//     （u16@16=-3/-6/-2）全只回 0x7D 菜单。
//
// 两条铁律（严格遵守"不猜机制"）：
//  1. 0x7D 菜单回显逻辑（buildClickAck）已逐字段验证，保留不动：
//     服务端只回显客户端 0x6B 自带的 @6 与 @21/@23，不查表。
//  2. 事件执行需两层门禁 + 真值白名单（见 shouldExecuteEvent）：
//     ① u16@16==0 ② 事件.csv(地图,@6) 命中且启用 ③ 真值白名单放行。
//     取消/算了/参观/纯对话页在事件表无 id 或不是末级，天然安全。
//     白名单默认全关——疗伤成功分支、金钱不足失败分支尚未抓真值，
//     不贸然开启事件副作用。
//
// 完整证据：_re/d0/d0_npc_identity_truth.md、d0_medical_truth.md。

import (
	"jyserver/internal/jyevents"
	"jyserver/internal/jystore"
)

// eventTriggerAllow 是 "允许按末级 @6 执行事件表指令" 的真值白名单。
//
// 键 = [地图, 末级@6 事件id]。默认全空：任何组合都不放行。
// 只有当某 (地图,@6) 拿到"点它确实触发此事件"的真值抓包后，才可加入。
// 注意键已不是旧版的 @8 —— 旧 (地图,@8) 记忆与白名单键语义作废。
var eventTriggerAllow = map[[2]uint32]bool{}

// shouldRunEvent 判断这次末级点击是否允许执行事件表指令。
// 默认 false；仅真值白名单内的 (地图,末级@6) 放行。
func shouldRunEvent(mapID uint16, eventID uint32) bool {
	return eventTriggerAllow[[2]uint32{uint32(mapID), eventID}]
}

// isFinalClick 判断 u16@16 是否为 0（末级选项）。
// D0 跨四图 25 帧：非 0 的帧一律只是菜单/对话层，从不执行事件。
func isFinalClick(offset16 int16) bool {
	return offset16 == 0
}

// shouldExecuteEvent 是末级事件执行的两层门禁 + 真值白名单（D0 定案）。
//
// ① isFinalClick：u16@16 == 0（本帧是可选终点）
// ② 事件表(地图,@6) 命中且 Enabled（取消/算了/参观在这一层被挡）
// ③ shouldRunEvent：真值白名单放行（默认全关，防未抓真值的组合误触发）
//
// 三层缺一不可。纯函数，便于逐图测试。
func shouldExecuteEvent(mapID uint16, eventID uint32, offset16 int16) bool {
	if !isFinalClick(offset16) {
		return false
	}
	ev, ok := eventByID(mapID, eventID)
	if !ok || !ev.Enabled {
		return false
	}
	return shouldRunEvent(mapID, eventID)
}

// clickKind 是点击目标的权威功能分类。
type clickKind string

const (
	clickUnknown clickKind = ""         // 认不出：主流程只回菜单，不触发
	clickMaster  clickKind = "master"   // 师傅（学武/消点，Kind=1/2）
	clickMedical clickKind = "medical"  // 医疗（Kind=3，事件表里有扣钱）
	clickCleanse clickKind = "cleanse"  // 消杀气（Kind=4，事件表里有扣杀气）
	clickEvent   clickKind = "event"    // 纯事件（事件.csv 有指令，非师傅）
)

// clickTarget 是 (地图, 末级@6) 的权威解析结果。
type clickTarget struct {
	Kind     clickKind
	Master   *master            // Kind=master/medical/cleanse 时非空
	Event    *jyevents.Event    // 命中事件表时非空
	TargetID uint32             // 师傅 ItemID 或事件 ID
	Label    string             // 师傅名 / 事件名（仅日志用）
	Source   string             // "saved" / "master" / "event"，排查用
}

// resolveClickTarget 按权威表解析一次末级点击的身份。纯查询，无副作用。
//
// eventID 是末级 @6（不是 @8）。saved 只用于兼容 jypos 显式绑定；
// 旧版由 0x6B @8 自动学习来的 (地图,@8) 记忆已作废，handler 传 nil。
func resolveClickTarget(mapID uint16, eventID uint32, saved *jystore.ClickTarget) clickTarget {
	// ① 显式绑定（jypos）优先。仅当绑定键与新语义一致时才采用。
	if saved != nil && saved.Kind != "" {
		switch saved.Kind {
		case "master":
			if m := masterByItemID(saved.TargetID); m != nil {
				return clickTarget{Kind: clickMaster, Master: m, TargetID: saved.TargetID,
					Label: m.Name, Source: "saved"}
			}
		case "event":
			if ev, ok := eventByID(mapID, saved.TargetID); ok {
				return clickTarget{Kind: clickEvent, Event: ev, TargetID: saved.TargetID,
					Label: ev.Name, Source: "saved"}
			}
		}
	}

	// ② 师傅表：用末级 @6 查。多数末级是事件项，师傅表 event_id 是入口编号，
	// 命中属弱证据（仅日志用）；真正的执行判定走 shouldExecuteEvent 的事件表分支。
	if m := masterAtEvent(mapID, eventID); m != nil {
		kind := clickMaster
		switch m.Kind {
		case 3:
			kind = clickMedical
		case 4:
			kind = clickCleanse
		}
		ct := clickTarget{Kind: kind, Master: m, TargetID: m.ItemID, Label: m.Name, Source: "master"}
		if ev, ok := eventByID(mapID, eventID); ok {
			ct.Event = ev
		}
		return ct
	}

	// ③ 事件表：(地图, 末级@6) 有指令就是事件项。
	if ev, ok := eventByID(mapID, eventID); ok {
		return clickTarget{Kind: clickEvent, Event: ev, TargetID: eventID, Label: ev.Name, Source: "event"}
	}

	// ④ 认不出：绝不猜测。
	return clickTarget{Kind: clickUnknown}
}

// masterByItemID 按师傅 ItemID（次编号）找记录。
func masterByItemID(itemID uint32) *master {
	for i := range setup.masters {
		if setup.masters[i].ItemID == itemID {
			return &setup.masters[i]
		}
	}
	return nil
}

// eventByID 查事件表。(地图, 事件编号) 双键。
func eventByID(mapID uint16, eventID uint32) (*jyevents.Event, bool) {
	if setup.events == nil {
		return nil, false
	}
	return setup.events.Get(int(mapID), int(eventID))
}

// applyClickTargetTable 在末级点击被识别后执行功能。
//
// 只在 handler 确认 u16@16==0（末级）后调用。0x7D 菜单已由 D0 验证并先发出去，
// 这里只处理功能副作用；是否真正执行由 shouldExecuteEvent 三层门禁裁决。
// 不再写 (地图,@6) 记忆——旧 (地图,@8) 自动学习记忆已作废，无需重建。
func (c *Conn) applyClickTargetTable(mapID uint16, eventID uint32, ct clickTarget, offset16 int16) {
	switch ct.Kind {
	case clickUnknown:
		return
	case clickMaster:
		// 师傅身份只记日志。学武/消点仍走既有 dlgStage 对话链，这里不重复触发。
		c.log.Printf("[#%d] 末级识别：地图%d @6=%d → 师傅「%s」(ID %d, 来源%s)",
			c.id, mapID, eventID, ct.Label, ct.TargetID, ct.Source)
	case clickMedical, clickCleanse:
		c.log.Printf("[#%d] 末级识别：地图%d @6=%d → %s「%s」(主编号%d)",
			c.id, mapID, eventID, ct.Kind, ct.Label, ct.Master.Kind)
		if !shouldExecuteEvent(mapID, eventID, offset16) {
			c.log.Printf("[#%d] (地图%d,@6=%d) 未过末级/事件表/白名单三层门禁，仅识别不执行",
				c.id, mapID, eventID)
			return
		}
		c.runEventOn(int(mapID), eventID)
	case clickEvent:
		c.log.Printf("[#%d] 末级识别：地图%d @6=%d → 事件「%s」(来源%s)",
			c.id, mapID, eventID, ct.Label, ct.Source)
		if !shouldExecuteEvent(mapID, eventID, offset16) {
			c.log.Printf("[#%d] (地图%d,@6=%d) 未过末级/事件表/白名单三层门禁，仅识别不执行",
				c.id, mapID, eventID)
			return
		}
		c.runEventOn(int(mapID), eventID)
	}
}
