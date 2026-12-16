package main

// 玩家战败链：被打到 0 血 → 结束战斗 → 回出生点 → 掉骨 → 最高级非基本武功 -1。
//
// ── 流程（至尊服 `进入战斗程序集.ecode` 0xE5 分支 + 官服规则，2026-12-15 定案）──
//
//	怪打我致血 ≤ 0 → 服务端打战败标记 + 血置 1，并**主动**走离场收尾
//	  → 离场四连：0x81 02 / 0x82 常态 / 0xE6 / 0x7B 18 01 <1>
//	  → 「你已死亡」提示
//	  → 最高等级非基本武功（排除 8001~8015）降 1 级，≥2 才掉 → 0x70 刷新
//	  → 死亡地点生成墓碑 + 身上装备挂骨
//	  → 回建角城市出生点（sendSceneEntry 落地序列）
//	客户端若随后补发 C→S 0xE5，由 battleLeaveDone 幂等拦掉，不会重复收尾。
//
// 与至尊服有意不同：
//   - 不做替身娃娃 40270 / 实战 100000 门槛 / 随机掉级：用户 2026-12-15 明确选
//     「最高等级非基本武功 -1」，不照搬私服的随机掉级；
//   - 不做随机掉武器：原版是「身上所有物品掉在尸体上」，本服把已穿装备全部挂骨。
//
// ── 白骨持久化（2026-12-15 二轮实测后补）──
//
// 内存表 tombstones 只是缓存，权威在 jystore.tombstone（全局表，见 docs/存档结构.md）。
// 生死、捡骨、10 分钟转无名、授权变更都即时落库；进程启动 loadTombstones 重建。
// 死者账号只是 owner，捡骨可能是被授权的别人，所以不挂 players 外键。
//
// ── 白骨/捡骨协议（客户端 loginp_unpacked.exe 逆向，2026-12-15）──
//
//	S→C 0xAC 子命令 6  墓碑实体：06 <u32 账号> <u8 样式> <名字字节串>
//	                      样式 0 = 删墓碑；1..6 = 建墓碑（客户端 style-1 做样式索引）
//	S→C 0x0D 13B      地上/墓碑物品：<u32 账号><u32 itemID><u8 状态><u32 坐标>
//	                      itemID 高 16 位 == 1 → 挂到墓碑物品管理器，否则普通地面物品
//	                      墓碑坐标低 16 位 = x、高 16 位 = y
//	S→C 0x11 13B      物品被捡走：同上格式（客户端从墓碑管理器删记录）
//	S→C 0x29          <u32 账号><u8 1=授权捡取 / 2=取消授权>
//	C→S 0x0F          拾取请求：<u32 itemID><u8 状态><u32 坐标>（与地面物品同一帧）
//
// 墓碑 10 分钟变无名骸骨由服务端定时驱动：重发 0x11(旧主人) + 0x0D(账号 0)，
// 客户端 0x828084 在账号 0 时用「無名墓碑」名字，此时任何人都可捡。

import (
	"encoding/binary"
	"sort"
	"sync"
	"time"

	"jyserver/internal/jystore"
)

const (
	cmdTombAuth29  = 0x29
	cmdTombSceneAC = 0xAC

	// 客户端 0x7e3b10 用 style-1 索引全局墓碑样式表（≤5），所以 1..6 合法。
	tombStyle = byte(1)

	// 白骨保留时间；到期变无名骸骨，允许任何人捡。
	tombLifetime = 10 * time.Minute

	// 出生地图写进存档，重登后战败仍回建角城市。
	attrBirthMap = "出生地图"
)

// tombItem 是挂在一具白骨上的一件物品。
//
// X/Y 是客户端 0x0D 里下发的**每件物品自己的坐标**。同一物品有多件时，
// 必须逐件给不同坐标：客户端墓碑物品管理器的记录键是
// (x, y, itemID低16, itemID高16, 0/1标志)，同坐标同物品的多帧会被它当成同一条，
// 玩家点完可见记录后服务端骨上还会剩一堆「看不见」的重复件（2026-12-15 实测）。
// HasCoord=false 是老存档/单测的旧格式，取骨坐标 t.X/t.Y 兼容。
type tombItem struct {
	ID       uint32
	State    byte
	X, Y     uint16
	HasCoord bool
}

