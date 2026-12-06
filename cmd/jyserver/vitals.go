package main

// 角色「软状态」：精 / 气 / 神 / 内力 / 饱食 / 饮水。
//
// 为什么单独一层：这四个值不是靠 0x1E 或事件脚本维护的，
// 而是随战斗消耗、随时间恢复、随吃药补满。0x1E 只在登录时下发一次，
// 客户端之后靠 0x7B 的「属性绝对值」逐项刷新。
//
// 0x7B 的 attr id 现由真服抓包（2026-11-28 21:48，吃大还丹 + 客栈过夜）钉死：
//
//	0x16 → 精        吃药回包 16 01 92 DB 00 00 = 56210
//	0x18 → 气        同一回包 18 01 90 E2 00 00 = 57992（与数据库 dangqianxue 逐字节吻合）
//	0x1a → 神        同一回包 1a 01 92 DB 00 00 = 56210
//	0x1b → 当前内力  过夜回包 1b 01 BD 02 00 00 = 701（= 登录 0x1E 模板里的内力上限，即补满）
//	0x34 → 饱食      过夜回包 34 01 64 00 00 00 = 100
//	0x36 → 饮水      过夜回包 36 01 64 00 00 00 = 100
//
// 0x1B 的更正：文档 48 曾按「0x1a/0x1b 是第三对 u16」推成「0x1B = 神上限」，
// 但 0x1E 里神与神上限都是 56210，而 0x1B 实测 701（= 内力上限），说明 0x7B 的
// id 并非按 0x1E 模板成对排列。以抓包 + 数据库为准：0x1B = 当前内力。
//
// 上限类 id 于 2026-11-29 17:44 真服抓包定案（文档 48 §1.3）：
// 消「基本內功 8006」后，真服在 0x68 回执之后**连发 4 条单 attr 的 0x7B**：
//
//	0x15 → 精上限    0x17 → 气上限    0x19 → 神上限    0x1C → 内力上限
//
// 与当前值 0x16/0x18/0x1A/0x1B 紧邻配对。数值（该角色）：
//
//	等级 0 = 210 / 2000 / 210 / 1   （登录 0x1E 状态区实测）
//	等级 1 = 610 / 2400 / 610 / 6
//	等级 2 = 1010 / 2800 / 1010 / 11
//	等级 3 = 1410 / 3200 / 1410 / 16
//
// 即**每升 1 级 +400 / +400 / +400 / +5**。真服每条 0x5E 后都无条件重发这 4 帧
// （数值没变也发，与吃药「无条件下发 0x7B」一致），且只提升上限、不补当前值。
// 注意：旧静态推导的 0x17/0x19/0x1B/0x1D 是错的，实测 0x1B = 当前内力。

import (
	"fmt"

	"jyserver/internal/jyevents"
)

// 0x7B 里已实证的 attr id。
const (
	AttrIDJing  byte = 0x16 // 精
	AttrIDQi    byte = 0x18 // 气（气血）
	AttrIDShen  byte = 0x1a // 神
	AttrIDNei   byte = 0x1b // 当前内力
	AttrIDFood  byte = 0x34 // 饱食
	AttrIDWater byte = 0x36 // 饮水

	// 上限四项：2026-11-29 17:44 真服「消基本内功」抓包定案（见文件头）。
	AttrIDJingMax byte = 0x15 // 精上限
	AttrIDQiMax   byte = 0x17 // 气上限
	AttrIDShenMax byte = 0x19 // 神上限
	AttrIDNeiMax  byte = 0x1C // 内力上限
)

