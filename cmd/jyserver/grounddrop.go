package main

// 玩家丢弃 / 拾取 —— 私服 `扔物品.ecode` 的逐行转录。
//
// ⚠️ 与 drop.go 的「怪物掉落」是两套互不相干的协议：
//
//	drop.go        怪物死亡掉落：S→C 0xE4 出现 / 0x77 入包 / 0xE8 消失，
//	               C→S 0xE4 手动拾取（只带 2 字节格坐标）。
//	grounddrop.go  玩家从背包往外拖：C→S 0x0D 丢弃 / 0x0F 拾取（本文件）。
//
// ── 帧格式（全部照 `扔物品.ecode` 的拼包语句，已用 Go 服实测上行帧核对）──
//
//	C→S 0x0D len=9   <u32 itemID><u8 状态><u32 坐标>              丢弃请求
//	C→S 0x0F len=9   同上                                         拾取请求
//	S→C 0x0D len=17  <u32 账号><u32 itemID><u8 状态><u32 坐标>    地上物品出现
//	S→C 0x10 len=13  <u32 itemID><u8 状态><u32 坐标>              拾取成功（只发拾取者）
//	S→C 0x11 len=17  <u32 账号><u32 itemID><u8 状态><u32 坐标>    别人捡走了
//
// 私服源码对应（1-based 的帧内下标，帧 = F4 44 <总长> <cmd> <载荷>）：
//
//	物品名封包10 = 四字节十六转十 ([5][6][7][8])    → itemID
//	物品名状态   = [9]                              → 状态
//	物品名地址10 = 四字节十六转十 ([10][11][12][13]) → 坐标
//
// 实测上行样本（jyserver.log 16:56:00.753）：
//
//	A9 AC 00 00 C8 92 22 FD 0B
//	→ itemID = 0x0000ACA9 = 44201 稻米种子
//	→ 状态   = 0xC8 = 200（装备数据.csv 耐久列，稻米种子正是 200）
//	→ 坐标   = 0x0BFD2292
//
// 私服源码注释里还留着一帧完整的下行样本，字段宽度完全对得上：
//
//	"F4 44 11 0D 83 06 46 00 CE AF 00 00 3C CF 04 49 04"
//	→ 账号 0x00460683 / itemID 0xAFCE=45006 钓竿 / 状态 0x3C=60（钓竿耐久正是 60）/ 坐标 0x044904CF
//
// ── 私服原码（`扔物品.ecode`，逐行对照用）──
//
// 丢弃物品子程序：
//
//	索引 = 根据IP取索引 (取回客户)
//	.如果真 (索引 == 0) → _Lib0Cmd13 ()                       ' 断开
//	丢弃物品封包 = _Lib0Cmd100 (丢弃封包, " ", )              ' 按空格切成字节
//	.如果真 (_Lib0Cmd56 (丢弃物品封包) < 13) → _Lib0Cmd13 ()   ' 帧总长 < 13 断开
//	物品名封包10 = 四字节十六转十 ([5][6][7][8])
//	物品名状态   = [9]
//	物品名地址   = [10][11][12][13]
//	' 检测能否被交易
//	.计次循环首 (_Lib0Cmd56 (物品), i)
//	    .如果真 (物品[i].ID == 物品名封包10)
//	        .如果真 (物品[i].是否可以交易 == "0")
//	            左上通知 ("此物品不能丢弃", 取回客户)
//	            _Lib0Cmd13 ()
//	        .如果真结束
//	        _Lib0Cmd12 ()                                     ' 跳出循环
//	    .如果真结束
//	.计次循环尾 ()
//	.如果真 (背包检测 (物品名封包10, "1", 取回客户) == 假) → _Lib0Cmd13 ()
//	技能删除物品 (物品名封包10, "1", 取回客户)
//	全局扔地上物品数组 += { 物品ID, 物品状态, 物品坐标, 扔物品人员ID, 物品地图 }
//	发同一场景人员封包 ("F4 44 11 0D " + 账号(4) + 物品ID(4) + 状态(1) + 坐标(4), 地图, 取回客户)
//	_Lib0Cmd62 (丢弃物品封包)                                  ' 释放数组，不是发送
//
// 捡取丢弃物品：
//
//	索引 = 根据IP取索引 (取回客户)
//	.如果真 (索引 == 0) → _Lib0Cmd13 ()
//	分割发来封包 = _Lib0Cmd100 (发来封包, " ", )
//	.如果真 (_Lib0Cmd56 (分割发来封包) < 13) → _Lib0Cmd13 ()
//	物品名封包10 = 四字节十六转十 ([5][6][7][8])
//	物品名地址10 = 四字节十六转十 ([10][11][12][13])
//	成员数 = _Lib0Cmd56 (全局扔地上物品数组)
//	.计次循环首 (成员数, i)
//	    .如果真 (数组[成员数-i+1].物品ID   == 物品名封包10
//	          && 数组[成员数-i+1].物品坐标 == 物品名地址10
//	          && 数组[成员数-i+1].物品地图 == 角色[索引].地图)
//	        发送数据 ("F4 44 0D 10 " + 物品ID(4) + 状态(1) + 坐标(4), 取回客户)
//	        发同一场景人员封包 ("F4 44 11 11 " + 账号(4) + 物品ID(4) + 状态(1) + 坐标(4), 地图, 取回客户)
//	        物品保存 (物品ID, 账号, 200)
//	        删除数组[成员数-i+1]
//	        _Lib0Cmd12 ()                                     ' 跳出循环
//	    .如果真结束
//	.计次循环尾 ()
//	_Lib0Cmd62 (分割发来封包)
//
// 进地图发地上物品封包：
//
//	.计次循环首 (全局扔地上物品数组, i)
//	    .如果真 (数组[成员数-i+1].物品地图 == 角色[索引].地图)
//	        发送数据 ("F4 44 11 0D " + 扔物品人员ID(4) + 物品ID(4) + 状态(1) + 坐标(4), 取回客户)
//	    .如果真结束
//	.计次循环尾 ()
//
// ── 两条要点 ──
//
//  1. `_Lib0Cmd62` 是**释放分割数组**，不是回显请求。证据 `F5.ecode:59-61`：
//     `.计次循环尾 () / _Lib0Cmd62 (分割封包2) / _Lib0Cmd62 (过来封包2) / _Lib0Cmd13 ()`；
//     而且 `窗口1程序集.ecode:975` 每解析完一个包都调一次（对所有命令）。
//     所以丢弃成功后**服务端不给丢弃者发任何东西**，地上那件东西是客户端自己画的。
//     这里严格照此执行：不发回声帧。
//
//  2. 坐标是**不透明 4 字节**。私服从不解释它，只「存下来 + 原样回发」，
//     匹配时拿它当整数比大小。本实现同样不解释、不换算、不猜 x/y。

