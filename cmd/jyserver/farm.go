package main

// 「农夫」种地技能：原样移植私服 `农夫程序集.ecode`。
//
// 私服入口是 C→S 0x5B（种下种子）/ 0x5C（锄地，子命令 01 开始 / 02 收获）/ 0x5A（停止）。
// 主分发里 0x5A 先被「采集技能」拦截（窗口1程序集.ecode:8081），所以私服农夫那条
// `5B/5C/5A` 里的 0x5A 分支实际是死代码；本服 0x5A 是 S→C 摇属性（newchar.go），
// 方向不同不冲突，这里照私服原样也接 0x5A 停止（客户端种地停止会发它）。
//
// 帧格式（全部来自私服源码，`F4 44 <len> <cmd> ...`，len = 参数长 + 4）：
//
//	种下 S→C 0x66  <u32 账号><u8 地块><u16 种子><u8 01>      回给自己
//	种下 S→C 0x67  <u8 地块><u8 01>                          广播同图（种下标记）
//	锄地 S→C 0x66  <u32 账号><u8 地块><u16 种子><u8 03>      回给自己（锄地阶段）
//	锄地 S→C 0x82  <u32 账号><u16 06>                        回给自己+同图（劳作状态 06）
//	收获 S→C 0x64  <u16 产物><u8 01><u8 08><u8 等级><u32 熟练度>   成功
//	收获 S→C 0x64  <u16 0000><u8 00><u8 08><u8 等级><u32 熟练度>   失败（几率未中）
//	额外 S→C 0x77  <u32 物品><u8 耐久><u8 01>                额外物品入包
//	停止 S→C 0x82  <u32 账号><u16 00>                        回给自己
//	技能 S→C 0x76  BE 08 01 01 <u32 等级>                    刷新农夫等级
//	技能 S→C 0x76  BE 08 02 01 <u32 熟练度>                  刷新农夫熟练度
//
// 关键点：
//   - 0x64 是**通用的采集结果帧**（客户端 FUN_0066b238，伐木/钓鱼/挖矿/种地共用）。
//     载荷布局已用反编译核对：[0:2]=产物ID [2]=成败 [3]=0x08 [4]=等级 [5:9]=熟练度。
//     失败时客户端按**玩家当前采集技能类型**（`*(PTR_DAT_00b26540+0x1c)`）选提示文案，
//     种地有专属文案，不会借用伐木的（实测 + 字符串表核对，见下）：
//     1=好硬的木頭…（伐木） 2=魚都不吃餌…（钓鱼） 3=好難挖…（挖矿）
//     4=採集種子失敗／耕種失敗（种地） 其他=工作失敗
//     所以收获失败时客户端会正常显示「耕種失敗」，不需要额外处理。
//   - 0x76 第二字节 0x08 是农夫槽位；本服内功用 0x76 64 05（neigong.go），首字节不同
//     （0x64 vs 0xBE），客户端按首字节分流，二者可共存。
//   - 等级/熟练度存 Attrs["农夫"] / Attrs["农夫熟练度"]，登录时由 0x76 补发（见 sendFarmOnLogin）。
//   - 种子→产物映射、额外物品池、30% 额外几率全部照抄私服。
//   - 防加速：私服 `采集时间记录` 间隔 <4 秒拒绝（取时间间隔 单位 8=秒）；这里用 3 秒阈值。

import (
	"encoding/binary"
	"math/rand"
	"time"

	"jyserver/internal/jyevents"
)

const (
	cmdFarmPlant5B = 0x5B // C→S 种下种子
	cmdFarmHoe5C   = 0x5C // C→S 锄地（01 开始 / 02 收获）
	cmdFarmStop5A  = 0x5A // C→S 停止（私服死代码，这里照接）

	cmdFarmAck66   = 0x66 // S→C 种下/锄地确认（回自己）
	cmdFarmMark67  = 0x67 // S→C 地块标记广播（同图）
	cmdFarmGain64  = 0x64 // S→C 采集结果（产物 + 等级 + 熟练度）
	cmdFarmSkill76 = 0x76 // S→C 技能刷新（BE 08 …）

	farmSkillSlot = 0x08 // 农夫在 0x76 帧里的槽位
	farmMaxLevel  = 100  // 私服封顶 100 级

	// 私服 `_Lib0Cmd120(now, 采集时间记录, 8) < 4`：两次收获间隔 <4 秒判加速。
	// 留 1 秒余量，用 3 秒，避免正常网络抖动误伤。
	farmMinHarvestGap = 3 * time.Second

	// 私服 `另外物品几率 = 30`（百分比）。
	farmExtraItemRate = 30
)

