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
	HitMultiplier int             // 打点倍数：单杀实战 = 60 × 倍数（文档 43 §十二）
	GateRatio     float64         // 收益门槛：怪实战 / 玩家实战 低于此值 → 无经验三件套
	AutoPickup    bool            // 上线即开自动拾取
	PickupMode    pickupMode      // 过滤模式
	PickupItems   map[uint32]bool // 过滤物品集合
	PickupSilent  bool            // true 时不刷「VIP自動撿寶﹗」
	DefaultMobID  uint32          // 战斗默认怪：服务端尚未刷怪时的临时 mob 来源
	Source        string          // 实际读到的配置文件；空串表示全部走默认值

	// 战斗消耗与状态恢复（文档 48）
	JingPerKill    int  // 每杀一只扣多少「精」
	TickSeconds    int  // 状态定时器间隔（秒），0 = 关闭
	JingRegen      int  // 每拍回多少精（饱食 > 0 时）
	QiRegen        int  // 每拍回多少气
	ShenRegen      int  // 每拍回多少神
	NeiRegen       int  // 每拍回多少内力
	FoodDrain      int  // 每拍扣多少饱食
	WaterDrain     int  // 每拍扣多少饮水
	StarveJingLoss int  // 饱食为 0 时每拍掉多少精
	FoodAttrID     byte // 饱食的 0x7B attr id（文档 49 实测 0x34；0 = 不下发）
	WaterAttrID    byte // 饮水的 0x7B attr id（文档 49 实测 0x36；0 = 不下发）
	RestEnabled    bool // 客栈休息是否开启
	RestFee        int  // 住店费用（两）
	ItemUseCheck   bool // 吃药是否校验背包数量

	// 客户端操作扣精（文档 48/49）：客户端本地扣精不上报，服务端必须自己记账，
	// 否则精永远是满的，任何恢复药都看不出效果。
	// 具体哪些操作扣、扣多少尚未实测，所以**默认值全是 0 = 不扣**，
	// 只把入口预留好；实测后填 config.ini 即可，不用改代码。
	StartJing, StartQi, StartShen int // 新角色登录时的当前值（0 = 用上限；调试用）
	CostMoveJing                  int // 每次 0x06 移动报点扣精
	CostLearnJing                 int // 每次 0x5E 消点扣精
	CostAttackJing                int // 每次 0xD8 攻击上报扣精
	CostAttackQi                  int // 同上，扣气
	CostAttackShen                int // 同上，扣神

	// 武功灯笼 0x61（文档 51）：真服实测确认帧 = S→C 0x6E + 上行 3 字节原样回声。
	// 6e   = 定案实现（默认）；none = 只落库不回包；echo = 旧实验回 0x61（已证伪）。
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

	// 主动进战斗 / 战斗场景 / 怪物生成（文档 55 §8，三份真服抓包定案）
	BattleEnabled bool   // 总开关：关掉则 0x6F 恢复旧「一律换图」行为、战斗 handler 全部空转
	SpawnTableOn  bool   // 刷怪表开关：按 data/刷怪表.csv 的 (地图,点号) 选怪；关掉回落到 spawn_mob_id
	SpawnMobID    uint32 // 0x30 头 eid=0（对话式切磋）时生成的怪种；40011 黃狗 / 40079 白羊
	SpawnCount    int    // 敌方名册 N（实测 1 / 2 / 7）
	EIDBase       uint32 // 怪 eid 基数，实测 100000000
	EIDStep       uint32 // 槽位步进，实测 100000（eid = base + slot×step + mob_id）
	NeiPerBatch   int    // 每批结算扣多少当前内力（实测 428→427→426，逐批 −1）
	// 2026-11-30 22:18 真服击杀样本：C→S 0xD8 的回包对象按「攻击者句柄最高字节」分阵营。
	// 我方攻击敌人时回 01 + <敌人eid> + EnemyAckHP（活）/ 0（死），
	// 旧实现一律回玩家 eid，客户端把玩家的每次攻击都算成「玩家受击」，敌人血条不动。
	EnemyAckHP      int // 敌人受击 ack 的第三个 u32；真服 黃狗 D/E 两场都是 100
	EnemyHitsToKill int // 本场第 N 次敌人受击回 0（死亡信号）；0 = 不模拟死亡，恒回 EnemyAckHP
	// 2026-11-30 §12：仅控制「≥3 只怪时是否复刻样本③的额外 0xD4 位置帧」。
	// 真服单/双怪场严格 1:1，故默认关闭；0xD4 格坐标映射属 bug 修复，恒定启用。
	BattleMotionEnabled bool
	// 2026-11-30 §14：本场 0xD4 格坐标 XOR 掩码。-1 = auto（按 0xD9 合法矩形
	// 从第一条请求反推并缓存），0..255 = 手动固定（精确复刻某场真服：
	// 样本①18 / 样本②6 / 样本③28 / 11-30 单怪 44）。
	BattleGridMask int
}