import (
	"encoding/binary"
	"fmt"
	"sync"

	"jyserver/internal/jyevents"
)

const (
	cmdDropReq0D   = 0x0D // C→S 丢弃；S→C 地上物品出现（同号双向，靠方向区分）
	cmdPickupReq0F = 0x0F // C→S 拾取（S→C 0x0F 是客户端的 default 分支，私服也不回）
	cmdPickupOK10  = 0x10 // S→C 拾取成功
	cmdDropGone11  = 0x11 // S→C 别人捡走了

	// dropPayloadLen 是 0x0D / 0x0F 上行载荷长度：itemID(4) + 状态(1) + 坐标(4)。
	dropPayloadLen = 9
	// groundFrameLen 是 0x0D / 0x11 下行载荷长度：账号(4) + itemID(4) + 状态(1) + 坐标(4)。
	groundFrameLen = 13
)

// dropNotifySelf 控制「丢弃后是否把同一帧 13 字节 0x0D 也发给丢弃者本人」。
//
// **实测必须开**，这是本服与私服原码唯一的已知行为差异，有对照实验支撑：
//
//	回声=开，长度校验严格(==9)：客户端发出 0x0F(10 字节) → 被服务端丢掉 → 「点了没反应」
//	回声=关，长度校验放宽(>=9)：客户端**一个 0x0F 都不发** → 「点不动」
//	                          （jyserver.log 17:37:18 丢弃后到 17:37:26 只有 0x06 移动帧）
//
// 结论：这个客户端只把**服务端权威下发**的地面物品当可拾取对象；自己刚丢的那件
// 只是本地乐观绘制的装饰，点击时不产生任何包。私服原码不发这一帧
// （`_Lib0Cmd62` 是释放数组，见文件头），是因为私服客户端版本不同。
//
// 广播给同图**其他人**的帧与私服完全一致，这一条只影响丢弃者自己的收包。
// 别为了「照抄私服」把它关掉 —— 关掉就等于丢弃功能不可用。
const dropNotifySelf = true

