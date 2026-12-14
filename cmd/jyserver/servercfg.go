package main

// 服务端可调参数：全部来自 config.ini。
//
// 原则：**缺文件、缺段、缺键一律回落内置默认值**。
// 服务端此前没有配置文件也能跑，加配置不能变成「少一个 ini 就起不来」。
//
// 键名为什么用 ASCII：私服原版 config.ini 是 GBK 编码，键名是中文
// （`[ServerSet] 打点倍数=10`），Go 源码里的 UTF-8 字面量直接比会永远不等。
// 所以这里同时支持两种：ASCII 键（本工程自己的写法）和 GBK 键（私服原文件）。

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// pickupMode 是自动拾取的过滤模式。
type pickupMode int

const (
	pickupAll   pickupMode = iota // 不过滤，全部自动捡
	pickupBlack                   // 黑名单：列出的**不**自动捡，留在地上
	pickupWhite                   // 白名单：只有列出的自动捡
)

func (m pickupMode) String() string {
	switch m {
	case pickupBlack:
		return "黑名单"
	case pickupWhite:
		return "白名单"
	default:
		return "不过滤"
	}
}

// serverConfig 汇总服务端可调参数。
type serverConfig struct {
	// 监听端口。game_port 是 0x01 游戏协议端口（默认 6732）；
	// web_* 是内置管理工具（Vue 页面 + REST API），默认 80。
	// 命令行 -port 显式指定时优先于 game_port。
	GamePort   int
	WebEnabled bool
	WebPort    int
	WebBind    string

	LogLevel      string          // 日志级别：debug / info / error（默认 info）
	HitMultiplier int             // 打点倍数：单杀实战 = 60 × 倍数（文档 43 §十二）
	GateRatio     float64         // 收益门槛：怪实战 / 玩家实战 低于此值 → 无经验三件套
	AutoPickup    bool            // 上线即开自动拾取
	PickupMode    pickupMode      // 过滤模式
	PickupItems   map[uint32]bool // 过滤物品集合
	PickupSilent  bool            // true 时不刷「VIP自動撿寶﹗」
	DefaultMobID  uint32          // 战斗默认怪：服务端尚未刷怪时的临时 mob 来源
	Source        string          // 实际读到的配置文件；空串表示全部走默认值

	// SessionKey 是客户端登录换键后的 XOR 密钥（0 = 自动识别，扫 256 个值）。
	//
	// 客户端收到 0x01 登录应答后会把密钥换掉，值由应答里那 4 字节算出
	// （反汇编 0x009EA572 / 0x009EA68A / 0x009EB04D 三处同一段公式）：
	//
	//	key = (v + 0xA3) mod 0xD9
	//
	// 其中 v 来自客户端内部结构，服务端拿不到；但**只要 0x01 应答的 4 字节固定，
	// key 就恒定**——本服应答写死 A2 BC 28 37，实测 12 次登录全部换到 0x7D。
	// 所以配成 7D 之后，登录应答一发出就直接切键，不必再暴力搜索。
	// 换客户端版本导致 key 变化时，把这个值改掉即可；配 0 则退回自动识别。
	SessionKey byte

	// TradeEnabled：玩家间交易总开关（0x1C/0x1D/0x1E/0x1F）。
	TradeEnabled bool
	// TradeSendItemFrames：成交后用 0x77 把收到的物品推给客户端。
	//
	// 私服结算调用的是 `物品保存`（只写账本，不发 0x77），只有 `物品保存加发封包`
	// 才发 —— 也就是说成交时是**客户端自己**按 0x20 同步到的内容增减背包。
	// 所以默认关闭，照私服的帧序走。
	// 万一某版客户端不自行处理（表现为成交后背包不变、要重登才看到），
	// 打开它即可用 0x77 补发；但客户端若也自行处理，会变成双份。
	TradeSendItemFrames bool

	// ShopSellList1B：打开商店（0x09）后是否随商品列表下发一条带背包物品的 0x1B。
	//
	// 私服 `窗口1程序集.ecode:4351` 在回 0x09 商品列表时，紧接着拼了一条
	// 带物品的 0x1B 长包（寿桃 31007 耐久 50、钓竿 45001 耐久 60），
	// 再单独发一条。本服以前只发空 0x1B，商店「卖出」页不显示玩家持有物。
	// 0x1B 的附加字段写进 rec+7..10，卖出页据此取数量。
	ShopSellList1B bool

	// 回收（卖 NPC）与「交易之道」熟练度。
	//
	// 私服只给 VIP>4 的玩家折钱，且完全没有实现交易之道自增；
	// 本服把「卖 NPC」做成所有玩家可用，并按卖出的件数涨交易之道熟练度。
	// 公式与阈值全部配置化，避免把自定规则冒充官服机制。
	RecycleEnabled     bool
	TradeSkillExpMul   int // 每件涨「悟性 × 本值」点熟练度
	TradeSkillNeedBase int // 升到 L 级所需熟练度 = L² × 本值
	TradeSkillMaxLevel int // 交易之道等级上限

	// 农夫种地（见 farm.go）。私服阈值表来源未确证，沿用可配置二次曲线。
	FarmEnabled       bool
	FarmSkillExpMul   int // 每次收获涨「悟性 × 本值」点熟练度
	FarmSkillNeedBase int // 升到 L 级所需熟练度 = L² × 本值
	// 收获成功率：本服自定「作物分档基础值 + 农夫等级加成」（见 farm.go farmHarvestRate）。
	// 私服是硬编码 `几率=100`（实际 99%），与作物/等级都无关。
	FarmRateCap           int // 成功率上限（%），默认 99
	FarmRateLevelPerLevel int // 每多少级 +1%，默认 2（即 0.5%/级）

	// 采集技能 伐木/捕鱼/采矿（见 gather.go，逐条照私服）。
	CollectEnabled       bool
	CollectSkillExpMul   int // 每次采集涨「悟性 × 本值」点熟练度
	CollectSkillNeedBase int // 升到 L 级所需熟练度 = L² × 本值（私服 base=1）
	CollectMinGap        int // 两次采集最小间隔（秒），私服 4 秒，留余量默认 3

	// 合成技能（烧炭等，见 synth.go）
	SynthEnabled bool

	// 战斗消耗与状态恢复（文档 48）
	TickSeconds  int  // 状态定时器间隔（秒），0 = 关闭
	JingRegen    int  // 每拍回多少精（饱食 > 0 时）
	QiRegen      int  // 每拍回多少气
	ShenRegen    int  // 每拍回多少神
	NeiRegen     int  // 每拍回多少内力
	FoodDrain    int  // 每拍扣多少饱食
	WaterDrain   int  // 每拍扣多少饮水
	FoodAttrID   byte // 饱食的 0x7B attr id（文档 49 实测 0x34；0 = 不下发）
	WaterAttrID  byte // 饮水的 0x7B attr id（文档 49 实测 0x36；0 = 不下发）
	RestEnabled  bool // 客栈休息是否开启
	RestFee      int  // 住店费用（两）
	ItemUseCheck bool // 吃药是否校验背包数量
	// ItemRefresh1B：礼盒/派发/购买物品后是否补一帧 0x1B。
	// 0x1B 的真实作用是给刚入包的记录打「新物品」位（rec+6 |= 0x80），
	// **不能**让已打开的物品窗口重排格子 —— 那一层客户端不提供任何入口，
	// 详见 itemrefresh.go 文件头。留开关是为了万一某版客户端表现异常能一键关掉。
	ItemRefresh1B bool

	// 客户端操作扣精（文档 48/49）：客户端本地扣精不上报，服务端必须自己记账，
	// 否则精永远是满的，任何恢复药都看不出效果。
	// 具体哪些操作扣、扣多少尚未实测，所以**默认值全是 0 = 不扣**，
	// 只把入口预留好；实测后填 config.ini 即可，不用改代码。
	StartJing, StartQi, StartShen int // 新角色登录时的当前值（0 = 用上限；调试用）
	CostMoveJing                  int // 每次 0x06 移动报点扣精
	CostMiniGameJing              int // 每次 C→S 0x6E 月影舞步小游戏成功扣精（用户定案暂定 10）
	CostLearnJing                 int // 每投 1 点学点扣精（fixed 模型）
	CostLearnShen                 int // 每投 1 点学点扣神（fixed 模型，官服实测 0）
	// 消点扣精模型：
	//   fixed   = 每点 cost_learn_jing（官服 2026-12-02 21:03 样本：投 1 点 → 精 52→45，扣 7；
	//              但本服 config.ini 自 2026-12-04 起按用户要求魔改为 0 = 不扣精）
	//   formula = 社区拟合式逐点版 floor(武学系数 / 悟性) + learn_jing_k
	LearnJingModel string
	LearnJingK     int // formula 模型的常数偏移 K（官服样本反推 7，社区给原版收费服 K≈10）
	// 升级阈值缩放（百分比）：need = (级+1)³ × 系数 × pct/100。
	// 100 = 文档 46 的原式；官服 2026-12-02 21:25 样本反推 8006 的 7→8 级只扣 415
	// （原式 2560），即 ≈16%。单点样本不足以改曲线，默认 100 不动，见文档 65 §4。
	LearnNeedPct int
	// 升级阈值**实测覆盖表**开关（文档 66）：data/升级阈值.csv 里写了 (武功, 等级, 熟练度)
	// 就用实测值，没写的等级回落到 need=(级+1)³×系数×learn_need_pct。
	// **默认 off**：武学升级不追求和官服逐点拟合（官服阈值分武学/基本功两支且互相矛盾），
	// 拿不准就先按我们自己的立方模型。on = 按表覆盖，用于对照/复现官服样本。
	NeedTableOn    bool
	CostAttackJing int // 每次 0xD8 攻击上报扣精
	CostAttackQi   int // 同上，扣气
	CostAttackShen int // 同上，扣神

	// 武功灯笼 0x61（文档 51）：真服实测确认帧 = S→C 0x6E + 上行 3 字节原样回声。
	// 6e = 定案实现（默认）；none = 只落库不回包（复现定案前的旧行为）。
	EquipReplyMode string
	// 登录时用 0x6E 逐槽补发存档里的灯笼装备表（文档 51 §1.6）。
	// 真服靠 0x1E 回填，但 Go 服 1413 模板与真服 1965 布局不通用，故走 0x6E。
	EquipLoginResend bool

	// 消点提升精/气/神/内力上限：私服自己加的改动，2026-11-29 17:44 真服抓包定案
	// （文档 48 §1.3）。真服在消「基本內功 8006」后连发 4 帧单 attr 0x7B：
	// 0x15/0x17/0x19/0x1C，每升 1 级 +400/+400/+400/+5，只抬上限不补当前值。
	// Go 服 1413 模板基线是 260/108/308/1，与真服 210/2000/210/1 不同，
	// 所以默认 relative = 只按增量抬，不改角色基线；absolute 才会设成真服数值。
	LearnCapSync                                                    string // off | relative（默认） | absolute
	LearnCapSkill                                                   int    // 只有这个武功触发上限提升（实测仅 8006 基本內功）
	CapPerLevelJing, CapPerLevelQi, CapPerLevelShen, CapPerLevelNei int
	CapBaseJing, CapBaseQi, CapBaseShen, CapBaseNei                 int // 仅 absolute 用

	// 修炼内功（文档 64，官服 2026-12-02 21:22 抓包）：客户端 0x62 → 服务端五帧
	// （0x7B气 / 0x76×2 / 0x7B四项 / 0x6F / 0x80）。
	// 样本里精/气/神/内力一项没变，所以默认「只回包、不给收益」：
	//   NeigongReply  = official（默认，按官服回五帧）| off（静默，旧行为）
	//   NeigongGain   = 每次修炼加多少熟练度（0 = 不加，官服样本无法反推）
	//   NeigongNeiCost= 每次修炼扣多少内力（0 = 不扣）
	NeigongReply   string
	NeigongGain    int
	NeigongNeiCost int

	// 主动进战斗 / 战斗场景 / 怪物生成（文档 55 §8，三份真服抓包定案）
	BattleEnabled bool // 总开关：关掉则 0x6F 恢复旧「一律换图」行为、战斗 handler 全部空转
	SpawnTableOn  bool // 刷怪表开关：按 data/刷怪表.csv 的 (地图,点号) 选怪；关掉回落到 spawn_mob_id
	// 2026-12-01 23:57 地图 5000 实测：客户端 0xDA 上报的场景怪 eid（1e8+slot*1e5+mob_id）
	// 才是画面里真正被打的那只；刷怪表生成的另一套 eid 会让血条/移动都不认。
	// 打开则用 DA 的 eid + 反查 mob 覆盖本场名册；关掉则完全以刷怪表为准。
	PreferSceneEIDs bool
	// 服务端权威地图（练功洞 + 实测动物图）：这些图的怪完全由刷怪表决定，
	// 忽略 0xDA 上报的场景 eid（真服里这些图的 DA 回传的就是 D5 名册本身，
	// 见 2026-12-01 21:36 样本：13000 点5 的 DA 6 个 eid 与 D5 逐个相同）。
	// 其余地图按客户端场景怪走（PreferSceneEIDs 生效）。
	// 格式：`12994-13078,13083-13099,2654,2801,4000`；空串 = 没有权威图（全按场景怪）。
	SpawnAuthorityMaps string
	// 2026-12-02 20:09 官服抓包（darkthunder）：D1 头 2B 是战斗句柄（样本 0x0017），
	// 客户端在随后的 0xD9/0xD2 原样回传；官服按场次递增，Go 服从 BattleHandleBase 起递增。
	// 句柄不参与任何服务端校验，仅用于逐字节还原；默认 1 保持旧行为。
	BattleHandleBase uint16
	// 开战帧格式：true = 官服 0xDD 14B（01 01 | eid | 当前气血 | 00×4，20:09 抓包）；
	// false = 旧 0xDC 23B（文档 55 私服样本）。默认 true 对齐官服客户端。
	BattleOpenDD bool
	SpawnMobID   uint32 // 0x30 头 eid=0（对话式切磋）时生成的怪种；40011 黃狗 / 40079 白羊
	SpawnCount   int    // 敌方名册 N（实测 1 / 2 / 7）
	EIDBase      uint32 // 怪 eid 基数，实测 100000000
	EIDStep      uint32 // 槽位步进，实测 100000（eid = base + slot×step + mob_id）
	NeiPerBatch  int    // 每批结算扣多少当前内力（实测 428→427→426，逐批 −1）
	// 2026-11-30 22:18 真服击杀样本：C→S 0xD8 的回包对象按「攻击者句柄最高字节」分阵营。
	// 我方攻击敌人时回 01 + <敌人eid> + EnemyAckHP（活）/ 0（死），
	// 旧实现一律回玩家 eid，客户端把玩家的每次攻击都算成「玩家受击」，敌人血条不动。
	EnemyAckHP      int // 敌人受击 ack 的第三个 u32；真服 黃狗 D/E 两场都是 100
	EnemyHitsToKill int // divide 模式：本场第 N 次敌人受击归零；0 = 不模拟死亡，恒回 EnemyAckHP
	// 2026-12-03 19:20 伤害模型（文档 72）。三源交叉后改为「服务端算伤害」：
	//   · MOB 表自带 攻/防/回避/命中/聚气速度，原版服务端就是用它们算的；
	//   · 官服真帧：不良少年 攻=2，玩家每击只掉 1 血 ⇒ 差值型且下限 1；
	//     玩家每击 12~15，基准 14、±10% 浮动正好覆盖 12.6~15.4；
	//   · 45 次我方攻击只有 28 次掉血（62.2%），与「闪避独立 roll」吻合。
	//
	// "diff"（默认）= max(攻−防, 1) × (1 ± jitter%)；"divide" = 旧等分模型（A/B 用）。
	DamageModel     string
	PlayerAtk       int32 // 玩家总攻击（diff 模式）；实测反推 14（打防 2 的怪掉 12~15）
	PlayerDef       int32 // 玩家总防御（diff 模式）；实测反推 1（怪攻 2 → 掉 1 = 下限）
	PlayerHitRate   int   // 我方攻击命中率百分比（实测 62）；0 = 必中
	DamageJitterPct int   // 伤害**正向**浮动上限百分比（实测 25：12 → 12..15；1 → 恒 1）

	// 17173 攻防公式模型（damage_model=classic，默认关闭）。
	// 公式见 battle_classic.go；所有参数都能在 config.ini 里调，
	// 未配置的项走 defaultServerConfig 里的兜底值。
	ClassicVariant    string  // "ratio"=比值型（版本A，默认）/ "diff"=差值型（版本B）
	ClassicCoefScale  float64 // 表系数缩放：武学系数.csv 的攻/防是整数，乘这个还原成原文小数域
	ClassicRatioScale float64 // 比值型结果 → 气血尺度的倍率
	ClassicDiffScale  float64 // 差值型结果 → 气血尺度的倍率
	ClassicMinDamage  int32   // 伤害下限（默认 1）
	ClassicMaxDamage  int32   // 伤害上限（默认不限）
	// 攻方参数：≤0 的项由运行时从存档/表推导（见 classicAttackInput）。
	ClassicAtkSkillLevel float64 // T：特殊武功等级；0 = 用 BasicSkill 代替
	ClassicAtkCoef       float64 // W：武功攻击系数；0 = 查 武学系数.csv.攻
	ClassicBaseSkill     float64 // 基本武功等级；0 = 兜底 ClassicDefaultBaseSkill
	ClassicBasicInner    float64 // 基本内功等级；0 = 读存档 Skills["8006"]
	ClassicWeaponAtk     float64 // 武器攻击强度；0 = 从装备槽求和
	ClassicCombat        float64 // 实战经验；0 = 读存档 Attrs["实战经验"]
	ClassicStateMul      float64 // 状态倍率；0 = 视为 1
	// 防方参数：≤0 的项由运行时从表推导。
	ClassicDefSkillLevel    float64 // T：防御武功等级；0 = 用 MOB.Level
	ClassicDefCoef          float64 // F：防御系数；0 = 查 武学系数.csv.防（按 MOB.武功ID）
	ClassicBlockSkill       float64 // 拆招卸力；0 = 兜底 ClassicDefaultBaseSkill
	ClassicArmorDef         float64 // 防具防御；0 = 兜底 ClassicDefaultArmor
	ClassicDefaultBaseSkill float64 // 存档里没有基础武功等级时的兜底
	ClassicDefaultArmor     float64 // 怪物没配防具时的兜底
	// 2026-12-03 §22：C→S 0xDF 里哪些 type 算「击杀上报」。默认 0x13(1只)/0x17(3只)。
	// 0x0C 是剧情战过程上报、0x45 是敌人攻击类过程上报（实测误差 ⇒ 敌人"自杀"），
	// 都不能结算。unknown type 只记日志；实测到新的击杀 type 时加进这里即可。
	KillReportTypes []byte
	// 2026-12-03 18:45：0xDF 扣血后是否发 0xD8 血条广播（01 | eid | hp，9B）。
	// 官服 kill_window_full.log 62 条真帧定案（文档 70 §3.2）；默认开。
	// 关掉只影响「血条是否绿」，气血账本照常扣，死亡判定不变（仅调试用）。
	BattleHpBroadcast bool
	// 文档 67 §4.2：官服剧情战里怪归零的同一毫秒就发了收益，**没有**等到任何 C→S 0xDF
	// （那 13 条 0xDF 全是战斗中的过程上报）。开着它就在「这一击把敌人打到 0 血」时
	// 先结算一次，之后到达的 0xDF 因名册已消费而不重复发奖。默认关 = 保持现有 0xDF 链路。
	SettleOnHPZero bool
	// 2026-11-30 §12：仅控制「≥3 只怪时是否复刻样本③的额外 0xD4 位置帧」。
	// 真服单/双怪场严格 1:1，故默认关闭；0xD4 格坐标映射属 bug 修复，恒定启用。
	BattleMotionEnabled bool
	// 文档 55 §20：本场 0xD4 格坐标 XOR 掩码。
	//   -1 = 公式（默认）：K = (userid + 0x30 arandseed + 6) % 50，官服真战斗 10/10 命中；
	//   -2 = 强制按 0xD9 合法矩形反推（只在调试「没有 arandseed」时用）；
	//   0..255 = 手动固定（逐字节复刻某一场抓包用，例如官服 11-30 单怪 44）。
	// 官服/官方客户端只有 XOR 这一种形态；私服那套镜像编码属于它自己改造的客户端，已移除。
	BattleGridMask int
	// 是否把还原出的 ack 格坐标钳进本场 0xD9 矩形（默认 false）。
	//
	// 官服 2026-12-02 20:51 不良少年场证明 ack 会**越出** 0xD9 包围盒
	// （矩形 x21..27，真值 ack x 到 19），因为 0xD9 只是双方初始站位的包围盒，
	// 不是全图合法格。所以默认不钳 —— 钳了反而把正确坐标改错（19→21）。
	// 只有确认某场出现「怪被画到地图外」且坐标明显离谱时才开。
	BattleGridRectClamp bool
}