// farmIdleResetDelay 是「收获后客户端还会不会继续锄地」的判定窗口。
//
// 实机：收获成功后客户端约 20ms 内就发 0x5B + 0x5C 01 接着种；
// 一旦它自己算到背包没种子，会**静默**结束整个种植循环——一个包都不发，
// 连 0x5A 都没有。服务端先前发的 0x82=06 因此无人复位，锄地图标就卡在头上。
// 这个窗口用于兜这种「客户端悄悄跑了」的情况。
var farmIdleResetDelay = 2 * time.Second

const (
	attrFarmLevel = "农夫"
	attrFarmExp   = "农夫熟练度"
)

// farmSeedProduct 是私服的种子→产物映射（农夫程序集.ecode:113-462），逐条照抄。
var farmSeedProduct = map[uint16]uint16{
	44201: 44206, 44202: 44207, 44203: 44208, 44204: 44209, 44205: 44210, 44211: 44212,
	55001: 55004, 55002: 55005, 55003: 55006,
	55028: 55007, 55029: 55008, 55030: 55009, 55031: 55010, 55032: 55011,
	55033: 55012, 55034: 55013, 55035: 55014, 55036: 55015, 55037: 55016,
	55038: 55017, 55039: 55018, 55040: 55019, 55041: 55020, 55042: 55021,
	55043: 55022, 55044: 55023, 55045: 55024, 55046: 55025, 55047: 55026,
	55048: 55027,
	44218: 44213, 44219: 44214, 44220: 44215, 44221: 44216, 44222: 44217,
	44226: 44223, 44227: 44224, 44228: 44225, 44229: 44230,
}

// farmExtraItems 是私服的「另外得到物品」池（农夫程序集.ecode:498-517），20 项照抄。
var farmExtraItems = []uint16{
	44233, 44235, 44230, 55701, 55702, 55703, 55704, 55705, 55706, 55707,
	55708, 55709, 55710, 55711, 55712, 55713, 55714, 55715, 55716, 55717,
}

// farmBaseRate 返回某个种子的基础成功率（%），按作物分档。
//
// 私服没有这套：`得到农夫采集物` 开头硬编码 `几率 = 100`，39 个种子分支共用，
// 与作物、等级都无关。官服公式拿不到（JYPanda 加壳，静态无逻辑），
// 所以这里按「作物档位 + 农夫等级」自定，数值可在 config.ini 调上限与等级斜率。
//
// 分档依据私服映射表里的 ID 段（同一段是同一批作物）：
//
//	44201~44211  低阶 6 种   95%
//	55001~55003  中阶 3 种   90%
//	44218~44229  高阶 9 种   85%
//	55028~55048  草药链 21 种 70%（成品 55007~55027，是长链里最高的一档）
func farmBaseRate(seed uint16) int {
	switch {
	case seed >= 44201 && seed <= 44211:
		return 95
	case seed >= 55001 && seed <= 55003:
		return 90
	case seed >= 44218 && seed <= 44229:
		return 85
	case seed >= 55028 && seed <= 55048:
		return 70
	}
	return 99
}