// 存档键名。用 ASCII 前缀，避免和事件引擎里已有的「气血 / 内力 / 杀气」等
// 中文键混在一起（那些键会被 sendAttrRefresh 当成 0x7B 属性名去映射）。
const (
	kVitJing     = "vit.jing"
	kVitJingMax  = "vit.jing_max"
	kVitQi       = "vit.qi"
	kVitQiMax    = "vit.qi_max"
	kVitShen     = "vit.shen"
	kVitShenMax  = "vit.shen_max"
	kVitNei      = "vit.nei"
	kVitNeiMax   = "vit.nei_max"
	kVitFood     = "vit.food"
	kVitFoodMax  = "vit.food_max"
	kVitWater    = "vit.water"
	kVitWaterMax = "vit.water_max"
)

// vitals 是一次快照。
type vitals struct {
	Jing, JingMax   int
	Qi, QiMax       int
	Shen, ShenMax   int
	Nei, NeiMax     int
	Food, FoodMax   int
	Water, WaterMax int
}

// defaultVitals 与 0x1E 的 1413 模板逐项一致（0x228~0x23C、0x26A/0x26D）。
func defaultVitals() vitals {
	return vitals{
		Jing: 260, JingMax: 260,
		Qi: 108, QiMax: 108,
		Shen: 308, ShenMax: 308,
		Nei: 1, NeiMax: 1,
		Food: 100, FoodMax: 100,
		Water: 100, WaterMax: 100,
	}
}

// clamp 把当前值限在 [0, 上限] 内。
func (v *vitals) clamp() {
	v.JingMax = atLeast(v.JingMax, 1)
	v.QiMax = atLeast(v.QiMax, 1)
	v.ShenMax = atLeast(v.ShenMax, 1)
	v.NeiMax = atLeast(v.NeiMax, 1)
	v.FoodMax = atLeast(v.FoodMax, 1)
	v.WaterMax = atLeast(v.WaterMax, 1)
	v.Jing = clampInt(v.Jing, 0, v.JingMax)
	v.Qi = clampInt(v.Qi, 0, v.QiMax)
	v.Shen = clampInt(v.Shen, 0, v.ShenMax)
	v.Nei = clampInt(v.Nei, 0, v.NeiMax)
	v.Food = clampInt(v.Food, 0, v.FoodMax)
	v.Water = clampInt(v.Water, 0, v.WaterMax)
}

