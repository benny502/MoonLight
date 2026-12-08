package main

import (
	"math"
	"math/rand"
	"strings"

	"jyserver/internal/jydata"
)

// 战斗伤害公式 —— 2026-12-07 自研「实战压制」模型（代号 suppress）。
//
// 【为什么推翻上一版 K=14 线性模型】
//   上午按挂机对照表把 K=14 标定成「伤害 ≥ 怪HP」，也就是一击秒杀。
//   用户当晚指出：这条链路是**普攻**，不该按特技的秒杀口径标定；
//   而且游戏里的「实战」实际承担的是别的游戏的**等级压制**职责。
//   MOB数据.csv 第 4 列正是怪的实战值，且与挂机表区间高度吻合：
//     流氓 300 ∈ 0~500      采花贼 8000 ∈ 500~1万
//     苏普 100000 ∈ 1万~30万 阿曼 450000 ∈ 30万~80万
//     浣熊 2e6 ∈ 80万~500万  简管家 1e7 ∈ 500万~3000万
//     城车 1e8 ∈ 1亿~3亿
//   所以压制轴直接取 `Mob.Combat`，不再自己从等级反推。
//
// 【公式】压制比 R = (玩家实战+1)/(怪实战+1)；怪打人时取倒数对称。
//
//	supp(R) = R>=1 ? √R : R^suppExpDown   // 占优温和、劣势衰减
//
//	玩家打怪（普攻，加算）= max(1, round(P × 0.44 × min(1,supp) − 怪防))
//	玩家打怪（特技，乘算）= max(普攻伤害+1, round(P × 0.44 × W × gL × gC × min(1,supp) − 怪防))
//	怪打玩家（减法）       = max(1, 怪攻 − 人物防) × supp(倒数) × mobHitScale
//
// 【2026-12-08 14:45 用户定案：普攻加算、特技乘算，两套独立逻辑】
//   用户原话：「普攻和特技应该是两套计算逻辑，比如普攻某个方面是加算，特技是乘算，
//   到了后期玩家肯定基本都用特技打怪，所以不用考虑后期普攻打不死怪物。
//   只要让普攻能作为前期过渡手段就好。」
//   于是：
//   · 普攻只保留 `P × 0.44` 这一个**固定缩放**（P 自身是四项相加），
//     不再吃实战曲线 gC —— 它是纯线性链路，前期够用、后期乏力，符合「过渡手段」定位。
//   · 特技在同一个基准 `P × 0.44` 上**连乘** W × gL × gC，三个因子都 ≥ 1，
//     所以特技从 0 级 0 实战的第一击起就严格高于同条件普攻（地板再兜一层 +1）。
//   · 之前「普攻也吃 gC」是为了让普攻跟上 MOB 表血量跨度，现在不需要了：
//     后期由特技接手，普攻打不动高级怪是设计意图，不是缺陷。
//
// 【2026-12-08 大改：玩家打怪不再乘怪血】
//   旧式 `怪HP/10 × supp × eff` 以怪血为基准，导致「同一个玩家打越强的怪伤害数字
//   越大」。用户 12:21 明确否掉，玩家打怪两条链路（普攻/特技）统一改成**绝对伤害**：
//   怪只通过防御参与，越强的怪表现为血厚防高 ⇒ 击数多。详见 privateMobDamage
//   与 skill_formula.go 的文件头。
//
// 【2026-12-08 15:10 怪打玩家也改成减法】
//   私服 `辅助.ecode:2022 怪打人` 是纯减法：`(怪攻 − 人物防) × 10`，差值 ≤0 掉 1 血。
//   JYPanda 同样 `Detal = Attack − Prevent`（钳 ≥1）。旧式「玩家血上限/10」既不是
//   私服也不是 JYPanda，而且让「血越厚挨打越疼」。现已改成减法，系数按本服血量
//   标定为 1（私服 ×10 与本服气血尺度不匹配，见 mobHitScale）。
//
//   普攻的 0.44 由官服 7 点锚点反解（见 basicAtkScale）；特技用同一个基准，
//   再乘 W × gL × gC，所以两条链路的伤害可以直接按倍数比较。
//
// 【为什么劣势侧不是 R²】用户原本定 R²，但官服实测（初始账号打不良少年 = 7 点）
//   反解出 supp(1/1201) ≈ 0.24；而纯 R² 要等于 0.24 需要 R = 0.49，也就是只差 2 倍。
//   supp 必须单调递减 ⇒ 所有 R ≤ 0.49 都得 ≥ 0.24 ⇒ 低端必然被压成一条平线，
//   「被压制 2 倍」与「被压制 1000 倍」完全等价，击数顺序还会被整数取整噪声打乱
//   （实测 流氓45击 / 不良少年43击）。2026-12-07 23:55 用户改定为幂律 R^0.2。
//
// 【防御】玩家打怪改成**直接相减**（2026-12-08），不再用 eff = P/(P+怪防) 的乘法减伤。
//   乘法减伤在低攻高防时会退化成「永远打 1 点」，减法至少能靠堆攻击力破防；
//   而且「防 30 就是少 30 点」比「防 30 按比例打折」好解释得多。
//   代价是防高过攻击力时落到下限 1 —— 这正是「装备/实战不够就别打这只怪」的门槛。
//
// 【标定】官服实测：初始账号打不良少年（HP 300 / 防 2）约 7 点伤害、43 击。
//   本服当前角色 P≈83.2、suppExpDown=0.2、basicAtkScale=0.44
//   ⇒ 83.2 × 0.44 × 0.2421 − 2 ≈ 6.86 ⇒ 7 点，吻合。
//
// 【随机因素】暴击从普攻链路**完全移除**：武学系数.csv 暴击列基本武功均为 10，
//   按私服 `10/250×级数` 只有 0.12，整数判定 1..100 恒不触发。
//   privateAttackWithCrit 保留为历史函数但主链路不再调用；攻特同样不参与。
//
// 【证据级别】本模型是工程自研（L0），依据挂机对照表（用户共识 L2）
//   + 本服数据表（L3），**不是官服真帧确证**。未经真帧回归不得写进 docs/战斗机制.md。

