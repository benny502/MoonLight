package main

// 掉落与拾取：地面物品表、掉落生成、手动拾取、VIP 自动拾取。
//
// 链路（逆向分析-44，双向实测）：
//
//	S→C 0xE4 <x><y><itemID:u16>   物品出现在地面
//	S→C 0x77 <itemID:u32><耐久><数量>  入包
//	S→C 0xE8 <jyid:u32><x><y>     地面物品消失
//	C→S 0xE4 <x><y>               手动拾取请求（只带坐标，一格一件）
//
// 自动拾取是私服自实现：每件掉落物按 0xE4 → 0x77 → 0xE8 → 0x1A 四连补发，
// 客户端全程零参与。文档 55 §3.8（7 只白羊 / 6 组掉落）逐字段复核过本文件头这四条格式：
// 0x77 第 5 字节确为「装备数据.csv 耐久列」（羊皮 200 / 生羊肉 40），第 6 字节为数量；
// 0x1A 固定串 64 56 49 50 … = Big5「VIP自動撿寶﹗」，是自动拾取提示、不是物品名。
// 开关命令 C→S 0xC7 实测载荷固定 04 40 63 78 67 88。
//
// ⚠️ 数据表来源：data/NPC掉落.csv 是**私服**原表（`_re/d0/d3_tables_audit_report.md`），
// 官服那张我们没有。2026-12-02 官服剧情战（不良少年 38127）零掉落，但**这不构成矛盾**——
// 两张表不同（文档 67 §3）。口径：拿不到官服表就按私服表跑，别拿官服样本反推这张表对错。

import (
	"math/rand"
	"sort"

	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
)

// 掉落/拾取相关命令字。
const (
	cmdDropShowE4  = 0xE4 // S→C 地面出现；C→S 手动拾取（同号双向）
	cmdItemIn77    = 0x77 // S→C 入包
	cmdDropGoneE8  = 0xE8 // S→C 地面消失
	cmdSysText1A   = 0x1A // S→C 系统栏文本（前缀 0x64）
	cmdVipToggleC7 = 0xC7 // C→S 自动拾取开关（私服扩展）

	// cmdItemDel6B 是 S→C 删物品帧（官服 2026-12-09 23:04 抓包实证）。
	// 载荷与 0x77 相同：buildItemIn(itemID, 耐久, 数量)。
	// 与 C→S 的 cmdClick6B（选页/点击）同号但方向相反、语义无关 —— 类似 cmd1A.go。
	cmdItemDel6B = 0x6B
)

// sysTextPrefix 是 0x1A 载荷的固定前缀 'd'（实测 `64 56 49 50 …`）。
const sysTextPrefix = 0x64

// groundKey 把 (x,y) 压成一个 key。坐标各 8 位，一格只放一件。
func groundKey(x, y byte) uint16 { return uint16(x)<<8 | uint16(y) }

// dropForKills 为每个被击杀目标生成掉落。
//
// 目标只带 eid，mob_id 由 mobForEID 解析（当前实现见该函数注释）。
// 每件物品独立判定掉宝率；落点围绕玩家 ±3 格。
func (c *Conn) dropForKills(eids []uint32) {
	if setup.tables == nil {
		return
	}
	for _, eid := range eids {
		mobID := c.mobForEID(eid)
		d := setup.tables.Drops[mobID]
		if d == nil {
			c.log.Debugf("[#%d] 掉落：eid=0x%08x 未找到 mob=%d 的掉落表，跳过", c.id, eid, mobID)
			continue
		}
		for _, item := range d.Slots {
			if item == 0 {
				continue
			}
			// 原表 6397 行掉宝率全是 100 ⇒ 不改配置就是必掉；
			// [drop] drop_rate 叠加一个总概率（50 = 每件独立 50%）。
			if !dropRoll(dropChance(d.Rate)) {
				continue
			}
			x, y := c.dropPos()
			x, y = c.groundPut(x, y, uint16(item))
			c.sendDropShow(x, y, uint16(item))
			if c.autoPickupOn() && cfg.pickupAllowed(item) {
				c.pickUp(uint16(item), x, y, true)
			}
		}
	}
	// 黄金 VIP 山洞额外掉落（秘本 / 特殊物品），与私服原掉落表相互独立。
	c.dropVipBonus(len(eids))
}