// defaultServerConfig 是官方/私服现状对应的默认值。
func defaultServerConfig() serverConfig {
	return serverConfig{
		GamePort:   6732,
		WebEnabled: true,
		WebPort:    80,
		WebBind:    "0.0.0.0",

		LogLevel:      "INFO", // 默认只看 INFO/ERROR，协议收发要把 config.ini 改成 debug 才打
		HitMultiplier: 10,     // 私服 config.ini 现值，必须与实测 600 = 60×10 对齐
		GateRatio:     0.05,   // 观测边界 0.0041(零) ~ 0.682(满额) 之间，待实测校准
		AutoPickup:    false,
		PickupMode:    pickupAll,
		PickupItems:   map[uint32]bool{},

		TickSeconds:   15,
		JingRegen:     5,
		QiRegen:       2,
		ShenRegen:     1,
		NeiRegen:      1,
		FoodDrain:     1,
		WaterDrain:    1,
		FoodAttrID:    0x34, // 抓包钉死：过夜回包 34 01 64 …= 饱食 100
		WaterAttrID:   0x36, // 抓包钉死：过夜回包 36 01 64 …= 饮水 100
		RestEnabled:   true,
		RestFee:       10,
		ItemUseCheck:  false,
		ItemRefresh1B: true,
		// 0x6E 月影舞步小游戏：客户端在本地把精扣到见底且不上报消耗量，
		// 服务端必须自己扣一次并回 0x7B 绝对值，否则面板停在错误值。
		// 用户 2026-12-14 定案：暂定每次成功 -10（官服真值未取证）。
		CostMiniGameJing: 10,
		// 扣精规则未实测 → 默认 0，行为与之前完全一致（不猜数值）。
		EquipReplyMode:   "6e", // 真服实测：0x61 后回 0x6E + 上行 3 字节回声
		EquipLoginResend: true, // 登录逐槽补发装备表（真服靠 0x1E，Go 服走 0x6E）

		TradeEnabled:        true,  // 玩家间交易默认开
		TradeSendItemFrames: false, // 照私服帧序：成交不补 0x77，由客户端自行增减

		ShopSellList1B: true, // 打开商店时随 0x09 下发背包物品，供「卖出」页显示

		RecycleEnabled:     true, // 卖 NPC 默认开
		TradeSkillExpMul:   1,    // 每件 = 悟性 × 1 点熟练度
		TradeSkillNeedBase: 10,   // need(L) = L² × 10
		TradeSkillMaxLevel: 100,  // 与生活技能面板的常规上限一致

		FarmEnabled:           true, // 农夫种地默认开
		FarmSkillExpMul:       1,    // 每次收获 = 悟性 × 1 点熟练度
		FarmSkillNeedBase:     10,   // need(L) = L² × 10
		FarmRateCap:           99,   // 成功率上限 99%（私服 `随机(1,100) < 100` 的实际值）
		FarmRateLevelPerLevel: 2,    // 每 2 级 +1%

		CollectEnabled:       true, // 采集技能默认开
		CollectSkillExpMul:   1,    // 每次采集 = 悟性 × 1 点熟练度（私服技能倍数）
		CollectSkillNeedBase: 1,    // 私服 _Lib0Cmd27(L,2) = L²，无倍率
		CollectMinGap:        3,    // 私服 4 秒，留 1 秒余量

		SynthEnabled: true, // 合成技能（烧炭）默认开

		// 消点提升上限：数值全部来自 17:44 真服抓包，不臆测。
		LearnCapSync:    "relative",
		LearnCapSkill:   8006, // 基本內功；同场消 3921 蔣家心法无上限帧
		CapPerLevelJing: 400,
		CapPerLevelQi:   400,
		CapPerLevelShen: 400,
		CapPerLevelNei:  5,
		CapBaseJing:     210, // 等级 0，登录 0x1E 状态区实测
		CapBaseQi:       2000,
		CapBaseShen:     210,
		CapBaseNei:      1,

		// 升级阈值缩放：100 = 文档 46 原式（(级+1)³×系数）。官服 21:25 样本反推 ≈16，
		// 但只有一个升级点，默认先不动，见文档 65 §4。
		LearnNeedPct: 100,
		NeedTableOn:  false,

		// 修炼内功（文档 64）：只复刻官服回包，不凭空给收益（样本四项状态未变）。
		NeigongReply:   "official",
		NeigongGain:    0,
		NeigongNeiCost: 0,

		// 主动进战斗（文档 55 §4/§8）：默认值对应样本①「2 只黃狗」的单只基线，
		// 想复现 7 只白羊就把 spawn_count=7、spawn_mob_id=40079。
		BattleEnabled:      true,
		SpawnTableOn:       true,
		PreferSceneEIDs:    true,
		SpawnAuthorityMaps: "12994-13078,13083-13099,2654,2801,4000",
		BattleHandleBase:   1,
		BattleOpenDD:       true, // 对齐官服 0xDD 14B 开战帧
		SpawnMobID:         40011,
		SpawnCount:         1,
		EIDBase:            100000000,
		EIDStep:            100000,
		NeiPerBatch:        1,
		EnemyAckHP:         100,
		EnemyHitsToKill:    2,
		DamageModel:        "diff", // 实测锚定：MOB 攻防 + 下限 1 + ±10%
		PlayerAtk:          14,     // 打防 2 的怪掉 12~15，反推总攻 14
		PlayerDef:          1,      // 怪攻 2 → 掉 1，反推防御 ≥1 且被下限吃住
		PlayerHitRate:      62,     // 45 次上报 / 28 次掉血 = 62.2%
		DamageJitterPct:    25,     // 正向上限：12→12..15，1→恒 1

		// 17173 公式（classic）：默认参数。比值型为主，ratioScale 把
		// 「攻击总值/防御总值」的比值压到气血尺度（原文例子 680000/1000=680）。
		ClassicVariant:   classicRatio,
		ClassicCoefScale: 0.001, // 表值 200 → 0.2（原文寂灭爪 0.383 的量级）
		// 真实量级：玩家攻总值≈204（T=10,W=0.2），怪防总值≈3（T=200,F由MOB防反推），
		// 比值≈67；ratioScale=0.2 → 13 点，落在官服实测每击 12~15 区间。
		ClassicRatioScale:       0.2,
		ClassicDiffScale:        1,
		ClassicMinDamage:        1,
		ClassicMaxDamage:        0, // 0 = 不限
		ClassicDefaultBaseSkill: 10,
		ClassicDefaultArmor:     0,

		BattleHpBroadcast:   true,
		KillReportTypes:     nil, // 默认空：0xDF 已确认是「攻击光影开始」，不结算
		SettleOnHPZero:      false,
		BattleMotionEnabled: false,
		BattleGridMask:      -1,
		BattleGridRectClamp: false,
	}
}

