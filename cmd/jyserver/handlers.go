package main

import (
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
	"jyserver/internal/jystore"
)

// 命令字派发与各命令处理。
//
// 已实现的流程（对照真实服务端日志的顺序）：
//   C->S 0x01 登录        →  S->C 0x01 登录成功
//   C->S 0x74 角色数据块   （只记录）
//   C->S 0x18 数值三连     （只记录）
//   C->S 0x19 就绪        →  S->C 0x1E 角色数据
//                          →  S->C 0x02 实体属性流（空载荷 = 无操作）
//                          →  S->C 0x89 场景切换标记（sub=1 + u32 地图/场景 id）
//                          →  S->C 0x31 场景初始化完成
//
// 0x02 / 0x89 的真实结构见 逆向分析-12-S2C载荷布局.md（由客户端 handler 反推）：
//   0x02 = 96 字节/条：u32 实体id + u16 地图 + 90 字节状态块（块头 4 字节是 x/y）
//   0x89 = 1 字节子命令：1 → u32(@2)；2 → 无参数
//
// 其余命令先记录，回复留空 —— 等抓到更多样本再补。

// 命令字常量
const (
	cmdCharData   = 0x1E
	cmdEntityStat = 0x02 // 实体状态流：96 字节/条（id + 地图 + x/y + 90 字节状态）
	cmdSceneEnts  = 0x40 // 场景实体名册：id + 名字 + 称号 + 8 字节外观
	cmdSceneMark  = 0x89 // 场景切换标记（sub=1 带 u32 地图/场景 id）
	cmdSceneOK    = 0x31
	cmdReady      = 0x19
	cmdStats      = 0x18
	cmdCharBlk    = 0x74
	cmdPasswd     = 0x58
	cmdAck16      = 0x16
	cmdAccount    = 0x14
	cmdInfo20     = 0x20
	cmdAck25      = 0x25
	cmdClick6B    = 0x6B
	cmdClick71    = 0x71 // 实测：客户端「点实体」真正的请求包（官服抓包确认）
	cmdMove06     = 0x06 // 实测：客户端移动/位置上报（u16 x, y, x2, y2, ?, dir）
	cmdTeleport5D = 0x5D // 实测：客户端「请求换地图」——u16 地图, u16 x, u16 y（走路过界/传送员都走它）
	cmdBoundary6F = 0x6F // 实测：客户端「走到地图边界换图」——u32 ?, u16 地图, u16 x, u16 y（与 0x5D 同类，另一种触发）
	cmdSetPos08   = 0x08 // 实测：服务端回「设置角色地图/坐标」——u16 地图, u16 x, u16 y, u8 标志
	cmdMenuAck7D  = 0x7D // 实测：点功能性 NPC 的菜单回执——回显 0x6B 的 @6 与 @21
	cmdEnter08    = 0x08 // 实测：客户端「请求落地/进入地图」——u32 ?, u16 地图, u16 x, u16 y, u8 flag
	cmdShop09     = 0x09 // 实测：请求商品列表；S→C 用同号回 u8 0 + N×(u32 id, u32 价)
	cmdBuy0A      = 0x0A // 实测：购买——u32 物品id, u32 数量；S→C 回 u8 状态 + u32 id + u32 0
	cmdReply88    = 0x88 // 实测：点实体后服务端唯一的响应（6 字节，无文本）
)

// probe88 是「点实体响应」的探针序列。
//
// 官服实测响应恒为 `01 00 00 00 00 00`（点实体后 60ms 到达，之后没有任何文本包）——
// 由此判断对话框正文是**客户端本地**按 id 从 TextMrg 取的，服务端只给 id。
//
// 下面这组候选覆盖「id 在哪一位、多宽」以及真实 TextMrg 的 id 区间（10001…），
// 每点一次 NPC 就换一个发；谁能让对话框文字变，就说明 id 在那一位。
var probe88 = [][]byte{
	{0x01, 0x00, 0x00, 0x00, 0x00, 0x00}, // 官服原样（基线）
	{0x01, 0x01, 0x00, 0x00, 0x00, 0x00}, // u32 id = 1
	{0x01, 0x11, 0x27, 0x00, 0x00, 0x00}, // u32 id = 10001（TextMrg 第一条）
	{0x01, 0x12, 0x27, 0x00, 0x00, 0x00}, // u32 id = 10002
	{0x01, 0x15, 0x29, 0x00, 0x00, 0x00}, // u32 id = 10501
	{0x01, 0x20, 0x4e, 0x00, 0x00, 0x00}, // u32 id = 20000
	{0x01, 0x11, 0x27, 0x00, 0x00},       // 5 字节（少一字节的对照组）
	{0x01, 0x11, 0x27},                   // 3 字节（u16 id = 0x2711 的对照组）
}

// reply88 控制点实体响应：
//
//	""     用官服原样载荷（01 00 00 00 00 00）
//	其他   当作十六进制载荷发出
var reply88 string

// reply88Probe 为 true 时，每点一次实体就按 probe88 顺序换下一个载荷发。
var reply88Probe bool

var (
	reply88Mu  sync.Mutex
	reply88Idx int
)

// nextProbe88 返回下一个探针载荷（循环），probe 关闭时返回 nil。
func nextProbe88() ([]byte, int) {
	if !reply88Probe {
		return nil, -1
	}
	reply88Mu.Lock()
	defer reply88Mu.Unlock()
	p := probe88[reply88Idx%len(probe88)]
	n := reply88Idx
	reply88Idx++
	return p, n
}

// parseHexArgs 解析 "72 06 00" 或 "720600" 形式的十六进制字符串。
func parseHexArgs(s string) ([]byte, error) {
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "\t", "")
	if len(s)%2 != 0 {
		return nil, fmt.Errorf("十六进制长度必须为偶数")
	}
	out := make([]byte, len(s)/2)
	for i := 0; i < len(out); i++ {
		v, err := strconv.ParseUint(s[i*2:i*2+2], 16, 8)
		if err != nil {
			return nil, fmt.Errorf("十六进制解析失败: %v", err)
		}
		out[i] = byte(v)
	}
	return out, nil
}

// reply6B 控制对 0x6B（早先以为的点击包）的应答方式：
//
//	""     不回复（默认）
//	"echo" 原样回显参数
//	其他   当作十六进制参数发出
var reply6B string

// playAllDrama 自动连播全部剧情组（不依赖点 NPC）。
//
// NPC 还没能在客户端显示出来时，用这个模式也能把原版剧情完整演一遍。
func (c *Conn) playAllDrama(intervalMS int) {
	// 后台协程兜底：panic 会带走整个进程，这里隔离掉
	defer func() {
		if r := recover(); r != nil {
			c.log.Printf("[#%d] !! 剧情协程 panic（已隔离）: %v", c.id, r)
		}
	}()
	n := len(setup.drama)
	c.log.Printf("[#%d] 自动连播 %d 组剧情，每组间隔 %d ms", c.id, n, intervalMS)
	for i, g := range setup.drama {
		if len(g.Nodes) == 0 {
			continue
		}
		c.log.Printf("[#%d] 剧情 %d/%d「%s」（%d 句）", c.id, i+1, n, g.Title, len(g.Nodes))
		if c.isClosed() {
			c.log.Printf("[#%d] 连接已关闭，停止连播", c.id)
			return
		}
		c.playDrama(g, setup.dramaDelay, setup.dramaWith14, setup.dramaWithA9)
		if i < n-1 && intervalMS > 0 {
			time.Sleep(time.Duration(intervalMS) * time.Millisecond)
		}
	}
	c.log.Printf("[#%d] 全部剧情播完", c.id)
}