// mobForEID 把战斗实体 id 解析成 mob_id。
//
// 文档 55 §4 已定案：S→C 0xD5 名册下发的怪 eid 满足
//
//	eid = 100000000 + 槽位×100000 + mob_id，故 mob_id = eid % 100000
//
// （黃狗 40011 / 陶孟邪 38532 / 白羊 40079 共 10 个 eid 全部命中）。
// 本场名册由服务端在 0xE3 时存进 Conn.battleMob，优先查它；
// 名册没命中时再用公式，且**必须确认怪表里真有这个 id** 才采用。
//
// ⚠️ 文档 55 §6.3：C→S 0xDF 载荷里的 eid 是另一套特效实体编号，
// eid%100000 在 MOB数据.csv 里查不到。settleBattleBatch 只把名册 eid 传进来，
// 所以这里的怪表校验是对那条风险的第二道保险。
func (c *Conn) mobForEID(eid uint32) uint32 {
	c.mu.Lock()
	if id, ok := c.battleMob[eid]; ok && id != 0 {
		c.mu.Unlock()
		return id
	}
	c.mu.Unlock()
	if cfg.EIDBase > 0 && eid >= cfg.EIDBase {
		if id := eid % 100000; id > 0 && setup.tables != nil && setup.tables.Mobs[id] != nil {
			return id
		}
	}
	return defaultMobID
}

// dropChance 把 NPC掉落.csv 的掉宝率与 [drop] drop_rate（百分比）合成最终概率。
//
// 原表 6397 行的掉宝率全是 100，所以默认 100% 就是必掉；想改概率掉落不必改 CSV，
// 在 config.ini 的 [drop] 段填 drop_rate=50 即可（每件物品独立判定）。
// 代码默认值 100 保证不带配置文件时行为不变；两段相乘后钳到 0..100。
func dropChance(tableRate uint32) uint32 {
	rate := int(tableRate) * cfg.DropRate / 100
	if rate < 0 {
		return 0
	}
	if rate > 100 {
		return 100
	}
	return uint32(rate)
}

// dropRoll 判定一次掉宝率。rate 是百分比（100 必掉、0 必不掉）。
func dropRoll(rate uint32) bool {
	if rate == 0 {
		return false
	}
	if rate >= 100 {
		return true
	}
	return rand.Intn(100) < int(rate)
}

// dropPos 返回一个围绕玩家战斗格的落点（±1 格，夹在 0..255）。
//
// 2026-12-15 修正：0xE4 的坐标空间是**战斗格**（官服真帧 (24,28)、羊毛落地帧
// `17 1a 18 ad` = (23,26)），不是世界地图坐标。旧实现拿 lastX/lastY（如
// (8582,2978)）再 clamp 成 u8，结果恒为 (255,255)；groundPut 只能在 253~255
// 这 3×3 格里塞，第 10 件起全部覆盖回 (255,255)，客户端看不到掉落也捡不到。
// 现在优先用 C→S 0xD3 上报的玩家战斗格；没有 0xD3 时用 0xD9 格池包围盒中心
// （无 0xD9 则用默认矩形 4..27 中心）兜底，永远落在战斗棋盘内。
// 散布范围用户实测定为 ±1（±3 在画面上离人物太远），一格相邻最多 9 个落点。
func (c *Conn) dropPos() (byte, byte) {
	c.mu.Lock()
	px, py := int(c.battlePlayerGrid[0]), int(c.battlePlayerGrid[1])
	set := c.battlePlayerGridSet
	if !set {
		r := battleGridRectFromPool(c.battleGridPool)
		px, py = (int(r.loX)+int(r.hiX))/2, (int(r.loY)+int(r.hiY))/2
	}
	c.mu.Unlock()
	return clampByte(px + rand.Intn(3) - 1), clampByte(py + rand.Intn(3) - 1)
}