var cfg = defaultServerConfig()

// pickupAllowed 判断某物品是否允许自动捡。
func (c serverConfig) pickupAllowed(itemID uint32) bool {
	switch c.PickupMode {
	case pickupBlack:
		return !c.PickupItems[itemID]
	case pickupWhite:
		return c.PickupItems[itemID]
	default:
		return true
	}
}

// gbk 键名（私服 config.ini 的原始字节，GBK 编码）。
var gbkHitMultiplier = []byte{0xB4, 0xF2, 0xB5, 0xE3, 0xB1, 0xB6, 0xCA, 0xFD} // 打点倍数

// loadServerConfig 依次尝试候选路径，读到第一个存在的文件即用，其余忽略。
// 返回实际使用的路径（空串表示全部走默认值）。
func loadServerConfig(cands []string) string {
	for _, p := range cands {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		cfg = defaultServerConfig()
		applyConfig(data)
		cfg.Source = p
		return p
	}
	cfg = defaultServerConfig()
	return ""
}

// configCandidates 返回配置文件的候选路径（按优先级）。
func configCandidates(extra string) []string {
	var out []string
	if extra != "" {
		out = append(out, extra)
	}
	if exe, err := os.Executable(); err == nil {
		out = append(out, filepath.Join(filepath.Dir(exe), "config", "config.ini"))
	}
	out = append(out,
		filepath.Join("cmd", "jyserver", "config", "config.ini"),
		filepath.Join("config", "config.ini"),
	)
	return out
}