// nextSeqDrama 取「下一组」原版剧情。
//
// `-drama-seq N` 打开后：第一次点击播第 N 组，之后每点一次推进一组，
// 原版台词走 0x14（已实测能在客户端显示）。
func (c *Conn) nextSeqDrama() (dramaGroup, int, bool) {
	if setup.dramaSeq < 0 || len(setup.drama) == 0 {
		return dramaGroup{}, 0, false
	}
	c.mu.Lock()
	if c.dramaSeqIdx < 0 {
		c.dramaSeqIdx = setup.dramaSeq
	}
	idx := c.dramaSeqIdx
	if idx >= len(setup.drama) {
		c.mu.Unlock()
		return dramaGroup{}, idx, false
	}
	c.dramaSeqIdx++
	c.mu.Unlock()
	return setup.drama[idx], idx, true
}

// advanceDrama 是「点一下 → 播下一组」的统一入口。
func (c *Conn) advanceDrama(trigger string) {
	g, idx, ok := c.nextSeqDrama()
	if !ok {
		if len(setup.drama) > 0 && setup.dramaSeq >= 0 {
			c.log.Printf("[#%d] 剧情已播完（共 %d 组）", c.id, len(setup.drama))
		}
		return
	}
	c.log.Printf("[#%d] 剧情推进（%s）→ 第 %d 组「%s」，%d 句",
		c.id, trigger, idx, g.Title, len(g.Nodes))
	c.goSafe("playDrama", func() { c.playDrama(g, setup.dramaDelay, setup.dramaWith14, setup.dramaWithA9) })
}

// handleMove06 处理 cmd=0x06 —— 客户端移动报点。
//
// 官服抓包实测格式（12 字节）：
//
//	u16 x, u16 y, u16 x2, u16 y2, u16 ?, u16 dir
//
// 前两个 u16 就是**当前坐标**（样本 3E 12 22 06 → (0x123E,0x0622) = (4670,1570)，
// 与客户端左下角显示的坐标完全一致）。
func handleMove06(c *Conn, args []byte) {
	if len(args) < 8 {
		c.log.Printf("[#%d] 移动报点 0x06 太短: %s", c.id, jyproto.Hex(args))
		return
	}
	x := uint16(args[0]) | uint16(args[1])<<8
	y := uint16(args[2]) | uint16(args[3])<<8
	x2 := uint16(args[4]) | uint16(args[5])<<8
	y2 := uint16(args[6]) | uint16(args[7])<<8
	dir := uint16(0)
	if len(args) >= 12 {
		dir = uint16(args[10]) | uint16(args[11])<<8
	}
	c.mu.Lock()
	c.lastX, c.lastY = x, y
	needScene := setup.npcsFollow && !c.sceneSent && len(setup.npcs) > 0
	if needScene {
		c.sceneSent = true
	}
	c.mu.Unlock()
	c.log.Printf("[#%d] 移动报点 (%d,%d) → (%d,%d) dir=%d", c.id, x, y, x2, y2, dir)

	// 实时落库（节流到每 2 秒最多一次）：下次登录（甚至服务端重启后）都能回到这里
	c.mu.Lock()
	curMap := c.lastMap
	c.mu.Unlock()
	c.persistPos(curMap, x2, y2)

	// 等客户端自己报出真实坐标后，再把 NPC 放到它旁边。
	// 为什么需要：客户端不一定接受 0x1E 里的坐标（实测有时用本地缓存位置），
	// 用固定 -npcs-at 会放到屏幕外，表现为"NPC 没出现"。
	if needScene {
		anchor := fmt.Sprintf("%d,%d", x, y)
		list, e := applyNpcAnchor(setup.npcs, anchor)
		if e != nil {
			c.log.Printf("[#%d] 按实际坐标 %s 铺 NPC 失败: %v", c.id, anchor, e)
			return
		}
		c.log.Printf("[#%d] 收到实际坐标 (%d,%d)，据此下发 NPC", c.id, x, y)
		if err := c.sendNPCScene(list); err != nil {
			c.log.Printf("[#%d] 下发 NPC 场景失败: %v", c.id, err)
		}
	}
}

// goSafe 起一个带 panic 隔离的后台协程。
//
// Go 里任何一个 goroutine panic 都会让**整个进程**退出，
// 而服务端要长期跑，所以所有后台任务都从这里走。
func (c *Conn) goSafe(name string, fn func()) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				c.log.Printf("[#%d] !! 后台任务 %s panic（已隔离，服务端继续）: %v", c.id, name, r)
			}
		}()
		fn()
	}()
}

// applyEvent 执行一条事件，并生成一句给玩家看的反馈。
//
// 事件脚本（data\事件.csv）只有「标记/物品/属性/武功/验证」这类**效果**，
// 没有台词——台词在剧情树里。所以这里返回的是"发生了什么"，不是对白。
func applyEvent(st *jyevents.State, e *jyevents.Event) string {
	name := e.Name
	if name == "" {
		name = fmt.Sprintf("事件%d", e.Key.EventID)
	}
	res, err := st.Run(e)
	var b strings.Builder
	b.WriteString("【" + name + "】")
	if err != nil {
		if res != nil && res.Guard != "" {
			b.WriteString("条件不满足：" + res.Guard)
		} else {
			b.WriteString("执行失败：" + err.Error())
		}
		return b.String()
	}
	if res == nil || len(res.Applied) == 0 {
		b.WriteString("无事发生")
	} else {
		b.WriteString(strings.Join(res.Applied, "、"))
	}
	if len(res.Unknown) > 0 {
		b.WriteString("（未识别：" + strings.Join(res.Unknown, "、") + "）")
	}
	return b.String()
}

// nearestEntity 在已知 NPC 表里找离玩家最近的一个实体。
//
// 为什么要它：这套客户端点 NPC 只发 `0x71 01 00`（2 字节，**不带实体 id**），
// 而事件表是按 (地图, 事件id/实体id) 索引的。既然玩家点之前一定站得离目标最近，
// 就用最近邻推断他点的是谁。
func (c *Conn) nearestEntity() (uint32, bool) {
	if len(setup.npcs) == 0 {
		return 0, false
	}
	c.mu.Lock()
	px, py := c.lastX, c.lastY
	c.mu.Unlock()
	best := uint32(0)
	bestD := -1
	for _, d := range setup.npcs {
		dx := int(d.X) - int(px)
		dy := int(d.Y) - int(py)
		dist := dx*dx + dy*dy
		if bestD < 0 || dist < bestD {
			bestD, best = dist, d.ID
		}
	}
	// 太远就不算（400 单位 ≈ 4 格屏幕距离）
	if bestD > 400*400 {
		return 0, false
	}
	return best, true
}