// groundDrop 是地上一件玩家丢弃物，对应私服 `全局扔地上物品数组` 的一条
// （`扔地上物品属性类`：物品ID / 物品状态 / 物品坐标 / 扔物品人员ID / 物品地图）。
type groundDrop struct {
	ItemID uint32
	State  byte   // 丢弃时的物品状态（实测是耐久）
	Coord  uint32 // 不透明坐标，原样回发
	Owner  uint32 // 扔物品人员ID（账号）
	MapID  uint16
}

// groundDrops 是全局地面物品表。跨连接共享，所有读写都必须走 groundMu。
var (
	groundMu    sync.Mutex
	groundDrops []groundDrop
)

// parseDropPayload 解析 0x0D / 0x0F 的载荷前 9 字节。
//
// **长度是「至少 9」，不是「恰好 9」** —— 这是照私服来的：
// 私服写的是 `_Lib0Cmd56(分割发来封包) < 13 → _Lib0Cmd13()`，即帧总长 ≥ 13
// （= 头 4 字节 + 载荷 9 字节）就放行，后面多出来的字节它根本不看。
//
// 实测（jyserver.log 2026-12-08 17:29）：
//
//	丢弃 0x0D len=9   A9 AC 00 00 C8 1C 23 42 0C
//	拾取 0x0F len=10  A9 AC 00 00 C8 1C 23 42 0C 2D   ← 前 9 字节完全相同，多 1 字节
//	拾取 0x0F len=10  A9 AC 00 00 C8 0B 23 61 0C 91   ← 多出的字节是变值（45 / 145）
//
// 第 10 字节含义未定（可能是拾取数量或剩余负重），私服不读它，本服也不读。
// 之前写成 `!= 9` 导致所有 0x0F 被整条丢弃、拾取从不记账 —— 别再收紧成等号。
//
// 私服对畸形包直接 `_Lib0Cmd13()` 断开；本服一律「记日志 + 忽略」，
// 不因为一个坏包踢人 —— 这是本文件唯一的偏差，与协议无关。
func parseDropPayload(args []byte) (itemID uint32, state byte, coord uint32, ok bool) {
	if len(args) < dropPayloadLen {
		return 0, 0, 0, false
	}
	return binary.LittleEndian.Uint32(args[0:4]), args[4], binary.LittleEndian.Uint32(args[5:9]), true
}

// buildGroundFrame 构造 S→C 0x0D / 0x11 的 13 字节载荷：
// <u32 账号><u32 itemID><u8 状态><u32 坐标>。
func buildGroundFrame(account, itemID uint32, state byte, coord uint32) []byte {
	b := make([]byte, groundFrameLen)
	binary.LittleEndian.PutUint32(b[0:], account)
	binary.LittleEndian.PutUint32(b[4:], itemID)
	b[8] = state
	binary.LittleEndian.PutUint32(b[9:], coord)
	return b
}

// buildPickupOK 构造 S→C 0x10 的 9 字节载荷：<u32 itemID><u8 状态><u32 坐标>。
func buildPickupOK(itemID uint32, state byte, coord uint32) []byte {
	b := make([]byte, dropPayloadLen)
	binary.LittleEndian.PutUint32(b[0:], itemID)
	b[4] = state
	binary.LittleEndian.PutUint32(b[5:], coord)
	return b
}