// privateAtkInput 是私服「人物攻击力」的全部输入。
type privateAtkInput struct {
	SkillID     uint32  // 提供 SkillAtk/SkillLevel 的武学 ID（仅用于日志与排查）
	SkillAtk    float64 // 根据武功ID查攻(使用武功) —— 武学系数.csv.攻
	SkillLevel  float64 // 角色.使用武功级数
	WeaponStr   float64 // 角色.总共武器强度
	HeartAtk    float64 // 根据武功ID查攻(心) —— 心法武学的攻列
	HeartLevel  float64 // 角色.使用心法级数
	Combat      float64 // 角色.实战
	Rage        bool    // 角色.狂状态（Go 服暂无字段，恒 false）
	InnerElixir float64 // 角色.内丹等级（0 = 未开启）
	Crit        float64 // 角色.暴击 = 心法查暴击/250 × 心法级数
	AttrSpecial float64 // 角色.攻特触发等级（0 = 不触发）
}

// privateAttackPower 算私服「人物攻击力」，不含量子化的随机加成。
//
//	武功攻击 / 50 × 使用武功级数
//	  + 总共武器强度 × 2
//	  + 心法攻击 / 50 × 使用心法级数
//	  + 实战 / 10000000
//	若狂: ×1.2
//	若内丹: ×(1 + 内丹等级/1000)
func privateAttackPower(in privateAtkInput) float64 {
	p := in.SkillAtk/50*in.SkillLevel +
		in.WeaponStr*2 +
		in.HeartAtk/50*in.HeartLevel +
		in.Combat/1e7
	if in.Rage {
		p *= 1.2
	}
	if in.InnerElixir > 0 {
		p *= 1 + in.InnerElixir/1000
	}
	return p
}

// privateAttackWithCrit 是私服暴击的历史实现，普攻链路已不再调用。
//
// 武学系数.csv 暴击列基本武功均为 10，按私服 `10/250×级数` 算出的 Crit
// 只有 0.12，整数判定 `1..100 < int(Crit)` 恒不成立 —— 基本武功永不暴击。
// 2026-12-07 用户确认后从主链路移除；函数保留仅供以后接入心法暴击时参考。
func privateAttackWithCrit(in privateAtkInput, base float64, r *rand.Rand) (float64, bool) {
	critHit := false
	if in.Crit > 0 && r.Intn(100)+1 < int(in.Crit) {
		critHit = true
		base *= 2 // 固定 2 倍，不随机
	}
	return base, critHit
}