// tombstone 是服务端保存的一具白骨。
//
// Owner 是死者账号，即便变无名骸骨也保留（用于广播 0x11 删除旧记录）；
// Anonymous 为真时不再校验捡取权限。
type tombstone struct {
	DBID      int64 // jystore.tombstone.id，0 = 还没落库
	Owner     uint32
	Name      []byte
	MapID     uint16
	X, Y      uint16
	Items     []tombItem
	Born      time.Time
	Anonymous bool
	Permits   map[uint32]bool // 授权捡取这份骨的账号
}

// persist 把内存白骨快照写进存档。必须在 tombMu 外调用（SQLite 是同步 IO）。
// 骨上物品被捡空时由调用方直接删库行，不走到这里。
func (t *tombstone) persist() {
	if setup.store == nil || t.DBID < 0 {
		return
	}
	tombMu.Lock()
	s := jystore.Tombstone{
		ID: t.DBID, Owner: t.Owner, Name: append([]byte(nil), t.Name...),
		MapID: t.MapID, X: t.X, Y: t.Y, Born: t.Born, Anonymous: t.Anonymous,
	}
	for _, it := range t.Items {
		s.Items = append(s.Items, jystore.TombItem{
			ID: uint16(it.ID), State: it.State, X: it.X, Y: it.Y, HasCoord: it.HasCoord,
		})
	}
	for acc := range t.Permits {
		s.Permits = append(s.Permits, acc)
	}
	sort.Slice(s.Permits, func(i, j int) bool { return s.Permits[i] < s.Permits[j] })
	tombMu.Unlock()
	if err := setup.store.PutTombstone(&s); err != nil {
		tombLogErr("白骨 %d 存档失败: %v", t.DBID, err)
		return
	}
	t.DBID = s.ID // 回填自增主键（首次落库）
}

// loadTombstones 启动时从存档重建内存白骨表，并启动超时定时器。
func loadTombstones() {
	if setup.store == nil {
		return
	}
	list, err := setup.store.LoadTombstones()
	if err != nil {
		tombLogErr("读取白骨存档失败: %v", err)
		return
	}
	tombMu.Lock()
	tombstones = nil
	for _, s := range list {
		permits := map[uint32]bool{}
		for _, acc := range s.Permits {
			permits[acc] = true
		}
		tomb := &tombstone{
			DBID: s.ID, Owner: s.Owner, Name: s.Name, MapID: s.MapID,
			X: s.X, Y: s.Y, Born: s.Born, Anonymous: s.Anonymous, Permits: permits,
		}
		for _, it := range s.Items {
			tomb.Items = append(tomb.Items, tombItem{
				ID: uint32(it.ID), State: it.State,
				X: it.X, Y: it.Y, HasCoord: it.HasCoord,
			})
		}
		tombstones = append(tombstones, tomb)
	}
	n := len(tombstones)
	tombMu.Unlock()
	startTombTickerGlobal()
	if n > 0 {
		tombLogf("已载入 %d 具白骨（含挂骨物品，重启后仍可捡）", n)
	}
}

// tombLogf / tombLogErr 由 main.go 注入日志输出，避免在 death.go 里依赖全局 log 变量。
var tombLogf = func(format string, args ...any) {}
var tombLogErr = func(format string, args ...any) {}

// removeTombstone 从内存表移除并删库行（最后一件物品被捡走时用）。
func removeTombstone(t *tombstone) {
	tombMu.Lock()
	for i, x := range tombstones {
		if x == t {
			tombstones = append(tombstones[:i], tombstones[i+1:]...)
			break
		}
	}
	tombMu.Unlock()
	if setup.store != nil && t.DBID > 0 {
		if err := setup.store.DeleteTombstone(t.DBID); err != nil {
			tombLogErr("删除白骨 %d 存档失败: %v", t.DBID, err)
		}
	}
}

var (
	tombMu     sync.Mutex
	tombstones []*tombstone
	tombTicker sync.Once
)

// buildTombEntityAC 构造 S→C 0xAC 子命令 6：<06><u32 账号><u8 样式><名字>。
// 样式 0 表示删墓碑（名字可空）。
func buildTombEntityAC(owner uint32, style byte, name []byte) []byte {
	p := make([]byte, 6, 6+len(name))
	p[0] = 6
	binary.LittleEndian.PutUint32(p[1:5], owner)
	p[5] = style
	p = append(p, name...)
	return p
}