// runEvent 查 (地图, 事件id) 对应的事件并**执行**它，再把结果回给客户端。
//
// 这是「点 NPC → 查事件表 → 发物品/学武学/加属性」的那条链路。
// 事件状态（标记/物品/属性/武学）存在连接上，同一会话内持续累计。
func (c *Conn) runEvent(ent uint32) { c.runEventOn(setup.eventMap, ent) }

// learnFromMaster 处理「向师傅学武」。
//
// 目前只知道师傅的(地图,坐标,事件编号)，不知道客户端学武的请求包格式，
// 所以最小实现：把该武学记进事件状态（存档会持久化），并发一条系统讯息确认。
// 真机验证后如果发现客户端有专门的请求包，再替换这里。
// buildSkill70 构造 S→C 0x70 武学面板更新包（12 字节）。
//
// 客户端 handler FUN_0067a600 的读法（已反编译坐实）：
//
//	u16 @0 → 全局 DAT+0x52（含义待定，先填技能 id，实测不对再改）
//	u16 @2 → 全局 DAT+0x4a（含义待定，先填 0）
//	u16 @4 → 技能 id（8001~8015=基本技能，其它=进阶表 50 项×9 字节）
//	u16 @6 → 等级
//	u32 @8 → 熟练度
//
// 技能 id 与 `武学系数.csv` 的 ID 一致（师傅.csv 的「武功代码」就是它）。
func buildSkill70(skillID uint16, level uint16, exp uint32) []byte {
	a, b := skillID, uint16(0)
	p := make([]byte, 12)
	p[0], p[1] = byte(a), byte(a>>8) // 待定字段（客户端写进 DAT+0x52）
	p[2], p[3] = byte(b), byte(b>>8) // 待定字段（客户端写进 DAT+0x4a）
	p[4], p[5] = byte(skillID), byte(skillID>>8)
	p[6], p[7] = byte(level), byte(level>>8)
	p[8] = byte(exp)
	p[9] = byte(exp >> 8)
	p[10] = byte(exp >> 16)
	p[11] = byte(exp >> 24)
	return p
}

func (c *Conn) learnFromMaster(m *master) {
	if m == nil {
		return
	}
	skills := setup.masterSkills[m.ItemID]
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	names := make([]string, 0, len(skills))
	for _, sk := range skills {
		c.evState.Skills[int(sk.SkillCode)] = sk.Level
		names = append(names, sk.SkillName)
	}
	if len(skills) == 0 {
		key := int(m.ItemID)
		if key == 0 {
			key = int(m.EventID)
		}
		c.evState.Skills[key] = 1
	}
	c.mu.Unlock()

	if len(skills) > 0 {
		c.log.Printf("[#%d] 学武：%s（师傅 ID %d）教了 %d 门：%s",
			c.id, m.Name, m.ItemID, len(skills), strings.Join(names, "、"))
	} else {
		c.log.Printf("[#%d] 学武：%s（师傅 ID %d）在 师傅.csv 里没有记录", c.id, m.Name, m.ItemID)
	}
	// 客户端是 Big5，发出去的文本必须是繁体，否则会整条发不出去。
	// 名字优先用 师傅.csv 里的（= 客户端显示的名字）；masters_tech 那份是外挂数据，
	// 同一个 NPC 名字可能不同（例：外挂叫「王虎」，客户端叫「蒋从良」）。
	displayName := m.Name
	if len(skills) > 0 && skills[0].MasterName != "" {
		displayName = skills[0].MasterName
	}
	text := "【師傅】" + displayName + "　傳你"
	if len(names) > 0 {
		text += strings.Join(names, "、")
	} else {
		text += "一式"
	}
	text += "，已記入武學。"
	safe := jyproto.SanitizeForBig5(text)
	if p, err := jyproto.BuildDialog14(jyproto.DialogSubSystem, safe); err == nil {
		_ = c.send(0x14, p)
		c.log.Printf("[#%d] 学武提示已发送: %s", c.id, safe)
	} else {
		c.log.Printf("[#%d] 学武提示发送失败: %v", c.id, err)
	}

	// 关键：发 0x70 把每门武学写进客户端的武学面板（之前只写存档，面板一直是空的）。
	// 等级先给 1（刚学到手），熟练度 0；待定字段（@0/@2）先按「技能id / 0」猜，实测再调。
	for _, sk := range skills {
		if !setup.skill70 {
			break
		}
		p := buildSkill70(uint16(sk.SkillCode), 1, 0)
		if err := c.send(0x70, p); err != nil {
			c.log.Printf("[#%d] 发 0x70 技能 %d 失败: %v", c.id, sk.SkillCode, err)
		} else {
			c.log.Printf("[#%d] 已发 0x70：技能 %d「%s」等级 1", c.id, sk.SkillCode, sk.SkillName)
		}
	}
}

// runEventOn 与 runEvent 相同，但地图 id 由调用方给（0x6B 包里带着当前地图）。
func (c *Conn) runEventOn(mapID int, ent uint32) {
	if setup.events == nil {
		return
	}
	e, ok := setup.events.Get(mapID, int(ent))
	if !ok {
		c.log.Printf("[#%d] 事件表里没有 map=%d id=%d", c.id, mapID, ent)
		return
	}
	if !e.Enabled {
		c.log.Printf("[#%d] 事件 map=%d id=%d「%s」未启用，不触发", c.id, e.Key.MapID, e.Key.EventID, e.Name)
		return
	}
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	st := c.evState
	c.mu.Unlock()

	text := applyEvent(st, e)
	c.log.Printf("[#%d] 执行事件 map=%d id=%d「%s」→ %s", c.id, e.Key.MapID, e.Key.EventID, e.Name, text)

	// 反馈走 0x14 sub=3（系统讯息，已实测可显示）
	safe := jyproto.SanitizeForBig5(text)
	if safe != text {
		c.log.Printf("[#%d] 文本含 Big5 外字符，已规范化: %q → %q", c.id, text, safe)
	}
	if p, err := jyproto.BuildDialog14(jyproto.DialogSubSystem, safe); err == nil {
		if err := c.send(0x14, p); err != nil {
			c.log.Printf("[#%d] 事件反馈发送失败: %v", c.id, err)
		}
	} else {
		c.log.Printf("[#%d] 事件反馈构造失败: %v", c.id, err)
	}
}

// buildSetPos08 构造 cmd=0x08 —— 官服实测 `f1 0a 3e 12 22 06 01`：
// u16 地图, u16 x, u16 y, u8 0x01。换场景后由它把角色放到落点。
// flag 是末字节：官服两次样本分别是 01 和 05，实测**回显 0x5D 请求的第 7 个字节**。
func buildSetPos08(mapID, x, y uint16, flag byte) []byte {
	return []byte{
		byte(mapID), byte(mapID >> 8),
		byte(x), byte(x >> 8),
		byte(y), byte(y >> 8),
		flag,
	}
}

