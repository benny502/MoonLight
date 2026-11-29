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
// 上限类 id（精上限/气上限/神上限/内力上限）至今没有任何样本，故**不下发上限**：
// 客户端上限继续用登录时 0x1E 模板里的值，乱猜 id 只会覆盖别的字段。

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

// setVitalsFull 把四项恢复到上限（客栈休息用）。
func (c *Conn) setVitalsFull() (vitals, bool) {
	c.mu.Lock()
	before := c.vitalsLocked()
	v := before
	v.Jing, v.Qi, v.Shen, v.Nei = v.JingMax, v.QiMax, v.ShenMax, v.NeiMax
	c.storeVitalsLocked(v)
	c.mu.Unlock()
	return v, v != before
}

// sendVitals 用 0x7B 下发「当前值」四项 + 饱食/饮水。
//
// 只发当前值，不发上限：上限的 attr id 没有样本（见文件头），而客户端本身
// 已经有 0x1E 模板里的上限，够用。真服也是这个套路 —— 吃大还丹只回 16/1a/18
// 三条，过夜只回 16/18/1b 三条，从不带上限。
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

// describeVitals 生成一行可读摘要，日志用。
func describeVitals(v vitals) string {
	return fmt.Sprintf("精 %d/%d 气 %d/%d 神 %d/%d 内力 %d/%d 饱食 %d/%d 饮水 %d/%d",
		v.Jing, v.JingMax, v.Qi, v.QiMax, v.Shen, v.ShenMax, v.Nei, v.NeiMax,
		v.Food, v.FoodMax, v.Water, v.WaterMax)
}