// suppExpDown 是劣势侧压制倍率的指数（2026-12-07 23:55 用户定案，替换原来的 R²）。
//
// 为什么不能用 R²：官服实测「初始账号打不良少年 = 7 点」反解出 supp(1/1201) ≈ 0.24，
// 而纯 R² 要等于 0.24 需要 R = 0.49（只差 2 倍）。supp 单调递减 ⇒ 所有 R ≤ 0.49
// 都得 ≥ 0.24 ⇒ 低端被压成平线，「被压制 2 倍」和「被压制 1000 倍」完全等价，
// 击数顺序还会被整数取整噪声打乱（实测 流氓 45 击 / 不良少年 43 击，反了）。
//
// 0.2 由 7 点反解：R^0.2 |(1/1201) = 0.2421 ⇒ 30 × 0.2421 × 0.9765 ≈ 7.09 ⇒ 7 点。
// 取 0.2 之后劣势侧变成缓坡，被压制 2 倍只掉 13% 伤害，但全区间可分辨、严格单调。
const suppExpDown = 0.2

// clampFloat 把 v 限制在 [lo, hi]。
func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// combatSuppression 算实战压制倍率。
// R>=1（己方实战占优）取 sqrt(R) 温和放大；R<1（劣势）取 R^suppExpDown 缓坡衰减。
// 怪打人时把两个参数对调即可对称使用。
//
// 注意两侧指数不对称：占优侧 0.5、劣势侧 0.2，所以
// supp(a,b)×supp(b,a) = (强/弱)^0.3 > 1 —— 强者吃到的加成大于弱者吃的惩罚，
// 这正是「实战作为等级压制轴」想要的方向。
func combatSuppression(ownCombat, foeCombat float64) float64 {
	if ownCombat < 0 {
		ownCombat = 0
	}
	if foeCombat < 0 {
		foeCombat = 0
	}
	r := (ownCombat + 1) / (foeCombat + 1)
	if r >= 1 {
		return math.Sqrt(r)
	}
	return math.Pow(r, suppExpDown)
}

// basicAtkScale 是**攻击力 → 伤害**的固定缩放，由官服 7 点锚点反解。
//
// 两条链路共用这一个基准，差别只在后面乘什么：
//
//	普攻 = P × basicAtkScale × supp                  （加算：只有固定缩放）
//	特技 = P × basicAtkScale × W × gL × gC × supp    （乘算：再乘三个 ≥1 的因子）
//
// 【0.44 是怎么来的】官服实测初始账号打不良少年（HP 300 / 防 2）约 7 点，
// 本服该角色攻击力 P ≈ 83.2、supp(实战 0 / 怪 1200) = (1/1201)^0.2 ≈ 0.2421。
// 要 max(1, round(P × M × supp − 2)) = 7，解得 M ≈ 0.44：
//
//	83.2 × 0.44 × 0.2421 − 2 = 6.86 ⇒ 7 点（43 击打死 300 血，与官服吻合）
//
// 【为什么特技从第一击就强】W 托底 1（见 skillWeaponPower），gL / gC 托底也是 1，
// 所以最差的一档特技 = 普攻 × 1.0，再由 skillDamage 的地板保证严格 +1。
// 之前 W 托底写 0.5，导致低攻门派武学被普攻反超（用户 2026-12-08 14:45 否决）。
const basicAtkScale = 0.44

// basicAttackDamage 是普攻在**减防之前**的攻击力，也是特技的乘算基准。
//
// 特技 = basicAttackDamage × (W × gL × gC) − 怪防，
// 所以「特技高于普攻」在公式结构上就是必然的，不靠调参维持。
func basicAttackDamage(power, playerCombat, mobCombat float64) float64 {
	return power * basicAtkScale * math.Min(1, combatSuppression(playerCombat, mobCombat))
}