// sendSceneEntry 下发"落地"序列。
//
// 两份抓包记录的顺序**不一致**，所以做成开关（`-scene-order`）：
//
//	official（默认，npc_live3 抓包 / 逆向分析-29）：
//	    89(02) → 08(地图,x,y,flag) → 3D → 42 → B9(01) → [0xBA] → 31
//	legacy（shop_tp 抓包 / 旧实现）：
//	    08 → 31 → 3D → 42 → B9(01) → [0xBA] → 89(02)
//
// 语义上 official 更合理：0x89 是「场景切换开始」，0x31 是「场景就绪」，
// 就绪必须最后发。旧顺序把 0x31 提前，客户端可能在拿到落点前就认为场景已就绪，
// 从而一直停在门口反复请求换图。
func (c *Conn) sendSceneEntry(mapID, x, y uint16, flag byte) {
	pos := buildSetPos08(mapID, x, y, flag)
	sendBA := func() {
		if len(setup.npcs) > 0 {
			_ = c.send(0xBA, buildEntityListBA(setup.npcs))
		}
	}

	if setup.sceneOrder == "legacy" {
		if err := c.send(cmdSetPos08, pos); err != nil {
			c.log.Printf("[#%d] 回 0x08 失败: %v", c.id, err)
			return
		}
		_ = c.send(cmdSceneOK, nil)
		_ = c.send(0x3D, nil)
		_ = c.send(0x42, nil)
		_ = c.send(0xB9, []byte{0x01})
		sendBA()
		_ = c.send(cmdSceneMark, []byte{0x02})
	} else {
		_ = c.send(cmdSceneMark, []byte{0x02}) // 89(02) 场景切换开始
		if err := c.send(cmdSetPos08, pos); err != nil {
			c.log.Printf("[#%d] 回 0x08 失败: %v", c.id, err)
			return
		}
		_ = c.send(0x3D, nil)
		_ = c.send(0x42, nil)
		_ = c.send(0xB9, []byte{0x01})
		sendBA()
		_ = c.send(cmdSceneOK, nil) // 31 场景就绪（最后）
	}

	c.mu.Lock()
	c.prevMap = c.lastMap
	c.lastSceneAt = time.Now()
	c.lastMap = mapID
	c.lastX, c.lastY = x, y
	c.mu.Unlock()
	c.log.Printf("[#%d] 已下发落地序列（%s）：地图 %d (%d,%d) flag=0x%02X",
		c.id, setup.sceneOrder, mapID, x, y, flag)
}

// bounceBlocked 判断这次换图请求是不是「刚落地就想弹回上一张图」的振荡。
//
// 客户端落到门上会立刻发反向 0x5D（实测 20ms），这里给它 1 秒冷静期。
func (c *Conn) bounceBlocked(mp uint16) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.prevMap != 0 && mp == c.prevMap && time.Since(c.lastSceneAt) < time.Second {
		return true
	}
	return false
}

// handleEnter08 处理 **C→S `0x08`** —— 客户端"请求落地/进入地图"。
//
// 官服实测载荷（12 字节）：
//
//	u32 ?（16/20，原因未定）│ u16 地图 │ u16 x │ u16 y │ u8 flag │ u8 ?
//
// 选传送目的地后客户端就发它（例如古墓派：地图 4000，坐标 4872,1656）。
func handleEnter08(c *Conn, args []byte) {
	if len(args) < 11 {
		c.log.Printf("[#%d] 落地请求 0x08 太短: %s", c.id, jyproto.Hex(args))
		return
	}
	mp := uint16(args[4]) | uint16(args[5])<<8
	x := uint16(args[6]) | uint16(args[7])<<8
	y := uint16(args[8]) | uint16(args[9])<<8
	flag := args[10]
	c.log.Printf("[#%d] 落地请求 0x08 → 地图 %d (%d,%d) flag=0x%02X", c.id, mp, x, y, flag)
	c.sendSceneEntry(mp, x, y, flag)
}

// handleTeleport5D 处理 cmd=0x5D —— 客户端**请求换地图**。
//
// 官服实测（走路过界那次）：
//
//	C→S  5D f1 0a 3e 12 22 06 01 02 00 00 00 73   → 目的地 地图 2801 (4670,1570)
//	S→C  89(02) → 08(f1 0a 3e 12 22 06 01) → 3D → 42 → B9(01) → BA → 31
//
// 这条链路同时覆盖"走路到地图边界"和"点传送员"两种情况。
func handleTeleport5D(c *Conn, args []byte) {
	if len(args) < 6 {
		c.log.Printf("[#%d] 换地图请求 0x5D 太短: %s", c.id, jyproto.Hex(args))
		return
	}
	mp := uint16(args[0]) | uint16(args[1])<<8
	x := uint16(args[2]) | uint16(args[3])<<8
	y := uint16(args[4]) | uint16(args[5])<<8
	flag := byte(0x01)
	if len(args) > 6 {
		flag = args[6] // 官服实测：0x08 的末字节就是这个
	}
	if c.bounceBlocked(mp) {
		c.log.Printf("[#%d] 换图请求 0x5D → 地图 %d 被防振荡拦下（刚落地就想弹回）", c.id, mp)
		return
	}
	// 客户端会把同一个换图请求连发两次（实测间隔 120ms）。两次都回整串落地序列
	// 会让客户端重载两次场景（看起来就是「闪一下/被弹一下」），所以去重。
	c.mu.Lock()
	dup := !c.last5DAt.IsZero() && time.Since(c.last5DAt) < 800*time.Millisecond &&
		c.last5DMap == mp && c.last5DX == x && c.last5DY == y
	if !dup {
		c.last5DAt, c.last5DMap, c.last5DX, c.last5DY = time.Now(), mp, x, y
	}
	c.mu.Unlock()
	if dup {
		c.log.Printf("[#%d] 换图请求 0x5D → 地图 %d (%d,%d) 是 %v 内的重复请求，忽略", c.id, mp, x, y, time.Since(c.last5DAt))
		return
	}
	// 关菜单兜底：下发 NPC 菜单后 2 秒内，客户端可能因为「離開」而顺手发一次换图
	//（角色走到门口）。实测这会把人弹出地图，所以这段时间内的换图请求直接忽略。
	c.mu.Lock()
	menuAgo := time.Since(c.menuSentAt)
	fromMap := c.lastMap
	c.mu.Unlock()
	if !c.menuSentAt.IsZero() && menuAgo < 2*time.Second {
		c.log.Printf("[#%d] 换图请求 0x5D → 地图 %d 被拦下（刚下发菜单 %v 前，疑似關菜單副作用）",
			c.id, mp, menuAgo.Round(time.Millisecond))
		return
	}

	// 默认**原样回显** —— 官服实测就是回显：
	//   C→S 0x5D f2 0a 6e 00 72 01 05（地图 2802 坐标 110,370）
	//   S→C 0x08 f2 0a 6e 00 72 01 05（完全相同）
	// 之前我们擅自把"触发点"翻译成板块表的"落点"，结果进钱庄(2827)时
	// 角色被丢到 (3568,1873) 这种地图外的坐标上卡死。默认改回回显。
	c.log.Printf("[#%d] 换地图请求 0x5D → 地图 %d 坐标 (%d,%d) flag=0x%02X（原样回显）",
		c.id, mp, x, y, flag)
	c.sendSceneEntry(mp, x, y, flag)
	_ = fromMap // 保留变量供将来做板块表翻译
}

