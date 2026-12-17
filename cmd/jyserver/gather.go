package main

// 采集技能「伐木 / 捕鱼 / 采矿」：照私服 窗口1程序集.ecode:8097「采集技能」、
// 辅助.ecode:3033「变更技能等级和熟练度」、:3279「得到技能采集物」、
// 合成物品.ecode:24829「合成技能得到物品」原样移植。
//
// 三种技能共用 C→S 0x5A，靠 args[4] 子命令 + args[5] 技能号分流：
//
//	C→S 0x5A <u32 序号><u8 子命令><u8 技能号><u8...>
//	   子命令 01 = 进入劳作模式，02 = 采集一次，03 = 停止
//	   技能号  01 = 伐木(林)  02 = 捕鱼(鱼)  03 = 采矿(矿)
//
// S→C 帧（全部取自私服拼包串，F4 44 <len> <cmd> ...，len = 参数长 + 4）：
//
//	进入模式 0x82 <u32 账号><u16 状态>   伐木=03 捕鱼=04 采矿=05（回自己 + 广播同图）
//	停止     0x82 <u32 账号><u16 0000>   （回自己 + 广播同图）
//	扣精     0x7B <attr 0x16> 当前精     私服「改变自身属性(当前精)」
//	升级     0x76 BE <槽> 01 01 <u32 等级>   伐木槽00 采矿槽05 捕鱼槽09
//	         0x76 BE <槽> 02 01 <u32 熟练度>
//	采集结果 0x64 <u16 物品><u8 01><u8 槽><u8 等级><u32 熟练度>
//	         物品 ID 为 0 时客户端按当前劳作类型显示失败文案（鱼=「魚都不吃餌…」）
//
// 关键点：
//   - 2xxx 章的实机日志里，客户端进入捕鱼后会**每 ~180ms 重发** sub=01 握手帧
//     （args=xx 00 00 00 01 02 ...）。私服对 sub=01 回 0x82=04；本服此前把
//     所有 0x5A 都当「农夫停止」回 0x82=00，客户端一直收不到 04 就无限重发。
//   - 农夫停止帧是 **5 字节**（args=xx 00 00 00 03），与采集技能 13 字节天然区分。
//     handleCollect5A 先按长度分流，短帧仍交 handleFarm5A，不影响已验证的种地。
//   - 防加速只在 sub=02 采集动作做：私服 `取时间间隔(now,采集时间记录,8) < 4`
//     拒绝并提示「禁止加速采集」。sub=01 握手帧高频重发，不能套防加速。
//   - 采集物分档表逐区间照抄 辅助.ecode；但**落空率改成本服自定**：捕鱼按等级
//     单调下降（1~10 级 20%，每 10 级 −2%，100 级 0%），私服原表在高等级的
//     10% 落空缺口（71~99 级 roll=31~40）补成正常产物，避免与统一落空叠加。

import (
	"encoding/binary"
	"math/rand"
	"time"

	"jyserver/internal/jyevents"
)

// gatherRoll 可注入，测试里钉死骰子验证落空/产物边界；生产用 rand.Intn(100)+1。
var gatherRoll = func() int { return rand.Intn(100) + 1 }

const (
	// 与农夫 0x5A / 0x64 / 0x76 共用命令字，由 handleCollect5A 分流。
	cmdCollect5A = 0x5A
	cmdGather64  = 0x64 // S→C 采集结果（与农夫 sendFarm64 同命令字）
	cmdGather76  = 0x76 // S→C 技能刷新（与农夫 sendFarm76 同命令字）

	collectSubMode = 0x01 // 进入劳作模式
	collectSubTake = 0x02 // 采集一次
	collectSubStop = 0x03 // 停止

	collectKindWood = 0x01 // 伐木（林）
	collectKindFish = 0x02 // 捕鱼（鱼）
	collectKindMine = 0x03 // 采矿（矿）

	collectMaxLevel = 100 // 私服封顶 100 级

	// 0x82 劳作状态（农夫是 06，此处三技能是 03/04/05）。
	collectStatusWood = 0x0003
	collectStatusFish = 0x0004
	collectStatusMine = 0x0005
	collectStatusIdle = 0x0000
)