// privateMobDamage 是普攻的绝对伤害（玩家打怪）。
//
//	damage = max(1, round(P × basicAtkScale × min(1, supp) − 怪防))
//
// 【为什么不乘怪血】旧式 `怪HP/10 × supp × eff` 的基准就是怪自己的血量，
// 于是同一个玩家打越强的怪、单次伤害数字越大（打 180 血流氓 4 点、打 9 万血
// 令狐冲 3.8 万）。用户 2026-12-08 12:21 明确否掉这个方向：反直觉。
// 现在伤害只由玩家攻击力与实战压制决定，怪只通过**防御**参与，
// 所以「越强的怪」表现为血更厚、防更高 ⇒ 击数更多，而不是单次数字更大。
//
// 【压制为什么封顶 1】supp 不封顶时，实战 1 亿打流氓（实战 300）得到
// √(1e8/300) ≈ 577，伤害变成几千万 —— 只是把「随怪血膨胀」换成「随压制膨胀」。
// 封顶后占优只表示「不被压制」，碾压靠击数少来体现。
//
// 【为什么不吃 gC】用户 2026-12-08 14:45 定案：普攻是**加算**链路，只做前期过渡。
// 之前给普攻也乘 gC 是为了让它跟上 MOB 表的血量跨度，结果普攻在后期同样能打，
// 特技失去存在意义。现在把 gC 收归特技独有：普攻随装备/实战线性成长，
// 到了高级怪自然打不动，那时玩家应该换特技 —— 这是设计意图，不是缺陷。
func privateMobDamage(power float64, mobDef int32, playerCombat, mobCombat float64) int32 {
	dmg := basicAttackDamage(power, playerCombat, mobCombat) - float64(mobDef)
	if dmg < 1 {
		return 1
	}
	if dmg > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(math.Round(dmg))
}

// privateDefInput 是玩家防御力的全部输入（怪打人分支）。
type privateDefInput struct {
	// SkillDef 是**灯笼「格」页（槽 13，格挡武学）+「内」页（槽 5，心法）**两门的
	// 防/50 × 级数 之和。
	//
	// 2026-12-08 16:47 用户定案（客户端灯笼 UI 截图）：灯笼按类别分页，
	// 其中**有一页专门是「格」= 格挡武学**，所以防御只针对「格」这个槽位；
	// 随后 16:49 补充「但是内功还是要计算的」，于是「内」页也计入。
	// 这与私服 `辅助.ecode:2048` 一致：
	//	根据武功ID查防(格)/50 × 格挡武功级数
	//	+ 总共防具强度×2
	//	+ 根据武功ID查防(心)/50 × 使用心法级数
	//	+ 实战/10000000
	// 上一版「灯笼 16 槽全部勾选武学都加防御」（15:11）作废 —— 那一版把
	// 刀法/剑法/拳法/轻功的防列也算进总防御，等于凭空多出几倍防御。
	//
	// ⚠️ 取槽必须用槽号 13 / 5，**不能**按「装备位置含 格/心」反查：
	// 一门 {剑;格;} 的武功（如氣化劍術 3937）可以同时在「剑」页(槽2) 和
	// 「格」页(槽13) 各勾一次，反查会先命中槽 2，拿到的是剑页那一份。
	SkillDef float64
	// BlockLevel 是拆招卸力（8015）等级，BasicInner 是基本内功（8006）等级。
	//
	// 用户 2026-12-08 16:26 定案：**官服不是纯靠拆招卸力，它和门派武学的防御
	// 一起作用，只是私服忽略了它**，所以本服也要引入。
	//
	// 官服原文（2003-02-24 17173 官方专区《攻防计算公式》）：
	//	公式三：防御总值 = 特殊武功防御值 × 基本武功加成 × 装备实战防御加成
	//	      防御的基本武功加成的算法和攻击的一样，只不过防御的基本武功是拆招卸力。
	//	      例如 100 的拆招卸力，90 的基本内功：1+0.002×100+0.001×90 = 1.29
	// 关键结构：这个加成**只乘「特殊武功防御值」这一项**，防具/实战是另一个独立倍率，
	// 不与它相乘。所以本服也只乘 SkillDef，不乘防具与实战项。
	BlockLevel float64
	BasicInner float64
	ArmorStr   float64 // 角色.总共防具强度
	Combat     float64 // 角色.实战
	Rage       bool    // 狂状态：防御 ×0.8
}