// handleBoundary6F 处理 cmd=0x6F —— 走到地图边界，请求切换地图。
//
// 实测（用户会话 #2，野外走到边界触发）：
//
//	C→S 0x6F  BE 02 00 00 │ B8 0B │ E1 00 │ 07 00 │ 00 00 36 DD 00 00 00
//	           u32 ?=702  │ 地图 3000 │ x=225 │ y=7    │ 尾 7 字节
//
// 结构 = u32 ? │ u16 地图 │ u16 x │ u16 y │ 尾……（地图/x/y 偏移与 0x08 一致）。
// 之前（逆向分析-00 §三十一）把它误标为「选择 NPC 菜单项」，实为换图。
func handleBoundary6F(c *Conn, args []byte) {
	if len(args) < 10 {
		c.log.Printf("[#%d] 换图请求 0x6F 太短: %s", c.id, jyproto.Hex(args))
		return
	}
	mp := uint16(args[4]) | uint16(args[5])<<8
	x := uint16(args[6]) | uint16(args[7])<<8
	y := uint16(args[8]) | uint16(args[9])<<8
	flag := byte(0x01)
	if c.bounceBlocked(mp) {
		c.log.Printf("[#%d] 换图请求 0x6F → 地图 %d 被防振荡拦下（刚落地就想弹回）", c.id, mp)
		return
	}
	c.log.Printf("[#%d] 换图请求 0x6F → 地图 %d (%d,%d) flag=0x%02X（%d 字节）",
		c.id, mp, x, y, flag, len(args))
	c.sendSceneEntry(mp, x, y, flag)
}

// handleClick71 处理 cmd=0x71 —— **实测的「点实体」请求**。
//
// 官服抓包（`逆向分析-25`）：客户端发 `71 01 00`，服务端 60ms 后回
// `88 01 00 00 00 00`，之后再无文本包。所以：
//   - 0x88 是点实体的唯一响应
//   - 对话框正文由客户端本地按 id 查表渲染
//
// 这里把 0x88 做成可配置 + 探针，用来验证「id 到底在哪一位」。
func handleClick71(c *Conn, args []byte) {
	var ent uint32
	if len(args) >= 4 {
		ent = uint32(args[0]) | uint32(args[1])<<8 | uint32(args[2])<<16 | uint32(args[3])<<24
	} else if len(args) >= 2 {
		ent = uint32(args[0]) | uint32(args[1])<<8
	}
	c.log.Printf("[#%d] 点实体请求 0x71 参数=%s（解析 id=%d）", c.id, jyproto.Hex(args), ent)

	var payload []byte
	if p, idx := nextProbe88(); p != nil {
		payload = p
		c.log.Printf("[#%d] 探针 #%d → 回 0x88 %s", c.id, idx, jyproto.Hex(p))
	} else if reply88 != "" {
		b, err := parseHexArgs(reply88)
		if err != nil {
			c.log.Printf("[#%d] -reply-88 参数错误: %v", c.id, err)
			return
		}
		payload = b
	} else {
		payload = []byte{0x01, 0x00, 0x00, 0x00, 0x00, 0x00} // 官服原样
	}
	if err := c.send(cmdReply88, payload); err != nil {
		c.log.Printf("[#%d] 回 0x88 失败: %v", c.id, err)
		return
	}
	c.record("S2C", cmdReply88, payload)

	// 事件链路：载荷带 4 字节实体 id 就用它，否则用"离玩家最近的 NPC"推断
	if len(args) >= 4 {
		c.runEvent(ent)
	} else if setup.events != nil {
		if id, ok := c.nearestEntity(); ok {
			c.log.Printf("[#%d] 0x71 未带实体 id，按最近邻推断为 %d", c.id, id)
			c.runEvent(id)
		} else {
			c.log.Printf("[#%d] 0x71 未带实体 id，附近也没有已知 NPC，跳过事件", c.id)
		}
	}

	// 点一次 NPC 就播下一组原版台词
	c.advanceDrama("0x71 点实体")
}

