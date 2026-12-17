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
//   - 替身娃娃 40270 按**官服死亡教学**实现（背包有就自动扣 1、免掉骨与掉级，
//     不论 PK 状态）；私服只在 pk状态=真 时检查，本服不照搬这个限制。
//   - 不做实战 100000 门槛 / 随机掉级：用户 2026-12-15 明确选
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
// 墓碑 10 分钟变无名骸骨由服务端推送驱动（客户端没有轮询帧）：重发 0x11(旧主人) + 0x0D(账号 0)，
// 客户端 0x828084 在账号 0 时用「無名墓碑」名字，此时任何人都可捡。
// 判定是惰性的（读骨入口先刷新一次），推送由指向「最早到期那具骨」的唯一定时器触发。

import (
	"encoding/binary"
	"fmt"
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

	// 替身娃娃：官服死亡教学明确「背包里放一个，死亡时自动扣除一个，
	// 不掉骸骨、不扣武功等级」。商城.csv / 装备数据.csv 均用这个 ID。
	substituteDollItemID = 40270

	// 追魂令：官服死亡教学「以滑鼠右鍵點擊追魂令即可使用，
	// 需為未變成無名屍骨前的骸骨才能使用」。装备数据.csv itemID 63585。
	soulRecallCharmID = 63585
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
	scheduleTombExpiry()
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
	// 骨没了，定时器可能还指着它；重排到剩余骨里最早到期的那具。
	scheduleTombExpiry()
}