// farmHarvestRate 计算某种子在指定农夫等级下的成功率（%）。
//
//	rate = min(farm_rate_cap, farmBaseRate(种子) + 等级 / farm_rate_level_per_level)
//
// 默认 2 → 每 2 级 +1%，满级 100 级时低阶作物 95+50 封到 99，草药链 70+50 也能到 99。
func farmHarvestRate(seed uint16, level int) int {
	if level < 0 {
		level = 0
	}
	per := cfg.FarmRateLevelPerLevel
	if per <= 0 {
		per = 2
	}
	rate := farmBaseRate(seed) + level/per
	cap := cfg.FarmRateCap
	if cap < 0 {
		cap = 0
	}
	if cap > 100 {
		cap = 100
	}
	if rate > cap {
		rate = cap
	}
	if rate < 0 {
		rate = 0
	}
	return rate
}

// farmRoll 是成功率掷骰（0~99）。抽成变量是为了单测能固定结果，避免概率导致偶发失败。
var farmRoll = func() int { return rand.Intn(100) }

// handleFarm5B 处理 C→S 0x5B：种下种子。
//
// 私服载荷（空格分隔文本）解析：地块=[5]，种下物品=[6][7]（u16 小端）。
// 本服 args 不含命令字：args[0]=地块，args[1:3]=种子 u16。
func handleFarm5B(c *Conn, args []byte) {
	if !cfg.FarmEnabled || len(args) < 3 {
		return
	}
	plot := args[0]
	seed := binary.LittleEndian.Uint16(args[1:3])
	if seed == 0 {
		return
	}

	// 扣 1 个种子；不够则提示并退出（私服 技能删除物品 内部就是这条判断）。
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	have := c.evState.Items[int(seed)]
	if have <= 0 {
		c.mu.Unlock()
		c.sendSysText("物品不足。")
		return
	}
	c.evState.Items[int(seed)] = have - 1
	left := c.evState.Items[int(seed)]
	if left <= 0 {
		delete(c.evState.Items, int(seed))
		left = 0
	}
	// 记录当前种下的种子，供 0x5C 收获时查产物映射（对应私服 角色.农夫种子）。
	c.farmSeed = seed
	c.mu.Unlock()

	c.saveItem(int(seed), left)

	// S→C 0x66：<u32 账号><u8 地块><u16 种子><u8 01>
	c.sendFarm66(plot, seed, 0x01)
	// S→C 0x67：广播同图种下标记 <u8 地块><u8 01>
	c.broadcastSameMap(cmdFarmMark67, []byte{plot, 0x01})

	// 背包里扣掉种子（私服 技能删除物品 的可见效果）。
	c.removeItemFrames(seed, 1)

	c.log.Infof("[#%d] 种下种子 %d @地块 %d（剩 %d）", c.id, seed, plot, left)
}

// handleFarm5C 处理 C→S 0x5C：锄地。
//
// 私服载荷：[9]=地块，[10]=子命令（01 开始 / 02 收获）。
// 本服 args：args[4]=地块，args[5]=子命令（前 4 字节是坐标等，不读）。
func handleFarm5C(c *Conn, args []byte) {
	if !cfg.FarmEnabled || len(args) < 6 {
		return
	}
	plot := args[4]
	sub := args[5]

	switch sub {
	case 0x01: // 开始锄地
		c.mu.Lock()
		seed := c.farmSeed
		c.farmLoopSeq++
		c.mu.Unlock()
		// S→C 0x66 阶段 03
		c.sendFarm66(plot, seed, 0x03)
		// S→C 0x82 状态 06（回自己 + 广播同图）
		c.sendAck82(0x0006)
		c.broadcastSameMap(cmdAck82, buildAck82Payload(c, 0x0006))
	case 0x02: // 收获
		c.farmHarvest(plot)
		// 注意：收获**不**复位 0x82 状态。种地是「锄地→收获→再锄地」的循环，
		// 收获后玩家仍在种地模式，头顶锄地图标应保留；只有停止（0x5A）才清。
		// 收获后广播地块清除标记 <u8 地块><u8 00>
		c.broadcastSameMap(cmdFarmMark67, []byte{plot, 0x00})
	}
}