// buildTombItemFrame 构造 13B 的 0x0D / 0x11 墓碑物品帧。
//
// itemID 的高 16 位必须置 1 —— 客户端 FUN_00660dc0 正是靠它选墓碑物品管理器
// （0x8284ac）而不是普通地面物品管理器（0x81a8d0）。
func buildTombItemFrame(cmd byte, owner, itemID uint32, state byte, x, y uint16) []byte {
	p := make([]byte, 13)
	binary.LittleEndian.PutUint32(p[0:4], owner)
	binary.LittleEndian.PutUint32(p[4:8], 0x00010000|(itemID&0xFFFF))
	p[8] = state
	binary.LittleEndian.PutUint16(p[9:11], x)
	binary.LittleEndian.PutUint16(p[11:13], y)
	return p
}

// assignTombItemCoords 给同物品的多件副本分配互不相同的展示坐标。
//
// 第一件留在骨坐标上（与旧行为一致）；第 n 件（n≥1）落在骨坐标右下的小网格。
// 客户端按 (x,y,itemID高16,itemID低16,标志) 识别一条地面记录，坐标相同就被当成
// 同一件，于是「看得见的记录」先耗尽、服务端骨上却还剩一堆重复件。
// 这里只改下发坐标，不改物品归属与账本；拾取时服务端按每件自己的坐标精确匹配。
func assignTombItemCoords(items []tombItem, x, y uint16) {
	seen := make(map[uint32]int, len(items))
	clamp := func(v uint32) uint16 {
		if v > 0xFFFF {
			return 0xFFFF
		}
		return uint16(v)
	}
	for i := range items {
		n := seen[items[i].ID]
		seen[items[i].ID] = n + 1
		if n == 0 {
			items[i].X, items[i].Y = x, y
		} else {
			// 8 列一圈，n=1 → (x+1,y+1)，n=8 → (x+8,y+1)，n=9 → (x+1,y+2)。
			items[i].X = clamp(uint32(x) + uint32((n-1)%8+1))
			items[i].Y = clamp(uint32(y) + uint32((n-1)/8+1))
		}
		items[i].HasCoord = true
	}
}

// itemCoord 返回物品下发用的坐标；老存档/单测没有逐件坐标时回落到骨坐标。
func (t *tombstone) itemCoord(it tombItem) (uint16, uint16) {
	if it.HasCoord {
		return it.X, it.Y
	}
	return t.X, t.Y
}

// buildTombAuth29 构造 S→C 0x29：<u32 账号><u8 1=授权 / 2=取消>。
func buildTombAuth29(owner uint32, grant bool) []byte {
	p := make([]byte, 5)
	binary.LittleEndian.PutUint32(p[0:4], owner)
	if grant {
		p[4] = 1
	} else {
		p[4] = 2
	}
	return p
}

// tombCoord 把 (x,y) 打包成客户端认的墓碑坐标：低 16 位 x、高 16 位 y。
func tombCoord(x, y uint16) uint32 {
	return uint32(x) | uint32(y)<<16
}

// markBattleDefeat 在怪打我扣到 0 血时由 sendCombatAck 调用。
//
// 服务端**主动**收尾：置战败标记、血托到 1、直接走 handleBattleLeaveE5。
// 2026-12-15 真机实测：第一场血空后客户端卡在战斗里，一直发 D8/DF 但就是不发
// 0xE5（重登后血已是 1 的第二场才会发），服务端干等造成双方互等死锁。
// 客户端随后那帧 0xE5 由 battleLeaveDone 幂等拦掉，四连与战败后续只走一次。
func (c *Conn) markBattleDefeat(curQi int) {
	c.mu.Lock()
	if c.battleDefeated || c.battleLeaveDone {
		c.mu.Unlock()
		return // 本场已血空过，不重复收尾
	}
	c.battleDefeated = true
	c.mu.Unlock()
	if curQi < 1 {
		c.addVitals(vitalsDelta{Qi: 1 - curQi})
	}
	handleBattleLeaveE5(c, nil)
}