// applyConfig 解析 INI 文本并覆盖 cfg 的对应项。
//
// 支持的最小语法：`[段]`、`键=值`、`;`/`#` 注释。值两端的空白被裁掉。
// 段名与键名都按小写比较；GBK 的「打点倍数」用字节比对。
func applyConfig(data []byte) {
	section := ""
	for _, raw := range bytes.Split(data, []byte("\n")) {
		line := bytes.TrimSpace(raw)
		if len(line) == 0 || line[0] == ';' || line[0] == '#' {
			continue
		}
		if line[0] == '[' {
			end := bytes.IndexByte(line, ']')
			if end > 1 {
				section = strings.ToLower(strings.TrimSpace(string(line[1:end])))
			}
			continue
		}
		eq := bytes.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		key := bytes.TrimSpace(line[:eq])
		val := strings.TrimSpace(string(line[eq+1:]))

		switch {
		case strings.EqualFold(string(key), "game_port"):
			if n, err := strconv.Atoi(val); err == nil && n > 0 && n < 65536 {
				cfg.GamePort = n
			}
		case strings.EqualFold(string(key), "web_enabled"):
			cfg.WebEnabled = truthy(val)
		case strings.EqualFold(string(key), "web_port"):
			if n, err := strconv.Atoi(val); err == nil && n > 0 && n < 65536 {
				cfg.WebPort = n
			}
		case strings.EqualFold(string(key), "web_bind"):
			if val != "" {
				cfg.WebBind = val
			}
		case strings.EqualFold(string(key), "session_key"):
			// 十六进制，例如 session_key=7D。0 或不写 = 自动识别。
			v := strings.TrimSpace(val)
			v = strings.TrimPrefix(strings.TrimPrefix(v, "0x"), "0X")
			if n, err := strconv.ParseUint(v, 16, 8); err == nil {
				cfg.SessionKey = byte(n)
			}
		case strings.EqualFold(string(key), "log_level"):
			// 无效值保持默认，别因为写错一个字就让日志全开或全关。
			if lv, ok := parseLogLevel(val); ok {
				cfg.LogLevel = lv.String()
			}
		case bytes.Equal(key, gbkHitMultiplier) || strings.EqualFold(string(key), "hit_multiplier"):
			if n, err := strconv.Atoi(val); err == nil && n > 0 {
				cfg.HitMultiplier = n
			}
		case strings.EqualFold(string(key), "gate_ratio"):
			if f, err := strconv.ParseFloat(val, 64); err == nil && f >= 0 {
				cfg.GateRatio = f
			}
		case strings.EqualFold(string(key), "default_mob"):
			if n, err := strconv.ParseUint(val, 10, 32); err == nil {
				cfg.DefaultMobID = uint32(n)
			}
		case strings.EqualFold(string(key), "enabled"):
			cfg.AutoPickup = truthy(val)
		case strings.EqualFold(string(key), "silent"):
			cfg.PickupSilent = truthy(val)
		case strings.EqualFold(string(key), "filter_mode"):
			switch strings.ToLower(val) {
			case "black", "黑名单":
				cfg.PickupMode = pickupBlack
			case "white", "白名单":
				cfg.PickupMode = pickupWhite
			default:
				cfg.PickupMode = pickupAll
			}
		case strings.EqualFold(string(key), "filter_items"):
			cfg.PickupItems = parseItemSet(val)
		case strings.EqualFold(string(key), "tick_seconds"):
			if n, ok := parseNonNeg(val); ok {
				cfg.TickSeconds = n
			}
		case strings.EqualFold(string(key), "jing_regen"):
			if n, ok := parseNonNeg(val); ok {
				cfg.JingRegen = n
			}
		case strings.EqualFold(string(key), "qi_regen"):
			if n, ok := parseNonNeg(val); ok {
				cfg.QiRegen = n
			}
		case strings.EqualFold(string(key), "shen_regen"):
			if n, ok := parseNonNeg(val); ok {
				cfg.ShenRegen = n
			}
		case strings.EqualFold(string(key), "nei_regen"):
			if n, ok := parseNonNeg(val); ok {
				cfg.NeiRegen = n
			}
		case strings.EqualFold(string(key), "food_drain"):
			if n, ok := parseNonNeg(val); ok {
				cfg.FoodDrain = n
			}
		case strings.EqualFold(string(key), "water_drain"):
			if n, ok := parseNonNeg(val); ok {
				cfg.WaterDrain = n
			}
		case strings.EqualFold(string(key), "food_attr_id"):
			if n, ok := parseNonNeg(val); ok {
				cfg.FoodAttrID = byte(n)
			}
		case strings.EqualFold(string(key), "water_attr_id"):
			if n, ok := parseNonNeg(val); ok {
				cfg.WaterAttrID = byte(n)
			}
		case strings.EqualFold(string(key), "rest_enabled"):
			cfg.RestEnabled = truthy(val)
		case strings.EqualFold(string(key), "rest_fee"):
			if n, ok := parseNonNeg(val); ok {
				cfg.RestFee = n
			}
		case strings.EqualFold(string(key), "item_use_check"):
			cfg.ItemUseCheck = truthy(val)
		case strings.EqualFold(string(key), "item_refresh_1b"):
			cfg.ItemRefresh1B = truthy(val)
		case strings.EqualFold(string(key), "shop_sell_list_1b"):
			cfg.ShopSellList1B = truthy(val)
		case strings.EqualFold(string(key), "start_jing"):
			if n, ok := parseNonNeg(val); ok {
				cfg.StartJing = n
			}
		case strings.EqualFold(string(key), "start_qi"):
			if n, ok := parseNonNeg(val); ok {
				cfg.StartQi = n
			}
		case strings.EqualFold(string(key), "start_shen"):
			if n, ok := parseNonNeg(val); ok {
				cfg.StartShen = n
			}
		case strings.EqualFold(string(key), "cost_move_jing"):
			if n, ok := parseNonNeg(val); ok {
				cfg.CostMoveJing = n
			}
		case strings.EqualFold(string(key), "cost_minigame_jing"):
			if n, ok := parseNonNeg(val); ok {
				cfg.CostMiniGameJing = n
			}
		case strings.EqualFold(string(key), "cost_learn_jing"):
			if n, ok := parseNonNeg(val); ok {
				cfg.CostLearnJing = n
			}
		case strings.EqualFold(string(key), "cost_learn_shen"):
			if n, ok := parseNonNeg(val); ok {
				cfg.CostLearnShen = n
			}
		case strings.EqualFold(string(key), "learn_jing_model"):
			switch strings.ToLower(strings.TrimSpace(string(val))) {
			case "formula":
				cfg.LearnJingModel = "formula"
			default:
				cfg.LearnJingModel = "fixed"
			}
		case strings.EqualFold(string(key), "learn_jing_k"):
			if n, ok := parseNonNeg(val); ok {
				cfg.LearnJingK = n
			}
		case strings.EqualFold(string(key), "learn_need_pct"):
			if n, ok := parseNonNeg(val); ok && n > 0 {
				cfg.LearnNeedPct = n
			}
		case strings.EqualFold(string(key), "need_table"):
			cfg.NeedTableOn = truthy(val)
		case strings.EqualFold(string(key), "neigong_reply"):
			switch strings.ToLower(strings.TrimSpace(string(val))) {
			case "0", "off", "false", "no", "none":
				cfg.NeigongReply = "off"
			default:
				cfg.NeigongReply = "official"
			}
		case strings.EqualFold(string(key), "neigong_gain"):
			if n, ok := parseNonNeg(val); ok {
				cfg.NeigongGain = n
			}
		case strings.EqualFold(string(key), "neigong_nei_cost"):
			if n, ok := parseNonNeg(val); ok {
				cfg.NeigongNeiCost = n
			}
		case strings.EqualFold(string(key), "cost_attack_jing"):
			if n, ok := parseNonNeg(val); ok {
				cfg.CostAttackJing = n
			}
		case strings.EqualFold(string(key), "cost_attack_qi"):
			if n, ok := parseNonNeg(val); ok {
				cfg.CostAttackQi = n
			}
		case strings.EqualFold(string(key), "cost_attack_shen"):
			if n, ok := parseNonNeg(val); ok {
				cfg.CostAttackShen = n
			}
		case strings.EqualFold(string(key), "equip_reply_mode"):
			switch strings.ToLower(strings.TrimSpace(val)) {
			case "none":
				cfg.EquipReplyMode = "none"
			default:
				cfg.EquipReplyMode = "6e" // 定案实现
			}
		case strings.EqualFold(string(key), "equip_login_resend"):
			switch strings.ToLower(strings.TrimSpace(val)) {
			case "0", "off", "false", "no":
				cfg.EquipLoginResend = false
			default:
				cfg.EquipLoginResend = true
			}
		case strings.EqualFold(string(key), "trade_enabled"):
			cfg.TradeEnabled = truthy(val)
		case strings.EqualFold(string(key), "trade_send_item_frames"):
			cfg.TradeSendItemFrames = truthy(val)
		case strings.EqualFold(string(key), "recycle_enabled"):
			cfg.RecycleEnabled = truthy(val)
		case strings.EqualFold(string(key), "trade_skill_exp_mul"):
			if n, ok := parseNonNeg(val); ok {
				cfg.TradeSkillExpMul = n
			}
		case strings.EqualFold(string(key), "trade_skill_need_base"):
			if n, ok := parseNonNeg(val); ok && n > 0 {
				cfg.TradeSkillNeedBase = n
			}
		case strings.EqualFold(string(key), "trade_skill_max_level"):
			if n, ok := parseNonNeg(val); ok && n > 0 {
				cfg.TradeSkillMaxLevel = n
			}
		case strings.EqualFold(string(key), "farm_enabled"):
			cfg.FarmEnabled = truthy(val)
		case strings.EqualFold(string(key), "farm_skill_exp_mul"):
			if n, ok := parseNonNeg(val); ok {
				cfg.FarmSkillExpMul = n
			}
		case strings.EqualFold(string(key), "farm_skill_need_base"):
			if n, ok := parseNonNeg(val); ok && n > 0 {
				cfg.FarmSkillNeedBase = n
			}
		case strings.EqualFold(string(key), "farm_rate_cap"):
			if n, ok := parseNonNeg(val); ok && n <= 100 {
				cfg.FarmRateCap = n
			}
		case strings.EqualFold(string(key), "farm_rate_level_per_level"):
			if n, ok := parseNonNeg(val); ok && n > 0 {
				cfg.FarmRateLevelPerLevel = n
			}
		case strings.EqualFold(string(key), "collect_enabled"):
			cfg.CollectEnabled = truthy(val)
		case strings.EqualFold(string(key), "collect_skill_exp_mul"):
			if n, ok := parseNonNeg(val); ok {
				cfg.CollectSkillExpMul = n
			}
		case strings.EqualFold(string(key), "collect_skill_need_base"):
			if n, ok := parseNonNeg(val); ok && n > 0 {
				cfg.CollectSkillNeedBase = n
			}
		case strings.EqualFold(string(key), "collect_min_gap"):
			if n, ok := parseNonNeg(val); ok && n > 0 {
				cfg.CollectMinGap = n
			}
		case strings.EqualFold(string(key), "synth_enabled"):
			cfg.SynthEnabled = truthy(val)
		case strings.EqualFold(string(key), "learn_cap_sync"):
			switch strings.ToLower(strings.TrimSpace(val)) {
			case "0", "off", "false", "no":
				cfg.LearnCapSync = "off"
			case "absolute", "abs":
				cfg.LearnCapSync = "absolute"
			default:
				cfg.LearnCapSync = "relative"
			}
		case strings.EqualFold(string(key), "learn_cap_skill"):
			if n, ok := parseNonNeg(val); ok {
				cfg.LearnCapSkill = n
			}
		case strings.EqualFold(string(key), "cap_per_level_jing"):
			if n, ok := parseNonNeg(val); ok {
				cfg.CapPerLevelJing = n
			}
		case strings.EqualFold(string(key), "cap_per_level_qi"):
			if n, ok := parseNonNeg(val); ok {
				cfg.CapPerLevelQi = n
			}
		case strings.EqualFold(string(key), "cap_per_level_shen"):
			if n, ok := parseNonNeg(val); ok {
				cfg.CapPerLevelShen = n
			}
		case strings.EqualFold(string(key), "cap_per_level_nei"):
			if n, ok := parseNonNeg(val); ok {
				cfg.CapPerLevelNei = n
			}
		case strings.EqualFold(string(key), "cap_base_jing"):
			if n, ok := parseNonNeg(val); ok {
				cfg.CapBaseJing = n
			}
		case strings.EqualFold(string(key), "cap_base_qi"):
			if n, ok := parseNonNeg(val); ok {
				cfg.CapBaseQi = n
			}
		case strings.EqualFold(string(key), "cap_base_shen"):
			if n, ok := parseNonNeg(val); ok {
				cfg.CapBaseShen = n
			}
		case strings.EqualFold(string(key), "cap_base_nei"):
			if n, ok := parseNonNeg(val); ok {
				cfg.CapBaseNei = n
			}
		case strings.EqualFold(string(key), "battle_enabled"):
			cfg.BattleEnabled = truthy(val)
		case strings.EqualFold(string(key), "spawn_table"):
			cfg.SpawnTableOn = truthy(val)
		case strings.EqualFold(string(key), "prefer_scene_eids"):
			cfg.PreferSceneEIDs = truthy(val)
		case strings.EqualFold(string(key), "spawn_authority_maps"):
			cfg.SpawnAuthorityMaps = val
		case strings.EqualFold(string(key), "battle_handle_base"):
			if n, err := strconv.ParseUint(val, 0, 16); err == nil {
				cfg.BattleHandleBase = uint16(n)
			}
		case strings.EqualFold(string(key), "battle_open_dd"):
			cfg.BattleOpenDD = truthy(val)
		case strings.EqualFold(string(key), "spawn_mob_id"):
			if n, err := strconv.ParseUint(val, 10, 32); err == nil {
				cfg.SpawnMobID = uint32(n)
			}
		case strings.EqualFold(string(key), "spawn_count"):
			if n, ok := parseNonNeg(val); ok {
				cfg.SpawnCount = n
			}
		case strings.EqualFold(string(key), "eid_base"):
			if n, err := strconv.ParseUint(val, 10, 32); err == nil {
				cfg.EIDBase = uint32(n)
			}
		case strings.EqualFold(string(key), "eid_step"):
			if n, err := strconv.ParseUint(val, 10, 32); err == nil {
				cfg.EIDStep = uint32(n)
			}
		case strings.EqualFold(string(key), "nei_per_batch"):
			if n, ok := parseNonNeg(val); ok {
				cfg.NeiPerBatch = n
			}
		case strings.EqualFold(string(key), "enemy_ack_hp"):
			if n, ok := parseNonNeg(val); ok {
				cfg.EnemyAckHP = n
			}
		case strings.EqualFold(string(key), "enemy_hits_to_kill"):
			if n, ok := parseNonNeg(val); ok {
				cfg.EnemyHitsToKill = n
			}
		case strings.EqualFold(string(key), "damage_model"):
			// diff = 差值型（默认）；divide = 旧等分模型；classic = 17173 攻防公式。
			switch strings.ToLower(strings.TrimSpace(val)) {
			case "diff", "difference":
				cfg.DamageModel = "diff"
			case "divide":
				cfg.DamageModel = "divide"
			case "classic":
				cfg.DamageModel = classicModel
			}
		case strings.EqualFold(string(key), "classic_variant"):
			switch strings.ToLower(strings.TrimSpace(val)) {
			case classicRatio:
				cfg.ClassicVariant = classicRatio
			case classicDiff:
				cfg.ClassicVariant = classicDiff
			}
		case strings.EqualFold(string(key), "classic_coef_scale"):
			if f, err := strconv.ParseFloat(val, 64); err == nil && f > 0 {
				cfg.ClassicCoefScale = f
			}
		case strings.EqualFold(string(key), "classic_ratio_scale"):
			if f, err := strconv.ParseFloat(val, 64); err == nil && f > 0 {
				cfg.ClassicRatioScale = f
			}
		case strings.EqualFold(string(key), "classic_diff_scale"):
			if f, err := strconv.ParseFloat(val, 64); err == nil && f > 0 {
				cfg.ClassicDiffScale = f
			}
		case strings.EqualFold(string(key), "classic_min_damage"):
			if n, ok := parseNonNeg(val); ok {
				cfg.ClassicMinDamage = int32(n)
			}
		case strings.EqualFold(string(key), "classic_max_damage"):
			if n, ok := parseNonNeg(val); ok {
				cfg.ClassicMaxDamage = int32(n)
			}
		case strings.EqualFold(string(key), "classic_atk_skill_level"):
			if f, err := strconv.ParseFloat(val, 64); err == nil && f >= 0 {
				cfg.ClassicAtkSkillLevel = f
			}
		case strings.EqualFold(string(key), "classic_atk_coef"):
			if f, err := strconv.ParseFloat(val, 64); err == nil && f >= 0 {
				cfg.ClassicAtkCoef = f
			}
		case strings.EqualFold(string(key), "classic_base_skill"):
			if f, err := strconv.ParseFloat(val, 64); err == nil && f >= 0 {
				cfg.ClassicBaseSkill = f
			}
		case strings.EqualFold(string(key), "classic_basic_inner"):
			if f, err := strconv.ParseFloat(val, 64); err == nil && f >= 0 {
				cfg.ClassicBasicInner = f
			}
		case strings.EqualFold(string(key), "classic_weapon_atk"):
			if f, err := strconv.ParseFloat(val, 64); err == nil && f >= 0 {
				cfg.ClassicWeaponAtk = f
			}
		case strings.EqualFold(string(key), "classic_combat"):
			if f, err := strconv.ParseFloat(val, 64); err == nil && f >= 0 {
				cfg.ClassicCombat = f
			}
		case strings.EqualFold(string(key), "classic_state_mul"):
			if f, err := strconv.ParseFloat(val, 64); err == nil && f > 0 {
				cfg.ClassicStateMul = f
			}
		case strings.EqualFold(string(key), "classic_def_skill_level"):
			if f, err := strconv.ParseFloat(val, 64); err == nil && f >= 0 {
				cfg.ClassicDefSkillLevel = f
			}
		case strings.EqualFold(string(key), "classic_def_coef"):
			if f, err := strconv.ParseFloat(val, 64); err == nil && f >= 0 {
				cfg.ClassicDefCoef = f
			}
		case strings.EqualFold(string(key), "classic_block_skill"):
			if f, err := strconv.ParseFloat(val, 64); err == nil && f >= 0 {
				cfg.ClassicBlockSkill = f
			}
		case strings.EqualFold(string(key), "classic_armor_def"):
			if f, err := strconv.ParseFloat(val, 64); err == nil && f >= 0 {
				cfg.ClassicArmorDef = f
			}
		case strings.EqualFold(string(key), "classic_default_base_skill"):
			if f, err := strconv.ParseFloat(val, 64); err == nil && f >= 0 {
				cfg.ClassicDefaultBaseSkill = f
			}
		case strings.EqualFold(string(key), "classic_default_armor"):
			if f, err := strconv.ParseFloat(val, 64); err == nil && f >= 0 {
				cfg.ClassicDefaultArmor = f
			}
		case strings.EqualFold(string(key), "player_atk"):
			if n, err := strconv.Atoi(val); err == nil && n >= 0 {
				cfg.PlayerAtk = int32(n)
			}
		case strings.EqualFold(string(key), "player_def"):
			if n, err := strconv.Atoi(val); err == nil && n >= 0 {
				cfg.PlayerDef = int32(n)
			}
		case strings.EqualFold(string(key), "player_hit_rate"):
			if n, ok := parseNonNeg(val); ok {
				if n > 100 {
					n = 100
				}
				cfg.PlayerHitRate = n
			}
		case strings.EqualFold(string(key), "damage_jitter_pct"):
			if n, ok := parseNonNeg(val); ok {
				if n > 100 {
					n = 100
				}
				cfg.DamageJitterPct = n
			}
		case strings.EqualFold(string(key), "battle_hp_broadcast"):
			// 1 = 扣血后发 0xEF 广播新气血（默认）；0 = 只扣血不广播（调试）。
			cfg.BattleHpBroadcast = truthy(val)
		case strings.EqualFold(string(key), "kill_report_types"):
			// 逗号分隔的十六进制 type，例如 "0x13,0x17"。写空/非法则保留默认。
			var out []byte
			for _, part := range strings.Split(string(val), ",") {
				p := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(part), "0x"), "0X"))
				if p == "" {
					continue
				}
				if n, err := strconv.ParseUint(p, 16, 8); err == nil {
					out = append(out, byte(n))
				}
			}
			if len(out) > 0 {
				cfg.KillReportTypes = out
			}
		case strings.EqualFold(string(key), "settle_on_hp_zero"):
			cfg.SettleOnHPZero = truthy(val)
		case strings.EqualFold(string(key), "battle_motion_enabled"):
			cfg.BattleMotionEnabled = truthy(val)
		case strings.EqualFold(string(key), "battle_grid_mask"):
			// -1 = 公式（默认）；-2 = 强制矩形反推；0..255 = 固定掩码；其余值保留默认。
			if n, err := strconv.Atoi(string(val)); err == nil && n >= -2 && n <= 255 {
				cfg.BattleGridMask = n
			}
		case strings.EqualFold(string(key), "battle_grid_rect_clamp"):
			// 1 = 把 ack 格坐标钳进本场 0xD9 矩形。默认 0：官服真值会越出该包围盒。
			cfg.BattleGridRectClamp = truthy(val)
		}
		_ = section // 段名只用于可读性，键名已足够唯一
	}
}