// handleFarm5A 处理 C→S 0x5A：停止种地。
//
// 两点都是实机（2026-12-10）校准出来的，跟私服源码的写法不同：
//
//  1. **不能**按私服那段 `分割发来封包[9] == "00"` 拦包。真实客户端取消种地发的
//     0x5A 第 5 字节是 03（日志：args=08 00 00 00 03 …），照私服拦就把包丢了，
//     0x82=06 没人复位，锄地图标一直卡在头上。
//  2. **不能**清 farmSeed。客户端取消只停自动循环，地里那颗种子还在：
//     22:29:05 取消 → 22:29:17 客户端直接发 0x5C 01 继续锄地（没有再发 0x5B）。
//     服务端这时若把 farmSeed 清成 0，回的 0x66 就是「种子 0」，客户端画不出庄稼，
//     22:29:34 收获必然失败。取消只该关图标，不该忘掉地里的东西。
func handleFarm5A(c *Conn, args []byte) {
	if !cfg.FarmEnabled || len(args) < 5 {
		return
	}
	c.sendAck82(0x0000)
	c.broadcastSameMap(cmdAck82, buildAck82Payload(c, 0x0000))
}

// farmHarvest 是收获逻辑，照搬私服 `得到农夫采集物`。
//
// 私服：先做加速检测，再按种子查产物（100% 几率），失败发空 0x64；
// 30% 额外给一件「另外物品」；最后清空农夫种子。
func (c *Conn) farmHarvest(plot byte) {
	c.mu.Lock()
	seed := c.farmSeed
	now := time.Now()
	if !c.farmLastHarvest.IsZero() && now.Sub(c.farmLastHarvest) < farmMinHarvestGap {
		c.mu.Unlock()
		c.sendSysText("禁止加速采集")
		return
	}
	c.farmLastHarvest = now
	c.farmSeed = 0
	seq := c.farmLoopSeq
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	level := c.evState.Attrs[attrFarmLevel]
	exp := c.evState.Attrs[attrFarmExp]
	c.mu.Unlock()

	product, ok := farmSeedProduct[seed]
	// 成功率 = 作物档位基础值 + 农夫等级加成（见 farmHarvestRate）。
	// 私服是硬编码 99%，与作物/等级无关；这里是本服自定。
	rate := farmHarvestRate(seed, level)
	if ok && farmRoll() < rate {
		// S→C 0x64：<u16 产物><u8 01><u8 08><u8 等级><u32 熟练度>
		c.sendFarm64(product, 0x01, level, exp)
		// 产物入包 + 落盘（私服 物品保存 + 0x64 帧）。
		dur := loginItemDurability(uint32(product))
		c.addItem(product, dur, 1)
		c.log.Infof("[#%d] 农夫收获：种子 %d → 产物 %d（等级 %d 熟练度 %d）", c.id, seed, product, level, exp)
		// 成功时**不立刻**复位 0x82：客户端会马上接着锄地，多发一个 00 会让图标闪一下。
		// 但它也可能因为背包没种子而静默退出循环（不发 0x5A），所以挂一个空闲兜底。
		c.armFarmIdleReset(seq)
	} else {
		// 失败：<u16 0000><u8 00><u8 08><u8 等级><u32 熟练度>
		c.sendFarm64(0x0000, 0x00, level, exp)
		// 收获失败（种子为 0 / 不在映射表）时，客户端会自动结束种植循环，
		// 但**不会再发 0x5A**，于是锄地图标（0x82=06）卡在头上。
		// 这里主动补发 0x82=00 复位。成功时不能发：客户端会立刻接着锄地，
		// 多发 00 会让图标闪一下。
		c.sendAck82(0x0000)
		c.broadcastSameMap(cmdAck82, buildAck82Payload(c, 0x0000))
		c.log.Infof("[#%d] 农夫收获：种子 %d 无产物（等级 %d 熟练度 %d），已复位劳作状态",
			c.id, seed, level, exp)
	}

	// 30% 额外物品（私服 另外物品几率 = 30）。
	if rand.Intn(100) < farmExtraItemRate {
		extra := farmExtraItems[rand.Intn(len(farmExtraItems))]
		dur := loginItemDurability(uint32(extra))
		if err := c.sendItemIn(extra, dur, 1, 1); err != nil {
			c.log.Errorf("[#%d] 农夫额外物品入包失败: %v", c.id, err)
		} else {
			c.sendSysText("得到了另外的物品")
			c.log.Infof("[#%d] 农夫额外物品：%d", c.id, extra)
		}
	}

	// 涨熟练度并刷新面板（私服 变更技能等级和熟练度「农夫」）。
	c.farmSkillGrow()
}