// clampByte 把坐标夹到 0..255。
func clampByte(v int) byte {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return byte(v)
}

// groundPut 把物品放到地面表。目标格被占则就近找空格，找不到就覆盖。
func (c *Conn) groundPut(x, y byte, itemID uint16) (byte, byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ground == nil {
		c.ground = map[uint16]uint16{}
	}
	if _, busy := c.ground[groundKey(x, y)]; !busy {
		c.ground[groundKey(x, y)] = itemID
		return x, y
	}
	for dy := -2; dy <= 2; dy++ {
		for dx := -2; dx <= 2; dx++ {
			nx, ny := int(x)+dx, int(y)+dy
			if nx < 0 || nx > 255 || ny < 0 || ny > 255 {
				continue
			}
			if _, busy := c.ground[groundKey(byte(nx), byte(ny))]; !busy {
				c.ground[groundKey(byte(nx), byte(ny))] = itemID
				return byte(nx), byte(ny)
			}
		}
	}
	c.ground[groundKey(x, y)] = itemID
	return x, y
}

// groundGet 取某格的地面物品。
func (c *Conn) groundGet(x, y byte) (uint16, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	itemID, ok := c.ground[groundKey(x, y)]
	return itemID, ok
}

// sendDropShow 发 S→C 0xE4：物品出现在地面（x, y, itemID:u16）。
func (c *Conn) sendDropShow(x, y byte, itemID uint16) {
	if err := c.send(cmdDropShowE4, buildDropShow(x, y, itemID)); err != nil {
		c.log.Errorf("[#%d] 发 0xE4 失败: %v", c.id, err)
	}
}

// buildDropShow 构造 4 字节地面出现包：<x><y><itemID:u16>。
func buildDropShow(x, y byte, itemID uint16) []byte {
	return []byte{x, y, byte(itemID), byte(itemID >> 8)}
}

// buildItemIn 构造 6 字节入包包：<itemID:u32><耐久><数量>。
//
// 真值：生虎肉 `e7 ac 00 00 28 01`（耐久40 数量1）、羊毛 `18 ad 00 00 c8 01`（200）。
func buildItemIn(itemID uint16, durability, count byte) []byte {
	return []byte{byte(itemID), byte(itemID >> 8), 0, 0, durability, count}
}

// sendItemIn 是所有 0x77 入包的统一入口：地面拾取和拜师标记入包共用这一条命令。
//
// stateDelta != 0 表示这是真实物品，发帧成功后把它写进 Items 并按物品域存档；
// 标记入包传 0——标记的权威状态在事件引擎的 Marks 里，已由 saveEventChanges
// 按标记域落盘，不能重复塞进 Items。
//
// 注意：send 本身会拿 c.mu；这里严格先发帧、再锁状态、最后在锁外存档。
func (c *Conn) sendItemIn(itemID uint16, durability, count byte, stateDelta int) error {
	if err := c.send(cmdItemIn77, buildItemIn(itemID, durability, count)); err != nil {
		return err
	}
	if stateDelta == 0 {
		return nil
	}
	key := int(itemID)
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	c.evState.Items[key] += stateDelta
	val := c.evState.Items[key]
	if val <= 0 {
		delete(c.evState.Items, key)
		val = 0
	}
	c.mu.Unlock()
	c.saveItem(key, val)
	return nil
}