// runDefeatAftermath 战败后续：回出生点 / 掉骨 / 武功掉级。
//
// 调用点只有 handleBattleLeaveE5，且离场四连**已经发完**，所以这里不再发 0x81。
// 死亡地点是离场前快照下来的（sendSceneEntry 会改 lastMap）。
func (c *Conn) runDefeatAftermath(deathMap, deathX, deathY uint16, owner uint32, name []byte, birthMap uint16) {
	c.log.Infof("[#%d] 战败后续：地图 %d (%d,%d) → 回城/掉骨/武功掉级",
		c.id, deathMap, deathX, deathY)

	c.sendSysText("你已死亡")

	// 掉骨：先脱装备（0x18 + 面板刷新），再把已穿装备 + 背包可转移物品
	// 一起挂到死亡地点的墓碑上（交易=0 的绑定物留包里）。
	items := c.defeatUnequipAll()
	items = append(items, c.defeatBackpackItems()...)
	c.spawnTombstone(owner, name, deathMap, deathX, deathY, items)

	// 武功掉级：等级最高的非基本武功 -1。
	c.defeatSkillDown()

	// 回建角城市出生点。没记过出生地图（老存档）就退回扬州。
	if _, ok := birthPointOf(birthMap); !ok {
		birthMap = 8105
	}
	bp, _ := birthPointOf(birthMap)
	c.sendSceneEntry(birthMap, bp.X, bp.Y, 0x07)
	c.startTombTicker()
}

// defeatUnequipAll 把 8 个装备槽全部卸下，返回挂骨用的物品列表。
//
// 直接复用 handleUnequipItem16 是为了让装备账本、强度重算、0x18 应答和面板刷新
// 与玩家手动脱装备走完全相同的路径，不在战败链里另写一套。
func (c *Conn) defeatUnequipAll() []tombItem {
	slots := make([]byte, 0, len(itemEquipSlotNames))
	for pos := range itemEquipSlotNames {
		slots = append(slots, pos)
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })

	var out []tombItem
	for _, pos := range slots {
		c.mu.Lock()
		id := equippedItemIDLocked(c, pos)
		dur := byte(c.evState.Attrs[itemEquipDuraAttrKey(pos)])
		c.mu.Unlock()
		if id == 0 {
			continue
		}
		handleUnequipItem16(c, []byte{0x01, pos})
		out = append(out, tombItem{ID: id, State: dur})
	}
	return out
}

// defeatBackpackItems 把背包里所有「可转移」物品摘下来准备挂骨。
//
// 判定就是私服丢弃规则 `物品[i].是否可以交易 == "0" → 此物品不能丢弃`（见
// grounddrop.go canDrop）：装备数据.csv「交易」列 0 = 绑定/不可转移，留包里；
// 其余全部挂骨，包括药品、材料、工具、礼盒等（官服规则：所有可转移物品都掉）。
//
// 账本与客户端同步：先按 class 聚合删掉 evState.Items 并 saveItem，
// 再逐件发 S→C 0x6B（官服删物品帧，与合成删材料一模一样），客户端才不会
// 在回城后仍显示已经掉在骨上的东西。
func (c *Conn) defeatBackpackItems() []tombItem {
	c.mu.Lock()
	ids := make([]int, 0, len(c.evState.Items))
	for id := range c.evState.Items {
		ids = append(ids, id)
	}
	sort.Ints(ids) // 顺序确定，便于复现与测试
	type removed struct {
		id    int
		count int
	}
	var gone []removed
	var out []tombItem
	for _, id := range ids {
		count := c.evState.Items[id]
		if count <= 0 || !canDrop(uint32(id)) {
			continue
		}
		dura := byte(loginItemDurability(uint32(id)))
		for i := 0; i < count; i++ {
			out = append(out, tombItem{ID: uint32(id), State: dura})
		}
		delete(c.evState.Items, id)
		gone = append(gone, removed{id: id, count: count})
	}
	c.mu.Unlock()

	for _, g := range gone {
		c.saveItem(g.id, 0)
		c.sendItemDel6B(uint16(g.id), g.count)
	}
	if len(gone) > 0 {
		c.log.Infof("[#%d] 战败掉背包：%d 类 %d 件可转移物品挂骨（绑定物留包）",
			c.id, len(gone), len(out))
	}
	return out
}