// armFarmIdleReset 挂一个一次性兜底：窗口内客户端既没有重新种下（farmSeed 仍为 0）、
// 也没有继续锄地（farmLoopSeq 未变），就认为它已经静默结束了种植循环，补发 0x82=00。
func (c *Conn) armFarmIdleReset(seq uint32) {
	// 先把窗口长度取成局部量：协程里再读包级变量会和测试改配置打架（-race 会报）。
	delay := farmIdleResetDelay
	time.AfterFunc(delay, func() {
		if c.isClosed() {
			return
		}
		c.mu.Lock()
		stale := c.farmLoopSeq == seq && c.farmSeed == 0
		c.mu.Unlock()
		if !stale {
			return
		}
		c.sendAck82(0x0000)
		c.broadcastSameMap(cmdAck82, buildAck82Payload(c, 0x0000))
		c.log.Infof("[#%d] 农夫：收获后 %v 客户端未继续锄地，复位劳作状态", c.id, delay)
	})
}

// farmSkillGrow 按私服公式涨农夫熟练度：全部熟练度 = 悟性 × 技能倍数 + 当前熟练度，
// 逐级扣阈值。私服阈值表来源未确证，这里沿用本服交易之道的可配置二次曲线
// need(L)=L²×base，并单独配 farm_skill_need_base / farm_skill_exp_mul。
func (c *Conn) farmSkillGrow() {
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	level := c.evState.Attrs[attrFarmLevel]
	exp := c.evState.Attrs[attrFarmExp]
	wit := c.evState.Attrs["悟性"]
	if wit <= 0 {
		wit = 20
	}
	if level >= farmMaxLevel {
		c.mu.Unlock()
		return
	}
	gain := wit * cfg.FarmSkillExpMul
	if gain < 0 {
		gain = 0
	}
	newLevel, newExp := farmSkillAdd(level, exp, gain)
	c.evState.Attrs[attrFarmLevel] = newLevel
	c.evState.Attrs[attrFarmExp] = newExp
	c.mu.Unlock()

	c.saveAttrs(map[string]int{attrFarmLevel: newLevel, attrFarmExp: newExp})
	// S→C 0x76：刷新等级 + 熟练度（BE 08 01 01 / BE 08 02 01）
	c.sendFarm76(0x01, newLevel)
	c.sendFarm76(0x02, newExp)
	c.log.Infof("[#%d] 农夫熟练度 +%d：%d 级（熟练度 %d）", c.id, gain, newLevel, newExp)
}

// farmSkillAdd 把 gain 点熟练度加到当前等级/熟练度上，逐级扣阈值。
func farmSkillAdd(level, exp, gain int) (int, int) {
	if level < 0 {
		level = 0
	}
	if exp < 0 {
		exp = 0
	}
	if level >= farmMaxLevel {
		return farmMaxLevel, 0
	}
	exp += gain
	for level < farmMaxLevel {
		need := farmSkillNeed(level + 1)
		if exp < need {
			break
		}
		exp -= need
		level++
	}
	if level >= farmMaxLevel {
		return farmMaxLevel, 0
	}
	return level, exp
}

// farmSkillNeed 返回从 level 升到 level+1 所需熟练度（可配置二次曲线）。
func farmSkillNeed(nextLevel int) int {
	if nextLevel <= 1 {
		nextLevel = 1
	}
	base := cfg.FarmSkillNeedBase
	if base <= 0 {
		base = 10
	}
	n := nextLevel
	if n > 100000 {
		return 1 << 30
	}
	v := n * n * base
	if v < 0 || v > 1<<30 {
		return 1 << 30
	}
	return v
}

// ---------- 帧构造 ----------