// handleClick6B 处理 cmd=0x6B（点击实体 / NPC）。
//
// 实测：客户端点一次 NPC 只发一次 0x6B，之后不再发包，
// 说明它在等服务端响应。参数首个 u32 是实体 ID。
func handleClick6B(c *Conn, args []byte) {
	var ent uint32
	if len(args) >= 4 {
		ent = uint32(args[0]) | uint32(args[1])<<8 |
			uint32(args[2])<<16 | uint32(args[3])<<24
	}
	// 官服实测 23 字节结构：u32 实体id │ u16 地图 │ u16 ? │ u32 ? │ u16 ? │ i32 ? │ u8 01 │ u16 ? │ u32 ?
	// 地图取包里那个（不是 -event-map 的固定值），否则跨图后查不到事件。
	mapID := setup.eventMap
	if len(args) >= 6 {
		mapID = int(uint16(args[4]) | uint16(args[5])<<8)
	}
	c.log.Printf("[#%d] 点击实体 0x6B id=%d 地图=%d args=%s", c.id, ent, mapID, jyproto.Hex(args))

	// 官服实测 + 反编译 FUN_00688a90 确认：
	//   0x7D = [u16le npcId] + [N × u16le 菜单选项]，N = (总长-2)/2
	//   0 个选项 → 客户端播本地台词表；有选项 → 直接建菜单。
	//
	// 实测：0 选项时客户端要播台词表，而我们没下发过台词（表是空的），
	// 它永远不发 0x72，菜单就永远弹不出来 → 必须一步直发。
	//
	// 选项直接回显 0x6B 的 @21/@23（**保留 0**）：0 = 「離開」，
	// 去掉它玩家就关不掉菜单（实测会卡在对话里出不来）。
	// 关菜单可能让客户端顺手发一次换图（走到门口），由 menuSentAt 兜底拦掉。
	{
		opts := make([]byte, 0, 4)
		for _, off := range []int{21, 23} {
			if off+1 >= len(args) {
				break
			}
			opts = append(opts, args[off], args[off+1])
		}
		ack := append([]byte{args[6], args[7]}, opts...)
		if err := c.send(cmdMenuAck7D, ack); err != nil {
			c.log.Printf("[#%d] 回 0x7D 失败: %v", c.id, err)
		} else {
			c.mu.Lock()
			c.menuSentAt = time.Now()
			c.mu.Unlock()
			c.log.Printf("[#%d] 已回 0x7D %s（npcId=%d，%d 个选项，含 0=離開）",
				c.id, jyproto.Hex(ack), uint16(args[6])|uint16(args[7])<<8, len(opts)/2)
		}
	}

	// 0x6B 里其实有两个编号（2026-10-29 用真实点击验证）：
	//   @0  u32 实体id     —— 运行时唯一，每次可能不同
	//   @8  u32 NPC编号    —— **这张图上的 NPC id**，才是查表用的键
	//
	// 实测对照（地图 2824）：
	//   实体551 → NPC 5  → 事件表(2824,5) 存在但结果为空  ← 王虎（学武，走师傅表）
	//   实体896 → NPC 6  → 事件表(2824,6) 没有这一行      ← 装饰性 NPC，本来就没事
	//   实体131 → NPC 8  → 事件表(2824,8) = 属:金钱:-500   ← 药铺
	// 所以**不再需要坐标猜测**，直接按 NPC 编号查。
	npcID := ent
	if len(args) >= 12 {
		npcID = uint32(args[8]) | uint32(args[9])<<8 |
			uint32(args[10])<<16 | uint32(args[11])<<24
	}
	if npcID != ent {
		c.log.Printf("[#%d] NPC 编号 @8 = %d（实体 id %d）", c.id, npcID, ent)
	}

	if setup.events != nil {
		// ① 学过就按 id 认人
		if setup.store != nil {
			if ct, ok2, e2 := setup.store.GetClick(uint16(mapID), npcID); e2 == nil && ok2 {
				c.log.Printf("[#%d] 按 NPC 编号认出（第 %d 次）：地图 %d NPC %d → %s %d「%s」",
					c.id, ct.Hits+1, mapID, npcID, ct.Kind, ct.TargetID, ct.Label)
				c.applyClickTarget(uint16(mapID), ct.Kind, ct.TargetID)
				return
			}
		}

		// ② 事件表：键是 (地图, NPC编号)
		if e, ok := setup.events.Get(mapID, int(npcID)); ok {
			kinds := make([]string, 0, len(e.Actions))
			for _, a := range e.Actions {
				kinds = append(kinds, a.Kind)
			}
			c.log.Printf("[#%d] 命中事件 map=%d NPC=%d「%s」类型=%d 指令=%v",
				c.id, e.Key.MapID, e.Key.EventID, e.Name, e.Type, kinds)
			if !e.Enabled {
				c.log.Printf("[#%d] 事件未启用，不触发", c.id)
				return
			}
			// 这个 NPC 是不是某位师傅/医者？是的话按主编号走对应逻辑
			if m := masterAtEvent(uint16(mapID), npcID); m != nil {
				c.log.Printf("[#%d] 该 NPC 在师傅表里是「%s」（主编号 %d）", c.id, m.Name, m.Kind)
				c.rememberClick(uint16(mapID), npcID, "master", m.ItemID, m.Name)
				c.applyMasterAction(m)
				return
			}
			c.runEventOn(mapID, npcID)
			return
		}

		// ③ 事件表没有这一行，但师傅表里有「地图 + 事件号 == NPC编号」的 → 就是那位师傅
		if m := masterAtEvent(uint16(mapID), npcID); m != nil {
			c.log.Printf("[#%d] 事件表没有 (地图%d,NPC%d)，但师傅表命中「%s」（主编号 %d）",
				c.id, mapID, npcID, m.Name, m.Kind)
			c.rememberClick(uint16(mapID), npcID, "master", m.ItemID, m.Name)
			c.applyMasterAction(m)
			return
		}

		// ④ 没有就是没有。
		//
		// 这里**故意不做任何坐标猜测**（历史教训）：
		//   * 按「最近的师傅」猜 → 野外一张图 203 个 NPC，必然认错人
		//   * 按「这张图只有一位师傅」猜 → 实测把「全真知客道长」认成「李莫愁」
		// 学武机制没完全搞清之前，宁可没反应，也不要乱教武功。
		// 需要某个 NPC 有功能时，用 jypos 显式绑定：
		//   jypos -db saves/jy.db -bind-map 4000 -bind-npc 33 -bind-master 38049 -bind-label 名字
		c.log.Printf("[#%d] 地图 %d NPC %d：无事件、非师傅 → 不处理（不猜测）", c.id, mapID, npcID)
	}

	// 点了 NPC 就播一段原版台词（两条文本通道）
	if len(setup.drama) > 0 {
		if g, err := pickGroup(setup.drama, setup.dramaGroup); err == nil {
			c.goSafe("playDrama", func() { c.playDrama(g, setup.dramaDelay, setup.dramaWith14, setup.dramaWithA9) })
		}
	}

	switch {
	case reply6B == "":
		return
	case reply6B == "echo":
		if err := c.send(cmdClick6B, args); err != nil {
			c.log.Printf("[#%d] 回显 0x6B 失败: %v", c.id, err)
		} else {
			c.log.Printf("[#%d] 已回显 0x6B", c.id)
		}
	default:
		b, err := parseHexArgs(reply6B)
		if err != nil {
			c.log.Printf("[#%d] -reply-6b 参数错误: %v", c.id, err)
			return
		}
		if err := c.send(cmdClick6B, b); err != nil {
			c.log.Printf("[#%d] 回 0x6B 失败: %v", c.id, err)
		} else {
			c.log.Printf("[#%d] 已回 0x6B %s", c.id, jyproto.Hex(b))
		}
	}
}

// Handler 处理一个已解密、已切好的包
type Handler func(c *Conn, args []byte)

type serverSetup struct {
	handlers        map[byte]Handler
	replyOK         []byte
	replyFail       []byte
	sendCharData    bool
	charName        string
	charTitle       string
	sceneFile       string
	scene           *SceneScript
	npcs            []npcDef                 // 非空时由服务端自己生成 0x40 + 0x02
	selfID          uint32                   // 非 0 时把「玩家自己」也作为一个实体发出去（否则自身不显示）
	npcsFollow      bool                     // true=等客户端第一条 0x06 再按真实位置放 NPC
	saveDir         string                   // 非空时按账号存/读独立存档（saves/<账号>.json）
	store           *jystore.Store           // 非 nil 时用 SQLite（实时位置 + 全量状态）
	xymap           map[[2]uint16][]mapLink  // 板块移动表（源地图,目标地图）→ 多条落点（按触发点择近）
	sceneOrder      string                   // "official"（默认）或 "legacy"，落地序列的包顺序
	skill70         bool                     // 是否发 0x70 武学更新
	forcePos        bool                     // true=登录后额外发一次 0x08，强制把角色放到存档位置
	masters         []master                 // 师傅表（地图/坐标/事件编号）
	masterSkills    map[uint32][]masterSkill // 师傅ID → 教的武功（来自 师傅.csv）
	masterByMap     map[uint16][]uint32      // 地图 → 该图上的师傅ID清单
	shops           map[uint16][]shopItem    // 商人 id → 商品表（来自 商人.csv）
	shopNames       map[uint16]string        // 商人 id → 人物名
	rawCharTemplate []byte                   // 非 nil 时原样把它当作 0x1E 载荷发出（切换新旧布局用）

	// 剧情播放（-drama）
	drama       []dramaGroup
	dramaGroup  int
	dramaDelay  int
	dramaWith14 bool
	dramaWithA9 bool
	dramaAfter  int  // 0x19 之后等多久还没收到 0x31 就兜底播放（毫秒）
	dramaProbe  bool // 探针模式：同一句台词按 0x02/0x05..0x0C 各发一遍
	dramaSeq    int  // >=0 时开启「点一次实体播下一组」模式，值=起始组号
	dramaAuto   int  // >0 时登录后自动连播全部剧情，值=每组间隔（毫秒）

	// 事件脚本（-events）：0x6B 点击时用来判断该不该触发
	events   *jyevents.Script
	eventMap int
}

var setup serverSetup