// defeatSkillDown 把等级最高的非基本武功降 1 级（等级 < 2 不掉），并发 0x70。
// 同级多门时取 ID 最小的，保证结果确定可测。
func (c *Conn) defeatSkillDown() (skillID, newLevel int, ok bool) {
	c.mu.Lock()
	if c.evState == nil || len(c.evState.Skills) == 0 {
		c.mu.Unlock()
		return 0, 0, false
	}
	bestID, bestLevel := 0, 0
	for id, lv := range c.evState.Skills {
		if id <= 0 || lv < 2 || isBasicSkill(uint16(id)) {
			continue
		}
		if lv > bestLevel || (lv == bestLevel && (bestID == 0 || id < bestID)) {
			bestID, bestLevel = id, lv
		}
	}
	if bestID == 0 {
		c.mu.Unlock()
		return 0, 0, false
	}
	c.evState.Skills[bestID] = bestLevel - 1
	c.mu.Unlock()

	c.saveSkill(bestID, bestLevel-1)
	study, jing := c.skill70PanelState()
	exp := 0
	c.mu.Lock()
	if c.evState != nil {
		exp = c.evState.Attrs[skillExpKey(bestID)]
	}
	c.mu.Unlock()
	if err := c.send(0x70, buildSkill70(uint16(bestID), study, jing,
		uint16(bestLevel-1), uint32(exp))); err != nil {
		c.log.Errorf("[#%d] 战败掉级后 0x70 刷新失败: %v", c.id, err)
	}
	c.log.Infof("[#%d] 战败掉级：武功 %d 等级 %d → %d", c.id, bestID, bestLevel, bestLevel-1)
	return bestID, bestLevel - 1, true
}

// spawnTombstone 在死亡地点建墓碑并把物品挂上去，广播给同图所有人（含自己）。
func (c *Conn) spawnTombstone(owner uint32, name []byte, mapID, x, y uint16, items []tombItem) {
	// 同物品多件必须给不同坐标，否则客户端只认一条记录（见 assignTombItemCoords）。
	assignTombItemCoords(items, x, y)
	// 一件物品都没有也建碑：官服战败后原地留尸体/墓碑，玩家回去能看到。
	t := &tombstone{
		Owner: owner, Name: append([]byte(nil), name...), MapID: mapID,
		X: x, Y: y, Items: items, Born: time.Now(), Permits: map[uint32]bool{},
	}
	tombMu.Lock()
	tombstones = append(tombstones, t)
	tombMu.Unlock()
	t.persist() // 死亡当场落库，重启/重登后还在

	c.broadcastSameMap(cmdTombSceneAC, buildTombEntityAC(owner, tombStyle, name))
	for _, it := range t.Items {
		ix, iy := t.itemCoord(it)
		frame := buildTombItemFrame(cmdDropReq0D, owner, it.ID, it.State, ix, iy)
		c.broadcastSameMap(cmdDropReq0D, frame)
	}
	c.log.Infof("[#%d] 掉骨：地图 %d (%d,%d)，账号 %d，挂骨 %d 件",
		c.id, mapID, x, y, owner, len(items))
}

// sendTombstones 进地图时补发现存的墓碑（sendSceneEntry 落地序列之后调用）。
func (c *Conn) sendTombstones(mapID uint16) int {
	tombMu.Lock()
	list := make([]*tombstone, 0, len(tombstones))
	for _, t := range tombstones {
		if t.MapID == mapID {
			list = append(list, t)
		}
	}
	tombMu.Unlock()

	n := 0
	for _, t := range list {
		style := tombStyle
		name := t.Name
		owner := t.Owner
		if t.Anonymous {
			owner, style, name = 0, tombStyle, []byte("無名墓碑")
		}
		if err := c.send(cmdTombSceneAC, buildTombEntityAC(owner, style, name)); err != nil {
			break
		}
		for _, it := range t.Items {
			ix, iy := t.itemCoord(it)
			if err := c.send(cmdDropReq0D, buildTombItemFrame(cmdDropReq0D,
				owner, it.ID, it.State, ix, iy)); err != nil {
				break
			}
			n++
		}
	}
	return n
}

// findTombItem 找与 (账号可见性, itemID, x, y, map) 匹配的墓碑物品。
//
// 返回墓碑指针、物品下标。无名骸骨或已授权账号都能捡；本人永远能捡。
func findTombItem(account, itemID uint32, x, y, mapID uint16) (*tombstone, int, bool) {
	tombMu.Lock()
	defer tombMu.Unlock()
	for _, t := range tombstones {
		if t.MapID != mapID {
			continue
		}
		if t.Owner != account && !t.Anonymous && !t.Permits[account] {
			continue
		}
		// 同物品多件已按逐件坐标下发，0x0F 回传的也是那一件的坐标，必须精确匹配。
		// 老存档/旧客户端发骨坐标时退回第一件同 ID 物品，保持兼容。
		fallback := -1
		for i, it := range t.Items {
			if it.ID != (itemID & 0xFFFF) {
				continue
			}
			ix, iy := t.itemCoord(it)
			if ix == x && iy == y {
				return t, i, true
			}
			if fallback < 0 && x == t.X && y == t.Y {
				fallback = i
			}
		}
		if fallback >= 0 {
			return t, fallback, true
		}
	}
	return nil, -1, false
}