// defaultServerConfig 是官方/私服现状对应的默认值。
func defaultServerConfig() serverConfig {
	return serverConfig{
		HitMultiplier: 10,   // 私服 config.ini 现值，必须与实测 600 = 60×10 对齐
		GateRatio:     0.05, // 观测边界 0.0041(零) ~ 0.682(满额) 之间，待实测校准
		AutoPickup:    false,
		PickupMode:    pickupAll,
		PickupItems:   map[uint32]bool{},

		JingPerKill:    5,
		TickSeconds:    15,
		JingRegen:      5,
		QiRegen:        2,
		ShenRegen:      1,
		NeiRegen:       1,
		FoodDrain:      1,
		WaterDrain:     1,
		StarveJingLoss: 2,
		FoodAttrID:     0x34, // 抓包钉死：过夜回包 34 01 64 …= 饱食 100
		WaterAttrID:    0x36, // 抓包钉死：过夜回包 36 01 64 …= 饮水 100
		RestEnabled:    true,
		RestFee:        10,
		ItemUseCheck:   false,
		// 扣精规则未实测 → 默认 0，行为与之前完全一致（不猜数值）。
		EquipReplyMode:   "6e", // 真服实测：0x61 后回 0x6E + 上行 3 字节回声
		EquipLoginResend: true, // 登录逐槽补发装备表（真服靠 0x1E，Go 服走 0x6E）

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

		// 主动进战斗（文档 55 §4/§8）：默认值对应样本①「2 只黃狗」的单只基线，
		// 想复现 7 只白羊就把 spawn_count=7、spawn_mob_id=40079。
		BattleEnabled:       true,
		SpawnTableOn:        true,
		SpawnMobID:          40011,
		SpawnCount:          1,
		EIDBase:             100000000,
		EIDStep:             100000,
		NeiPerBatch:         1,
		EnemyAckHP:          100,
		EnemyHitsToKill:     2,
		BattleMotionEnabled: false,
		BattleGridMask:      -1,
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
		case strings.EqualFold(string(key), "jing_per_kill"):
			if n, ok := parseNonNeg(val); ok {
				cfg.JingPerKill = n
			}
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
		case strings.EqualFold(string(key), "starve_jing_loss"):
			if n, ok := parseNonNeg(val); ok {
				cfg.StarveJingLoss = n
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
		case strings.EqualFold(string(key), "cost_learn_jing"):
			if n, ok := parseNonNeg(val); ok {
				cfg.CostLearnJing = n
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
			case "echo":
				cfg.EquipReplyMode = "echo" // 旧实验：回 0x61，真服实测已证伪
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
		case strings.EqualFold(string(key), "battle_motion_enabled"):
			cfg.BattleMotionEnabled = truthy(val)
		case strings.EqualFold(string(key), "battle_grid_mask"):
			// -1 = auto；0..255 = 固定掩码；其余值保留默认。
			if n, err := strconv.Atoi(string(val)); err == nil && n >= -1 && n <= 255 {
				cfg.BattleGridMask = n
			}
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
	return fmt.Sprintf("打点倍数 %d / 门槛比 %.4f / 自动拾取 %v（%s，%d 项过滤，静默 %v）/ 默认怪 %d"+
		" / 精耗 %d每杀 / 状态tick %ds（精+%d 气+%d 神+%d 内+%d，饱食-%d 饮水-%d） / 住店 %v %d两 / 吃药校验 %v"+
		" / 初始精气神 %d/%d/%d（0=满） / 操作扣精 移%d 消%d 攻%d/%d/%d / 灯笼回包 %s / 登录回填 %v"+
		" / 消点上限 %s（武功%d，每级 +%d/+%d/+%d/+%d）"+
		" / 主动进战斗 %v（刷怪表 %v，默认怪 %d ×%d，eid %d+槽×%d，每批内力 -%d，位置广播 %v，格掩码 %s，敌人受击 hp %d/%d击） / 来源 %s",
		cfg.HitMultiplier, cfg.GateRatio, cfg.AutoPickup, cfg.PickupMode,
		len(items), cfg.PickupSilent, cfg.DefaultMobID,
		cfg.JingPerKill, cfg.TickSeconds, cfg.JingRegen, cfg.QiRegen, cfg.ShenRegen, cfg.NeiRegen,
		cfg.FoodDrain, cfg.WaterDrain, cfg.RestEnabled, cfg.RestFee, cfg.ItemUseCheck,
		cfg.StartJing, cfg.StartQi, cfg.StartShen,
		cfg.CostMoveJing, cfg.CostLearnJing, cfg.CostAttackJing, cfg.CostAttackQi, cfg.CostAttackShen,
		cfg.EquipReplyMode, cfg.EquipLoginResend,
		cfg.LearnCapSync, cfg.LearnCapSkill,
		cfg.CapPerLevelJing, cfg.CapPerLevelQi, cfg.CapPerLevelShen, cfg.CapPerLevelNei,
		cfg.BattleEnabled, cfg.SpawnTableOn, cfg.SpawnMobID, cfg.SpawnCount, cfg.EIDBase, cfg.EIDStep, cfg.NeiPerBatch,
		cfg.BattleMotionEnabled, gridMaskText(cfg.BattleGridMask),
		cfg.EnemyAckHP, cfg.EnemyHitsToKill,
		src)
}

// gridMaskText 把 battle_grid_mask 格式化成启动摘要里的可读文本。
func gridMaskText(mask int) string {
	if mask < 0 {
		return "auto"
	}
	return strconv.Itoa(mask)
}
