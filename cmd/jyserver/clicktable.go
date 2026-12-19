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
//  1. 0x7D 页面回显只由 handleClick6B 的 buildPage7D 构造：页 ID 原样取客户端 @6，
//     选项按事件表 type 从请求列表末尾倒取（见 docs/事件机制.md §2.1）。
//     旧的 buildClickAck（回显 @21/@23）已无生产调用点，2026-12-18 删除。
//  2. 事件执行只按 (地图,@6) 查事件表（见 handleClick6B / execClickEvent）。
//     事件自身的 验证: 守卫与 Enabled 负责安全性；取消/算了/参观这类项
//     在事件表无对应 id，天然无副作用。
//
// 完整证据：_re/d0/d0_npc_identity_truth.md、d0_medical_truth.md、
// 本仓库 .workbuddy-ai/memory/2026-12-09.md（21:20 / 21:40 两条）。
//
// 2026-12-10 清理：历史上的 click 目标识别/三层门禁链
// （resolveClickTarget / applyClickTargetTable / isFinalClick /
// shouldExecuteEvent / shouldRunEvent / clickTarget / clickKind）无生产调用点，
// 已全部删除。本文件只保留下面这个事件表查询函数。

import "jyserver/internal/jyevents"

// eventByID 查事件表。(地图, 事件编号) 双键。
// 生产调用点：execClickEvent —— 每次 0x6B 都按 (地图, @6) 查这里。
func eventByID(mapID uint16, eventID uint32) (*jyevents.Event, bool) {
	if setup.events == nil {
		return nil, false
	}
	return setup.events.Get(int(mapID), int(eventID))
}