// sendBackpackOnLogin 把存档里的背包物品用 0x77 逐件补发回客户端。
//
// 为什么必须有这一步（2026-12-08 实测缺口）：客户端背包 = 0x1E 物品区 + 历次 0x77 累积，
// 而 sendCharData 的 0x1E 物品区只写标记（patchCharDataMarks），普通物品从不写。
// 于是服务端账本里有的东西（宝盒发的、GM 改档塞的、以后新增的入包路径），
// 只要没在当前会话走过 0x77，重登后客户端一律看不到 —— 本服账号存档 19 件，
// 日志「载入 SQLite 存档：物品 19」，但背包是空的。
//
// 用 stateDelta=0：这些物品本来就在账本里，补发只是重放入包帧，绝不能再加一遍。
// 耐久取装备表/药品表（与 giftItemDurability 同源），表里没有就退回 1。
// 数量按账本逐件发（count=1），跟礼盒、地面拾取的已验证帧序一致。
func (c *Conn) sendBackpackOnLogin() {
	if c.evState == nil {
		return
	}

	type itemStack struct {
		id    uint32
		count int
	}
	c.mu.Lock()
	stacks := make([]itemStack, 0, len(c.evState.Items))
	for id, n := range c.evState.Items {
		if n <= 0 || id <= 0 || id > 0xFFFF {
			continue
		}
		stacks = append(stacks, itemStack{uint32(id), n})
	}
	c.mu.Unlock()
	sort.Slice(stacks, func(i, j int) bool { return stacks[i].id < stacks[j].id })

	sent := 0
	for _, stack := range stacks {
		dur := c.itemDurability(stack.id)
		for i := 0; i < stack.count; i++ {
			if err := c.sendItemIn(uint16(stack.id), dur, 1, 0); err != nil {
				c.log.Errorf("[#%d] 登录补发背包物品 %d 失败: %v", c.id, stack.id, err)
				return
			}
			sent++
		}
	}
	if sent > 0 {
		c.log.Infof("[#%d] 登录补发背包：%d 件（%d 种），客户端据此重建背包", c.id, sent, len(stacks))
	}
}

// loginItemDurability 取登录补发 0x77 用的耐久字节。
// 装备表优先、药品表兜底，与 giftItemDurability 同源；超过一个字节钳到 255。
func loginItemDurability(itemID uint32) byte {
	if setup.tables != nil {
		if eq := setup.tables.Equipment[itemID]; eq != nil && eq.Durability > 0 {
			if eq.Durability > 255 {
				return 255
			}
			return byte(eq.Durability)
		}
		if med := setup.tables.Medicine[itemID]; med != nil && med.Durability > 0 {
			if med.Durability > 255 {
				return 255
			}
			return byte(med.Durability)
		}
	}
	return 1
}

// buildDropGone 构造 6 字节地面消失包：<jyid:u32><x><y>。
func buildDropGone(jyid uint32, x, y byte) []byte {
	return []byte{
		byte(jyid), byte(jyid >> 8), byte(jyid >> 16), byte(jyid >> 24),
		x, y,
	}
}

// pickUp 执行一次拾取（手动与自动共用）。
//
// 顺序照抓包：0x77 入包 → 0xE8 地面消失（同一包连发）→ 自动时才发 0x1A。
// 手动拾取**不发**任何文本：实测服务端在当事人连接上不下发“得到了”广播，
// 客户端自己会弹提示（文档 44 §6.4）。
func (c *Conn) pickUp(itemID uint16, x, y byte, auto bool) {
	c.mu.Lock()
	if c.ground == nil {
		c.ground = map[uint16]uint16{}
	}
	delete(c.ground, groundKey(x, y))
	jyid := c.account
	c.mu.Unlock()

	dura := c.itemDurability(uint32(itemID))
	if err := c.sendItemIn(itemID, dura, 1, 1); err != nil {
		c.log.Errorf("[#%d] 发 0x77 失败: %v", c.id, err)
	}
	if err := c.send(cmdDropGoneE8, buildDropGone(jyid, x, y)); err != nil {
		c.log.Errorf("[#%d] 发 0xE8 失败: %v", c.id, err)
	}
	if auto && !cfg.PickupSilent {
		c.sendSysText("VIP自動撿寶﹗")
	}
	if auto {
		c.log.Infof("[#%d] 拾取（自动）：item=%d (%d,%d) 耐久=%d", c.id, itemID, x, y, dura)
	} else {
		c.log.Infof("[#%d] 拾取（手动）：item=%d (%d,%d) 耐久=%d", c.id, itemID, x, y, dura)
	}
}