// parseNonNeg 解析非负整数；负值/非数字一律视为「没写」，保留默认。
func parseNonNeg(s string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

// isSpawnAuthorityMap 判断地图是否「服务端权威」（练功洞/动物图）。
// 这类图的怪完全由刷怪表决定，忽略 0xDA 上报的场景怪 eid。
// 配置格式：`12994-13078,13083-13099,2654,2801,4000`（区间含端点，支持单项）。
func isSpawnAuthorityMap(mapID uint16) bool {
	if mapID == 0 {
		return false
	}
	for _, part := range strings.Split(cfg.SpawnAuthorityMaps, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if strings.Contains(part, "-") {
			ab := strings.SplitN(part, "-", 2)
			lo, e1 := strconv.Atoi(strings.TrimSpace(ab[0]))
			hi, e2 := strconv.Atoi(strings.TrimSpace(ab[1]))
			if e1 == nil && e2 == nil && mapID >= uint16(lo) && mapID <= uint16(hi) {
				return true
			}
		} else if n, err := strconv.Atoi(part); err == nil && int(mapID) == n {
			return true
		}
	}
	return false
}

// truthy 解析布尔值：1/true/yes/on/开 都算真。
func truthy(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on", "y", "开", "启用":
		return true
	}
	return false
}

// parseItemSet 解析逗号/空格分隔的 itemID 列表。
func parseItemSet(s string) map[uint32]bool {
	out := map[uint32]bool{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '|'
	}) {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		n, err := strconv.ParseUint(f, 10, 32)
		if err != nil {
			continue
		}
		out[uint32(n)] = true
	}
	return out
}