var (
	tombMu     sync.Mutex
	tombstones []*tombstone

	// tombTimer 是唯一的「无名化」定时器，只指向当前最早到期的那具骨；
	// 没有未匿名骨时为 nil（不占任何唤醒）。取代原先每分钟空转的 ticker。
	// 锁序：先 tombMu 再 tombTimerMu（scheduleTombExpiry 两者同时持有）。
	tombTimerMu sync.Mutex
	tombTimer   *time.Timer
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

// runDefeatAftermath 战败后续：回出生点 /（替身娃娃免罚或）掉骨 / 武功掉级。
//
// 调用点只有 handleBattleLeaveE5，且离场四连**已经发完**，所以这里不再发 0x81。
// 死亡地点是离场前快照下来的（sendSceneEntry 会改 lastMap）。
func (c *Conn) runDefeatAftermath(deathMap, deathX, deathY uint16, owner uint32, name []byte, birthMap uint16) {
	c.log.Infof("[#%d] 战败后续：地图 %d (%d,%d) → 回城/掉骨/武功掉级",
		c.id, deathMap, deathX, deathY)

	c.sendSysText("你已死亡")

	// 替身娃娃优先于掉骨判定：先扣掉它，剩余背包物品才不会被挂到骨上。
	// 有娃娃就直接跳过脱装备、掉骨与掉级，只保留「回记录点」这一死亡结果。
	if !c.consumeSubstituteDoll() {
		// 掉骨：先脱装备（0x18 + 面板刷新），再把已穿装备 + 背包可转移物品
		// 一起挂到死亡地点的墓碑上（交易=0 的绑定物留包里）。
		items := c.defeatUnequipAll()
		items = append(items, c.defeatBackpackItems()...)
		c.spawnTombstone(owner, name, deathMap, deathX, deathY, items)

		// 武功掉级：等级最高的非基本武功 -1。
		c.defeatSkillDown()
	}

	// 回建角城市出生点。没记过出生地图（老存档）就退回扬州。
	if _, ok := birthPointOf(birthMap); !ok {
		birthMap = 8105
	}
	bp, _ := birthPointOf(birthMap)
	c.sendSceneEntry(birthMap, bp.X, bp.Y, 0x07)
	scheduleTombExpiry()
}

// consumeSubstituteDoll 死亡时自动消耗一个替身娃娃，免除全部死亡惩罚。
//
// 官服《死亡教學》：「只要將替身娃娃放在背包裡，當玩家死亡時，系統會自動
// 扣除一個替身娃娃，而玩家不會遺落骸骨，也不會被扣武功等級喔！」
// 私服 `进入战斗程序集.ecode:886/1099` 只在 pk状态=真 时检查，本服按官服口径
// 对任何战败都生效（仍会回记录点，这是死亡本身的结果，不是惩罚）。
//
// 发包照私服 `失去物品加数据库`：0x6B <u32 物品ID><耐久><01>；提示走
// 0x14 sub=03「拥有替身娃娃死亡不掉级！」（私服 下方通知 是 0x14 sub=08，
// 本服 sendSysMsg 用 sub=03 的纯系统讯息通道，避免误改客户端持有物状态）。
func (c *Conn) consumeSubstituteDoll() bool {
	c.mu.Lock()
	if c.evState == nil || c.evState.Items[substituteDollItemID] <= 0 {
		c.mu.Unlock()
		return false
	}
	left := c.evState.Items[substituteDollItemID] - 1
	if left > 0 {
		c.evState.Items[substituteDollItemID] = left
	} else {
		delete(c.evState.Items, substituteDollItemID)
	}
	c.mu.Unlock()

	c.saveItem(substituteDollItemID, left)
	c.sendItemDel6B(substituteDollItemID, 1)
	c.sendSysMsg("拥有替身娃娃死亡不掉级！")
	c.log.Infof("[#%d] 替身娃娃生效：消耗 1 个（余 %d），免掉骨与武功掉级", c.id, left)
	return true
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
		dura := c.itemDurabilityLocked(uint32(id))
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
	// 左上角滚动提示（0x1A）：私服只提示「武功随机掉一级」，本服补上具体武功名，
	// 玩家不用开武功面板也知道是哪门掉级。名字取武学系数表，查不到用 ID 兜底；
	// sendSysText 统一做简易繁转与 Big5 编码。注意不要用 sendSysMsg（0x14 sub=03 是左中聊天栏）。
	c.sendSysText(fmt.Sprintf("%s 等级下降 1 级", skillNameOf(uint32(bestID))))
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
	scheduleTombExpiry()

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
// 发之前先惰性刷新一次到期状态，保证进图看到的名字/归属不会因为定时器还没跑而滞后。
func (c *Conn) sendTombstones(mapID uint16) int {
	ageTombstones()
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

// findTombForPickup 为 C→S 0x0F 的墓碑拾取请求定位目标白骨。
// 点我们打散坐标后的单件记录时发的是那件的展示坐标（如 (257,326)），
// 点骨本体时才发骨坐标 (249,323)。但两种帧的 itemID 高 16 位都是 1，
// 官服/仿真服都按整骨一次拾取，所以这里不要求坐标等于骨坐标：
//
//  1. 优先找骨坐标匹配且有该物品的骨；
//  2. 再找逐件展示坐标匹配且有该物品的骨；
//  3. 最后退回同图有该物品且有捡取权限的骨（同图多骨重叠时兜底）。
func findTombForPickup(account, itemID uint32, x, y, mapID uint16) *tombstone {
	ageTombstones() // 惰性刷新：到期骨先转无名，别人才能捡（不依赖定时器是否已跑）
	tombMu.Lock()
	defer tombMu.Unlock()
	wantID := itemID & 0xFFFF
	allowed := func(t *tombstone) bool {
		return t.Owner == account || t.Anonymous || t.Permits[account]
	}
	hasItem := func(t *tombstone) bool {
		for _, it := range t.Items {
			if it.ID == wantID {
				return true
			}
		}
		return false
	}

	var fallback *tombstone
	for _, t := range tombstones {
		if t.MapID != mapID || !allowed(t) || !hasItem(t) {
			continue
		}
		if t.X == x && t.Y == y {
			return t
		}
		for _, it := range t.Items {
			if it.ID == wantID && it.HasCoord && it.X == x && it.Y == y {
				return t
			}
		}
		if fallback == nil {
			fallback = t
		}
	}
	return fallback
}

// isSoulRecallCharmUse 从 C→S 0x0B 载荷里找追魂令 ID。
// 真机 23:44:08：`61 F8 00 00 C8 01 03 00 00 00 1A`，u32 在第 0 字节。
// 口径与礼盒/药品一致：偏移 0..3 各试 u32/u16，兼容客户端把 ID 放不同位置。
func isSoulRecallCharmUse(args []byte) bool {
	for off := 0; off <= 3; off++ {
		if off+4 <= len(args) && binary.LittleEndian.Uint32(args[off:]) == soulRecallCharmID {
			return true
		}
		if off+2 <= len(args) && binary.LittleEndian.Uint16(args[off:]) == soulRecallCharmID {
			return true
		}
	}
	return false
}

// findOwnTombForRecall 找自己尚未变成无名骸骨的墓碑。
// 官服死亡教学限定「未變成無名屍骨前」，所以 Anonymous 的一律不认；
// 也不接受别人授权给我的骨——追魂令只唤回自己的骸骨。
// 多具骨（历史遗留）时取 Born 最新的一具，结果确定。
func findOwnTombForRecall(account uint32) *tombstone {
	ageTombstones() // 惰性刷新：刚到期的骨不该再被追魂令认领（官服限定「未變成無名屍骨前」）
	tombMu.Lock()
	defer tombMu.Unlock()
	var best *tombstone
	for _, t := range tombstones {
		if t.Owner != account || t.Anonymous || len(t.Items) == 0 {
			continue
		}
		if best == nil || t.Born.After(best.Born) {
			best = t
		}
	}
	return best
}

// handleSoulRecallCharm 右键追魂令：把自己的未无名骸骨整具召回。
//
// 帧序：0x0B 回声 →（成功时）整骨 0x10/0x11/0x77 + 0x14 → 0xAC 删墓碑实体。
// 客户端右键使用物品时已在本地把它消耗掉，因此：
//   - 成功：服务端 consumeItems 扣账，避免重登补发；
//   - 失败（没有可用骸骨）：服务端不扣账，补一帧 0x77 把追魂令放回客户端背包。
//
// 入包与落库复用整骨拾取路径，保证 item 数量写的是累加后的绝对值。
func (c *Conn) handleSoulRecallCharm(args []byte) {
	if len(args) < 6 {
		return
	}
	c.mu.Lock()
	have := 0
	if c.evState != nil {
		have = c.evState.Items[soulRecallCharmID]
	}
	c.mu.Unlock()
	if have <= 0 {
		c.sendSysMsg("你身上没有追魂令。")
		return
	}

	if err := c.send(cmdUseItem0B, args[:6]); err != nil {
		c.log.Errorf("[#%d] 追魂令回 0x0B 确认失败: %v", c.id, err)
		return
	}
	t := findOwnTombForRecall(c.account)
	if t == nil {
		c.sendItemIn(uint16(soulRecallCharmID), c.itemDurability(soulRecallCharmID), 1, 0)
		c.sendSysMsg("没有可召回的骸骨，追魂令未使用。")
		c.log.Infof("[#%d] 追魂令未生效：账号 %d 没有未无名的骸骨", c.id, c.account)
		return
	}
	if _, ok := c.consumeItems(soulRecallCharmID, 1); !ok {
		c.sendItemIn(uint16(soulRecallCharmID), c.itemDurability(soulRecallCharmID), 1, 0)
		c.log.Errorf("[#%d] 追魂令扣账失败：账本不足", c.id)
		return
	}

	state := byte(0)
	tombMu.Lock()
	if len(t.Items) > 0 {
		state = t.Items[0].State // 客户端墓碑记录键不含状态，取第一件即可
	}
	owner, mapID := t.Owner, t.MapID
	tombMu.Unlock()

	c.pickupTombAll(t, state)
	broadcastMap(cmdTombSceneAC, buildTombEntityAC(owner, 0, nil), mapID, nil)
	c.sendSysText("追魂令已將骸骨上的物品召回。")
	c.log.Infof("[#%d] 追魂令生效：账号 %d 地图 %d (%d,%d) 的骸骨整具召回，消耗 1 个（余 %d）",
		c.id, owner, mapID, t.X, t.Y, have-1)
}

// takeTombItem 已随单件捡骨兜底分支移除；拾骨统一走 pickupTombAll。

// grantTombPickup 给 target 授权/取消捡取 owner 的白骨（S→C 0x29）。
func (c *Conn) grantTombPickup(owner, target uint32, grant bool) {
	ageTombstones() // 惰性刷新：已到期转无名的骨不再接受授权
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

// ageTombstones 把超过 tombLifetime 的骨改判为无名骸骨，落库并向同图广播状态切换。
//
// 它是「判定」的唯一入口，两条路径都会调：
//   - 事件驱动：scheduleTombExpiry 排的唯一定时器到期时；
//   - 惰性：进图补发、拾取、追魂令、授权这些读骨入口先调一次，保证结果不依赖
//     定时器是否已经跑过（旧实现每分钟扫一次，最多有 60 秒窗口：10:00~10:59
//     之间过期的骨仍按「有主」处理）。
//
// 客户端没有「查询尸体状态」的轮询帧，无名化只能靠 0x11 + 0x0D 推送生效，
// 所以定时器不能去掉，只能从「每分钟空转」改成「只朝最早到期的那具骨排一次」。
func ageTombstones() {
	now := time.Now()
	tombMu.Lock()
	var aged []*tombstone
	for i := len(tombstones) - 1; i >= 0; i-- {
		if expireTombLocked(tombstones[i], now) {
			aged = append(aged, tombstones[i])
		}
	}
	tombMu.Unlock()
	finishTombExpiry(aged)
}

// expireTombLocked 在持有 tombMu 时把一具已到期的骨改判为无名；返回是否发生变更。
func expireTombLocked(t *tombstone, now time.Time) bool {
	if t.Anonymous || now.Before(t.Born.Add(tombLifetime)) {
		return false
	}
	t.Anonymous = true
	t.Permits = map[uint32]bool{}
	return true
}

// finishTombExpiry 对已改判无名的骨落库并广播：删旧主人记录 + 以账号 0 重发
// （客户端 0x828084 在账号 0 时画「無名墓碑」）。必须在 tombMu 外调用。
func finishTombExpiry(aged []*tombstone) {
	for _, t := range aged {
		t.persist() // 无名状态与授权清空也要落库，重启后不会又变回有名骨
		for _, it := range t.Items {
			ix, iy := t.itemCoord(it)
			old := buildTombItemFrame(cmdDropGone11, t.Owner, it.ID, it.State, ix, iy)
			newFrame := buildTombItemFrame(cmdDropReq0D, 0, it.ID, it.State, ix, iy)
			broadcastTombToMap(t.MapID, cmdDropGone11, old)
			broadcastTombToMap(t.MapID, cmdDropReq0D, newFrame)
		}
	}
}

// scheduleTombExpiry 把唯一的定时器重排到「最早到期的那具骨」。
//
// 没有未匿名骨就停表（不排任何唤醒）；有骨时每具骨最多唤醒一次，到期即推送，
// 比原先每分钟空转的 ticker 省，且匿名化时机精确到到期时刻。
// 建骨、删骨、匿名化、启动加载、死亡回城五处状态变化后都要重排。
func scheduleTombExpiry() {
	tombMu.Lock()
	var next time.Time
	for _, t := range tombstones {
		if t.Anonymous {
			continue
		}
		due := t.Born.Add(tombLifetime)
		if next.IsZero() || due.Before(next) {
			next = due
		}
	}
	// 快照与排表在同一把锁内完成，避免两个并发调用用旧快照覆盖掉更近的到期时间。
	tombTimerMu.Lock()
	if tombTimer != nil {
		tombTimer.Stop()
		tombTimer = nil
	}
	if !next.IsZero() {
		d := time.Until(next)
		if d < 0 {
			d = 0
		}
		tombTimer = time.AfterFunc(d, func() {
			ageTombstones()
			scheduleTombExpiry()
		})
	}
	tombTimerMu.Unlock()
	tombMu.Unlock()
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
	scheduleTombExpiry() // 清空后停表，避免用例之间残留定时器
}

// tombSnapshot 返回当前白骨数量（单测用）。
func tombSnapshot() int {
	tombMu.Lock()
	defer tombMu.Unlock()
	return len(tombstones)
}
