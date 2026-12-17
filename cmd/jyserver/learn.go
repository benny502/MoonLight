package main

import (
	"fmt"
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
//
// ⚠️ 2026-12-02 21:25 官服三连消点样本（文档 65）把这个公式**证伪了一半**：
// 8006 基本内功 7→8 级实测只扣了 **415**，而本式给 8³×5 = 2560（差 6.17 倍）。
//
// 2026-12-02 21:40 官服第二个样本（文档 66）把形状也否了：3921 蒋家心法实测
// need(3/4/5)=35/64/107（二阶差分恒 14，二次曲线），与立方曲线比值 0.55/0.51/0.50 —— 递减，
// 不是常数，调 pct 只能凑一两个等级。两条样本还互相矛盾（415 无法用「曲线×系数」解释）。
//
// 结论：**公式保留作回落，实测点走 need_store.go 的覆盖表**（data/升级阈值.csv），
// 由 skillNeedExpFor() 统一查询。learn_need_pct 仍是全局缩放，只影响没写进表的等级。
func skillNeedExp(level int, coef float64) int {
	if level < 1 {
		level = 1
	}
	if coef <= 0 {
		coef = 1
	}
	need := math.Pow(float64(level+1), 3) * coef * needScale()
	if need > math.MaxInt32 {
		return math.MaxInt32
	}
	return int(need)
}

// skillNeedExpFor 是消点/修炼内功**实际使用**的入口：先查实测覆盖表（data/升级阈值.csv），
// 命中就用官服实测值；没命中才回落到公式 skillNeedExp()。
//
// 为什么不是「把公式改成二次」（逆向分析 66）：
//   - 3921 蒋家心法（系数 1）实测 need(3/4/5)=35/64/107，三点二阶差分恒 14 ⇒ 二次曲线；
//   - 8006 基本內功（系数 5）实测 need(7)=415，而「曲线 × 系数」要求 need(7) > 5×107=535，矛盾；
//   - 所以阈值至少是两支（武学/基本功），甚至可能就是表。用表覆盖，已知点逐字节对齐，
//     未测点保持原公式，不拿一个未验证的曲线去改所有武学。
//
// **默认不开**（cfg.NeedTableOn=false）：武学升级不追求和官服逐点拟合，拿不准就先按我们自己的
// 立方模型跑；表只是把 4 个实测点留档，想逐点复现官服样本时把 [learn] need_table 改成 on。
func skillNeedExpFor(skill uint32, level int, coef float64) int {
	if cfg.NeedTableOn {
		if v, ok := needOverride(skill, level); ok {
			return v
		}
	}
	return skillNeedExp(level, coef)
}

// needScale 是升级阈值的百分比缩放（config: learn_need_pct，默认 100）。
//
// 只影响「升一级要多少熟练度」，不影响每点投点的 gain（悟性/2）与扣精。
func needScale() float64 {
	if cfg.LearnNeedPct <= 0 {
		return 1
	}
	return float64(cfg.LearnNeedPct) / 100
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
// **键存在就原样返回，包括 0 和负数** —— 装备减益可以把账本悟性打到负数，
// 那是个真实值，不能被当成「字段缺失」回退到模板 26（否则悟性 −15 反而按
// 26/2 加熟练度）。钳制只发生在消费端 learnGain（max(2,悟性)）与 learnCost。
// 只有键不存在才读 0x1E 模板的属性区。新布局七维在**包尾 −837**
// （jyproto.OffAttrsFromEnd），顺序 臂力 胆识 悟性 富源 定力 机敏 根骨，
// 悟性是第 3 个 → 偏移 +2。1413 字节模板对应 @0x242，值 26；用相对偏移是为了
// 兼容不同长度的 0x1E（文档 71 §2.1）。模板也读不到时退回 20。
func (c *Conn) wisdom() int {
	c.mu.Lock()
	if c.evState != nil {
		if w, ok := c.evState.Attrs["悟性"]; ok {
			w += skillGrowthBonus(c.evState, "悟性")
			c.mu.Unlock()
			return w
		}
	}
	c.mu.Unlock()
	if raw := jyproto.CharTemplateNew(); len(raw) > jyproto.OffAttrsFromEnd {
		if o := len(raw) - jyproto.OffAttrsFromEnd; o+3 <= len(raw) {
			if w := int(raw[o+2]); w > 0 {
				return w
			}
		}
	}
	return 20
}

// learnGain 返回本次投入 pts 点学习点数换来的熟练度（max(2,悟性)/2 每点，向下取整）。
//
// 2026-12-09 用户定案：账本悟性可以为负（面板只在下发层夹到 0，账本保留真值
// 以便脱装备还原），但负悟性绝不能变成倒扣熟练度。这里显式钳到 2：
// 悟性 −15 投 1 点 → +1（2/2），不倒扣也不至于完全不涨。
// 钳到 2 而不是 1，是因为 /2 向下取整时悟性 1 会得到 0 —— 那就又变成「白投点」。
func learnGain(pts, wisdom int) int {
	if pts <= 0 {
		return 0
	}
	if wisdom < 2 {
		wisdom = 2
	}
	return pts * wisdom / 2
}

// applyLearnExp 把 gain 点熟练度加到 exp 上，按 need 逐级扣除，返回新等级与新剩余熟练度。
//
// limit 是等级上限（师傅能教到的级数；<=0 表示不限）。到达上限后不再升级，
// 多余熟练度仍留在 exp 里（私服在满级时会回「超过熟练度最大天书!」，这条提示我们暂时不发）。
func applyLearnExp(cur, exp, gain, limit int, coef float64) (level, left int) {
	return applyLearnExpFor(cur, exp, gain, limit, coef, 0)
}

// applyLearnExpFor 与 applyLearnExp 相同，但带上武功 id —— 升级阈值要按武功查实测覆盖表
// （data/升级阈值.csv）。skill 传 0 等于「不查表」。
func applyLearnExpFor(cur, exp, gain, limit int, coef float64, skill uint32) (level, left int) {
	level = cur
	left = exp + gain
	for limit <= 0 || level < limit {
		need := skillNeedExpFor(skill, level, coef)
		if need <= 0 || left < need {
			break
		}
		left -= need
		level++
	}
	return level, left
}

// === 消点精力/神消耗 ===
//
// 官服从来没有公开过消点扣精公式（文档 63）。现有两条依据：
//
//  1. 官服实测（2026-12-02 21:03 clearpoint_snapshot.pcapng，唯一一份带"消点前后精"的样本）：
//     21:02:32 S→C 0x7B  16 01 34 00 00 00 → 精 52
//     21:03:10 S→C 0x68  51 0F 02 00 00 00 00 00 38 00 2D 00 → 投 1 点，回执末字段精 45
//     21:03:14 S→C 0x7B  16 01 2D 00 00 00 → 精 45（这条 0x7B 是随后 0x61 灯笼确认触发的，不是消点发的）
//     同期 神 0x1A = 0x016F = 367 前后不变，且 0x19(神上限) 也是 367 → **官服消点不扣神**
//   ⇒ 投 1 点 = 扣 7 精，且 0x5E 只回 0x68 一帧（不额外推 0x7B）。
//
//  2. 老玩家社区拟合式（非官方，原版收费服 K≈10）：
//         本次精耗 = 系数 × 投点 / 悟性 + K
//     把 K 取 7 就能对上上面的样本（蒋家心法系数 1、悟性≈16 → 1×1/16 = 0 取整后 + 7 = 7）。
//     ⚠️ 该式的「系数项」在本样本里恒为 0（所有武学系数 ÷ 悟性 都 < 1），
//     所以「高系数武功更吃精」这一半**没有任何数据支持**，只能等更多样本。
//
// 因此默认走 fixed（每点固定 cost_learn_jing），formula 只作为可选项保留。

// learnCostModel 返回规范化后的扣精模型（空 / 未知 → fixed）。
func learnCostModel() string {
	if cfg.LearnJingModel == "formula" {
		return "formula"
	}
	return "fixed"
}

// learnCost 返回本次消点应扣的（精, 神）点数与来源说明。
//
// fixed   : 精 = 每点 cost_learn_jing × 投点；神 = 每点 cost_learn_shen × 投点
// formula : 每点 = floor(武学系数 / 悟性) + learn_jing_k，再乘投点（逐点计，见上面的说明）
//
// pts<=0 或悟性异常时按 1 点、悟性 1 兜底，保证不会算出负数或除零。
func learnCost(pts, wisdom int, coef float64) (jing, shen int, src string) {
	if pts < 1 {
		pts = 1
	}
	switch learnCostModel() {
	case "formula":
		if wisdom < 1 {
			wisdom = 1
		}
		if coef < 0 {
			coef = 0
		}
		per := int(coef/float64(wisdom)) + cfg.LearnJingK
		if per < 0 {
			per = 0
		}
		return per * pts, 0, "formula"
	default:
		return cfg.CostLearnJing * pts, cfg.CostLearnShen * pts, "fixed"
	}
}

// learnJingText 是启动摘要里「消%d神%d（…）」括号中的可读说明。
func learnJingText() string {
	if learnCostModel() == "formula" {
		return fmt.Sprintf("formula ⌊系数/悟性⌋+%d", cfg.LearnJingK)
	}
	return "fixed"
}