// collectDef 是一门采集技能的静态参数。
type collectDef struct {
	name   string // 属性键前缀，实际键为 name / name+"熟练度"
	slot   byte   // 0x76 与 0x64 里的技能槽位
	status uint16 // 0x82 进入劳作模式的状态值
}

var collectDefs = map[byte]collectDef{
	collectKindWood: {"伐木", 0x00, collectStatusWood},
	collectKindFish: {"捕鱼", 0x09, collectStatusFish},
	collectKindMine: {"采矿", 0x05, collectStatusMine},
}

// handleCollect5A 是 0x5A 的统一入口。
//
// 农夫停止帧是 5 字节（实机 args=08 00 00 00 03），采集技能帧是 13 字节；
// 靠长度分流，短帧继续走 handleFarm5A（取消种地只关图标、不清种子，已回归钉死）。
func handleCollect5A(c *Conn, args []byte) {
	if len(args) >= 6 && (args[4] == collectSubMode || args[4] == collectSubTake || args[4] == collectSubStop) {
		handleGather5A(c, args)
		return
	}
	handleFarm5A(c, args)
}

// handleGather5A 处理 13 字节的采集技能帧。
func handleGather5A(c *Conn, args []byte) {
	if !cfg.CollectEnabled || len(args) < 6 {
		return
	}
	sub, kind := args[4], args[5]

	switch sub {
	case collectSubMode:
		// 私服 sub=01：只回 0x82 劳作状态，回自己 + 广播同图。
		// 不在这里做防加速——客户端进模式后正是每 180ms 重发此帧。
		def, ok := collectDefs[kind]
		if !ok {
			return
		}
		c.sendAck82(def.status)
		c.broadcastSameMap(cmdAck82, buildAck82Payload(c, def.status))
		c.log.Infof("[#%d] 采集：进入劳作模式 kind=%d（0x82=%04X）", c.id, kind, def.status)

	case collectSubTake:
		c.gatherTake(kind)

	case collectSubStop:
		// 私服 sub=03：0x82=00，劳作图区消失。
		c.sendAck82(collectStatusIdle)
		c.broadcastSameMap(cmdAck82, buildAck82Payload(c, collectStatusIdle))
	}
}

// gatherTake 执行私服 sub=02「采集一次」的完整链路：
// 防加速 → 扣精 → 涨熟练度(0x76) → 按等级分档出物品(0x64 + 入包)。
func (c *Conn) gatherTake(kind byte) {
	def, ok := collectDefs[kind]
	if !ok {
		return
	}

	// 防加速：私服 `取时间间隔(now,采集时间记录,8) < 4` 用秒。
	// 留 1 秒余量（与农夫一致），避免正常节奏被误判。
	now := time.Now()
	c.mu.Lock()
	gap := time.Duration(cfg.CollectMinGap) * time.Second
	if gap <= 0 {
		gap = 3 * time.Second
	}
	if !c.collectLastAt.IsZero() && now.Sub(c.collectLastAt) < gap {
		c.mu.Unlock()
		c.sendSysText("禁止加速采集")
		return
	}
	c.collectLastAt = now
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	level := c.evState.Attrs[def.name]
	exp := c.evState.Attrs[def.name+"熟练度"]
	c.mu.Unlock()

	// 私服 `如果真 (当前精 - 1 > 0)`：当前精 >= 2 才允许采集，扣 1 点。
	v := c.vSnapshot()
	if v.Jing < 2 {
		return
	}
	c.spendVitals(vitalsDelta{Jing: 1})

	// 变更技能等级和熟练度：gain = 悟性 × 技能倍数，逐级扣 L²×base。
	wit := c.vitWuxing()
	gain := wit * cfg.CollectSkillExpMul
	if gain < 0 {
		gain = 0
	}
	newLevel, newExp := c.gatherGrow(def, level, exp, gain)

	// 采集物：roll = 取随机数(1,100)，两端包含。
	roll := gatherRoll()
	item := gatherItem(kind, newLevel, roll)
	if item != 0 {
		dur := c.itemDurability(uint32(item))
		c.addItem(item, dur, 1)
	}
	// S→C 0x64：<u16 物品><u8 01><u8 槽><u8 等级><u32 熟练度>。
	c.sendGather64(def, item, newLevel, newExp)

	c.log.Infof("[#%d] 采集 kind=%d roll=%d → 物品 %d（%s %d 级 熟练度 %d，+%d）",
		c.id, kind, roll, item, def.name, newLevel, newExp, gain)
}

