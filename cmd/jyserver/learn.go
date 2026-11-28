package main

import (
	"math"

	"jyserver/internal/jyproto"
)

// === 消点（学点 → 熟练度 → 武学等级）模型 ===
//
// 官服规则：1 点学习点数**不直接升 1 级**，而是换成「悟性/2」点熟练度；
// 熟练度攒够本级阈值才升 1 级，升级时扣除该级阈值，余数留到下一级。
// 旧实现把投点直接加到等级上（1 点 1 级），与官服不符。
//
// 静态依据：私服 服务端.exe FUN_006ef0f0（反编译 _re/out/sf_xiaodian_FUN_006ef0f0.c:2406-2440）
//
//	gain    = round(投点 × 悟性 × DAT_00dd88e8)        // 全局系数，官服 0.5 → 悟性/2
//	need(l) = int( Power(l + DAT_009d628d, 3.0) × 系数 )  // DAT_009d628d 实测 = 1.0（0x9D628D 处 double）
//	do { if (gain - need(l) <= 0) break; gain -= need(l); l++ }
//
// 系数 = 武学系数.csv 的「熟练度」列（jydata.SkillCoef.Proficiency）。
//
// 三个真机样本全部吻合（不是拟合，是逐项对上）：
//
//	官服 learn6     基本内功 8006 系数 5   投 1 点 → 等级 2 不变、熟练度 9
//	                （悟性 18 → 18/2 = 9；need(2) = 3³×5 = 135 > 9，所以不升级）
//	D0 私服         少林长拳 1006 系数 1.5 投 1 点 → 等级 3、熟练度 52
//	                （悟性 26 → 每次 +13，52 = 4 次；need(3) = 4³×1.5 = 96 > 52）
//	D0 私服         少林身法 1003 系数 1   投 1 点 → 等级 39、熟练度 34332
//	                （need(39) = 40³×1 = 64000 > 34332）
//
// 最后一条同时排除了「need 是线性/平方」的可能：若按 (l+1)×3×系数 只有 120，
// 34332 早就该连升几十级了。

// skillNeedExp 返回「从 level 升到 level+1」所需熟练度，即 floor((level+1)³ × 系数)。
//
// level 传 0 时按 1 算（0→1 与 1→2 同价，避免新学的武功白送一级）。
func skillNeedExp(level int, coef float64) int {
	if level < 1 {
		level = 1
	}
	if coef <= 0 {
		coef = 1
	}
	need := math.Pow(float64(level+1), 3) * coef
	if need > math.MaxInt32 {
		return math.MaxInt32
	}
	return int(need)
}

// skillCoefOf 取该武学的熟练度系数；表里查不到（或为 0）时按 1 处理。
func skillCoefOf(skill uint32) float64 {
	if sc, ok := setup.tables.Skill(skill); ok && sc != nil && sc.Proficiency > 0 {
		return sc.Proficiency
	}
	return 1
}

// wisdom 取玩家悟性。
//
// 优先用存档里的「悟性」（事件/道具加过悟性时以它为准）；
// 没有则读 0x1E 模板的属性区（新布局 0x240 起 7 个 u8：臂力 胆识 悟性 富源 定力 机敏 根骨，
// 悟性是第 3 个 → 0x242），当前模板值 26；
// 模板也读不到时退回 20，保证不会因为缺字段变成「投点不加熟练度」。
func (c *Conn) wisdom() int {
	c.mu.Lock()
	if c.evState != nil {
		if w := c.evState.Attrs["悟性"]; w > 0 {
			c.mu.Unlock()
			return w
		}
	}
	c.mu.Unlock()
	if raw := jyproto.CharTemplateNew(); len(raw) > 0x242 {
		if w := int(raw[0x242]); w > 0 {
			return w
		}
	}
	return 20
}

// learnGain 返回本次投入 pts 点学习点数换来的熟练度（悟性/2 每点，向下取整）。
func learnGain(pts, wisdom int) int {
	if pts <= 0 || wisdom <= 0 {
		return 0
	}
	return pts * wisdom / 2
}

// applyLearnExp 把 gain 点熟练度加到 exp 上，按 need 逐级扣除，返回新等级与新剩余熟练度。
//
// limit 是等级上限（师傅能教到的级数；<=0 表示不限）。到达上限后不再升级，
// 多余熟练度仍留在 exp 里（私服在满级时会回「超过熟练度最大天书!」，这条提示我们暂时不发）。
func applyLearnExp(cur, exp, gain, limit int, coef float64) (level, left int) {
	level = cur
	left = exp + gain
	for limit <= 0 || level < limit {
		need := skillNeedExp(level, coef)
		if need <= 0 || left < need {
			break
		}
		left -= need
		level++
	}
	return level, left
}