// handle 是总派发入口
func (c *Conn) handle(p jyproto.Packet) {
	if h, ok := setup.handlers[p.Cmd]; ok {
		h(c, p.Payload)
		return
	}
	c.log.Printf("[#%d] 未实现 cmd=0x%02X（%d 字节）%s", c.id, p.Cmd, len(p.Payload), jyproto.Hex(p.Payload))
	if len(p.Payload) >= 4 {
		// 顺手按 u32/u16 拆一遍，方便肉眼判断结构
		u0 := uint32(p.Payload[0]) | uint32(p.Payload[1])<<8 | uint32(p.Payload[2])<<16 | uint32(p.Payload[3])<<24
		var h0, h1 uint16
		if len(p.Payload) >= 6 {
			h0 = uint16(p.Payload[4]) | uint16(p.Payload[5])<<8
		}
		if len(p.Payload) >= 8 {
			h1 = uint16(p.Payload[6]) | uint16(p.Payload[7])<<8
		}
		c.log.Printf("[#%d]   拆分：u32@0=%d  u16@4=%d  u16@6=%d", c.id, u0, h0, h1)
	}
}

// handleLogin 处理 cmd=0x01：账号 u32 LE + 校验 u32 LE + 口令 ASCII
func handleLogin(c *Conn, args []byte) {
	acc, chk, pw, err := jyproto.ParseLogin(args)
	if err != nil {
		c.log.Printf("[#%d] 登录包异常: %v", c.id, err)
		return
	}

	calc := jyproto.LoginChecksum(acc, []byte(pw))
	if calc != chk {
		c.log.Printf("[#%d] 登录校验不符：账号=%d 包里 0x%08X 算得 0x%08X 口令=%q",
			c.id, acc, chk, calc, pw)
		c.sendReply(false)
		return
	}

	c.mu.Lock()
	c.authed = true
	c.account = acc
	c.mu.Unlock()

	c.log.Printf("[#%d] 登录校验通过：账号=%d 口令=%q", c.id, acc, pw)
	c.sendReply(true)
}

// handleReady 处理 cmd=0x19（客户端准备就绪）。
// 真实服务端的顺序：收到 0x19 之后才开始下发角色数据与场景初始化。
func handleReady(c *Conn, args []byte) {
	c.log.Printf("[#%d] 客户端就绪，开始下发场景数据", c.id)

	if setup.sendCharData {
		c.loadPlayerState() // 必须先载入，0x1E 才会用上次的位置
		c.sendCharData()
	}

	// 有 NPC 表就自己生成场景包（0x40 名册 + 0x02 坐标），不依赖抓包
	if len(setup.npcs) > 0 && !setup.npcsFollow {
		if err := c.sendNPCScene(setup.npcs); err != nil {
			c.log.Printf("[#%d] 下发自造场景失败: %v", c.id, err)
		}
	}
	// 剧情：这里不立刻播。实测客户端在 0x19 之后约 0.9 秒才发 0x31（初始化完成），
	// 太早发文本会被丢掉。所以等 0x31 再播；若一直没等到，用 -drama-after 兜底。
	if len(setup.drama) > 0 {
		delay := setup.dramaAfter
		if delay < 0 {
			delay = 0
		}
		time.AfterFunc(time.Duration(delay)*time.Millisecond, func() {
			c.playDramaOnce("0x19 超时兜底")
		})
	}
	// 有剧本就完整回放（异步：回放很长，不能堵住读循环）
	if setup.scene != nil {
		sc := setup.scene
		c.goSafe("sendScene", func() { c.sendScene(sc) })
		return
	}

	// 没有剧本时只发最小序列，让客户端至少知道场景初始化完成
	// 0x02 空载荷：客户端 handler 的循环立刻退出，等价于无操作
	if err := c.send(cmdEntityStat, nil); err != nil {
		c.log.Printf("[#%d] 发 0x02 失败: %v", c.id, err)
		return
	}
	// 0x89 sub=1 + u32（实证样本 F4 44 09 89 01 49 B2 01 00 → u32 = 0x1B249）
	if err := c.send(cmdSceneMark, []byte{0x01, 0x49, 0xB2, 0x01, 0x00}); err != nil {
		c.log.Printf("[#%d] 发 0x89 失败: %v", c.id, err)
		return
	}
	// 实证：F4 44 04 31（空参数）
	if err := c.send(cmdSceneOK, nil); err != nil {
		c.log.Printf("[#%d] 发 0x31 失败: %v", c.id, err)
	}
}

func (c *Conn) sendReply(ok bool) {
	args := setup.replyFail
	if ok {
		args = setup.replyOK
	}
	if err := c.send(jyproto.CmdLogin, args); err != nil {
		c.log.Printf("[#%d] 回登录响应失败: %v", c.id, err)
	}
	c.record("S2C", jyproto.CmdLogin, args)
}

// markDramaPlayed 返回 true 表示「这次可以播」，并且把它标记为已播。
// 抽出来单独测试，避免测试真的往 socket 写数据。
func (c *Conn) markDramaPlayed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dramaPlayed {
		return false
	}
	c.dramaPlayed = true
	return true
}

// playDramaOnce 保证「每连接只播一次」——
// 0x31（客户端初始化完成）与 -drama-after 的兜底定时器谁先到谁播。
func (c *Conn) playDramaOnce(reason string) {
	if !c.markDramaPlayed() {
		return
	}
	g, err := pickGroup(setup.drama, setup.dramaGroup)
	if err != nil {
		c.log.Printf("[#%d] 剧情组无效: %v", c.id, err)
		return
	}
	c.log.Printf("[#%d] 触发剧情（%s）", c.id, reason)
	if setup.dramaProbe {
		// 探针模式：拿这一组的第一句当样本，把每个候选子命令都试一遍
		sample := "測試子命令"
		if len(g.Nodes) > 0 && g.Nodes[0].Text != "" {
			sample = g.Nodes[0].Text
		}
		c.goSafe("probeDrama", func() { c.probeDrama(sample, setup.dramaDelay) })
		return
	}
	c.goSafe("playDrama", func() { c.playDrama(g, setup.dramaDelay, setup.dramaWith14, setup.dramaWithA9) })
}

// handleClientInit 处理 C->S 0x31：客户端场景初始化完成。
//
// 实测 payload：59 0C "192.168.1.49" + Big5 服务器名。
// 关键是**它比 0x19 晚约 0.9 秒**，是"客户端真的能显示了"的信号，
// 所以剧情要等它到了再播。
func handleClientInit(c *Conn, args []byte) {
	head := byte(0)
	ip := ""
	rest := args
	if len(args) >= 2 {
		head = args[0]
		n := int(args[1])
		if 2+n <= len(args) {
			ip = string(args[2 : 2+n])
			rest = args[2+n:]
		}
	}
	c.log.Printf("[#%d] 客户端初始化完成：head=%02X ip=%q 其余=%s",
		c.id, head, ip, jyproto.Hex(rest))
	// 强制落点：客户端有时不采纳 0x1E 里的坐标（用本地缓存的旧位置），
	// 登录流程走完后再用 0x08 明确告诉它"你在哪"。
	if setup.forcePos {
		c.mu.Lock()
		mp, px, py := c.lastMap, c.lastX, c.lastY
		c.mu.Unlock()
		if mp != 0 {
			c.log.Printf("[#%d] 强制落点：地图 %d 坐标 (%d,%d)", c.id, mp, px, py)
			c.sendSceneEntry(mp, px, py, 0x01)
		}
	}
	// 只有配了剧情树才触发；否则会误报「组号 0 越界（共 0 组）」
	if len(setup.drama) > 0 {
		if setup.dramaAuto > 0 {
			// 自动连播模式：playAllDrama 自己从第 0 组播起，
			// 所以这里只占用「已播过」标记，**不再单独发一次**，否则第 0 组会播两遍。
			c.markDramaPlayed()
			c.goSafe("playAllDrama", func() { c.playAllDrama(setup.dramaAuto) })
		} else {
			c.playDramaOnce("0x31 客户端初始化完成")
		}
	}
}