// vitWuxing 取存档里的悟性，缺失按 20 兜底（与 farm.go / recycle.go 一致）。
func (c *Conn) vitWuxing() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.evState == nil {
		return 20
	}
	w := effectiveAttr(c.evState, "悟性")
	if w <= 0 {
		return 20
	}
	return w
}

// gatherGrow 把 gain 点熟练度加到当前等级/熟练度上并落盘，
// 然后按私服帧序发两条 0x76（先等级、后熟练度）。
func (c *Conn) gatherGrow(def collectDef, level, exp, gain int) (int, int) {
	newLevel, newExp := collectSkillAdd(level, exp, gain)

	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	c.evState.Attrs[def.name] = newLevel
	c.evState.Attrs[def.name+"熟练度"] = newExp
	c.mu.Unlock()

	c.saveAttrs(map[string]int{def.name: newLevel, def.name + "熟练度": newExp})
	c.sendGather76(def, 0x01, newLevel)
	c.sendGather76(def, 0x02, newExp)
	return newLevel, newExp
}

// collectSkillAdd 逐级扣阈值。私服 `_Lib0Cmd27(L,2)` 即 L²，base 可配。
func collectSkillAdd(level, exp, gain int) (int, int) {
	if level < 0 {
		level = 0
	}
	if exp < 0 {
		exp = 0
	}
	if level >= collectMaxLevel {
		return collectMaxLevel, 0
	}
	exp += gain
	for level < collectMaxLevel {
		need := collectSkillNeed(level + 1)
		if exp < need {
			break
		}
		exp -= need
		level++
	}
	if level >= collectMaxLevel {
		return collectMaxLevel, 0
	}
	return level, exp
}

func collectSkillNeed(nextLevel int) int {
	if nextLevel <= 1 {
		nextLevel = 1
	}
	base := cfg.CollectSkillNeedBase
	if base <= 0 {
		base = 1 // 私服原样 L²
	}
	if nextLevel > 100000 {
		return 1 << 30
	}
	v := nextLevel * nextLevel * base
	if v < 0 || v > 1<<30 {
		return 1 << 30
	}
	return v
}

// ---------- 帧构造 ----------

// sendGather76 发 S→C 0x76：BE <槽> <01 等级|02 熟练度> 01 <u32 值>。
func (c *Conn) sendGather76(def collectDef, kind byte, val int) {
	p := make([]byte, 8)
	p[0] = 0xBE
	p[1] = def.slot
	p[2] = kind
	p[3] = 0x01
	binary.LittleEndian.PutUint32(p[4:8], uint32(val))
	if err := c.send(cmdGather76, p); err != nil {
		c.log.Errorf("[#%d] 发 0x76 采集技能失败: %v", c.id, err)
	}
}

// sendGather64 发 S→C 0x64：<u16 物品><u8 01><u8 槽><u8 等级><u32 熟练度>。
func (c *Conn) sendGather64(def collectDef, item uint16, level, exp int) {
	c.sendGather64Result(def, item, 0x01, level, exp)
}

// sendGather64Result 是带成败字节的版本：合成失败要发 success=0x00
// （私服 `F4 44 0D 64 00 00 00 00 …`），采集/种地成功一律 0x01。
func (c *Conn) sendGather64Result(def collectDef, item uint16, success byte, level, exp int) {
	p := make([]byte, 9)
	binary.LittleEndian.PutUint16(p[0:2], item)
	p[2] = success
	p[3] = def.slot
	p[4] = byte(level)
	binary.LittleEndian.PutUint32(p[5:9], uint32(exp))
	if err := c.send(cmdGather64, p); err != nil {
		c.log.Errorf("[#%d] 发 0x64 采集结果失败: %v", c.id, err)
	}
}