// describeConfig 返回一行可读摘要，启动时打日志用。
func describeConfig() string {
	src := cfg.Source
	if src == "" {
		src = "（无配置文件，用内置默认）"
	}
	items := make([]string, 0, len(cfg.PickupItems))
	for id := range cfg.PickupItems {
		items = append(items, strconv.FormatUint(uint64(id), 10))
	}
	return fmt.Sprintf("日志 %s / 伤害公式 绝对伤害(普攻加算 P×0.44 / 特技乘算 P×0.44×W×gL×gC / 压制封顶1 / 劣势R^0.2) / 打点倍数 %d / 门槛比 %.4f / 自动拾取 %v（%s，%d 项过滤，静默 %v）/ 默认怪 %d"+
		" / 状态tick %ds（精+%d 气+%d 神+%d 内+%d，饱食-%d 饮水-%d） / 住店 %v %d两 / 吃药校验 %v"+
		" / 初始精气神 %d/%d/%d（0=满） / 操作扣精 移%d 小游戏%d 消%d神%d（%s） 攻%d/%d/%d / 灯笼回包 %s / 登录回填 %v"+
		" / 消点上限 %s（武功%d，每级 +%d/+%d/+%d/+%d，阈值 %d%% 实测表 %v）"+
		" / 修炼内功 %s（每次 +%d 熟练度，-%d 内力）"+
		" / 主动进战斗 %v（刷怪表 %v，场景eid优先 %v，默认怪 %d ×%d，eid %d+槽×%d，每批内力 -%d，位置广播 %v，格坐标 %s，敌人受击 hp %d/%d击） / 来源 %s",
		cfg.LogLevel, cfg.HitMultiplier, cfg.GateRatio, cfg.AutoPickup, cfg.PickupMode,
		len(items), cfg.PickupSilent, cfg.DefaultMobID,
		cfg.TickSeconds, cfg.JingRegen, cfg.QiRegen, cfg.ShenRegen, cfg.NeiRegen,
		cfg.FoodDrain, cfg.WaterDrain, cfg.RestEnabled, cfg.RestFee, cfg.ItemUseCheck,
		cfg.StartJing, cfg.StartQi, cfg.StartShen,
		cfg.CostMoveJing, cfg.CostMiniGameJing, cfg.CostLearnJing, cfg.CostLearnShen, learnJingText(),
		cfg.CostAttackJing, cfg.CostAttackQi, cfg.CostAttackShen,
		cfg.EquipReplyMode, cfg.EquipLoginResend,
		cfg.LearnCapSync, cfg.LearnCapSkill,
		cfg.CapPerLevelJing, cfg.CapPerLevelQi, cfg.CapPerLevelShen, cfg.CapPerLevelNei,
		cfg.LearnNeedPct, cfg.NeedTableOn,
		cfg.NeigongReply, cfg.NeigongGain, cfg.NeigongNeiCost,
		cfg.BattleEnabled, cfg.SpawnTableOn, cfg.PreferSceneEIDs,
		cfg.SpawnMobID, cfg.SpawnCount, cfg.EIDBase, cfg.EIDStep, cfg.NeiPerBatch,
		cfg.BattleMotionEnabled, gridText(cfg.BattleGridMask),
		cfg.EnemyAckHP, cfg.EnemyHitsToKill,
		src)
}

// gridText 把 0xD4 格坐标还原方案格式化成启动摘要里的可读文本。
func gridText(mask int) string {
	if mask < 0 {
		return "xor 公式(userid+arandseed+6)%50"
	}
	return fmt.Sprintf("xor 固定 %d", mask)
}