// 拆招卸力 / 基本内功 的技能 ID。
//
// 两者都是基本武功，装备位置列是空 `{}`，进不了灯笼，所以不会出现在 SkillDef 里 ——
// 它们是**独立字段**（私服 `renwu.chaizhao`、`@Struct.ecode:157`），必须单独读等级。
const (
	skillIDBlockDefense = 8015 // 拆招卸力（最大 150 级）
	skillIDBasicInner   = 8006 // 基本内功（最大 140 级）
)

// 拆招卸力 / 基本内功 的每级防御加成系数，取自官服原文 0.002 / 0.001。
//
// 量级：拆招 100 级 = +20%（与「早年资料 100 级拆招大约提供 20% 防御加成」吻合）；
// 满级拆招 150 + 基内 140 = 1 + 0.30 + 0.14 = **×1.44**。
// 不采用 JYPanda 1.107 的 0.025：那是官服系数的 12.5 倍，拆招 150 级会变成 ×4.75，
// 在减法模型里等于无敌（后期 5616 → 26676，攻 10000 的怪也只掉 1 血）。
const (
	blockDefPerLevel      = 0.002
	basicInnerDefPerLevel = 0.001
)

// blockDefMultiplier 是「拆招卸力 + 基本内功」带来的防御倍率。
//
//	1 + 0.002 × 拆招卸力等级 + 0.001 × 基本内功等级
func blockDefMultiplier(blockLevel, basicInner float64) float64 {
	if blockLevel < 0 {
		blockLevel = 0
	}
	if basicInner < 0 {
		basicInner = 0
	}
	return 1 + blockDefPerLevel*blockLevel + basicInnerDefPerLevel*basicInner
}

// privateDefensePower 算玩家「人物防御力」。
//
//	(格挡武学 防/50×级数 + 心法 防/50×级数) × (1 + 0.002×拆招 + 0.001×基内)
//	  + 总共防具强度 × 2 + 实战 / 10000000
//	若狂: ×0.8
//
// 主体沿用私服 `辅助.ecode:2048` 的算式，改动：
//  1. 私服「格」「心」两门之外本服也不加别的分页（用户 2026-12-08 16:47/16:49 定案）；
//  2. 武学项乘上拆招卸力/基本内功倍率（官服结构，私服漏掉的项）。
func privateDefensePower(in privateDefInput) float64 {
	d := in.SkillDef*blockDefMultiplier(in.BlockLevel, in.BasicInner) +
		in.ArmorStr*2 + in.Combat/1e7
	if in.Rage {
		d *= 0.8
	}
	return d
}

// mobHitScale 是「怪打玩家」的伤害系数，**沿用私服原值 10**。
//
// 私服 `辅助.ecode:2109` 是 `(怪攻击力 − 人物防御力) × 10`。为什么不能取 1：
// 本服 MOB 表低档怪攻列很小（不良少年 2、黄狗 3、老虎 6），而玩家气血是 108~1308。
// 系数取 1 时采花贼（攻 6）打防 3.2 的玩家只有 2.8 血 —— 要 467 击才打死，
// 等于完全没有威胁；取 10 之后是 47 血 / 28 击，与「低级怪磨人」的定位相符。
//
// 量级核对（玩家防 3.2、血 1308、实战 600）：流氓(攻1) 9 血、采花贼(攻6) 47 血、
// 苏普(攻30) 758 血 2 击、青牛(攻129) 1 击。低档安全、高档致命，梯度正常。
const mobHitScale = 10.0