// sendCollectOnLogin 登录时补发三套 0x76 等级/熟练度，
// 让客户端技能面板在重登后恢复（私服把这些塞在 0x1E 的 11 门生活技能里，
// 本服 0x1E 的第 17 组是战斗类，不含伐木/捕鱼/采矿）。
func (c *Conn) sendCollectOnLogin() {
	c.mu.Lock()
	if c.evState == nil {
		c.mu.Unlock()
		return
	}
	vals := make(map[byte][2]int)
	for kind, def := range collectDefs {
		lv := c.evState.Attrs[def.name]
		ex := c.evState.Attrs[def.name+"熟练度"]
		if lv != 0 || ex != 0 {
			vals[kind] = [2]int{lv, ex}
		}
	}
	c.mu.Unlock()
	for kind, v := range vals {
		def := collectDefs[kind]
		c.sendGather76(def, 0x01, v[0])
		c.sendGather76(def, 0x02, v[1])
	}
}

// ---------- 采集物分档（照抄 辅助.ecode:3431-3619 捕鱼、:3324-3427 伐木、:3643-3737 采矿） ----------

// gatherItem 按技能与等级、roll(1..100) 查产物。返回 0 表示落空（客户端显示失败文案）。
func gatherItem(kind byte, level, roll int) uint16 {
	switch kind {
	case collectKindFish:
		return fishItem(level, roll)
	case collectKindWood:
		return woodItem(level, roll)
	case collectKindMine:
		return mineItem(level, roll)
	}
	return 0
}

// fishMissRate 是捕鱼落空率（%）：等级越高越不容易空手。
// 1~10 级 20%，每 10 级降 2%，100 级 0%。
// 私服原表在 71~99 级反而留了 10% 落空，本服按「越高越稳」改成单调下降。
func fishMissRate(level int) int {
	if level >= 100 {
		return 0
	}
	if level <= 0 {
		return 20
	}
	miss := 20 - ((level-1)/10)*2
	if miss < 0 {
		return 0
	}
	return miss
}

func fishItem(level, r int) uint16 {
	// 先判落空；未落空则把 1..100 压回产物分档表的 1..100，
	// 保持原有相对概率，只整体抬高低等级的空手率。
	miss := fishMissRate(level)
	if r <= miss {
		return 0
	}
	if miss > 0 {
		r = 1 + (r-miss-1)*99/(99-miss)
	}

	switch {
	case level < 11:
		return 44051
	case level < 21: // 11~20；私服 r=100 落空，本服补成鲢鱼
		if r < 31 {
			return 44051
		}
		return 44052
	case level < 31:
		if r < 31 {
			return 44051
		}
		if r < 61 {
			return 44052
		}
		return 44053
	case level < 41:
		if r < 31 {
			return 44051
		}
		if r < 61 {
			return 44052
		}
		if r < 71 {
			return 44053
		}
		return 44054
	case level < 51:
		if r < 31 {
			return 44051
		}
		if r < 41 {
			return 44052
		}
		if r < 51 {
			return 44053
		}
		if r < 61 {
			return 44054
		}
		return 44055
	case level < 61:
		if r < 31 {
			return 44051
		}
		if r < 41 {
			return 44052
		}
		if r < 51 {
			return 44053
		}
		if r < 61 {
			return 44054
		}
		if r < 71 {
			return 44055
		}
		return 44056
	case level < 71:
		if r < 31 {
			return 44051
		}
		if r < 41 {
			return 44052
		}
		if r < 51 {
			return 44053
		}
		if r < 61 {
			return 44054
		}
		if r < 71 {
			return 44055
		}
		if r < 81 {
			return 44056
		}
		return 44057
	case level < 81: // 71~80；私服 r=31..40 落空，本服补成鳗鱼
		switch {
		case r < 11:
			return 44051
		case r < 21:
			return 44052
		case r < 41:
			return 44053
		case r >= 41 && r < 51:
			return 44054
		case r >= 51 && r < 61:
			return 44055
		case r >= 61 && r < 71:
			return 44056
		case r >= 71 && r < 81:
			return 44057
		case r >= 81:
			return 44058
		}
	case level < 91: // 81~90；私服 r=31..40 落空，本服补成鳗鱼
		switch {
		case r < 11:
			return 44051
		case r < 21:
			return 44052
		case r < 41:
			return 44053
		case r >= 41 && r < 51:
			return 44054
		case r >= 51 && r < 61:
			return 44055
		case r >= 61 && r < 71:
			return 44056
		case r >= 71 && r < 81:
			return 44057
		case r >= 81 && r < 91:
			return 44058
		case r >= 91:
			return 44059
		}
	case level < 100: // 91~99；私服 r=31..40 落空，本服补成鳗鱼
		switch {
		case r < 11:
			return 44060
		case r < 21:
			return 44052
		case r < 41:
			return 44053
		case r >= 41 && r < 51:
			return 44054
		case r >= 51 && r < 61:
			return 44055
		case r >= 61 && r < 71:
			return 44056
		case r >= 71 && r < 81:
			return 44057
		case r >= 81 && r < 91:
			return 44058
		case r >= 91:
			return 44059
		}
	default: // 100 级
		switch {
		case r < 8:
			return 44054
		case r == 8:
			return 44063
		case r < 11:
			return 44058
		case r < 21:
			return 44061
		case r < 24:
			return 28197
		case r < 27:
			return 28198
		case r < 55:
			return 44064
		case r < 61:
			return 44065
		case r < 65:
			return 44066
		case r < 71:
			return 44067
		case r < 91:
			return 44059
		default:
			return 58249
		}
	}
	return 0
}