// canDrop 对应私服 `物品[i].是否可以交易 == "0"` → 「此物品不能丢弃」。
//
// 装备数据.csv 的「交易」列 0 = 不可交易，非 0 = 可交易。
// 药品表没有这一列（私服取的是物品实例上的字段），一律放行。
func canDrop(itemID uint32) bool {
	if setup.tables == nil {
		return true
	}
	if e := setup.tables.Equipment[itemID]; e != nil {
		return e.Trade != 0
	}
	return true
}

// handleDrop0D 处理 C→S 0x0D：对应私服 `丢弃物品子程序`。
func handleDrop0D(c *Conn, args []byte) {
	itemID, state, coord, ok := parseDropPayload(args)
	if !ok {
		c.log.Debugf("[#%d] 0x0D 长度 %d 不是丢弃请求，忽略", c.id, len(args))
		return
	}
	if !canDrop(itemID) {
		// 私服：左上通知("此物品不能丢弃") + 断开连接。本服只提示，不断线。
		c.log.Infof("[#%d] 丢弃被拒：物品 %d 不可交易（装备数据 交易列=0）", c.id, itemID)
		c.sendSysText("此物品不能丟棄")
		return
	}

	// 技能删除物品(id, 1)：背包 -1。
	//
	// 私服在这之前有 `背包检测(id, 1)`，失败就 `_Lib0Cmd13()` 断开。本服不照抄，
	// 原因是**两边背包不同源**：
	//   客户端背包的权威在客户端（0x1E 物品区 + 历次 0x77 累积），
	//   服务端 `evState.Items` 只记「经过本服 0x77 的那些」。
	// 玩家身上凡是没走过 0x77 的东西（旧档、GM 改档、以后还没实现的入包路径），
	// 账本里都是 0 —— 照抄踢人会把正常玩家踢下线。
	//
	// 代价要认：服务端不再校验「你真有这件东西」，改包能凭空丢出可交易物品，
	// 丢出去再捡回来就是刷物品。单机私服可接受；要做多人就得先把背包权威挪到服务端。
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	if c.evState.Items[int(itemID)] > 0 {
		c.evState.Items[int(itemID)]--
	} else {
		c.log.Infof("[#%d] 丢弃：物品 %d 不在背包账本里（have=0），仍放行", c.id, itemID)
	}
	left := c.evState.Items[int(itemID)]
	if left <= 0 {
		delete(c.evState.Items, int(itemID))
		left = 0
	}
	acc := c.account
	mp := c.lastMap
	c.mu.Unlock()
	c.saveItem(int(itemID), left)

	// 全局扔地上物品数组 += 一条
	d := groundDrop{ItemID: itemID, State: state, Coord: coord, Owner: acc, MapID: mp}
	groundMu.Lock()
	groundDrops = append(groundDrops, d)
	total := len(groundDrops)
	groundMu.Unlock()

	// 发同一场景人员封包(13B 0x0D, 地图, 取回客户) —— 排除自己。
	sent := c.broadcastSameMap(cmdDropReq0D, buildGroundFrame(acc, itemID, state, coord))

	// 对照实验（2026-12-08 17:25）：额外把同一帧正牌 13 字节 0x0D 发给丢弃者本人。
	//
	// 为什么加：私服原码确实不发（见文件头 `_Lib0Cmd62` 那条），照抄之后实测
	// 「客户端画得出地面物品，但点它一个包都不发」，捡不起来。
	// 怀疑客户端把「自己刚丢的那件」画成了纯装饰（本地乐观显示），
	// 只有收到服务端权威的 0x0D 才转成可点对象。
	//
	// 这一条是**唯一**偏离私服原码的地方，且只影响丢弃者自己的收包，
	// 广播给别人的帧一个字都没变。验完就删：见 dropNotifySelf。
	if dropNotifySelf {
		if err := c.send(cmdDropReq0D, buildGroundFrame(acc, itemID, state, coord)); err != nil {
			c.log.Errorf("[#%d] 回 0x0D 给丢弃者失败: %v", c.id, err)
		}
	}

	c.log.Infof("[#%d] 丢弃：item=%d 状态=%d 坐标=0x%08X 地图=%d → 地面（同图广播 %d 人，回自己=%v，地面共 %d 件，背包剩 %d）",
		c.id, itemID, state, coord, mp, sent, dropNotifySelf, total, left)
}