// itemDurability 取物品耐久（0x77 的第 5 字节）。
//
// 实测生虎肉 40、虎皮/羊毛 200，与物品表一致；表里查不到时退化成 1，
// 不填 0（0 会让客户端显示为已损坏）。
func itemDurability(itemID uint16) byte {
	id := uint32(itemID)
	if setup.tables != nil {
		if e := setup.tables.Equipment[id]; e != nil && e.Durability > 0 {
			return clampByte(int(e.Durability))
		}
		if m := setup.tables.Medicine[id]; m != nil && m.Durability > 0 {
			return clampByte(int(m.Durability))
		}
	}
	return 1
}

// sendSysText 发 S→C 0x1A：左上角滚动提示（滚动讯息），载荷 = 前缀 0x64 + Big5。
//
// ⚠️ 界面有三处信息栏，别混：左上角滚动 = 0x1A（本函数）；左边中间聊天栏 =
// 0x14 sub=03（sendSysMsg）；右下角信息栏当前未确证通道、未使用。
func (c *Conn) sendSysText(s string) {
	// 事件表/师傅表的文本是简体（「金钱」），Big5 表只有繁体（「金錢」）。
	// 这里必须先简→繁，否则整条 0x1A 系统提示会被丢弃（21:23 实测报错）。
	b, err := jyproto.ToBig5(jyproto.SanitizeForBig5(s))
	if err != nil {
		c.log.Errorf("[#%d] 0x1A 文本转 Big5 失败：%v", c.id, err)
		return
	}
	p := make([]byte, 0, len(b)+1)
	p = append(p, sysTextPrefix)
	p = append(p, b...)
	if err := c.send(cmdSysText1A, p); err != nil {
		c.log.Errorf("[#%d] 发 0x1A 失败: %v", c.id, err)
	}
}

// handlePickupE4 处理 C→S 0xE4：手动拾取请求。
//
// 载荷只有 2 字节坐标，没有 itemID —— 服务端按格子查地面表，
// 所以长度不是 2 的一律忽略（S→C 同号但方向不同，不会走到这里）。
func handlePickupE4(c *Conn, args []byte) {
	if len(args) != 2 {
		c.log.Debugf("[#%d] 0xE4 上行长度 %d 非拾取请求，忽略", c.id, len(args))
		return
	}
	x, y := args[0], args[1]
	itemID, ok := c.groundGet(x, y)
	if !ok {
		c.log.Infof("[#%d] 拾取 (%d,%d)：该格没有物品", c.id, x, y)
		return
	}
	c.pickUp(itemID, x, y, false)
}

// handleVipToggleC7 处理 C→S 0xC7：自动拾取开关。
//
// 实测客户端只会发「暂停」，载荷固定 `04 40 63 78 67 88`，服务端回
// `0x1A 暫停VIP功能﹗`。这里做成**切换**，玩家再按一次就能开回来
// （不改客户端的前提下，这是唯一能重新打开的入口）。
func handleVipToggleC7(c *Conn, args []byte) {
	c.mu.Lock()
	c.vipAuto = !c.vipAuto
	on := c.vipAuto
	c.mu.Unlock()
	if on {
		c.log.Infof("[#%d] 自动拾取：开启", c.id)
		c.sendSysText("開啟VIP功能﹗")
		return
	}
	c.log.Infof("[#%d] 自动拾取：暂停", c.id)
	c.sendSysText("暫停VIP功能﹗")
}

// autoPickupByVIP 是私服的自动拾取门槛：角色.VIP等级 > 1（白金及以上）。
// 至尊服 `DFD8.ecode:319` 掉宝后立即按这个条件调 `自动捡宝`，不依赖客户端开关。
func autoPickupByVIP(level int) bool { return level > 1 }

// autoPickupOn 报告自动拾取是否开启。
func (c *Conn) autoPickupOn() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.vipAuto
}