// privateMobHitDamage 是「怪打玩家」的伤害，结构照私服 `辅助.ecode:2022 怪打人`：
//
//	攻击力差值 = 怪攻击力 − 人物防御力
//	差值 ≤ 0 → 掉 1 血
//	否则     → 差值 × mobHitScale
//
// 【为什么不乘玩家血上限】旧式 `玩家血上限/10 × supp × eff` 让「血越厚的玩家
// 挨同一只怪打，单次掉血越多」，反直觉且没有依据。私服与 JYPanda 都是纯减法：
// 防御够了就是 1 血，防御不够就被打穿。2026-12-08 用户定案改成减法。
//
// 【为什么保留 supp】私服没有实战压制（实战只以 /1e7 进攻防），但本服把实战
// 当等级压制轴用（2026-12-07 定案），玩家打怪有 supp，怪打人对称才有意义。
// supp 只放大「差值」，不会让防御失效：差值 ≤0 时先托到 1，再乘 supp。
func privateMobHitDamage(mobAtk int32, defPower, playerCombat, mobCombat float64) int32 {
	diff := float64(mobAtk) - defPower
	if diff <= 0 {
		// 私服 `辅助.ecode:2104`：攻击力差值 ≤0 直接返回 1，**不乘系数**。
		// 写成 max(1,差值)×10 会让「防够」变成 10 血，不是私服行为。
		return 1
	}
	dmg := diff * combatSuppression(mobCombat, playerCombat) * mobHitScale
	if dmg < 1 {
		return 1
	}
	if dmg > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(math.Round(dmg))
}

// ---------- 装配：从存档 / 静态表取公式输入 ----------
// 以下函数都是 Locked 后缀：**调用方必须已持有 c.mu**。
// 原因：applyBattleHit 在 c.mu 内调用，若再调 equippedSlots()/vSnapshot() 会死锁。

// privateEquipSkillLocked 取灯笼 16 槽里第一个装备位置含 keyword 的武功 ID。
// 私服的「心」= 角色[].心（心法槽）、「格」= 角色[].格（格挡武功槽）；
// Go 服用武学表.装备位置（如 "{心;}" / "{拳;格;}"）反查，与 heartSkill() 同口径。
func privateEquipSkillLocked(c *Conn, tables *jydata.Tables, keyword string) uint32 {
	if c == nil || c.evState == nil || tables == nil {
		return 0
	}
	for i := 0; i < equipSlotCount; i++ {
		id := uint32(equippedSkillLocked(c, byte(i)))
		if id == 0 {
			continue
		}
		if sc, ok := tables.Skill(id); ok && sc != nil && strings.Contains(sc.EquipPos, keyword) {
			return id
		}
	}
	return 0
}

// privateUseSkillLocked 取私服「使用武功」的武学 ID。
// 优先用 C→S 0xD7 逐击上报的招式编号（= 武学ID×100+式序），与 0xD7 的 type 无关：
// 私服的「使用武功」就是玩家当前选定的那门，不区分基础/门派/内功。
// 没有上报时回退到已学基础武功里等级最高的一门，仍没有则 0（公式该项为 0）。
func privateUseSkillLocked(c *Conn) uint32 {
	if c == nil {
		return 0
	}
	if c.battleSkillNo > 0 {
		return c.battleSkillNo / 100
	}
	best, bestLv := uint32(0), 0
	for _, id := range classicBaseSkillIDs {
		if lv := int(classicSkillLevelOf(c, int(id))); lv > bestLv {
			bestLv, best = lv, id
		}
	}
	return best
}

// privateAttackInputLocked 装配玩家攻击力输入（调用方持 c.mu）。
func privateAttackInputLocked(c *Conn, tables *jydata.Tables) privateAtkInput {
	var in privateAtkInput
	if c == nil || c.evState == nil {
		return in
	}

	skillID := privateUseSkillLocked(c)
	in.SkillID = skillID
	in.SkillLevel = float64(c.evState.Skills[int(skillID)])
	heartID := privateEquipSkillLocked(c, tables, "心")
	in.HeartLevel = float64(c.evState.Skills[int(heartID)])
	in.Combat = float64(c.evState.Attrs["实战经验"])
	in.WeaponStr = float64(c.evState.Attrs[attrTotalWeaponStrength])

	if tables != nil {
		if sk, ok := tables.Skill(skillID); ok && sk != nil {
			in.SkillAtk = float64(sk.Attack)
		}
		if sk, ok := tables.Skill(heartID); ok && sk != nil {
			in.HeartAtk = float64(sk.Attack)
			// 私服 游戏框架.ecode:33：暴击 = 心法查暴击 / 250 × 心法级数。
			in.Crit = float64(sk.Crit) / 250 * in.HeartLevel
		}
	}
	// Rage / InnerElixir / AttrSpecial：Go 服存档暂无字段，保持零值。
	return in
}