func atLeast(v, min int) int {
	if v < min {
		return min
	}
	return v
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// vitalsDelta 是一次变更。零值字段表示不变（上限 0 表示不变）。
type vitalsDelta struct {
	Jing, JingMax int
	Qi, QiMax     int
	Shen, ShenMax int
	Nei, NeiMax   int
	Food, Water   int
}

// vitalsLocked 读当前值（调用方必须已持锁）。
func (c *Conn) vitalsLocked() vitals {
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	a := c.evState.Attrs
	d := defaultVitals()
	v := vitals{
		Jing: a[kVitJing], JingMax: a[kVitJingMax],
		Qi: a[kVitQi], QiMax: a[kVitQiMax],
		Shen: a[kVitShen], ShenMax: a[kVitShenMax],
		Nei: a[kVitNei], NeiMax: a[kVitNeiMax],
		Food: a[kVitFood], FoodMax: a[kVitFoodMax],
		Water: a[kVitWater], WaterMax: a[kVitWaterMax],
	}
	// 首次（或缺键）时按模板补默认值；有键但是 0 是合法状态（精尽/饿死）。
	if _, ok := a[kVitJingMax]; !ok {
		v = d
	}
	v.clamp()
	return v
}

// storeVitalsLocked 写回状态（调用方必须已持锁）。
func (c *Conn) storeVitalsLocked(v vitals) {
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	a := c.evState.Attrs
	a[kVitJing], a[kVitJingMax] = v.Jing, v.JingMax
	a[kVitQi], a[kVitQiMax] = v.Qi, v.QiMax
	a[kVitShen], a[kVitShenMax] = v.Shen, v.ShenMax
	a[kVitNei], a[kVitNeiMax] = v.Nei, v.NeiMax
	a[kVitFood], a[kVitFoodMax] = v.Food, v.FoodMax
	a[kVitWater], a[kVitWaterMax] = v.Water, v.WaterMax
}

// initVitals 在登录时把状态落进内存（已有存档则以存档为准）。
//
// start_jing/qi/shen 是**调试用登录覆盖**：只要 > 0 就把当前值设成它，
// 不管有没有存档（0 = 完全不干预）。用来把精压到低于上限，验证吃药的相对回复；
// 上限不被改动，clamp 仍然生效。
func (c *Conn) initVitals() vitals {
	c.mu.Lock()
	defer c.mu.Unlock()
	v := c.vitalsLocked()
	if cfg.StartJing > 0 {
		v.Jing = clampInt(cfg.StartJing, 0, v.JingMax)
	}
	if cfg.StartQi > 0 {
		v.Qi = clampInt(cfg.StartQi, 0, v.QiMax)
	}
	if cfg.StartShen > 0 {
		v.Shen = clampInt(cfg.StartShen, 0, v.ShenMax)
	}
	c.storeVitalsLocked(v)
	return v
}

// vSnapshot 取当前值快照。
func (c *Conn) vSnapshot() vitals {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.vitalsLocked()
}

// addVitals 按 delta 增减并落库，返回变更后的值与「是否有变化」。
func (c *Conn) addVitals(d vitalsDelta) (vitals, bool) {
	c.mu.Lock()
	before := c.vitalsLocked()
	v := before
	v.Jing += d.Jing
	v.JingMax += d.JingMax
	v.Qi += d.Qi
	v.QiMax += d.QiMax
	v.Shen += d.Shen
	v.ShenMax += d.ShenMax
	v.Nei += d.Nei
	v.NeiMax += d.NeiMax
	v.Food += d.Food
	v.Water += d.Water
	v.clamp()
	c.storeVitalsLocked(v)
	c.mu.Unlock()
	if v != before {
		c.saveVitals(v)
	}
	return v, v != before
}

// spendVitals 是服务端替客户端记账「操作消耗」的唯一入口。
//
// 客户端本地扣精不上报，所以 0x06 移动 / 0x5E 消点 / 0xD8 攻击这些动作
// 要由服务端按 config 的成本扣一次，并用 0x7B 把结果推给客户端。
// 目前各成本默认 0（规则未实测，不猜数值）；实测后只改 config.ini 即可。
// 参数里的字段写**正数**表示扣多少。
func (c *Conn) spendVitals(cost vitalsDelta) (vitals, bool) {
	if cost == (vitalsDelta{}) {
		return c.vSnapshot(), false
	}
	v, changed := c.addVitals(vitalsDelta{
		Jing: -cost.Jing, Qi: -cost.Qi, Shen: -cost.Shen, Nei: -cost.Nei,
		Food: -cost.Food, Water: -cost.Water,
	})
	if changed {
		if err := c.sendVitals(v); err != nil {
			c.log.Printf("[#%d] 操作扣精后下发 0x7B 失败: %v", c.id, err)
		}
	}
	return v, changed
}

// spendLearnVitals 是消点（0x5E）专用的扣精入口。
//
// 与 spendVitals 的区别：**精不额外推 0x7B**。
// 官服 2026-12-02 21:03 消点样本只回一帧 0x68，末字段就是扣后的当前精（45）；
// 紧随其后的 0x7B 是 4 秒后 0x61 灯笼确认触发的，不是消点发的。
// 我们照此实现：精走 0x68 回执，避免多发一帧把官服时序打乱。
//
// 神不同——0x68 里没有神字段，一旦配置开启扣神就必须补一帧 0x7B，
// 否则客户端面板的神会停在旧值（官服实测消点不扣神，默认 cost_learn_shen=0）。
func (c *Conn) spendLearnVitals(jing, shen int) (vitals, bool) {
	if jing <= 0 && shen <= 0 {
		return c.vSnapshot(), false
	}
	d := vitalsDelta{}
	if jing > 0 {
		d.Jing = -jing
	}
	if shen > 0 {
		d.Shen = -shen
	}
	v, changed := c.addVitals(d)
	if changed && shen > 0 {
		if err := c.sendVitals(v); err != nil {
			c.log.Printf("[#%d] 消点扣神后下发 0x7B 失败: %v", c.id, err)
		}
	}
	return v, changed
}

// setVitalsFull 把四项恢复到上限（客栈休息用）。
func (c *Conn) setVitalsFull() (vitals, bool) {
	c.mu.Lock()
	before := c.vitalsLocked()
	v := before
	v.Jing, v.Qi, v.Shen, v.Nei = v.JingMax, v.QiMax, v.ShenMax, v.NeiMax
	c.storeVitalsLocked(v)
	c.mu.Unlock()
	if v != before {
		c.saveVitals(v)
	}
	return v, v != before
}

// sendVitals 用**一帧** 0x7B 下发「当前值」四项 + 饱食/饮水。
//
// 上限单独走 sendVitalsCaps：真服消点/过夜是**逐帧**发当前值，吃药是逐帧发，
// 而 Go 服这里合并成一帧六项（客户端两种都认，已实机验证）。上限帧不与当前值混发，
// 因为真服只在「上限真的变化」时下发 0x15/0x17/0x19/0x1C。
func (c *Conn) sendVitals(v vitals) error {
	entries := []AttrEntry{
		{ID: AttrIDJing, Value: int64(v.Jing)},
		{ID: AttrIDQi, Value: int64(v.Qi)},
		{ID: AttrIDShen, Value: int64(v.Shen)},
		{ID: AttrIDNei, Value: int64(v.Nei)},
	}
	if cfg.FoodAttrID != 0 {
		entries = append(entries, AttrEntry{ID: cfg.FoodAttrID, Value: int64(v.Food)})
	}
	if cfg.WaterAttrID != 0 {
		entries = append(entries, AttrEntry{ID: cfg.WaterAttrID, Value: int64(v.Water)})
	}
	if err := c.send(cmdAttr7B, buildAttrAck7B(entries...)); err != nil {
		return fmt.Errorf("下发精气神 0x7B: %w", err)
	}
	return nil
}

// sendLoginVitalsBurst 登录 0x31（服务端场景就绪）之后补发精气神全量。
//
// 官服 2026-12-04 17:49 登录抓包（login_full.log）两段式定案：
//   - #18（0x19 后 87ms）：0x7B len=24，只有上限三项 15/17/19 + FB，**无当前值**；
//   - #55 S→C 0x31（t+212ms）= 分界点；
//   - #86/#87（t+244ms，即 0x31 后 32ms）：两帧**完全相同**的 48B 八项全量
//     15 16 17 18 19 1A 1B 1C（上限/当前成对），连发两遍是对客户端初始化早期
//     吞帧的容错；
//   - #88（同刻）：一帧 24B 纯当前四项（16/18/1A/1B）；
//   - #219 C→S 0x31（t+668ms）：客户端回"初始化完成"，比补发晚 424ms。
//
// ⇒ 补发锚点是**服务端下发的 0x31**，不是客户端回包。Go 服此前只在
// handleClientInit（C→S 0x31）补一帧六项 + 4 帧上限，时序晚 424ms 且帧格式不符，
// 用户 20:49 真帧里登录 0x7B 精=25 面板却显示 0，tick 重发才显示。
//
// 上限值必须取账本：0x1E 模板精上限 260，账本被消点抬到 1060，用模板值面板会归零。
// vitalsBurstFrames 构造官服 #86/#87/#88 那组帧的字节：
//   - 两帧逐字节相同的 48B 八项全量（上限/当前成对交错 15..1C）
//   - 一帧 24B 纯当前四项（16/18/1A/1B）
//
// 值一律取账本快照，不用 0x1E 模板值。登录补发与消点回填共用这组字节，
// 两者面对的是同一个客户端 bug：上限帧与当前值帧分开发时，客户端会在
// 处理上限变化后把当前值缓存清掉，必须让「上限+当前」在同一帧内原子到达。
func vitalsBurstFrames(v vitals) [][]byte {
	full := buildAttrAck7B(
		AttrEntry{ID: AttrIDJingMax, Value: int64(v.JingMax)},
		AttrEntry{ID: AttrIDJing, Value: int64(v.Jing)},
		AttrEntry{ID: AttrIDQiMax, Value: int64(v.QiMax)},
		AttrEntry{ID: AttrIDQi, Value: int64(v.Qi)},
		AttrEntry{ID: AttrIDShenMax, Value: int64(v.ShenMax)},
		AttrEntry{ID: AttrIDShen, Value: int64(v.Shen)},
		AttrEntry{ID: AttrIDNei, Value: int64(v.Nei)},       // 0x1B = 当前内力（文档 48 §1.3）
		AttrEntry{ID: AttrIDNeiMax, Value: int64(v.NeiMax)}, // 0x1C = 内力上限
	)
	cur := buildAttrAck7B(
		AttrEntry{ID: AttrIDJing, Value: int64(v.Jing)},
		AttrEntry{ID: AttrIDQi, Value: int64(v.Qi)},
		AttrEntry{ID: AttrIDShen, Value: int64(v.Shen)},
		AttrEntry{ID: AttrIDNei, Value: int64(v.Nei)},
	)
	// 官服 #86 = #87 逐字节相同：连发两遍，让客户端早期吞掉第一遍。
	return [][]byte{full, full, cur}
}

// sendVitalsBurst 把 vitalsBurstFrames 的三帧发出去。
func (c *Conn) sendVitalsBurst(v vitals) {
	frames := vitalsBurstFrames(v)
	for i, frame := range frames {
		if err := c.send(cmdAttr7B, frame); err != nil {
			c.log.Printf("[#%d] 补发精气神 0x7B 第 %d 帧失败: %v", c.id, i+1, err)
		}
	}
}

func (c *Conn) sendLoginVitalsBurst() {
	v := c.vSnapshot()
	c.sendVitalsBurst(v)
	c.log.Printf("[#%d] 登录 0x31 后补发精气神：%s（2×48B 全量 + 1×24B 当前）", c.id, describeVitals(v))
}

// sendLearnVitalsBurst 消点成功后回填当前值（文档 72 §21）。
//
// 用户 2026-12-04 21:22 真帧：0x68(精65) → 0x7B 当前值(精65) → 4×0x7B 上限，
// 客户端面板精被清空成 0，直到 15s 后 tick 再发一帧当前值(精70)才回填。
// 当前值帧与 tick 帧格式完全相同（36B 六项），唯一差别是消点后面跟了 4 帧上限。
// 官服/私服不暴露此问题，是因为它们的精在消点时恰好等于客户端本地值
// （官服 52→45 扣 7、私服恒 210 满值），本服按用户要求魔改成「消点不扣精」后
// 账本精 65 与客户端本地估算不一致，才触发。
//
// 修复照搬官服登录 #86/#87/#88 的形态：把「上限+当前」打包进同一帧原子下发，
// 连发两遍做吞帧容错；调用点必须在 applyLearnCaps 的 4 帧上限**之后**。
func (c *Conn) sendLearnVitalsBurst() {
	v := c.vSnapshot()
	c.sendVitalsBurst(v)
	c.log.Printf("[#%d] 消点上限帧后回填精气神：%s（2×48B 全量 + 1×24B 当前）", c.id, describeVitals(v))
}

// sendVitalsCaps 按真服格式下发四项上限：**每帧 0x7B 只带一个 attr（6 字节）**，共 4 帧。
// 真服 17:44 消点样本即此形态：15 01 62 02 00 00 / 17 01 60 09 00 00 /
// 19 01 62 02 00 00 / 1c 01 06 00 00 00。
func (c *Conn) sendVitalsCaps(v vitals) error {
	for _, e := range []AttrEntry{
		{ID: AttrIDJingMax, Value: int64(v.JingMax)},
		{ID: AttrIDQiMax, Value: int64(v.QiMax)},
		{ID: AttrIDShenMax, Value: int64(v.ShenMax)},
		{ID: AttrIDNeiMax, Value: int64(v.NeiMax)},
	} {
		if err := c.send(cmdAttr7B, buildAttrAck7B(e)); err != nil {
			return fmt.Errorf("下发上限 0x7B(0x%02X): %w", e.ID, err)
		}
	}
	return nil
}

// applyLearnCaps 复刻私服改动：消「基本內功」时直接按等级抬高精/气/神/内力上限。
//
// 实测边界（2026-11-29 17:44 真服抓包，文档 48 §1.3）：
//   - 只有 8006 基本內功触发；同场消 3921 蔣家心法只回 0x68、一帧上限都没有；
//   - 每条 0x5E 后无条件重发 4 帧（数值没变也发，与吃药一致）；
//   - 只抬上限，不补当前值（当前精在 0x68 里恒为 210）。
//
// 数值模式由 config 决定：
//
//	relative（默认）：现有上限 + 增量×升级数。Go 服 1413 模板基线 260/108/308/1
//	                  与真服 210/2000/210/1 不同，故复刻「行为」而非绝对值。
//	absolute        ：基线 + 等级×增量，数值与真服逐字节一致（会改角色基线）。
func (c *Conn) applyLearnCaps(skill uint32, lvFrom, lvTo int) {
	if cfg.LearnCapSync == "off" || int(skill) != cfg.LearnCapSkill {
		return
	}
	// 真服每条 0x5E 都重发 4 帧，即使本次没升级、数值没变（17:44:53 样本）。
	// 所以这里不因「没升级」早退，只是 relative 模式的累加量为 0。
	n := lvTo - lvFrom
	if n < 0 {
		n = 0
	}
	c.mu.Lock()
	before := c.vitalsLocked()
	v := before
	if cfg.LearnCapSync == "absolute" {
		v.JingMax = cfg.CapBaseJing + lvTo*cfg.CapPerLevelJing
		v.QiMax = cfg.CapBaseQi + lvTo*cfg.CapPerLevelQi
		v.ShenMax = cfg.CapBaseShen + lvTo*cfg.CapPerLevelShen
		v.NeiMax = cfg.CapBaseNei + lvTo*cfg.CapPerLevelNei
	} else {
		v.JingMax += n * cfg.CapPerLevelJing
		v.QiMax += n * cfg.CapPerLevelQi
		v.ShenMax += n * cfg.CapPerLevelShen
		v.NeiMax += n * cfg.CapPerLevelNei
	}
	v.clamp() // 只夹上界，不抬高当前值：与真服「只抬上限不补血」一致
	c.storeVitalsLocked(v)
	c.mu.Unlock()
	if v != before {
		c.saveVitals(v)
	}

	if err := c.sendVitalsCaps(v); err != nil {
		c.log.Printf("[#%d] 消点提升上限后下发 0x7B 失败: %v", c.id, err)
		return
	}
	c.log.Printf("[#%d] 消点提升上限（%s，%d→%d 级）：精 %d 气 %d 神 %d 内力 %d，当前值不变 %s",
		c.id, cfg.LearnCapSync, lvFrom, lvTo, v.JingMax, v.QiMax, v.ShenMax, v.NeiMax,
		describeVitals(v))
}

// describeVitals 生成一行可读摘要，日志用。
func describeVitals(v vitals) string {
	return fmt.Sprintf("精 %d/%d 气 %d/%d 神 %d/%d 内力 %d/%d 饱食 %d/%d 饮水 %d/%d",
		v.Jing, v.JingMax, v.Qi, v.QiMax, v.Shen, v.ShenMax, v.Nei, v.NeiMax,
		v.Food, v.FoodMax, v.Water, v.WaterMax)
}
