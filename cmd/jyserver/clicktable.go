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
//   - u16@16（偏移 16，有符号 i16）语义【未定案】。早前把它当"层级深度、
//     0=末级"是从拜师等 25 帧推广来的，2026-12-09 被用户实测推翻：
//     「新手点点明」整条对话走到底都没出现 0，值为 -7/-4/-2/-1/1，
//     正数负数都有。私服 事件程序.ecode 只解析 byte[9..12]（地图+事件值），
//     byte[16] 从未读取。故本文件保留该字段的解析供观察，但事件执行不再依赖它。
//
// 两条铁律（严格遵守"不猜机制"）：
//  1. 0x7D 菜单回显逻辑（buildClickAck）已逐字段验证，保留不动：
//     服务端只回显客户端 0x6B 自带的 @6 与 @21/@23，不查表。
//  2. 事件执行只按 (地图,@6) 查事件表（见 handleClick6B / execClickEvent）。
//     事件自身的 验证: 守卫与 Enabled 负责安全性；取消/算了/参观这类项
//     在事件表无对应 id，天然无副作用。
//
// 完整证据：_re/d0/d0_npc_identity_truth.md、d0_medical_truth.md、
// 本仓库 .workbuddy-ai/memory/2026-12-09.md（21:20 / 21:40 两条）。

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

// isFinalClick 是历史遗留判据（u16@16==0 = 末级），2026-12-09 已废弃。
//
// 保留仅为兼容旧测试与字段观察：实测「新手点点明」整链无 0，层级值有
// -7/-4/-2/-1/1。主流程 handleClick6B 已不再调用它，事件执行不看 @16。
func isFinalClick(offset16 int16) bool {
	return offset16 == 0
}

// shouldExecuteEvent 是历史遗留的三层门禁，2026-12-09 已废弃，主流程不再调用。
//
// 旧判据：① @16==0 ② 事件表命中且启用 ③ 真值白名单放行。
// 新行为：只要 (地图,@6) 命中启用的事件表条目就执行，安全性由事件自身的
// 验证: 守卫承担（语义已按私服对齐：验证:标记/物品 = 身上【没有】才通过，
// 见 internal/jyevents/exec.go 的 Cond）。
func shouldExecuteEvent(mapID uint16, eventID uint32, offset16 int16) bool {
	ev, ok := eventByID(mapID, eventID)
	if !ok || !ev.Enabled {
		return false
	}
	return shouldRunEvent(mapID, eventID)
}

// clickKind 是点击目标的权威功能分类。
type clickKind string

const (
	clickUnknown clickKind = ""        // 认不出：主流程只回菜单，不触发
	clickMaster  clickKind = "master"  // 师傅（学武/消点，Kind=1/2）
	clickMedical clickKind = "medical" // 医疗（Kind=3，事件表里有扣钱）
	clickCleanse clickKind = "cleanse" // 消杀气（Kind=4，事件表里有扣杀气）
	clickEvent   clickKind = "event"   // 纯事件（事件.csv 有指令，非师傅）
)

// clickTarget 是 (地图, 末级@6) 的权威解析结果。
type clickTarget struct {
	Kind     clickKind
	Master   *master         // Kind=master/medical/cleanse 时非空
	Event    *jyevents.Event // 命中事件表时非空
	TargetID uint32          // 师傅 ItemID 或事件 ID
	Label    string          // 师傅名 / 事件名（仅日志用）
	Source   string          // "saved" / "master" / "event"，排查用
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
		c.log.Infof("[#%d] 末级识别：地图%d @6=%d → 师傅「%s」(ID %d, 来源%s)",
			c.id, mapID, eventID, ct.Label, ct.TargetID, ct.Source)
	case clickMedical, clickCleanse:
		c.log.Infof("[#%d] 末级识别：地图%d @6=%d → %s「%s」(主编号%d)",
			c.id, mapID, eventID, ct.Kind, ct.Label, ct.Master.Kind)
		if !shouldExecuteEvent(mapID, eventID, offset16) {
			c.log.Infof("[#%d] (地图%d,@6=%d) 未过末级/事件表/白名单三层门禁，仅识别不执行",
				c.id, mapID, eventID)
			return
		}
		c.runEventOn(int(mapID), eventID)
	case clickEvent:
		c.log.Infof("[#%d] 末级识别：地图%d @6=%d → 事件「%s」(来源%s)",
			c.id, mapID, eventID, ct.Label, ct.Source)
		if !shouldExecuteEvent(mapID, eventID, offset16) {
			c.log.Infof("[#%d] (地图%d,@6=%d) 未过末级/事件表/白名单三层门禁，仅识别不执行",
				c.id, mapID, eventID)
			return
		}
		c.runEventOn(int(mapID), eventID)
	}
}