// pickupTombAll 一次把整具白骨的所有物品收进背包。
//
// 仿真服真机（2026-12-16 22:48，截图「共計獲得物品23件」）+ 官服《死亡教學》
// 「若拾骨之玩家無法負荷骸骨上的裝備物品…」都说明：捡骨是**整骨一次搬走**，
// 不是玩家逐件点击。旧实现照私服地面物品 `扔物品.ecode` 一件一取，与官服不符。
//
// 回包口径：骨上每件物品各一帧 0x10（客户端靠它删掉墓碑管理器里的每条记录）
// 和一帧 0x11 广播；入包逐件 0x77（与已验证的单件拾取一致），账本聚合后一次落盘；
// 全部结束后只发一条合计 0x14 滚动通知，不逐件发到账提示。
func (c *Conn) pickupTombAll(t *tombstone, state byte) {
	tombMu.Lock()
	items := append([]tombItem(nil), t.Items...)
	tombMu.Unlock()
	if len(items) == 0 {
		return
	}
	removeTombstone(t) // 内存表 + 库行一起清掉

	owner, mapID := t.Owner, t.MapID
	counts := make(map[int]int, len(items))
	for _, it := range items {
		ix, iy := t.itemCoord(it)
		// 0x10 必须保留墓碑高 16 位，否则客户端不会从墓碑管理器删记录。
		if err := c.send(cmdPickupOK10, buildPickupOK(0x00010000|it.ID, state, tombCoord(ix, iy))); err != nil {
			c.log.Errorf("[#%d] 整骨拾取回 0x10 失败: %v", c.id, err)
		}
		broadcastMap(cmdDropGone11,
			buildTombItemFrame(cmdDropGone11, owner, it.ID, it.State, ix, iy), mapID, nil)
		if err := c.sendItemIn(uint16(it.ID), it.State, 1, 0); err != nil {
			c.log.Errorf("[#%d] 整骨拾取补发 0x77 失败: %v", c.id, err)
		}
		counts[int(it.ID)]++
	}

	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	for id, n := range counts {
		c.evState.Items[id] += n
	}
	// saveItems 写的是**绝对值**（intKVChanges 把值原样 Upsert，<=0 才是删除）。
	// 之前这里误传了本次增量 counts，导致重登后堆叠物品只剩「这次捡到的件数」，
	// 真机表现为材料变少、堆叠物消失。必须把累加后的账本值写回去。
	saved := make(map[int]int, len(counts))
	for id := range counts {
		saved[id] = c.evState.Items[id]
	}
	c.mu.Unlock()
	c.saveItems(saved)

	// 拾骨不逐件发到账提示（会刷屏），只在全部结束后发一条合计滚动提示（0x1A 左上角滚动讯息）。
	if len(items) > 1 {
		c.sendSysText(fmt.Sprintf("共計獲得物品%d件", len(items)))
	}
	c.log.Infof("[#%d] 整骨拾取：骨主=%d 地图=%d (%d,%d)，共 %d 件 %d 类",
		c.id, owner, mapID, t.X, t.Y, len(items), len(counts))
}