// privateSkillBaseInputLocked 是**特技**的攻击力输入。
//
// 与 privateAttackInputLocked 只差一处：SkillID / SkillAtk / SkillLevel 固定取
// 「已学基础武功里等级最高的那门」，而不是当前招式对应的武学。
//
// 【为什么必须这样】私服「人物攻击力」含 `武学攻/50 × 级数`，而武学系数.csv 里
// 基本武功的攻列 200 是全局最高（门派武学中位数 100、气化剑术 80、野球拳 450
// 但那是绝技）。若特技用当前门派武学的攻，P 会从 40 掉到 16（10 级时），
// 乘 W=1.2 也补不回 2.5 倍差距 —— 用户 2026-12-08 14:45 要求的
// 「特技从起始点就高于普攻」在结构上就不成立。
//
// 把「武功项」钉在基本武功上之后，两条链路共用同一个 P 基准：
//
//	普攻 = P × 0.44 × supp
//	特技 = P × 0.44 × W × gL × gC × supp     （W/gL 仍描述门派武学自身）
//
// 于是「特技高于普攻」是数学必然，不靠调参维持。招式自己的威力（W）与
// 成长（gL）不受影响 —— 只是「内功底子」不再因为换招而缩水。
func privateSkillBaseInputLocked(c *Conn, tables *jydata.Tables) privateAtkInput {
	in := privateAttackInputLocked(c, tables)
	if c == nil || c.evState == nil {
		return in
	}
	best, bestLv := uint32(0), 0
	for _, id := range classicBaseSkillIDs {
		if lv := int(classicSkillLevelOf(c, int(id))); lv > bestLv {
			bestLv, best = lv, id
		}
	}
	if best == 0 {
		// 一门基础武功都没学：退回当前招式。此时两条链路的 P 仍然相同，
		// 所以「特技高于普攻」依旧成立。
		return in
	}
	in.SkillID, in.SkillLevel = best, float64(bestLv)
	if tables != nil {
		if sk, ok := tables.Skill(best); ok && sk != nil {
			in.SkillAtk = float64(sk.Attack)
		}
	}
	return in
}

// privateDefInputLocked 装配玩家防御力输入（调用方持 c.mu）。
//
// 武学项只取**灯笼「格」页（槽 13，格挡武学）+「内」页（槽 5，心法）**两门，
// 其余分页（刀/枪/剑/鞭/棍/刺/轻/毒/医/阵/拳/闪/镖）的武功不计防御。
func privateDefInputLocked(c *Conn, tables *jydata.Tables) privateDefInput {
	var in privateDefInput
	if c == nil || c.evState == nil {
		return in
	}

	in.ArmorStr = float64(c.evState.Attrs[attrTotalArmorStrength])
	in.Combat = float64(c.evState.Attrs["实战经验"])
	// 拆招卸力 / 基本内功是基本武功的独立字段，不在灯笼里，单独读等级。
	in.BlockLevel = float64(c.evState.Skills[skillIDBlockDefense])
	in.BasicInner = float64(c.evState.Skills[skillIDBasicInner])

	if tables == nil {
		return in
	}
	// 格挡武学（格页）+ 心法（内页）。固定按槽号取，不按装备位置反查
	// （见 SkillDef 注释：{剑;格;} 会同时出现在槽 2 和槽 13）。
	in.SkillDef = lanternSkillDefLocked(c, tables, equipSlotGe) +
		lanternSkillDefLocked(c, tables, equipSlotXin)
	return in
}

// lanternSkillDefLocked 取某个灯笼分页槽位的武学防御贡献：防/50 × 该武学级数。
// 槽空 / 表缺失 / 查不到武学都返回 0。调用方持 c.mu。
func lanternSkillDefLocked(c *Conn, tables *jydata.Tables, slot byte) float64 {
	if tables == nil || c.evState == nil {
		return 0
	}
	id := equippedSkillLocked(c, slot)
	if id == 0 {
		return 0
	}
	sk, ok := tables.Skill(uint32(id))
	if !ok || sk == nil {
		return 0
	}
	return float64(sk.Defense) / 50 * float64(c.evState.Skills[int(id)])
}