// sendCharData 构造并下发 cmd=0x1E 角色数据包
func (c *Conn) sendCharData() {
	cd, err := jyproto.NewCharData()
	if err != nil {
		c.log.Printf("[#%d] 构造角色数据失败: %v", c.id, err)
		return
	}
	if setup.charName != "" {
		cd.Name = setup.charName
	}
	if setup.charTitle != "" {
		cd.Title = setup.charTitle
	}

	if setup.rawCharTemplate != nil {
		// 先用本连接的身份/位置打补丁，再发（存档里的值优先）
		payload := setup.rawCharTemplate
		patch := jyproto.CharPatch{}
		c.mu.Lock()
		if len(c.charName) > 0 {
			patch.Name = append([]byte(nil), c.charName...)
		}
		if len(c.charTitle) > 0 {
			patch.Title = append([]byte(nil), c.charTitle...)
		}
		if c.lastMap != 0 {
			mp, px, py := uint32(c.lastMap), uint32(c.lastX), uint32(c.lastY)
			patch.Map, patch.X, patch.Y = &mp, &px, &py
		}
		c.mu.Unlock()
		if !patch.Empty() {
			if nb, e := jyproto.PatchCharData(payload, patch); e == nil {
				payload = nb
			} else {
				c.log.Printf("[#%d] 按存档打补丁失败（改用原模板）: %v", c.id, e)
			}
		}

		if err := c.send(cmdCharData, payload); err != nil {
			c.log.Printf("[#%d] 下发原始 0x1E 失败: %v", c.id, err)
			return
		}
		c.record("S2C", cmdCharData, payload)
		c.log.Printf("[#%d] 已下发 0x1E：%d 字节（含本用户名字/位置）", c.id, len(payload))
		return
	}

	payload, err := jyproto.BuildCharData(cd)
	if err != nil {
		c.log.Printf("[#%d] 构造角色数据失败: %v", c.id, err)
		return
	}
	if err := c.send(cmdCharData, payload); err != nil {
		c.log.Printf("[#%d] 发角色数据失败: %v", c.id, err)
		return
	}
	c.record("S2C", cmdCharData, payload)
	c.log.Printf("[#%d] 已下发角色数据：名称=%s 称号=%s 地图=%d 坐标=(%d,%d) 钱=%d 攻=%d 防=%d 武功 %d 条",
		c.id, dispStr(cd.Name), dispStr(cd.Title), cd.Map, cd.X, cd.Y,
		cd.Money, cd.Attack, cd.Defense, len(cd.Learned))
}

// dispStr 显示字符串：全是可打印 ASCII 就直接显示，否则（Big5 等）显示十六进制
func dispStr(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7E {
			return "0x" + strings.ToUpper(hex.EncodeToString([]byte(s)))
		}
	}
	return `"` + s + `"`
}

// handlePasswd 处理 cmd=0x58（改密请求）。
//
// 实证：客户端提交改密后会再发一个 0x14（账号/密码信息），
// 官服对这条交互的应答是两个 0x16：
//
//	F4 44 05 16 02
//	F4 44 05 16 01
//
// 我们照抄。参数（新密码）本身不校验，单机版随便填。
func handlePasswd(c *Conn, args []byte) {
	c.log.Printf("[#%d] 收到改密请求 args=%s", c.id, jyproto.Hex(args))
	// 官方时序：0x58 只回一个 0x16(02)，然后客户端才会发 0x14
	if err := c.send(cmdAck16, []byte{0x02}); err != nil {
		c.log.Printf("[#%d] 回 0x16 失败: %v", c.id, err)
		return
	}
	c.log.Printf("[#%d] 已回 0x16 02，等客户端发 0x14", c.id)
}

// handleAccount 处理 cmd=0x14（账号/密码信息，改密流程的第二步）。
// 官方时序：收到 0x14 后回第二个 0x16(01)。
func handleAccount(c *Conn, args []byte) {
	c.log.Printf("[#%d] 收到账号信息 args=%s", c.id, jyproto.Hex(args))
	if err := c.send(cmdAck16, []byte{0x01}); err != nil {
		c.log.Printf("[#%d] 回 0x16 失败: %v", c.id, err)
		return
	}
	c.log.Printf("[#%d] 已回 0x16 01，改密流程完成", c.id)
}

// handleInfo20 处理 cmd=0x20（客户端信息上报）。
// 实证：官服回一个 0x25，参数 00。
func handleInfo20(c *Conn, args []byte) {
	c.log.Printf("[#%d] 收到 0x20 args=%s", c.id, jyproto.Hex(args))
	if err := c.send(cmdAck25, []byte{0x00}); err != nil {
		c.log.Printf("[#%d] 回 0x25 失败: %v", c.id, err)
	}
}

// handleDialogDone72 处理 C→S 0x72（0 字节）—— 客户端关掉对话/界面。
//
// 两步菜单流程的第二步：NPC 剧情对话播完（玩家关掉或自动结束）后，
// 客户端发 0x72，这时才把「学武菜单」发过去。
func handleDialogDone72(c *Conn, args []byte) {
	c.mu.Lock()
	id := c.pendingMenuID
	opts := c.pendingMenuOpts
	c.pendingMenuOpts = nil
	c.mu.Unlock()
	if len(opts) == 0 {
		c.log.Printf("[#%d] 0x72 对话结束：没有待弹菜单", c.id)
		return
	}
	ack := []byte{byte(id), byte(id >> 8)}
	ack = append(ack, opts...)
	if err := c.send(cmdMenuAck7D, ack); err != nil {
		c.log.Printf("[#%d] 0x72 后弹菜单失败: %v", c.id, err)
		return
	}
	c.log.Printf("[#%d] 0x72 对话结束 → 弹出菜单 0x7D %s", c.id, jyproto.Hex(ack))
}

// parseOptSpec 解析 "1-20" / "1,2,3" 这种选项 id 规格。
func parseOptSpec(spec string) []uint16 {
	out := make([]uint16, 0, 32)
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if i := strings.IndexByte(part, '-'); i > 0 {
			lo, ok1 := strconv.Atoi(strings.TrimSpace(part[:i]))
			hi, ok2 := strconv.Atoi(strings.TrimSpace(part[i+1:]))
			if ok1 == nil && ok2 == nil && lo <= hi && hi-lo <= 200 {
				for v := lo; v <= hi; v++ {
					if v > 0 {
						out = append(out, uint16(v))
					}
				}
			}
			continue
		}
		if v, err := strconv.Atoi(part); err == nil && v > 0 {
			out = append(out, uint16(v))
		}
	}
	return out
}