// handlePickup0F 处理 C→S 0x0F：对应私服 `捡取丢弃物品`。
func handlePickup0F(c *Conn, args []byte) {
	itemID, state, coord, ok := parseDropPayload(args)
	if !ok {
		c.log.Debugf("[#%d] 0x0F 长度 %d 不是拾取请求，忽略", c.id, len(args))
		return
	}

	c.mu.Lock()
	mp := c.lastMap
	acc := c.account
	c.mu.Unlock()

	// 从数组尾部往前找（私服 `成员数 - i + 1` 就是这个方向：后丢的先捡到）。
	// 三个字段全都要相等：物品ID + 物品坐标 + 物品地图。
	groundMu.Lock()
	idx := -1
	for i := len(groundDrops) - 1; i >= 0; i-- {
		g := groundDrops[i]
		if g.ItemID == itemID && g.Coord == coord && g.MapID == mp {
			idx = i
			break
		}
	}
	var g groundDrop
	if idx >= 0 {
		g = groundDrops[idx]
		groundDrops = append(groundDrops[:idx], groundDrops[idx+1:]...)
	}
	groundMu.Unlock()

	if idx < 0 {
		// 墓碑物品：客户端点白骨上的东西发的也是 0x0F（与地面物品同一帧），
		// 只是坐标低/高 16 位是墓碑的 x/y，itemID 高 16 位 = 1 是墓碑标志。
		// 官服/仿真服对这帧是整骨一次收走（真机 23 件一次拾取），统一走 pickupTombAll；
		// 不再保留按 itemID 逐件匹配的单件捡骨兜底。
		x, y := uint16(coord), uint16(coord>>16)
		if itemID&0xFFFF0000 != 0 {
			if t := findTombForPickup(acc, itemID, x, y, mp); t != nil {
				c.pickupTombAll(t, state)
				return
			}
		}
		// 私服匹配不到就什么都不发（整段没有 else 分支）。
		c.log.Infof("[#%d] 拾取未命中：item=%d 坐标=0x%08X 地图=%d（地面表/白骨表里都没有这一条）",
			c.id, itemID, coord, mp)
		return
	}

	// 发送数据("F4 44 0D 10 " + 物品ID + 状态 + 坐标, 取回客户) —— 只发拾取者。
	// 状态/坐标取**地面记录里的**，不是请求里的（私服也是用数组字段）。
	if err := c.send(cmdPickupOK10, buildPickupOK(g.ItemID, g.State, g.Coord)); err != nil {
		c.log.Errorf("[#%d] 发 0x10 失败: %v", c.id, err)
	}
	// 发同一场景人员封包("F4 44 11 11 " + 账号 + 物品ID + 状态 + 坐标, 地图, 取回客户)
	sent := c.broadcastSameMap(cmdDropGone11, buildGroundFrame(acc, g.ItemID, g.State, g.Coord))

	// 物品保存(id, 账号, 200) → 本服写 Items 账本 + 按物品域落盘。
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	c.evState.Items[int(g.ItemID)]++
	got := c.evState.Items[int(g.ItemID)]
	c.mu.Unlock()
	c.saveItem(int(g.ItemID), got)
	c.sendItemGainMsg(uint16(g.ItemID), 1) // 到账提示，骨上/地面拾取口径一致

	c.log.Infof("[#%d] 拾取：item=%d 状态=%d 坐标=0x%08X 地图=%d（原主人 %d，同图广播 %d 人，背包共 %d）",
		c.id, g.ItemID, g.State, g.Coord, mp, g.Owner, sent, got)
}

// sendGroundDrops 对应私服 `进地图发地上物品封包`：把该地图上的丢弃物逐条
// 按 13 字节 0x0D 发给刚落地的人。私服从数组尾部往前发（新的先发）。
func (c *Conn) sendGroundDrops(mapID uint16) int {
	groundMu.Lock()
	list := make([]groundDrop, 0, len(groundDrops))
	for i := len(groundDrops) - 1; i >= 0; i-- {
		if groundDrops[i].MapID == mapID {
			list = append(list, groundDrops[i])
		}
	}
	groundMu.Unlock()

	for _, g := range list {
		if err := c.send(cmdDropReq0D, buildGroundFrame(g.Owner, g.ItemID, g.State, g.Coord)); err != nil {
			c.log.Debugf("[#%d] 补发地上物品失败（地图 %d）: %v", c.id, mapID, err)
			break
		}
	}
	return len(list)
}

// resetGroundDrops 清空地面表（只给单测用，避免用例之间互相污染）。
func resetGroundDrops() {
	groundMu.Lock()
	groundDrops = nil
	groundMu.Unlock()
}