// takeTombItem 从墓碑取下一件物品；墓碑空了就从表里移除。
// 注意：removeTombstone / persist 自己会拿 tombMu，必须在解锁后调用，否则死锁。
func takeTombItem(t *tombstone, idx int) tombItem {
	tombMu.Lock()
	it := t.Items[idx]
	t.Items = append(t.Items[:idx], t.Items[idx+1:]...)
	empty := len(t.Items) == 0
	tombMu.Unlock()
	if empty {
		removeTombstone(t) // 内存表 + 库行一起清掉
	} else {
		t.persist() // 骨上还剩东西：同步剩余物品
	}
	return it
}

// grantTombPickup 给 target 授权/取消捡取 owner 的白骨（S→C 0x29）。
func (c *Conn) grantTombPickup(owner, target uint32, grant bool) {
	tombMu.Lock()
	var affected []*tombstone
	for _, t := range tombstones {
		if t.Owner != owner {
			continue
		}
		if grant {
			t.Permits[target] = true
		} else {
			delete(t.Permits, target)
		}
		affected = append(affected, t)
	}
	tombMu.Unlock()
	// persist 内部会再拿 tombMu，必须在锁外调用。
	for _, t := range affected {
		t.persist()
	}
	if err := c.send(cmdTombAuth29, buildTombAuth29(owner, grant)); err != nil {
		c.log.Errorf("[#%d] 发 0x29 捡骨授权失败: %v", c.id, err)
	}
}

// startTombTicker 启动 10 分钟无名骸骨转换定时器（进程内只起一次）。
func (c *Conn) startTombTicker() { startTombTickerGlobal() }

// startTombTickerGlobal 是定时器本体，启动加载与首具白骨生成两条路径都调它。
func startTombTickerGlobal() {
	tombTicker.Do(func() {
		go func() {
			t := time.NewTicker(time.Minute)
			defer t.Stop()
			for range t.C {
				ageTombstones()
			}
		}()
	})
}

// ageTombstones 把超过 10 分钟的骨改判为无名骸骨，并向同图广播状态切换。
func ageTombstones() {
	now := time.Now()
	tombMu.Lock()
	var aged []*tombstone
	for i := len(tombstones) - 1; i >= 0; i-- {
		t := tombstones[i]
		if !t.Anonymous && now.Sub(t.Born) >= tombLifetime {
			t.Anonymous = true
			t.Permits = map[uint32]bool{}
			aged = append(aged, t)
		}
	}
	tombMu.Unlock()

	for _, t := range aged {
		t.persist() // 无名状态与授权清空也要落库，重启后不会又变回有名骨
		// 删旧主人记录 + 以账号 0 重发（客户端 0x828084 在账号 0 时画「無名墓碑」）。
		for _, it := range t.Items {
			ix, iy := t.itemCoord(it)
			old := buildTombItemFrame(cmdDropGone11, t.Owner, it.ID, it.State, ix, iy)
			newFrame := buildTombItemFrame(cmdDropReq0D, 0, it.ID, it.State, ix, iy)
			broadcastTombToMap(t.MapID, cmdDropGone11, old)
			broadcastTombToMap(t.MapID, cmdDropReq0D, newFrame)
		}
	}
}

// broadcastTombToMap 给在线同图玩家广播一帧墓碑相关包。
// 只从 online 表收集目标，发的时候不持 conn.mu（见 online.go 的锁序约定）。
func broadcastTombToMap(mapID uint16, cmd byte, payload []byte) int {
	return broadcastMap(cmd, payload, mapID, nil)
}

// resetTombstones 清空白骨表（只给单测用，避免用例之间互相污染）。
func resetTombstones() {
	tombMu.Lock()
	tombstones = nil
	tombMu.Unlock()
}

// tombSnapshot 返回当前白骨数量（单测用）。
func tombSnapshot() int {
	tombMu.Lock()
	defer tombMu.Unlock()
	return len(tombstones)
}