func woodItem(level, r int) uint16 {
	switch {
	case level < 31:
		return 44156
	case level < 51:
		if r < 31 {
			return 44154
		}
		if r < 61 {
			return 44155
		}
		return 44156
	case level < 61:
		// 私服这一段写了两个 >50&&<61 分支，后者覆盖前者，照抄后一版。
		if r < 11 {
			return 44154
		}
		if r < 21 {
			return 44155
		}
		if r < 31 {
			return 44156
		}
		if r < 41 {
			return 44153
		}
		return 44152
	case level < 100:
		if r < 11 {
			return 44154
		}
		if r < 21 {
			return 44155
		}
		if r < 31 {
			return 44156
		}
		if r < 41 {
			return 44153
		}
		if r < 51 {
			return 44152
		}
		return 44151
	default:
		if r < 11 {
			return 44154
		}
		if r < 21 {
			return 44155
		}
		if r < 31 {
			return 44156
		}
		if r < 41 {
			return 44153
		}
		if r < 51 {
			return 44152
		}
		if r < 81 {
			return 44151
		}
		return 44169
	}
}

func mineItem(level, r int) uint16 {
	switch {
	case level < 11:
		return 44021
	case level < 21:
		if r < 31 {
			return 44007
		}
		return 44006
	case level < 31:
		if r < 21 {
			return 44007
		}
		if r < 41 {
			return 44006
		}
		return 44005
	case level < 61:
		if r < 11 {
			return 44007
		}
		if r < 31 {
			return 44006
		}
		if r < 51 {
			return 44005
		}
		return 44004
	case level < 91:
		if r < 11 {
			return 44007
		}
		if r < 21 {
			return 44006
		}
		if r < 31 {
			return 44005
		}
		if r < 41 {
			return 44004
		}
		return 44003
	case level < 100:
		if r < 11 {
			return 44007
		}
		if r < 21 {
			return 44006
		}
		if r < 31 {
			return 44005
		}
		if r < 41 {
			return 44004
		}
		if r < 51 {
			return 44003
		}
		return 44002
	default:
		if r < 11 {
			return 44023
		}
		if r < 21 {
			return 44001
		}
		if r < 31 {
			return 44002
		}
		if r < 41 {
			return 44003
		}
		if r < 51 {
			return 44004
		}
		if r < 61 {
			return 44005
		}
		if r < 71 {
			return 44006
		}
		if r < 81 {
			return 44007
		}
		if r < 91 {
			return 44002
		}
		return 44003
	}
}