// sendFarm66 发 S→C 0x66：<u32 账号><u8 地块><u16 种子><u8 阶段>。
func (c *Conn) sendFarm66(plot byte, seed uint16, stage byte) {
	p := make([]byte, 8)
	c.mu.Lock()
	acc := c.account
	c.mu.Unlock()
	binary.LittleEndian.PutUint32(p[0:4], acc)
	p[4] = plot
	binary.LittleEndian.PutUint16(p[5:7], seed)
	p[7] = stage
	if err := c.send(cmdFarmAck66, p); err != nil {
		c.log.Errorf("[#%d] 发 0x66 失败: %v", c.id, err)
	}
}

// sendFarm64 发 S→C 0x64：<u16 产物><u8 成败><u8 08><u8 等级><u32 熟练度>。
func (c *Conn) sendFarm64(product uint16, success byte, level, exp int) {
	p := make([]byte, 9)
	binary.LittleEndian.PutUint16(p[0:2], product)
	p[2] = success
	p[3] = 0x08
	p[4] = byte(level)
	binary.LittleEndian.PutUint32(p[5:9], uint32(exp))
	if err := c.send(cmdFarmGain64, p); err != nil {
		c.log.Errorf("[#%d] 发 0x64 失败: %v", c.id, err)
	}
}

// sendFarm76 发 S→C 0x76：BE 08 <01 等级|02 熟练度> 01 <u32 值>。
func (c *Conn) sendFarm76(kind byte, val int) {
	p := make([]byte, 8)
	p[0] = 0xBE
	p[1] = farmSkillSlot
	p[2] = kind
	p[3] = 0x01
	binary.LittleEndian.PutUint32(p[4:8], uint32(val))
	if err := c.send(cmdFarmSkill76, p); err != nil {
		c.log.Errorf("[#%d] 发 0x76 农夫技能失败: %v", c.id, err)
	}
}

// buildAck82Payload 组 0x82 载荷 <u32 账号><u16 状态>，供广播用（sendAck82 只发自己）。
func buildAck82Payload(c *Conn, flag uint16) []byte {
	p := make([]byte, 6)
	c.mu.Lock()
	e := c.account
	c.mu.Unlock()
	binary.LittleEndian.PutUint32(p[0:4], e)
	binary.LittleEndian.PutUint16(p[4:6], flag)
	return p
}

// addItem 给背包加 count 个物品并落盘（不发 0x77，调用方自己发对应帧）。
func (c *Conn) addItem(itemID uint16, dur byte, count int) {
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	c.evState.Items[int(itemID)] += count
	val := c.evState.Items[int(itemID)]
	c.mu.Unlock()
	c.saveItem(int(itemID), val)
}

// removeItemFrames 发 count 帧 0x0B 把物品从客户端背包移除（私服 技能删除物品 的可见帧）。
// 本服回收/卖出也用同一帧（见 recycle.go）。
func (c *Conn) removeItemFrames(itemID uint16, count int) {
	dura := loginItemDurability(uint32(itemID))
	remove := make([]byte, 6)
	binary.LittleEndian.PutUint16(remove[0:2], itemID)
	remove[4] = dura
	remove[5] = 1
	for i := 0; i < count; i++ {
		if err := c.send(cmdUseItem0B, remove); err != nil {
			c.log.Errorf("[#%d] 农夫移除种子帧失败: %v", c.id, err)
			return
		}
	}
}

// sendFarmOnLogin 在登录时把农夫等级/熟练度补发两条 0x76（私服登录包内嵌，
// 本服 0x1E 的 17 项生活技能是战斗类，不含农夫，所以用 0x76 补发）。
func (c *Conn) sendFarmOnLogin() {
	c.mu.Lock()
	if c.evState == nil {
		c.mu.Unlock()
		return
	}
	level := c.evState.Attrs[attrFarmLevel]
	exp := c.evState.Attrs[attrFarmExp]
	c.mu.Unlock()
	if level == 0 && exp == 0 {
		return // 没练过就不发，避免刷面板
	}
	c.sendFarm76(0x01, level)
	c.sendFarm76(0x02, exp)
}
