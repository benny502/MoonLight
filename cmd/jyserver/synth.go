package main

// 「打铁」「烧炭」「矿类合成」：照搬私服 `合成物品.ecode` 的金属/碳类分支。
//
// 入口是 C→S 0x1B（实测 12 字节）。私服 `窗口1程序集.ecode:8190 合成技能`
// 只把分割后的第 5、6 字节拼成 `发来合成物品` 去比对，也就是 args[0..1]
// 的小端 u16，其余字节一律不解析：
//
//	矿类（槽 05 采矿，不涨熟练度）
//	  3F 03 玄铁矿   44001×3 → 44008      40 03 乌金矿   44002×3 → 44009
//	  41 03 白金矿   44003×3 → 44010      42 03 红石矿   44004×3 → 44011
//	  43 03 紫石矿   44005×3 → 44012      44 03 绿石矿   44006×3 → 44013
//	  45 03 青铜矿   44007×3 → 44014      4E 03 玄冰离火矿 44023×3 → 44024
//
//	打铁（槽 06 打铁，先涨熟练度再判定）
//	  46 03 玄铁        44008×3 → 44015   精几率
//	  47 03 乌金        44009×3 → 44016   福源
//	  48 03 白金        44010×3 → 44017   福源
//	  49 03 红晶铁      44011×3 → 44018   福源
//	  4A 03 紫晶铁      44012×3 → 44019   福源
//	  4B 03 绿晶铁      44013×3 → 44020   福源
//	  4C 03 青铜        44014×3 → 44021   福源
//	  4F 03 玄冰离火晶  44024×3 → 44025   精几率
//	  C6 04 玄冰离火晶钢 44015×5 + 44170×5 + 44025×3 → 61221   精几率
//
//	烧炭（槽 00 伐木，不涨熟练度）
//	  66 03 木炭 44156×3 → 44157   67 03 焦炭 44155×3 → 44158
//	  68 03 黑炭 44154×3 → 44159   69 03 无烟炭 44153×3 → 44160
//	  6A 03 白炭（黄桧）44152×3 → 44161   6B 03 赤炭（红桧）44151×3 → 44168
//	  73 03 千年桃花木炭 44169×3 → 44170   精几率
//
//	铸剑（槽 07 铸剑，先涨熟练度再判定）
//	  02 00 卜刀 44021×1 + 44157×3 → 11002 …共 691 条，明细见 synthRecipes 里的注释分组。
//
//	工匠（槽 01 工匠，先涨熟练度再判定）
//	  01 00 合成木刀 44156×3 + 44157×1 → 11001
//	  A4 00 合成木剑 44156×2 + 44155×1 → 12048 …共 71 条，明细见 synthRecipes 里的注释分组。
//
//	织布（槽 02 织布，先涨熟练度再判定）
//	  A0 03 麻线线轴   44209×3 + 45005×1 → 44314
//	  A1 03 棉线线轴   44210×3 + 45005×1 → 44315
//	  A2 03 羊毛线线轴 44312×3 + 45005×1 → 44316
//	  B4 03 五行草纤维线轴 44230×3 + 45005×1 → 44334
//	  AF 03 棉布       44315×3 → 44329
//	  B0 03 麻布       44314×3 → 44330
//	  B1 03 羊毛布     44316×3 → 44331
//	  B5 03 五行天丝绸缎 44334×3 → 44335
//	  1A 04 格纹地毯   44330×20 + 44018×4 + 44331×1 + 44329×5 → 49510
//	  1B 04 熊皮地毯   44331×3 + 44329×5 + 44330×20 + 44325×5 + 44324×8 → 49511
//
//	厨师（槽 0A 厨师，先涨熟练度再判定）
//	  F0 02 熟牛肉 44267+44102+44104 → 31001 …共 65 条，明细见 synthRecipes 里的注释分组。
//	  与打铁/织布的差别只有一处：私服厨师走 `合成技能得到物品(…,"厨师")`，
//	  该子程序内部同样是 `物品保存` + `0x64`，帧形与 `sendGather64Result` 逐字节相同。
//
//	猎人（槽 04 猎人，先涨熟练度再判定）
//	  A3 03 兔皮 44301×3 → 44317   A4 03 鹿皮 44302×3 → 44318
//	  A5 03 貂皮 44303×3 → 44319   A6 03 鳄鱼皮 44304×3 → 44320
//	  A7 03 蛇皮 44305×3 → 44321   A8 03 狼皮 44306×3 → 44322
//	  A9 03 豹皮 44307×3 → 44323   AA 03 虎皮 44308×3 → 44324
//	  AB 03 熊皮 44309×3 → 44325   AC 03 狐皮 44310×3 → 44326
//	  AD 03 羊皮 44311×3 → 44327   AE 03 牛皮 44313×3 → 44328
//	  B3 03 千年蛇皮 44332×3 → 44333
//
// 帧序（`合成技能` → `合成物品.ecode:84` 起）：
//
//	1. `如果真 (当前神 - 1 > 0)`：当前神 ≥ 2 才执行，扣 1 点神；
//	   本服走 spendVitals，会顺带推一帧 0x7B。
//	2. 任一材料不足：本服不扣神，回一帧 0x64 失败结果让客户端收尾（私服是静默返回且神已扣）。
//	3. 扣材料：服务端记账 + 客户端 0x6B ×N 可见帧（`合成技能删除物品`）。
//	4. 打铁/织布/厨师/猎人类先 `变更技能等级和熟练度`：涨「悟性 × 技能倍数」点，
//	   逐级扣 L²，并连发两条 0x76 刷新等级/熟练度。**失败也涨**（判定在其后）。
//	5. 成功 S→C 0x64 <u16 产物><01><u8 槽><u8 等级><u32 熟练度>
//	   失败 S→C 0x64 <u16 0000><00><u8 槽><u8 等级><u32 熟练度>
//
// 关键点：
//   - 矿类**不涨采矿熟练度**：私服这些分支没有调 `变更技能等级和熟练度`，
//     只把当前采矿等级/熟练度原样回显到 0x64。
//   - 打铁/铸剑/工匠/织布/裁缝/厨师/猎人类**涨本门熟练度**，且涨在判定之前，所以失败也会涨。
//   - 0x64 的槽位字节决定客户端拿哪门技能显示：
//     伐木 00 / 工匠 01 / 织布 02 / 裁缝 03 / 猎人 04 / 采矿 05 / 打铁 06 / 铸剑 07 / 厨师 0A。
//   - 成功率：`几率 < 基准`，其中 `几率 = 取随机数(1,110)/5` → 0..22（整数除法）。
//     基准是「富源」（本服属性键，私服源码写作「福源」，同一字段）或私服写死的
//     `精几率 = 8`（约 35%）。富源 19 时 roll 1..99 成功，约 90%。
//   - 与 S→C 0x1B（itemrefresh.go 的「新物品」标记）同命令字不同方向，不冲突。
//   - 私服 `合成物品` 开头还有「身上总物品数 + 1 > 499」的拦截，本服 addItem
//     不做上限检查（与采集/事件物品一致），这里不单独实现。
//
// 配方表的权威来源是客户端 `share/dat/cmpnent.dat`（2026-12-14 核实）：
//   - 文件 107,952 字节 = 2076 条 × 52 字节，每条 26 个 u16：
//     [0] 产物ID；[1..15] 五组材料（`u16 材料ID` + `u32 数量`，低 16 位在前）；
//     [16] 子类标记（0x100×n，n∈0..10）；[17] **技能**；[18] 恒为 2；[19] 等级门槛。
//   - **配方号 = 表内索引 + 1**（木刀索引 0 → 0x0001、匕首索引 119 → 0x0078、
//     绿石矿索引 835 → 0x0344、青铜矿索引 836 → 0x0345）。
//   - **[17] = 58929 + 10 × 技能槽**：58929 伐木 00、58939 工匠 01、58949 织布 02、
//     58959 裁缝 03、58969 猎人 04、58979 采矿 05、58989 打铁 06、58999 铸剑 07、
//     59029 厨师 0A。1354 条已实现配方与该映射零歧义，可据此判定任意一条配方的技能。
//   - 表里另有 220 条材料全空的占位记录（[17]=0 或 59029），以及 169 条 [17] ∈
//     {34545, 34555, 1905, 1906} 的制药类配方，均不属这九门，本服不实现。
//
// 私服 2022 版 `服务端.e` 的配方号与客户端**整体相差 6 位**（官服在 0x0715 前插了
// 6 条精六/精七披风），另有 188 条零散错号、35 条材料数量/种类与客户端不符、
// 1 条抄错产物（0x0794「(精九)透绿丝袄」抄成了 0x078D 的数据）。2026-12-14 已按
// 客户端表全部校正，并补入 299 条客户端有、私服未实现的配方。

import (
	"encoding/binary"
	"math/rand"

	"jyserver/internal/jyevents"
)

const cmdSynth1B = 0x1B

// synthJingChance 是私服 `合成物品` 里写死的 `精几率 = 8`：
// 高价值配方（玄铁/玄冰离火晶/千年桃花木炭）用它代替福源判定，成功率约 35%。
const synthJingChance = 8

// synthRoll 可注入，测试里钉死骰子；生产用取随机数(1,110)。
// 返回值再 /5 才是私服的「几率」，所以 110 种取值映射到 0..22。
var synthRoll = func() int { return rand.Intn(110) + 1 }

// 合成用到的九门成长技能。只借用 collectDef 的 name/slot 两个字段，
// status 与 0x5A 劳作模式无关，这里留零值。
var (
	synthSkillWood    = collectDef{name: "伐木", slot: 0x00}
	synthSkillWeave   = collectDef{name: "织布", slot: 0x02}
	synthSkillHunt    = collectDef{name: "猎人", slot: 0x04}
	synthSkillTailor  = collectDef{name: "裁缝", slot: 0x03}
	synthSkillMine    = collectDef{name: "采矿", slot: 0x05}
	synthSkillSmith   = collectDef{name: "打铁", slot: 0x06}
	synthSkillSword   = collectDef{name: "铸剑", slot: 0x07}
	synthSkillArtisan = collectDef{name: "工匠", slot: 0x01}
	synthSkillCook    = collectDef{name: "厨师", slot: 0x0A}
)

// synthMat 是一条材料需求。
type synthMat struct {
	id uint16
	n  int
}

// synthRecipe 是一条合成配方。
type synthRecipe struct {
	name  string
	skill collectDef // 决定 0x64 槽位与成长用的属性键
	gain  bool       // true = 先涨这门技能的熟练度（打铁），false = 只回显
	jing  bool       // true = 用私服写死的精几率 8 判定，false = 用富源
	mats  []synthMat
	prod  uint16
}

// synthRecipes 的键是 C→S 0x1B 前 2 字节的小端 u16（即 `4C 03` → 0x034C）。
var synthRecipes = map[uint16]synthRecipe{
	// ---- 矿类：槽 05 采矿，不涨熟练度，富源判定 ----
	0x033F: {"玄铁矿", synthSkillMine, false, false, []synthMat{{44001, 3}}, 44008},
	0x0340: {"乌金矿", synthSkillMine, false, false, []synthMat{{44002, 3}}, 44009},
	0x0341: {"白金矿", synthSkillMine, false, false, []synthMat{{44003, 3}}, 44010},
	0x0342: {"红石矿", synthSkillMine, false, false, []synthMat{{44004, 3}}, 44011},
	0x0343: {"紫石矿", synthSkillMine, false, false, []synthMat{{44005, 3}}, 44012},
	0x0344: {"绿石矿", synthSkillMine, false, false, []synthMat{{44006, 3}}, 44013},
	0x0345: {"青铜矿", synthSkillMine, false, false, []synthMat{{44007, 3}}, 44014},
	0x034E: {"玄冰离火矿", synthSkillMine, false, false, []synthMat{{44023, 3}}, 44024},

	// ---- 打铁：槽 06 打铁，先涨熟练度再判定 ----
	0x0346: {"玄铁", synthSkillSmith, true, true, []synthMat{{44008, 3}}, 44015},
	0x0347: {"乌金", synthSkillSmith, true, false, []synthMat{{44009, 3}}, 44016},
	0x0348: {"白金", synthSkillSmith, true, false, []synthMat{{44010, 3}}, 44017},
	0x0349: {"红晶铁", synthSkillSmith, true, false, []synthMat{{44011, 3}}, 44018},
	0x034A: {"紫晶铁", synthSkillSmith, true, false, []synthMat{{44012, 3}}, 44019},
	0x034B: {"绿晶铁", synthSkillSmith, true, false, []synthMat{{44013, 3}}, 44020},
	0x034C: {"青铜", synthSkillSmith, true, false, []synthMat{{44014, 3}}, 44021},
	0x034F: {"玄冰离火晶", synthSkillSmith, true, true, []synthMat{{44024, 3}}, 44025},
	0x04C6: {"玄冰离火晶钢", synthSkillSmith, true, true,
		[]synthMat{{44015, 5}, {44170, 5}, {44025, 3}}, 61221},

	// ---- 烧炭：槽 00 伐木，不涨熟练度 ----
	0x0366: {"木炭", synthSkillWood, false, false, []synthMat{{44156, 3}}, 44157},
	0x0367: {"焦炭", synthSkillWood, false, false, []synthMat{{44155, 3}}, 44158},
	0x0368: {"黑炭", synthSkillWood, false, false, []synthMat{{44154, 3}}, 44159},
	0x0369: {"无烟炭", synthSkillWood, false, false, []synthMat{{44153, 3}}, 44160},
	0x036A: {"白炭（黄桧）", synthSkillWood, false, false, []synthMat{{44152, 3}}, 44161},
	0x036B: {"赤炭（红桧）", synthSkillWood, false, false, []synthMat{{44151, 3}}, 44168},
	0x0373: {"千年桃花木炭", synthSkillWood, false, true, []synthMat{{44169, 3}}, 44170},

	// ---- 织布：槽 02 织布，先涨熟练度再判定，富源判定 ----
	// 线轴类固定再搭 1 个「线轴」（45005），布类只吃线轴。
	0x03A0: {"麻线线轴", synthSkillWeave, true, false,
		[]synthMat{{44209, 3}, {45005, 1}}, 44314},
	0x03A1: {"棉线线轴", synthSkillWeave, true, false,
		[]synthMat{{44210, 3}, {45005, 1}}, 44315},
	0x03A2: {"羊毛线线轴", synthSkillWeave, true, false,
		[]synthMat{{44312, 3}, {45005, 1}}, 44316},
	0x03B4: {"五行草纤维线轴", synthSkillWeave, true, false,
		[]synthMat{{44230, 3}, {45005, 1}}, 44334},
	0x03AF: {"棉布", synthSkillWeave, true, false, []synthMat{{44315, 3}}, 44329},
	0x03B0: {"麻布", synthSkillWeave, true, false, []synthMat{{44314, 3}}, 44330},
	0x03B1: {"羊毛布", synthSkillWeave, true, false, []synthMat{{44316, 3}}, 44331},
	0x03B5: {"五行天丝绸缎", synthSkillWeave, true, false, []synthMat{{44334, 3}}, 44335},
	0x041A: {"格纹地毯", synthSkillWeave, true, false,
		[]synthMat{{44330, 20}, {44018, 4}, {44331, 1}, {44329, 5}}, 49510},
	0x041B: {"熊皮地毯", synthSkillWeave, true, false,
		[]synthMat{{44331, 3}, {44329, 5}, {44330, 20}, {44325, 5}, {44324, 8}}, 49511},

	// ---- 厨师：槽 0A 厨师，先涨熟练度再判定，富源判定 ----
	// 私服 `合成物品.ecode:10574-11627`。材料量取私服 `合成技能删除物品` 的实际扣除数；
	// 其中 0x1869、0x032E 的 `查询物品 <N` 比实际扣除多 1（私服写岔了），本服按实际扣除记。

	// 基础肉/菜/饭
	0x02F0: {"熟牛肉", synthSkillCook, true, false, []synthMat{{44267, 1}, {44102, 1}, {44104, 1}}, 31001},
	0x02F1: {"牛肉饼", synthSkillCook, true, false, []synthMat{{44267, 1}, {44202, 1}, {44104, 1}}, 31002},
	0x02F2: {"熟羊肉", synthSkillCook, true, false, []synthMat{{44266, 1}, {44102, 1}, {44104, 1}}, 31003},
	0x02F7: {"滷牛肉", synthSkillCook, true, false, []synthMat{{44103, 1}, {44104, 1}, {44267, 2}}, 31008},
	0x02F9: {"鸡腿", synthSkillCook, true, false, []synthMat{{44102, 1}, {44104, 1}, {44259, 2}}, 31010},
	0x0302: {"炒白菜", synthSkillCook, true, false, []synthMat{{44212, 1}, {44102, 1}, {44104, 1}}, 31019},
	0x0303: {"蒸豆腐", synthSkillCook, true, false, []synthMat{{44106, 1}, {33001, 1}}, 31020},
	0x0304: {"炖鸡蛋", synthSkillCook, true, false, []synthMat{{44105, 1}, {33001, 1}, {44104, 1}}, 31021},
	0x0305: {"白切肉", synthSkillCook, true, false, []synthMat{{44256, 1}, {33001, 1}}, 31022},
	0x0306: {"锅贴", synthSkillCook, true, false, []synthMat{{44266, 1}, {44206, 1}, {44102, 1}, {44104, 1}}, 31023},
	0x0307: {"烧卖", synthSkillCook, true, false, []synthMat{{44256, 1}, {44206, 1}, {44212, 1}, {44102, 1}}, 31024},
	0x0308: {"蒸饺", synthSkillCook, true, false, []synthMat{{44267, 1}, {33001, 1}, {44207, 1}}, 31025},
	0x0309: {"水饺", synthSkillCook, true, false, []synthMat{{44256, 1}, {44212, 1}, {44207, 1}}, 31026},
	0x030A: {"炒饭", synthSkillCook, true, false, []synthMat{{44102, 1}, {44206, 1}}, 31027},
	0x030B: {"汤饭", synthSkillCook, true, false, []synthMat{{33001, 1}, {44206, 1}}, 31028},
	0x031E: {"煎豆腐", synthSkillCook, true, false, []synthMat{{44106, 1}, {44102, 1}}, 31044},
	0x031F: {"草菇煮白菜", synthSkillCook, true, false, []synthMat{{44355, 1}, {44212, 2}, {44104, 1}}, 31045},
	0x0320: {"冬菇炖鸡", synthSkillCook, true, false, []synthMat{{44355, 1}, {44354, 1}, {44259, 1}, {33001, 1}}, 31046},
	0x0329: {"烤鸡肉", synthSkillCook, true, false, []synthMat{{44259, 1}, {44102, 1}, {44104, 1}}, 31059},

	// 名菜
	0x02FA: {"鸳鸯五珍烩", synthSkillCook, true, false,
		[]synthMat{{31010, 1}, {31008, 1}, {44352, 2}, {44356, 2}, {31004, 2}}, 31011},
	0x02FB: {"叫化鸡", synthSkillCook, true, false,
		[]synthMat{{31010, 12}, {31019, 1}, {44102, 1}, {44106, 1}, {44355, 2}}, 31012},
	0x02FC: {"玉笛谁家听落梅", synthSkillCook, true, false,
		[]synthMat{{44212, 3}, {44202, 3}, {44105, 1}, {44103, 1}, {44356, 3}}, 31013},
	0x02FD: {"好逑汤", synthSkillCook, true, false,
		[]synthMat{{44212, 2}, {44208, 2}, {31004, 1}, {31003, 5}, {44354, 2}}, 31014},
	0x02FE: {"荷花瓣蒸鸡", synthSkillCook, true, false,
		[]synthMat{{31010, 6}, {44102, 1}, {44104, 1}, {44212, 3}, {44353, 3}}, 31015},
	0x0300: {"燻田鸡腿", synthSkillCook, true, false,
		[]synthMat{{34004, 1}, {31010, 6}, {44104, 1}, {31020, 2}}, 31017},
	0x0301: {"八宝肥鸭", synthSkillCook, true, false,
		[]synthMat{{32002, 2}, {44259, 2}, {44354, 2}, {31044, 1}, {31021, 1}}, 31018},
	0x030F: {"岁寒三友", synthSkillCook, true, false,
		[]synthMat{{31038, 1}, {44353, 2}, {44354, 2}, {44355, 2}, {44356, 2}}, 31032},
	0x0310: {"炒鸭掌友", synthSkillCook, true, false,
		[]synthMat{{44259, 5}, {44354, 1}, {44102, 1}, {44103, 1}, {44104, 1}}, 31033},
	0x0311: {"鸡舌羹", synthSkillCook, true, false,
		[]synthMat{{33001, 3}, {44259, 2}, {44212, 2}, {44354, 1}, {44355, 1}}, 31034},
	0x0312: {"鹿肚酿江瑶", synthSkillCook, true, false,
		[]synthMat{{44267, 3}, {34005, 2}, {32002, 2}, {44351, 2}, {44353, 1}}, 31035},
	0x0313: {"鸳鸯煎牛筋", synthSkillCook, true, false,
		[]synthMat{{44259, 3}, {44267, 2}, {44102, 1}, {44351, 2}, {44355, 1}}, 31036},
	0x0314: {"菊花兔丝", synthSkillCook, true, false,
		[]synthMat{{44254, 1}, {44257, 1}, {44104, 1}, {44351, 5}, {44355, 1}}, 31037},
	0x0315: {"爆獐腿", synthSkillCook, true, false,
		[]synthMat{{44261, 5}, {44103, 1}, {44104, 1}, {44212, 1}, {44354, 1}}, 31038},
	0x0316: {"薑醋金银蹄子", synthSkillCook, true, false,
		[]synthMat{{44101, 1}, {32001, 3}, {32002, 3}, {44351, 2}, {44356, 1}}, 31039},
	0x0317: {"糟溜鲤鱼", synthSkillCook, true, false,
		[]synthMat{{44051, 1}, {44103, 1}, {33001, 1}, {44101, 1}}, 31040},
	0x0318: {"糟溜鲢鱼", synthSkillCook, true, false,
		[]synthMat{{44052, 1}, {44103, 1}, {33001, 1}, {44101, 1}}, 31047},
	0x0319: {"糟溜鳗鱼", synthSkillCook, true, false,
		[]synthMat{{44053, 1}, {44103, 1}, {33001, 1}, {44101, 1}}, 31048},
	0x031A: {"糟溜吴郭鱼鱼", synthSkillCook, true, false,
		[]synthMat{{44054, 1}, {44103, 1}, {33001, 1}, {44101, 1}}, 31049},
	0x031B: {"酸辣汤", synthSkillCook, true, false,
		[]synthMat{{44212, 1}, {44354, 1}, {33001, 1}, {44101, 1}}, 31041},
	0x0321: {"清蒸大闸蟹", synthSkillCook, true, false,
		[]synthMat{{44061, 1}, {44106, 1}, {34001, 1}, {44223, 1}}, 31052},
	0x0322: {"烤香鱼", synthSkillCook, true, false,
		[]synthMat{{44063, 1}, {44102, 1}, {34001, 1}, {44225, 1}}, 31053},
	0x0323: {"当归虱目鱼", synthSkillCook, true, false,
		[]synthMat{{44064, 1}, {44104, 1}, {34001, 1}, {44224, 1}}, 31054},
	0x0324: {"油炸泥鳅", synthSkillCook, true, false,
		[]synthMat{{44066, 1}, {44102, 1}, {34001, 1}, {44214, 1}}, 31055},
	0x0325: {"清蒸虹鳟", synthSkillCook, true, false,
		[]synthMat{{44067, 1}, {44104, 1}, {44106, 1}, {44224, 1}}, 31056},
	0x0326: {"鲫鱼汤", synthSkillCook, true, false,
		[]synthMat{{44065, 1}, {44104, 1}, {44106, 1}, {44224, 1}}, 31057},
	0x0327: {"酱烧草鱼", synthSkillCook, true, false,
		[]synthMat{{44062, 1}, {44102, 1}, {44103, 1}, {44104, 1}}, 31058},
	0x0328: {"益寿首乌鸡汤", synthSkillCook, true, false,
		[]synthMat{{40478, 1}, {40479, 1}, {40480, 1}, {40481, 1}}, 31051},
	0x032A: {"汤圆（荤）", synthSkillCook, true, false,
		[]synthMat{{44207, 2}, {44212, 2}, {44256, 2}}, 31061},
	0x032B: {"二十四桥明月夜", synthSkillCook, true, false,
		[]synthMat{{44101, 2}, {32001, 4}, {32002, 3}, {44351, 1}, {44356, 1}}, 31060},
	0x032C: {"南瓜派", synthSkillCook, true, false,
		[]synthMat{{44103, 2}, {44233, 1}, {44207, 3}}, 31073},
	0x04C7: {"鱼翅", synthSkillCook, true, false, []synthMat{{44058, 10}}, 31131},
	0x0606: {"桃花饼", synthSkillCook, true, false,
		[]synthMat{{44103, 2}, {44207, 3}, {44235, 2}}, 31141},

	// 药膳（材料在 5 万号段）
	0x0608: {"十全大补鸡汤", synthSkillCook, true, false,
		[]synthMat{{44269, 1}, {55007, 1}, {55012, 1}}, 31155},
	// 私服这条的判断串写成 `09 06`、注释写 `6A 18`（0x186A）。2026-12-14 按客户端表
	// 核实：cmpnent.dat 只有 0x0609 一条，0x186A 已超出表长 2076，是私服多写的一份，
	// 已删除。
	0x0609: {"龟苓膏", synthSkillCook, true, false, []synthMat{{55011, 2}, {55708, 2}}, 31156},
	0x060A: {"养筋壮骨汤", synthSkillCook, true, false, []synthMat{{55015, 2}, {55707, 2}}, 31157},
	0x060B: {"玉檬露", synthSkillCook, true, false, []synthMat{{55711, 2}, {55025, 2}}, 31158},
	0x060C: {"冰清汤", synthSkillCook, true, false, []synthMat{{55714, 2}, {55027, 2}}, 31159},
	0x060D: {"活血益精膏", synthSkillCook, true, false, []synthMat{{55708, 2}, {55016, 2}}, 31160},

	// 加工食材（干肉/火腿等，做菜要用）
	0x032D: {"干肉", synthSkillCook, true, false, []synthMat{{44256, 1}, {44102, 1}}, 32001},
	0x032E: {"火腿", synthSkillCook, true, false, []synthMat{{44256, 1}, {44102, 1}}, 32002},
	0x0331: {"油条", synthSkillCook, true, false, []synthMat{{44207, 1}, {44102, 1}}, 32005},
	0x0333: {"红烧肉", synthSkillCook, true, false, []synthMat{{44256, 1}, {44102, 1}, {44104, 1}}, 32007},
	0x0335: {"烧饼", synthSkillCook, true, false, []synthMat{{44202, 1}, {44102, 1}, {32001, 1}}, 32009},
	0x0336: {"腊肉", synthSkillCook, true, false, []synthMat{{44256, 1}, {44104, 1}}, 32010},
	0x0337: {"腊鱼", synthSkillCook, true, false, []synthMat{{44053, 1}, {44104, 1}}, 32011},

	// ---- 猎人：槽 04 猎人，先涨熟练度再判定，富源判定 ----
	// 私服 `合成物品.ecode:530-691`。全是「生皮 ×3 → 皮革」，配方号 A3 03~AE 03 + B3 03。
	0x03A3: {"兔皮皮革", synthSkillHunt, true, false, []synthMat{{44301, 3}}, 44317},
	0x03A4: {"鹿皮皮革", synthSkillHunt, true, false, []synthMat{{44302, 3}}, 44318},
	0x03A5: {"貂皮皮革", synthSkillHunt, true, false, []synthMat{{44303, 3}}, 44319},
	0x03A6: {"鳄鱼皮皮革", synthSkillHunt, true, false, []synthMat{{44304, 3}}, 44320},
	0x03A7: {"蛇皮皮革", synthSkillHunt, true, false, []synthMat{{44305, 3}}, 44321},
	0x03A8: {"狼皮皮革", synthSkillHunt, true, false, []synthMat{{44306, 3}}, 44322},
	0x03A9: {"豹皮皮革", synthSkillHunt, true, false, []synthMat{{44307, 3}}, 44323},
	0x03AA: {"虎皮皮革", synthSkillHunt, true, false, []synthMat{{44308, 3}}, 44324},
	0x03AB: {"熊皮皮革", synthSkillHunt, true, false, []synthMat{{44309, 3}}, 44325},
	0x03AC: {"狐皮皮革", synthSkillHunt, true, false, []synthMat{{44310, 3}}, 44326},
	0x03AD: {"羊皮皮革", synthSkillHunt, true, false, []synthMat{{44311, 3}}, 44327},
	0x03AE: {"牛皮皮革", synthSkillHunt, true, false, []synthMat{{44313, 3}}, 44328},
	0x03B3: {"千年蛇皮皮革", synthSkillHunt, true, false, []synthMat{{44332, 3}}, 44333},

	// ---- 裁缝：槽 03 裁缝，先涨熟练度再判定 ----
	// 私服 `合成物品.ecode` 全部裁缝分支（514 条，已在生成时按 .判断 链顺序去重）。
	// 材料量取 `合成技能删除物品` 的实际扣除数；jing=true 的 174 条用私服写死的精几率 8。
	// 5 条 need/take 不一致（私服查询条件写岔），同样按实际扣除数记。
	0x01C0: {"粗布披风", synthSkillTailor, true, false, []synthMat{{44330, 3}}, 20001},                                                     // L4577
	0x01C1: {"精神披风", synthSkillTailor, true, false, []synthMat{{44330, 2}, {44317, 2}}, 20002},                                         // L4590
	0x01C2: {"雷霆披风", synthSkillTailor, true, false, []synthMat{{44330, 3}, {44327, 2}}, 20003},                                         // L4604
	0x01C3: {"雪雲披风", synthSkillTailor, true, false, []synthMat{{44330, 3}, {44328, 2}}, 20004},                                         // L4618
	0x01C4: {"正气披风", synthSkillTailor, true, false, []synthMat{{44329, 3}, {44322, 2}}, 20005},                                         // L4632
	0x01C5: {"神力披风", synthSkillTailor, true, false, []synthMat{{44326, 3}, {44322, 2}}, 20006},                                         // L4646
	0x01C6: {"万灵披风", synthSkillTailor, true, false, []synthMat{{44329, 3}, {44321, 2}}, 20007},                                         // L4660
	0x01C7: {"虚空披风", synthSkillTailor, true, false, []synthMat{{44326, 3}, {44319, 3}}, 20008},                                         // L4674
	0x01C8: {"鬼惊披风", synthSkillTailor, true, false, []synthMat{{44329, 3}, {44319, 3}}, 20009},                                         // L4688
	0x01C9: {"星月披风", synthSkillTailor, true, false, []synthMat{{44329, 3}, {44323, 3}}, 20010},                                         // L4702
	0x01CA: {"月梦披风", synthSkillTailor, true, false, []synthMat{{44320, 3}, {44331, 3}}, 20011},                                         // L4716
	0x01CB: {"金织披风", synthSkillTailor, true, false, []synthMat{{44324, 3}, {44325, 3}}, 20012},                                         // L4730
	0x01CC: {"兽皮披风", synthSkillTailor, true, false, []synthMat{{44330, 1}, {44318, 3}}, 20013},                                         // L4744
	0x01CD: {"羊毛披风", synthSkillTailor, true, false, []synthMat{{44327, 3}, {44331, 1}}, 20014},                                         // L4758
	0x01CE: {"武神披风", synthSkillTailor, true, false, []synthMat{{44319, 4}, {44323, 1}}, 20015},                                         // L4772
	0x01CF: {"玄天披风", synthSkillTailor, true, false, []synthMat{{44329, 2}, {44322, 3}}, 20016},                                         // L4786
	0x01D0: {"乌金披风", synthSkillTailor, true, false, []synthMat{{44016, 1}, {44331, 4}}, 20017},                                         // L4800
	0x01D1: {"白金披风", synthSkillTailor, true, false, []synthMat{{44017, 1}, {44331, 5}}, 20018},                                         // L4814
	0x01D2: {"青铜披风", synthSkillTailor, true, false, []synthMat{{44021, 1}, {44330, 4}}, 20019},                                         // L4828
	0x01D3: {"绿石披风", synthSkillTailor, true, false, []synthMat{{44020, 1}, {44330, 4}}, 20020},                                         // L4842
	0x01D4: {"红玉披风", synthSkillTailor, true, false, []synthMat{{44018, 1}, {44329, 4}}, 20021},                                         // L4856
	0x01D5: {"紫晶披风", synthSkillTailor, true, false, []synthMat{{44019, 1}, {44330, 4}}, 20022},                                         // L4870
	0x01D8: {"破坛披风", synthSkillTailor, true, false, []synthMat{{44015, 6}, {44331, 6}, {44324, 3}}, 20031},                             // L4884
	0x01D9: {"(强化)虚空披风", synthSkillTailor, true, false, []synthMat{{20008, 1}, {44333, 4}, {44335, 1}}, 20032},                         // L4899
	0x01DA: {"(强化)鬼惊披风", synthSkillTailor, true, false, []synthMat{{20009, 1}, {44333, 4}, {44335, 1}}, 20033},                         // L4914
	0x01DB: {"(强化)星月披风", synthSkillTailor, true, false, []synthMat{{20010, 1}, {44333, 4}, {44335, 1}}, 20034},                         // L4929
	0x01DC: {"(强化)月梦披风", synthSkillTailor, true, false, []synthMat{{20011, 1}, {44333, 4}, {44335, 1}}, 20035},                         // L4944
	0x01DD: {"(强化)金织披风", synthSkillTailor, true, false, []synthMat{{20012, 1}, {44333, 4}, {44335, 1}}, 20036},                         // L4959
	0x01DE: {"(强化)武神披风", synthSkillTailor, true, false, []synthMat{{20015, 1}, {44333, 4}, {44335, 1}}, 20037},                         // L4974
	0x01DF: {"(强化)乌金披风", synthSkillTailor, true, false, []synthMat{{20017, 1}, {44333, 4}, {44335, 1}}, 20038},                         // L4989
	0x01E0: {"(强化)白金披风", synthSkillTailor, true, false, []synthMat{{20018, 1}, {44333, 4}, {44335, 1}}, 20039},                         // L5004
	0x01E1: {"(强化)红玉披风", synthSkillTailor, true, false, []synthMat{{20021, 1}, {44333, 4}, {44335, 1}}, 20040},                         // L5019
	0x01E2: {"(强化)混天披风", synthSkillTailor, true, false, []synthMat{{20025, 1}, {44333, 4}, {44335, 1}}, 20041},                         // L5034
	0x01E3: {"(强化)迅捷披风", synthSkillTailor, true, false, []synthMat{{20026, 1}, {44333, 4}, {44335, 1}}, 20042},                         // L5049
	0x01E4: {"(强化)梦雲披风", synthSkillTailor, true, false, []synthMat{{20027, 1}, {44333, 4}, {44335, 1}}, 20043},                         // L5064
	0x01E5: {"(强化)破军披风", synthSkillTailor, true, false, []synthMat{{20028, 1}, {44333, 4}, {44335, 1}}, 20044},                         // L5080
	0x01E6: {"(强化)破坛披风", synthSkillTailor, true, false, []synthMat{{20031, 1}, {44333, 4}, {44335, 1}}, 20046},                         // L5095
	0x01E7: {"钢制护腕", synthSkillTailor, true, false, []synthMat{{44016, 1}, {44017, 2}, {44019, 2}}, 22001},                             // L5556
	0x01E8: {"玉镯", synthSkillTailor, true, false, []synthMat{{44021, 3}}, 22002},                                                       // L5571
	0x01E9: {"金丝镯", synthSkillTailor, true, false, []synthMat{{44020, 3}}, 22003},                                                      // L5584
	0x01EA: {"铁项护手", synthSkillTailor, true, false, []synthMat{{44021, 2}, {44020, 1}}, 22004},                                         // L5597
	0x01EB: {"绿石护手", synthSkillTailor, true, false, []synthMat{{44019, 1}, {44020, 3}}, 22005},                                         // L5611
	0x01EC: {"强效护手", synthSkillTailor, true, false, []synthMat{{44019, 2}, {44020, 2}, {44021, 1}}, 22006},                             // L5625
	0x01ED: {"愤击护手", synthSkillTailor, true, false, []synthMat{{44016, 1}, {44017, 2}, {44019, 1}}, 22007},                             // L5640
	0x01EE: {"轻巧护手", synthSkillTailor, true, false, []synthMat{{44021, 1}, {44020, 1}, {44019, 1}}, 22008},                             // L5655
	0x01EF: {"异芒护手", synthSkillTailor, true, false, []synthMat{{44021, 1}, {44020, 1}, {44019, 1}}, 22009},                             // L5670
	0x01F2: {"紫凤护手", synthSkillTailor, true, false, []synthMat{{44015, 1}, {44017, 2}, {44019, 1}}, 22012},                             // L5685
	0x01F4: {"水护腕", synthSkillTailor, true, false, []synthMat{{44016, 1}, {44017, 2}, {44020, 2}}, 22014},                              // L5700
	0x01F5: {"祥瑞护腕", synthSkillTailor, true, false, []synthMat{{44018, 1}, {44019, 2}, {44020, 1}}, 22015},                             // L5715
	0x01F6: {"霞光护腕", synthSkillTailor, true, false, []synthMat{{44021, 1}, {44019, 1}, {44020, 2}}, 22016},                             // L5730
	0x01F7: {"地灵手环", synthSkillTailor, true, false, []synthMat{{44018, 1}, {44019, 2}, {44020, 1}}, 22017},                             // L5745
	0x01F8: {"火灵手环", synthSkillTailor, true, false, []synthMat{{44018, 1}, {44019, 2}, {44020, 2}}, 22018},                             // L5760
	0x01F9: {"仙灵手环", synthSkillTailor, true, false, []synthMat{{44018, 1}, {44019, 2}, {44020, 1}}, 22019},                             // L5775
	0x01FD: {"霸王护手", synthSkillTailor, true, false, []synthMat{{44015, 6}, {44017, 3}, {44019, 2}}, 22031},                             // L5790
	0x01FE: {"(强化)钢制护腕", synthSkillTailor, true, false, []synthMat{{22001, 1}, {44333, 4}, {44025, 1}}, 22033},                         // L5805
	0x01FF: {"(强化)绿石护手", synthSkillTailor, true, false, []synthMat{{22005, 1}, {44333, 4}, {44025, 1}}, 22034},                         // L5820
	0x0200: {"(强化)强效护手", synthSkillTailor, true, false, []synthMat{{22006, 1}, {44333, 4}, {44025, 1}}, 22035},                         // L5835
	0x0201: {"(强化)愤击护手", synthSkillTailor, true, false, []synthMat{{22007, 1}, {44333, 4}, {44025, 1}}, 22036},                         // L5851
	0x0202: {"(强化)武神护手", synthSkillTailor, true, false, []synthMat{{22010, 1}, {44333, 4}, {44025, 1}}, 22037},                         // L5866
	0x0203: {"(强化)天神护手", synthSkillTailor, true, false, []synthMat{{22011, 1}, {44333, 4}, {44025, 1}}, 22038},                         // L5881
	0x0204: {"(强化)紫凤护手", synthSkillTailor, true, false, []synthMat{{22012, 1}, {44333, 4}, {44025, 1}}, 22039},                         // L5896
	0x0205: {"(强化)战神护手", synthSkillTailor, true, false, []synthMat{{22013, 1}, {44333, 4}, {44025, 1}}, 22040},                         // L5911
	0x0206: {"(强化)水护腕", synthSkillTailor, true, false, []synthMat{{22014, 1}, {44333, 4}, {44025, 1}}, 22041},                          // L5926
	0x0207: {"(强化)祥瑞护腕", synthSkillTailor, true, false, []synthMat{{22015, 1}, {44333, 4}, {44025, 1}}, 22042},                         // L5941
	0x0208: {"(强化)地灵手环", synthSkillTailor, true, false, []synthMat{{22017, 1}, {44333, 4}, {44025, 1}}, 22043},                         // L5956
	0x0209: {"(强化)火灵手环", synthSkillTailor, true, false, []synthMat{{22018, 1}, {44333, 4}, {44025, 1}}, 22044},                         // L5971
	0x020A: {"(强化)仙灵手环", synthSkillTailor, true, false, []synthMat{{22019, 1}, {44333, 4}, {44025, 1}}, 22045},                         // L5986
	0x020B: {"(强化)金钢圈", synthSkillTailor, true, false, []synthMat{{22023, 1}, {44333, 4}, {44025, 1}}, 22046},                          // L6001
	0x020C: {"(强化)风雲护腕", synthSkillTailor, true, false, []synthMat{{22024, 1}, {44333, 4}, {44025, 1}}, 22047},                         // L6016
	0x020D: {"(强化)铁战护手", synthSkillTailor, true, false, []synthMat{{22025, 1}, {44333, 4}, {44025, 1}}, 22048},                         // L6031
	0x020E: {"(强化)梦天护手", synthSkillTailor, true, false, []synthMat{{22026, 1}, {44333, 4}, {44025, 1}}, 22049},                         // L6046
	0x020F: {"(强化)雷雲护手", synthSkillTailor, true, false, []synthMat{{22027, 1}, {44333, 4}, {44025, 1}}, 22050},                         // L6061
	0x0210: {"(强化)贪狼护腕", synthSkillTailor, true, false, []synthMat{{22028, 1}, {44333, 4}, {44025, 1}}, 22051},                         // L6076
	0x0211: {"(强化)霸王护手", synthSkillTailor, true, false, []synthMat{{22031, 1}, {44333, 4}, {44025, 1}}, 22053},                         // L6091
	0x0212: {"(强化)聖火护腕", synthSkillTailor, true, false, []synthMat{{22032, 1}, {44333, 4}, {44025, 1}}, 22054},                         // L6106
	0x023F: {"凤头珠钗  裁缝", synthSkillTailor, true, false, []synthMat{{44018, 1}, {44020, 2}}, 25005},                                     // L1789
	0x0240: {"明珠金钗", synthSkillTailor, true, false, []synthMat{{44017, 1}, {44020, 2}}, 25006},                                         // L1803
	0x0241: {"帽子", synthSkillTailor, true, false, []synthMat{{44330, 3}, {44317, 4}}, 25007},                                           // L1817
	0x0242: {"黄金凤头钗", synthSkillTailor, true, false, []synthMat{{44015, 1}, {44017, 2}}, 25008},                                        // L1831
	0x0243: {"黄金髮簪", synthSkillTailor, true, false, []synthMat{{44020, 3}, {44019, 1}}, 25009},                                         // L1846
	0x0244: {"翠玉髮簪", synthSkillTailor, true, false, []synthMat{{44020, 4}}, 25010},                                                     // L1860
	0x0245: {"珍珠髮簪", synthSkillTailor, true, false, []synthMat{{44018, 3}}, 25011},                                                     // L1874
	0x0247: {"金簪", synthSkillTailor, true, false, []synthMat{{44016, 1}, {44020, 2}}, 25013},                                           // L1887
	0x0248: {"银簪", synthSkillTailor, true, false, []synthMat{{44017, 1}, {44020, 2}}, 25014},                                           // L1901
	0x0249: {"铜簪", synthSkillTailor, true, false, []synthMat{{44018, 1}, {44020, 2}}, 25015},                                           // L1915
	0x024A: {"铁簪", synthSkillTailor, true, false, []synthMat{{44020, 2}}, 25016},                                                       // L1929
	0x024B: {"绿棉帽", synthSkillTailor, true, false, []synthMat{{44329, 3}}, 25017},                                                      // L1942
	0x024C: {"红铁帽", synthSkillTailor, true, false, []synthMat{{44018, 2}, {44330, 2}}, 25018},                                          // L1955
	0x024D: {"羊皮帽", synthSkillTailor, true, false, []synthMat{{44327, 2}, {44331, 2}}, 25019},                                          // L1969
	0x0251: {"杀神盔", synthSkillTailor, true, false, []synthMat{{25019, 12}, {44324, 10}, {44015, 5}}, 25029},                            // L1983
	0x0252: {"(强化)明珠金钗", synthSkillTailor, true, false, []synthMat{{25006, 1}, {44333, 4}, {44169, 1}}, 25030},                         // L1998
	0x0253: {"(强化)帽子", synthSkillTailor, true, false, []synthMat{{25007, 1}, {44333, 4}, {44169, 1}}, 25031},                           // L2013
	0x0254: {"(强化)黄金凤头钗", synthSkillTailor, true, false, []synthMat{{25008, 1}, {44333, 4}, {44169, 1}}, 25032},                        // L2028
	0x0255: {"(强化)金簪", synthSkillTailor, true, false, []synthMat{{25013, 1}, {44333, 4}, {44169, 1}}, 25033},                           // L2043
	0x0256: {"(强化)绿棉帽", synthSkillTailor, true, false, []synthMat{{25017, 1}, {44333, 4}, {44169, 1}}, 25034},                          // L2058
	0x0257: {"(强化)红铁帽", synthSkillTailor, true, false, []synthMat{{25018, 1}, {44333, 4}, {44169, 1}}, 25035},                          // L2073
	0x0258: {"(强化)羊皮帽", synthSkillTailor, true, false, []synthMat{{25019, 1}, {44333, 4}, {44169, 1}}, 25036},                          // L2088
	0x0259: {"(强化)玄木簪", synthSkillTailor, true, false, []synthMat{{25020, 1}, {44333, 4}, {44169, 1}}, 25037},                          // L2103
	0x025A: {"(强化)绿锡帽", synthSkillTailor, true, false, []synthMat{{25022, 1}, {44333, 4}, {44169, 1}}, 25038},                          // L2118
	0x025B: {"(强化)雲彩帽", synthSkillTailor, true, false, []synthMat{{25023, 1}, {44333, 4}, {44169, 1}}, 25039},                          // L2133
	0x025C: {"(强化)飞翔帽", synthSkillTailor, true, false, []synthMat{{25024, 1}, {44333, 4}, {44169, 1}}, 25040},                          // L2148
	0x025D: {"(强化)天魁帽", synthSkillTailor, true, false, []synthMat{{25026, 1}, {44333, 4}, {44169, 1}}, 25041},                          // L2163
	0x025E: {"(强化)杀神盔", synthSkillTailor, true, false, []synthMat{{25029, 1}, {44333, 4}, {44169, 1}}, 25043},                          // L2178
	0x025F: {"皮靴", synthSkillTailor, true, false, []synthMat{{44327, 2}}, 26001},                                                       // L6584
	0x0260: {"普通靴", synthSkillTailor, true, false, []synthMat{{44330, 1}, {44327, 2}}, 26002},                                          // L6597
	0x0261: {"速行靴", synthSkillTailor, true, false, []synthMat{{44318, 3}, {44328, 3}}, 26003},                                          // L6611
	0x0262: {"风速靴", synthSkillTailor, true, false, []synthMat{{44321, 2}, {44318, 3}, {44329, 1}}, 26004},                              // L6625
	0x0263: {"加速靴", synthSkillTailor, true, false, []synthMat{{44321, 2}, {44318, 2}, {44329, 2}}, 26005},                              // L6640
	0x0264: {"绝影靴", synthSkillTailor, true, false, []synthMat{{44318, 2}, {44328, 4}}, 26006},                                          // L6655
	0x0265: {"百变靴", synthSkillTailor, true, false, []synthMat{{44330, 5}, {44327, 1}}, 26007},                                          // L6669
	0x0266: {"飘行靴", synthSkillTailor, true, false, []synthMat{{44330, 4}, {44327, 2}}, 26008},                                          // L6683
	0x0267: {"鬼魅靴", synthSkillTailor, true, false, []synthMat{{44326, 3}, {44329, 1}, {44319, 2}}, 26009},                              // L6697
	0x0268: {"幻化靴", synthSkillTailor, true, false, []synthMat{{44326, 3}, {44329, 2}, {44319, 1}}, 26010},                              // L6712
	0x0269: {"神行靴", synthSkillTailor, true, false, []synthMat{{44324, 2}, {44325, 2}, {44331, 2}}, 26011},                              // L6727
	0x026A: {"草鞋", synthSkillTailor, true, false, []synthMat{{44330, 2}}, 26012},                                                       // L6742
	0x026B: {"地灵靴", synthSkillTailor, true, false, []synthMat{{44321, 4}, {44329, 2}}, 26013},                                          // L6755
	0x026C: {"龙舞靴", synthSkillTailor, true, false, []synthMat{{44320, 6}}, 26014},                                                      // L6769
	0x026D: {"凤翔靴", synthSkillTailor, true, false, []synthMat{{44323, 6}}, 26015},                                                      // L6782
	0x026E: {"溜冰靴", synthSkillTailor, true, false, []synthMat{{44156, 1}, {44321, 2}, {44318, 3}}, 26016},                              // L6795
	0x026F: {"踏雪靴", synthSkillTailor, true, false, []synthMat{{44318, 3}, {44321, 2}, {44322, 1}}, 26017},                              // L6810
	0x0270: {"飞马靴", synthSkillTailor, true, false, []synthMat{{44326, 3}, {44319, 3}}, 26018},                                          // L6825
	0x0271: {"布鞋", synthSkillTailor, true, false, []synthMat{{44330, 3}}, 26019},                                                       // L6839
	0x027C: {"烈地靴", synthSkillTailor, true, false, []synthMat{{44015, 8}, {44324, 4}, {44325, 4}}, 26037},                              // L6852
	0x027D: {"(强化）百变靴", synthSkillTailor, true, false, []synthMat{{26007, 1}, {44333, 4}, {44025, 1}}, 26038},                          // L6867
	0x027E: {"(强化）飘行靴", synthSkillTailor, true, false, []synthMat{{26008, 1}, {44333, 4}, {44025, 1}}, 26039},                          // L6882
	0x027F: {"(强化）幻化靴", synthSkillTailor, true, false, []synthMat{{26010, 1}, {44333, 4}, {44025, 1}}, 26040},                          // L6897
	0x0280: {"(强化）神行靴", synthSkillTailor, true, false, []synthMat{{26011, 1}, {44333, 4}, {44025, 1}}, 26041},                          // L6912
	0x0281: {"(强化）地灵靴", synthSkillTailor, true, false, []synthMat{{26013, 1}, {44333, 4}, {44025, 1}}, 26042},                          // L6927
	0x0282: {"(强化）龙舞靴", synthSkillTailor, true, false, []synthMat{{26014, 1}, {44333, 4}, {44025, 1}}, 26043},                          // L6942
	0x0283: {"(强化）凤翔靴", synthSkillTailor, true, false, []synthMat{{26015, 1}, {44333, 4}, {44025, 1}}, 26044},                          // L6957
	0x0284: {"(强化）溜冰靴", synthSkillTailor, true, false, []synthMat{{26016, 1}, {44333, 4}, {44025, 1}}, 26045},                          // L6972
	0x0285: {"(强化）踏雪靴", synthSkillTailor, true, false, []synthMat{{26017, 1}, {44333, 4}, {44025, 1}}, 26046},                          // L6987
	0x0286: {"(强化）飞马靴", synthSkillTailor, true, false, []synthMat{{26018, 1}, {44333, 4}, {44025, 1}}, 26047},                          // L7002
	0x0287: {"(强化）蓝翔靴", synthSkillTailor, true, false, []synthMat{{26030, 1}, {44333, 4}, {44025, 1}}, 26056},                          // L7017
	0x0288: {"(强化）修罗靴", synthSkillTailor, true, false, []synthMat{{26031, 1}, {44333, 4}, {44025, 1}}, 26057},                          // L7032
	0x0289: {"(强化）定心靴", synthSkillTailor, true, false, []synthMat{{26033, 1}, {44333, 4}, {44025, 1}}, 26058},                          // L7047
	0x028A: {"(强化）艮山靴", synthSkillTailor, true, false, []synthMat{{26034, 1}, {44333, 4}, {44025, 1}}, 26059},                          // L7062
	0x028B: {"(强化）烈地靴", synthSkillTailor, true, false, []synthMat{{26037, 1}, {44333, 4}, {44025, 1}}, 26061},                          // L7077
	0x028C: {"牛皮背心  衣服:", synthSkillTailor, true, false, []synthMat{{44328, 2}, {44327, 1}}, 27001},                                    // L2640
	0x028D: {"黄罩甲", synthSkillTailor, true, false, []synthMat{{44329, 1}, {44328, 1}, {44021, 2}}, 27002},                              // L2654
	0x0291: {"缎袍", synthSkillTailor, true, false, []synthMat{{44329, 1}, {44328, 1}, {44327, 1}}, 27006},                               // L2669
	0x0292: {"便捷短衣", synthSkillTailor, true, false, []synthMat{{44328, 1}, {44327, 1}}, 27007},                                         // L2684
	0x0293: {"射日短衣", synthSkillTailor, true, false, []synthMat{{44330, 2}, {44317, 3}}, 27008},                                         // L2698
	0x0294: {"玄武长袍", synthSkillTailor, true, false, []synthMat{{44327, 2}}, 27009},                                                     // L2712
	0x0295: {"羊皮袄子", synthSkillTailor, true, false, []synthMat{{44327, 5}, {44326, 2}, {44328, 1}}, 27010},                             // L2725
	0x0296: {"布长袍", synthSkillTailor, true, false, []synthMat{{44329, 6}, {44315, 2}}, 27011},                                          // L2740
	0x0297: {"布棉袄", synthSkillTailor, true, false, []synthMat{{44329, 8}, {44318, 5}}, 27012},                                          // L2754
	0x0298: {"厚棉袄", synthSkillTailor, true, false, []synthMat{{44329, 8}, {44330, 5}, {44319, 2}, {44327, 1}}, 27013},                  // L2768
	0x0299: {"美好挺长衫", synthSkillTailor, true, false, []synthMat{{44331, 6}, {44330, 2}, {44320, 2}}, 27014},                            // L2784
	0x029A: {"劲衣", synthSkillTailor, true, false, []synthMat{{44329, 10}, {44323, 7}, {44325, 2}, {44326, 1}}, 27015},                  // L2799
	0x029B: {"劲衫", synthSkillTailor, true, false, []synthMat{{44331, 10}, {44330, 4}, {44317, 5}}, 27016},                              // L2815
	0x029C: {"旗袍", synthSkillTailor, true, false, []synthMat{{44331, 10}, {44330, 10}, {44317, 7}}, 27017},                             // L2830
	0x029D: {"绸袍", synthSkillTailor, true, false, []synthMat{{44331, 15}, {44330, 15}, {44317, 10}}, 27018},                            // L2845
	0x029E: {"威武长袍", synthSkillTailor, true, false, []synthMat{{44329, 14}, {44328, 6}, {44325, 3}}, 27019},                            // L2860
	0x029F: {"短衣", synthSkillTailor, true, false, []synthMat{{44330, 4}, {44327, 6}}, 27020},                                           // L2875
	0x02A0: {"血焰缎袍", synthSkillTailor, true, false, []synthMat{{44329, 7}, {44328, 5}, {44327, 1}}, 27021},                             // L2889
	0x02A1: {"缎面狐皮袍", synthSkillTailor, true, false, []synthMat{{44330, 5}, {44326, 5}}, 27022},                                        // L2904
	0x02A2: {"织锦皮袄", synthSkillTailor, true, false, []synthMat{{44330, 10}, {44331, 6}}, 27023},                                        // L2918
	0x02A3: {"羽裳", synthSkillTailor, true, false, []synthMat{{44327, 2}}, 27024},                                                       // L2932
	0x02A4: {"雲裳", synthSkillTailor, true, false, []synthMat{{44328, 5}, {44330, 1}, {44326, 2}}, 27025},                               // L2945
	0x02A5: {"霞衣", synthSkillTailor, true, false, []synthMat{{44328, 5}, {44330, 2}, {44326, 2}}, 27026},                               // L2960
	0x02A6: {"七彩霓裳", synthSkillTailor, true, false, []synthMat{{44331, 6}, {44330, 1}, {44319, 1}, {44325, 1}}, 27027},                 // L2975
	0x02A7: {"蝶衣", synthSkillTailor, true, false, []synthMat{{44331, 6}, {44330, 2}, {44319, 2}, {44327, 1}}, 27028},                   // L2991
	0x02A8: {"玉女彩装", synthSkillTailor, true, false, []synthMat{{44331, 10}, {44320, 4}, {44319, 1}}, 27029},                            // L3007
	0x02A9: {"神剑轻装", synthSkillTailor, true, false, []synthMat{{44320, 4}, {44328, 1}}, 27030},                                         // L3022
	0x02AA: {"天蚕轻装", synthSkillTailor, true, false, []synthMat{{44320, 5}, {44326, 3}}, 27031},                                         // L3036
	0x02AB: {"无极轻装", synthSkillTailor, true, false, []synthMat{{44320, 2}, {44326, 2}, {44331, 5}}, 27032},                             // L3050
	0x02AC: {"玄天轻装", synthSkillTailor, true, false, []synthMat{{44320, 3}, {44326, 3}, {44331, 6}}, 27033},                             // L3065
	0x02AD: {"轩辕轻装", synthSkillTailor, true, false, []synthMat{{44331, 5}, {44323, 5}, {44324, 4}}, 27034},                             // L3080
	0x02AE: {"九黎轻装", synthSkillTailor, true, false, []synthMat{{44331, 10}, {44320, 5}, {44319, 6}}, 27035},                            // L3095
	0x02AF: {"粗布道袍", synthSkillTailor, true, false, []synthMat{{44330, 3}, {44318, 6}}, 27036},                                         // L3110
	0x02B0: {"八卦道袍", synthSkillTailor, true, false, []synthMat{{44329, 2}, {44317, 5}, {44330, 2}}, 27037},                             // L3124
	0x02B1: {"五行道袍", synthSkillTailor, true, false, []synthMat{{44324, 1}, {44329, 3}}, 27038},                                         // L3139
	0x02B2: {"神龙道袍", synthSkillTailor, true, false, []synthMat{{44331, 3}, {44330, 2}, {44325, 1}}, 27039},                             // L3153
	0x02B3: {"太极道袍", synthSkillTailor, true, false, []synthMat{{44331, 4}, {44330, 3}, {44329, 1}}, 27040},                             // L3168
	0x02B4: {"真武道袍", synthSkillTailor, true, false, []synthMat{{44331, 4}, {44330, 4}, {44329, 4}, {44324, 1}}, 27041},                 // L3183
	0x02B5: {"武士服", synthSkillTailor, true, false, []synthMat{{44319, 4}, {44323, 4}}, 27042},                                          // L3199
	0x02B6: {"忍者服", synthSkillTailor, true, false, []synthMat{{44319, 1}, {44323, 5}, {44331, 4}}, 27043},                              // L3213
	0x02B7: {"黑豹服", synthSkillTailor, true, false, []synthMat{{44331, 5}, {44324, 4}, {44325, 3}}, 27044},                              // L3228
	0x02B8: {"迷彩服", synthSkillTailor, true, false, []synthMat{{44331, 7}, {44324, 10}, {44319, 1}}, 27045},                             // L3243
	0x02B9: {"流雲服", synthSkillTailor, true, false, []synthMat{{44015, 1}, {44324, 5}, {44325, 8}}, 27046},                              // L3258
	0x02BA: {"战鬥服", synthSkillTailor, true, false, []synthMat{{44324, 10}, {44331, 2}, {44329, 9}}, 27047},                             // L3273
	0x02BB: {"沙弥装", synthSkillTailor, true, false, []synthMat{{44327, 1}, {44317, 1}}, 27048},                                          // L3288
	0x02BC: {"达摩袈裟", synthSkillTailor, true, false, []synthMat{{44327, 10}, {44331, 5}}, 27049},                                        // L3302
	0x02BD: {"六祖袈裟", synthSkillTailor, true, false, []synthMat{{44329, 1}, {44020, 1}}, 27050},                                         // L3316
	0x02BE: {"降龙袈裟", synthSkillTailor, true, false, []synthMat{{44330, 5}}, 27051},                                                     // L3330
	0x02BF: {"伏虎袈裟", synthSkillTailor, true, false, []synthMat{{44330, 4}}, 27052},                                                     // L3343
	0x02C0: {"慈航袈裟", synthSkillTailor, true, false, []synthMat{{44330, 10}}, 27053},                                                    // L3356
	0x02C1: {"普渡袈裟", synthSkillTailor, true, false, []synthMat{{44318, 5}, {44319, 5}, {44329, 5}}, 27054},                             // L3369
	0x02C8: {"幻甲", synthSkillTailor, true, false, []synthMat{{44331, 15}, {44320, 10}, {44319, 8}, {44015, 10}}, 27082},                // L3384
	0x02C9: {"天后幻衣", synthSkillTailor, true, false, []synthMat{{44331, 7}, {44324, 10}, {44319, 1}, {44015, 2}}, 27083},                // L3400
	0x02CA: {"彩霞轻装", synthSkillTailor, true, false, []synthMat{{44323, 5}, {44319, 4}}, 27084},                                         // L3416
	0x02CB: {"绸缎长袍", synthSkillTailor, true, false, []synthMat{{44323, 5}, {44319, 2}, {44331, 6}}, 27085},                             // L3430
	0x02CC: {"天仙女装", synthSkillTailor, true, false, []synthMat{{44331, 6}, {44324, 5}, {44325, 3}}, 27086},                             // L3445
	0x02CD: {"透绿丝袄", synthSkillTailor, true, false, []synthMat{{44331, 5}, {44324, 10}, {44319, 2}}, 27087},                            // L3460
	0x02CE: {"梦天罗衫", synthSkillTailor, true, false, []synthMat{{44331, 5}, {44324, 10}, {44329, 7}}, 27088},                            // L3475
	0x02CF: {"(强化)布棉袄", synthSkillTailor, true, false, []synthMat{{27012, 1}, {44335, 4}, {44333, 2}}, 27089},                          // L3490
	0x02D0: {"(强化)厚棉袄", synthSkillTailor, true, false, []synthMat{{27013, 1}, {44335, 4}, {44333, 2}}, 27090},                          // L3505
	0x02D1: {"(强化)美好挺长杉", synthSkillTailor, true, false, []synthMat{{27014, 1}, {44335, 4}, {44333, 2}}, 27091},                        // L3520
	0x02D2: {"(强化)劲衣", synthSkillTailor, true, false, []synthMat{{27015, 1}, {44335, 4}, {44333, 2}}, 27092},                           // L3535
	0x02D3: {"(强化)劲衫", synthSkillTailor, true, false, []synthMat{{27016, 1}, {44335, 4}, {44333, 2}}, 27093},                           // L3550
	0x02D4: {"(强化)旗袍", synthSkillTailor, true, false, []synthMat{{27017, 1}, {44335, 4}, {44333, 2}}, 27094},                           // L3565
	0x02D5: {"(强化)绸袍", synthSkillTailor, true, false, []synthMat{{27018, 1}, {44335, 4}, {44333, 2}}, 27095},                           // L3580
	0x02D6: {"(强化)威武长袍", synthSkillTailor, true, false, []synthMat{{27019, 1}, {44335, 4}, {44333, 2}}, 27096},                         // L3595
	0x02D7: {"(强化)玉女彩装", synthSkillTailor, true, false, []synthMat{{27029, 1}, {44335, 4}, {44333, 2}}, 27097},                         // L3610
	0x02D8: {"(强化)玄天轻装", synthSkillTailor, true, false, []synthMat{{27033, 1}, {44335, 4}, {44333, 2}}, 27098},                         // L3625
	0x02D9: {"(强化)轩辕轻装", synthSkillTailor, true, false, []synthMat{{27034, 1}, {44335, 4}, {44333, 2}}, 27099},                         // L3640
	0x02DA: {"(强化)九黎轻装", synthSkillTailor, true, false, []synthMat{{27035, 1}, {44335, 4}, {44333, 2}}, 27100},                         // L3655
	0x02DB: {"(强化)忍者服", synthSkillTailor, true, false, []synthMat{{27043, 1}, {44335, 4}, {44333, 2}}, 27101},                          // L3670
	0x02DC: {"(强化)黑豹服", synthSkillTailor, true, false, []synthMat{{27044, 1}, {44335, 4}, {44333, 2}}, 27102},                          // L3685
	0x02DD: {"(强化)迷彩服", synthSkillTailor, true, false, []synthMat{{27045, 1}, {44335, 4}, {44333, 2}}, 27103},                          // L3700
	0x02DE: {"(强化)流雲服", synthSkillTailor, true, false, []synthMat{{27046, 1}, {44335, 4}, {44333, 2}}, 27104},                          // L3715
	0x02DF: {"(强化)战鬥服", synthSkillTailor, true, false, []synthMat{{27047, 1}, {44335, 4}, {44333, 2}}, 27105},                          // L3730
	0x02E0: {"(强化)达摩袈裟", synthSkillTailor, true, false, []synthMat{{27049, 1}, {44335, 4}, {44333, 2}}, 27106},                         // L3745
	0x02E1: {"(强化)战魂服", synthSkillTailor, true, false, []synthMat{{27072, 1}, {44335, 4}, {44333, 2}}, 27107},                          // L3760
	0x02E2: {"(强化)红罩甲", synthSkillTailor, true, false, []synthMat{{27073, 1}, {44335, 4}, {44333, 2}}, 27108},                          // L3775
	0x02E3: {"(强化)蓝衫", synthSkillTailor, true, false, []synthMat{{27074, 1}, {44335, 4}, {44333, 2}}, 27109},                           // L3790
	0x02E4: {"(强化)龙王甲", synthSkillTailor, true, false, []synthMat{{27075, 1}, {44335, 4}, {44333, 2}}, 27110},                          // L3805
	0x02E5: {"(强化)凤凰甲", synthSkillTailor, true, false, []synthMat{{27076, 1}, {44335, 4}, {44333, 2}}, 27111},                          // L3820
	0x02E6: {"(强化)麒麟甲", synthSkillTailor, true, false, []synthMat{{27077, 1}, {44335, 4}, {44333, 2}}, 27112},                          // L3835
	0x02E7: {"(强化)巽风战甲", synthSkillTailor, true, false, []synthMat{{27078, 1}, {44335, 4}, {44333, 2}}, 27113},                         // L3850
	0x02E8: {"(强化)幻甲", synthSkillTailor, true, false, []synthMat{{27082, 1}, {44335, 4}, {44333, 2}}, 27116},                           // L3865
	0x02E9: {"(强化)天后幻衣", synthSkillTailor, true, false, []synthMat{{27083, 1}, {44335, 4}, {44333, 2}}, 27117},                         // L3880
	0x02EA: {"(强化)彩霞轻装", synthSkillTailor, true, false, []synthMat{{27084, 1}, {44335, 4}, {44333, 2}}, 27118},                         // L3895
	0x02EB: {"(强化)绸缎长袍", synthSkillTailor, true, false, []synthMat{{27085, 1}, {44335, 4}, {44333, 2}}, 27119},                         // L3910
	0x02EC: {"(强化)天仙女装", synthSkillTailor, true, false, []synthMat{{27086, 1}, {44335, 4}, {44333, 2}}, 27120},                         // L3925
	0x02ED: {"(强化)透绿丝袄", synthSkillTailor, true, false, []synthMat{{27087, 1}, {44335, 4}, {44333, 2}}, 27121},                         // L3940
	0x02EE: {"((强化)梦天罗衫", synthSkillTailor, true, false, []synthMat{{27088, 1}, {44335, 4}, {44333, 2}}, 27122},                        // L3955
	0x04A0: {"狂神护手", synthSkillTailor, true, false, []synthMat{{44015, 2}, {44016, 5}, {44017, 3}}, 22058},                             // L6121
	0x04B2: {"震天披风", synthSkillTailor, true, false, []synthMat{{44320, 5}, {44331, 4}, {24009, 1}, {44333, 5}, {44335, 2}}, 20050},     // L5110
	0x04B3: {"震天护手", synthSkillTailor, true, false, []synthMat{{44015, 1}, {44016, 2}, {24003, 1}, {44333, 4}, {44025, 1}}, 22059},     // L6136
	0x04B6: {"震天盔", synthSkillTailor, true, false, []synthMat{{24006, 1}, {44015, 1}, {44016, 2}, {44025, 1}}, 25048},                  // L2193
	0x04B7: {"震天靴", synthSkillTailor, true, false, []synthMat{{44015, 1}, {44320, 5}, {44025, 1}, {24007, 1}}, 26063},                  // L7092
	0x04B8: {"震天甲", synthSkillTailor, true, false, []synthMat{{44015, 3}, {44331, 3}, {44335, 3}, {44025, 3}, {24008, 1}}, 27127},      // L3970
	0x04B9: {"七彩披风", synthSkillTailor, true, false, []synthMat{{20046, 1}, {44027, 1}}, 20051},                                         // L5127
	0x04BA: {"七彩护手", synthSkillTailor, true, false, []synthMat{{22053, 1}, {44028, 1}}, 22060},                                         // L6153
	0x04BD: {"七彩杀神盔", synthSkillTailor, true, false, []synthMat{{25043, 1}, {44031, 1}}, 25049},                                        // L2209
	0x04BE: {"七彩烈地靴", synthSkillTailor, true, false, []synthMat{{26061, 1}, {44032, 1}}, 26064},                                        // L7108
	0x04BF: {"七彩幻甲", synthSkillTailor, true, false, []synthMat{{27116, 1}, {44033, 1}}, 27128},                                         // L3987
	0x04D3: {"(精一)破坛披风", synthSkillTailor, true, true, []synthMat{{20046, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20057},              // L5141
	0x04D4: {"(精一)破军披风", synthSkillTailor, true, true, []synthMat{{20044, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20058},              // L5157
	0x04D5: {"(精一)乌金披风", synthSkillTailor, true, false, []synthMat{{20038, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20059},             // L5173
	0x04D6: {"(精一)梦雲披风", synthSkillTailor, true, false, []synthMat{{20043, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20060},             // L5189
	0x04D7: {"(精一)白金披风", synthSkillTailor, true, false, []synthMat{{20039, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20061},             // L5205
	0x04D8: {"(精二)破坛披风", synthSkillTailor, true, false, []synthMat{{20057, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20062},             // L5221
	0x04D9: {"(精二)破军披风", synthSkillTailor, true, false, []synthMat{{20058, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20063},             // L5237
	0x04DA: {"(精二)乌金披风", synthSkillTailor, true, false, []synthMat{{20059, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20064},             // L5253
	0x04DB: {"(精二)梦雲披风", synthSkillTailor, true, false, []synthMat{{20060, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20065},             // L5269
	0x04DC: {"(精二)白金披风", synthSkillTailor, true, false, []synthMat{{20061, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20066},             // L5285
	0x04DD: {"(精三)破坛披风", synthSkillTailor, true, true, []synthMat{{20062, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20067},              // L5301
	0x04DE: {"(精三)破军披风", synthSkillTailor, true, false, []synthMat{{20063, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20068},             // L5317
	0x04DF: {"(精三)乌金披风", synthSkillTailor, true, false, []synthMat{{20064, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20069},             // L5333
	0x04E0: {"(精三)梦雲披风", synthSkillTailor, true, false, []synthMat{{20065, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20070},             // L5349
	0x04E1: {"(精三)白金披风", synthSkillTailor, true, false, []synthMat{{20066, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20071},             // L5365
	0x04E2: {"(精四)破坛披风", synthSkillTailor, true, true, []synthMat{{20067, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20072},              // L5381
	0x04E3: {"(精四)破军披风", synthSkillTailor, true, false, []synthMat{{20068, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20073},             // L5397
	0x04E4: {"(精四)乌金披风", synthSkillTailor, true, false, []synthMat{{20069, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20074},             // L5413
	0x04E5: {"(精四)梦雲披风", synthSkillTailor, true, false, []synthMat{{20070, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20075},             // L5429
	0x04E6: {"(精四)白金披风", synthSkillTailor, true, false, []synthMat{{20071, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20076},             // L5445
	0x04E7: {"(精五)破坛披风", synthSkillTailor, true, true, []synthMat{{20072, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20077},              // L5461
	0x04E8: {"(精五)破军披风", synthSkillTailor, true, false, []synthMat{{20073, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20078},             // L5477
	0x04E9: {"(精五)乌金披风", synthSkillTailor, true, true, []synthMat{{20074, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20079},              // L5493
	0x04EA: {"(精五)梦雲披风", synthSkillTailor, true, false, []synthMat{{20075, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20080},             // L5509
	0x04EB: {"(精五)白金披风", synthSkillTailor, true, false, []synthMat{{20076, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 20081},             // L5525
	0x04ED: {"(精一)霸王护手", synthSkillTailor, true, true, []synthMat{{22053, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22067},              // L6183
	0x04EE: {"(精一)贪狼护腕", synthSkillTailor, true, true, []synthMat{{22051, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22068},              // L6199
	0x04EF: {"(精一)战神护手", synthSkillTailor, true, false, []synthMat{{22040, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22069},             // L6215
	0x04F2: {"(精二)霸王护手", synthSkillTailor, true, false, []synthMat{{22067, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22072},             // L6264
	0x04F3: {"(精二)贪狼护腕", synthSkillTailor, true, false, []synthMat{{22068, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22073},             // L6280
	0x04F4: {"(精二)战神护手", synthSkillTailor, true, true, []synthMat{{22069, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22074},              // L6296
	0x04F5: {"(精二)梦天护手", synthSkillTailor, true, false, []synthMat{{22070, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22075},             // L6312
	0x04F6: {"(精三)聖火护腕", synthSkillTailor, true, false, []synthMat{{22071, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22076},             // L6328
	0x04F7: {"(精三)霸王护手", synthSkillTailor, true, true, []synthMat{{22072, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22077},              // L6344
	0x04F8: {"(精三)贪狼护腕", synthSkillTailor, true, true, []synthMat{{22073, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22078},              // L6360
	0x04F9: {"(精三)战神护手", synthSkillTailor, true, false, []synthMat{{22074, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22079},             // L6376
	0x04FA: {"(精三)梦天护手", synthSkillTailor, true, false, []synthMat{{22075, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22080},             // L6392
	0x04FB: {"(精四)聖火护腕", synthSkillTailor, true, false, []synthMat{{22076, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22081},             // L6408
	0x04FC: {"(精四)霸王护手", synthSkillTailor, true, true, []synthMat{{22077, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22082},              // L6424
	0x04FD: {"(精四)贪狼护腕", synthSkillTailor, true, true, []synthMat{{22078, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22083},              // L6440
	0x04FE: {"(精四)战神护手", synthSkillTailor, true, false, []synthMat{{22079, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22084},             // L6456
	0x04FF: {"(精四)梦天护手", synthSkillTailor, true, false, []synthMat{{22080, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22085},             // L6472
	0x0500: {"(精五)聖火护腕", synthSkillTailor, true, true, []synthMat{{22081, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22086},              // L6488
	0x0501: {"(精五)霸王护手", synthSkillTailor, true, true, []synthMat{{22082, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22087},              // L6504
	0x0502: {"(精五)贪狼护腕", synthSkillTailor, true, true, []synthMat{{22083, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22088},              // L6520
	0x0503: {"(精五)战神护手", synthSkillTailor, true, false, []synthMat{{22084, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22089},             // L6536
	0x0504: {"(精五)梦天护手", synthSkillTailor, true, false, []synthMat{{22085, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22090},             // L6552
	0x0505: {"(精一)杀神盔", synthSkillTailor, true, true, []synthMat{{25043, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25055},               // L2224
	0x0506: {"(精一)天魁帽", synthSkillTailor, true, false, []synthMat{{25041, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25056},              // L2240
	0x0507: {"(精一)黄金凤头釵", synthSkillTailor, true, false, []synthMat{{25032, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25057},            // L2256
	0x0508: {"(精一)玄木簪", synthSkillTailor, true, false, []synthMat{{25037, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25058},              // L2273
	0x0509: {"(精一)飞翔帽", synthSkillTailor, true, false, []synthMat{{25040, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25059},              // L2289
	0x050A: {"(精二)杀神盔", synthSkillTailor, true, false, []synthMat{{25055, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25060},              // L2305
	0x050B: {"(精二)天魁帽", synthSkillTailor, true, false, []synthMat{{25056, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25061},              // L2321
	0x050C: {"(精二)黄金凤头钗", synthSkillTailor, true, false, []synthMat{{25057, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25062},            // L2337
	0x050D: {"(精二)玄木簪", synthSkillTailor, true, false, []synthMat{{25058, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25063},              // L2353
	0x050E: {"(精二)飞翔帽", synthSkillTailor, true, false, []synthMat{{25059, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25064},              // L2369
	0x050F: {"(精三)杀神盔", synthSkillTailor, true, true, []synthMat{{25060, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25065},               // L2385
	0x0510: {"(精三)天魁帽", synthSkillTailor, true, false, []synthMat{{25061, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25066},              // L2401
	0x0511: {"(精三)黄金凤头钗", synthSkillTailor, true, false, []synthMat{{25062, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25067},            // L2417
	0x0512: {"(精三)玄木簪", synthSkillTailor, true, false, []synthMat{{25063, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25068},              // L2433
	0x0513: {"(精三)飞翔帽", synthSkillTailor, true, false, []synthMat{{25064, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25069},              // L2449
	0x0514: {"(精四)杀神盔", synthSkillTailor, true, true, []synthMat{{25065, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25070},               // L2465
	0x0515: {"(精四)天魁帽", synthSkillTailor, true, true, []synthMat{{25066, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25071},               // L2481
	0x0516: {"(精四)黄金凤头钗", synthSkillTailor, true, false, []synthMat{{25067, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25072},            // L2497
	0x0517: {"(精四)玄木簪", synthSkillTailor, true, false, []synthMat{{25068, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25073},              // L2513
	0x0518: {"(精四)飞翔帽", synthSkillTailor, true, false, []synthMat{{25069, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25074},              // L2529
	0x0519: {"(精五)杀神盔", synthSkillTailor, true, true, []synthMat{{25070, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25075},               // L2545
	0x051A: {"(精五)天魁帽", synthSkillTailor, true, true, []synthMat{{25071, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25076},               // L2561
	0x051B: {"(精五)黄金凤头钗", synthSkillTailor, true, false, []synthMat{{25072, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25077},            // L2577
	0x051C: {"(精五)玄木簪", synthSkillTailor, true, false, []synthMat{{25073, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25078},              // L2593
	0x051D: {"(精五)飞翔帽", synthSkillTailor, true, false, []synthMat{{25074, 1}, {44333, 1}, {44169, 1}, {44015, 1}}, 25079},              // L2609
	0x051E: {"(精一)烈地靴", synthSkillTailor, true, true, []synthMat{{26061, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26070},               // L7122
	0x051F: {"(精一)艮山靴", synthSkillTailor, true, true, []synthMat{{26059, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26071},               // L7138
	0x0520: {"(精一)定心靴", synthSkillTailor, true, false, []synthMat{{26058, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26072},              // L7154
	0x0521: {"(精一)修罗靴", synthSkillTailor, true, false, []synthMat{{26057, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26073},              // L7170
	0x0522: {"(精一)飞马靴", synthSkillTailor, true, true, []synthMat{{26047, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26074},               // L7186
	0x0523: {"(精二)烈地靴", synthSkillTailor, true, false, []synthMat{{26070, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26075},              // L7202
	0x0524: {"(精二)艮山靴", synthSkillTailor, true, false, []synthMat{{26071, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26076},              // L7218
	0x0525: {"(精二)定心靴", synthSkillTailor, true, false, []synthMat{{26072, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26077},              // L7234
	0x0527: {"(精二)飞马靴", synthSkillTailor, true, false, []synthMat{{26074, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26079},              // L7266
	0x0528: {"(精三)烈地靴", synthSkillTailor, true, true, []synthMat{{26075, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26080},               // L7282
	0x0529: {"(精三)艮山靴", synthSkillTailor, true, true, []synthMat{{26076, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26081},               // L7299
	0x052A: {"(精三)定心靴", synthSkillTailor, true, false, []synthMat{{26077, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26082},              // L7316
	0x052B: {"(精三)修罗靴", synthSkillTailor, true, false, []synthMat{{26078, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26083},              // L7332
	0x052C: {"(精三)飞马靴", synthSkillTailor, true, false, []synthMat{{26079, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26084},              // L7348
	0x052D: {"(精四)烈地靴", synthSkillTailor, true, true, []synthMat{{26080, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26085},               // L7365
	0x052E: {"(精四)艮山靴", synthSkillTailor, true, false, []synthMat{{26081, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26086},              // L7381
	0x052F: {"(精四)定心靴", synthSkillTailor, true, false, []synthMat{{26082, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26087},              // L7397
	0x0530: {"(精四)修罗靴", synthSkillTailor, true, false, []synthMat{{26083, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26088},              // L7413
	0x0531: {"(精四)飞马靴", synthSkillTailor, true, false, []synthMat{{26084, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26089},              // L7429
	0x0532: {"(精五)烈地靴", synthSkillTailor, true, false, []synthMat{{26085, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26090},              // L7445
	0x0533: {"(精五)艮山靴", synthSkillTailor, true, true, []synthMat{{26086, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26091},               // L7461
	0x0534: {"(精五)定心靴", synthSkillTailor, true, false, []synthMat{{26087, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26092},              // L7477
	0x0535: {"(精五)修罗靴", synthSkillTailor, true, false, []synthMat{{26088, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26093},              // L7493
	0x0536: {"(精五)飞马靴", synthSkillTailor, true, false, []synthMat{{26089, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26094},              // L7509
	0x0538: {"(精一)巽风战甲", synthSkillTailor, true, true, []synthMat{{27113, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27135},              // L4017
	0x0539: {"(精一)梦天罗衫", synthSkillTailor, true, true, []synthMat{{27122, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27136},              // L4034
	0x053A: {"(精一)天后幻衣", synthSkillTailor, true, false, []synthMat{{27117, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27137},             // L4050
	0x053B: {"(精一)战魂服", synthSkillTailor, true, true, []synthMat{{27107, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27138},               // L4066
	0x053C: {"(精一)龙王甲", synthSkillTailor, true, false, []synthMat{{27110, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27139},              // L4082
	0x053D: {"(精一)透绿丝袄", synthSkillTailor, true, false, []synthMat{{27121, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27140},             // L4098
	0x053F: {"(精二)巽风战甲", synthSkillTailor, true, false, []synthMat{{27135, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27142},             // L4130
	0x0540: {"(精二)梦天罗衫", synthSkillTailor, true, false, []synthMat{{27136, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27143},             // L4146
	0x0541: {"(精二)天后幻衣", synthSkillTailor, true, false, []synthMat{{27137, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27144},             // L4162
	0x0542: {"(精二)战魂服", synthSkillTailor, true, false, []synthMat{{27138, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27145},              // L4178
	0x0543: {"(精二)龙王甲", synthSkillTailor, true, false, []synthMat{{27139, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27146},              // L4194
	0x0544: {"(精二)透绿丝袄", synthSkillTailor, true, false, []synthMat{{27140, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27147},             // L4210
	0x0546: {"(精三)巽风战甲", synthSkillTailor, true, true, []synthMat{{27142, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27149},              // L4242
	0x0547: {"(精三)梦天罗衫", synthSkillTailor, true, false, []synthMat{{27143, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27150},             // L4258
	0x0548: {"(精三)天后幻衣", synthSkillTailor, true, false, []synthMat{{27144, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27151},             // L4274
	0x0549: {"(精三)战魂服", synthSkillTailor, true, true, []synthMat{{27145, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27152},               // L4290
	0x054A: {"(精三)龙王甲", synthSkillTailor, true, false, []synthMat{{27146, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27153},              // L4306
	0x054B: {"(精三)透绿丝袄", synthSkillTailor, true, false, []synthMat{{27147, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27154},             // L4322
	0x054D: {"(精四)巽风战甲", synthSkillTailor, true, true, []synthMat{{27149, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27156},              // L4354
	0x054E: {"(精四)梦天罗衫", synthSkillTailor, true, false, []synthMat{{27150, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27157},             // L4370
	0x054F: {"(精四)天后幻衣", synthSkillTailor, true, false, []synthMat{{27151, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27158},             // L4386
	0x0550: {"(精四)战魂服", synthSkillTailor, true, true, []synthMat{{27152, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27159},               // L4402
	0x0551: {"(精四)龙王甲", synthSkillTailor, true, false, []synthMat{{27153, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27160},              // L4418
	0x0552: {"(精四)透绿丝袄", synthSkillTailor, true, false, []synthMat{{27154, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27161},             // L4434
	0x0554: {"(精五)巽风战甲", synthSkillTailor, true, true, []synthMat{{27156, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27163},              // L4466
	0x0555: {"(精五)梦天罗衫", synthSkillTailor, true, false, []synthMat{{27157, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27164},             // L4482
	0x0556: {"(精五)天后幻衣", synthSkillTailor, true, false, []synthMat{{27158, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27165},             // L4498
	0x0557: {"(精五)战魂服", synthSkillTailor, true, true, []synthMat{{27159, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27166},               // L4514
	0x0558: {"(精五)龙王甲", synthSkillTailor, true, true, []synthMat{{27160, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27167},               // L4530
	0x0559: {"(精五)透绿丝袄", synthSkillTailor, true, false, []synthMat{{27161, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27168},             // L4546
	0x071B: {"(精六)破坛披风", synthSkillTailor, true, true, []synthMat{{20077, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20801},  // L18130
	0x071C: {"(精六)破军披风", synthSkillTailor, true, true, []synthMat{{20078, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20802},  // L18152
	0x071D: {"(精六)乌金披风", synthSkillTailor, true, true, []synthMat{{20079, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20803},  // L18174
	0x071E: {"(精六)梦云披风", synthSkillTailor, true, true, []synthMat{{20080, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20804},  // L18196
	0x071F: {"(精六)白金披风", synthSkillTailor, true, true, []synthMat{{20081, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20805},  // L18218
	0x0720: {"(精七)破坛披风", synthSkillTailor, true, true, []synthMat{{20801, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20806},  // L18240
	0x0721: {"(精七)破军披风", synthSkillTailor, true, true, []synthMat{{20802, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20807},  // L18262
	0x0722: {"(精七)乌金披风", synthSkillTailor, true, true, []synthMat{{20803, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20808},  // L18284
	0x0723: {"(精七)梦云披风", synthSkillTailor, true, true, []synthMat{{20804, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20809},  // L18306
	0x0724: {"(精七)白金披风", synthSkillTailor, true, true, []synthMat{{20805, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20810},  // L18328
	0x0725: {"(精八)破坛披风", synthSkillTailor, true, true, []synthMat{{20806, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20811},  // L18350
	0x0726: {"(精八)破军披风", synthSkillTailor, true, true, []synthMat{{20807, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20812},  // L18372
	0x0727: {"(精八)乌金披风", synthSkillTailor, true, true, []synthMat{{20808, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20813},  // L18394
	0x0728: {"(精八)梦云披风", synthSkillTailor, true, true, []synthMat{{20809, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20814},  // L18416
	0x0729: {"(精八)白金披风", synthSkillTailor, true, true, []synthMat{{20810, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20815},  // L18438
	0x072A: {"(精九)破坛披风", synthSkillTailor, true, true, []synthMat{{20811, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20816},  // L18460
	0x072B: {"(精九)破军披风", synthSkillTailor, true, true, []synthMat{{20812, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20817},  // L18482
	0x072C: {"(精九)乌金披风", synthSkillTailor, true, true, []synthMat{{20813, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20818},  // L18504
	0x072D: {"(精九)梦云披风", synthSkillTailor, true, true, []synthMat{{20814, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20819},  // L18526
	0x072E: {"(精九)白金披风", synthSkillTailor, true, true, []synthMat{{20815, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20820},  // L18548
	0x072F: {"(精十)破坛披风", synthSkillTailor, true, true, []synthMat{{20816, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20821},  // L18570
	0x0730: {"(精十)破军披风", synthSkillTailor, true, true, []synthMat{{20817, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20822},  // L18592
	0x0731: {"(精十)乌金披风", synthSkillTailor, true, true, []synthMat{{20818, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20823},  // L18614
	0x0732: {"(精十)梦云披风", synthSkillTailor, true, true, []synthMat{{20819, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20824},  // L18636
	0x0733: {"(精十)白金披风", synthSkillTailor, true, true, []synthMat{{20820, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 20825},  // L18658
	0x0734: {"(精六)圣火护腕", synthSkillTailor, true, true, []synthMat{{22086, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22801},              // L18680
	0x0735: {"(精六)霸王护手", synthSkillTailor, true, true, []synthMat{{22087, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22802},              // L18701
	0x0736: {"(精六)贪狼护腕", synthSkillTailor, true, true, []synthMat{{22088, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22803},              // L18722
	0x0737: {"(精六)战神护手", synthSkillTailor, true, true, []synthMat{{22089, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22804},              // L18743
	0x0738: {"(精六)梦天护手", synthSkillTailor, true, true, []synthMat{{22090, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22805},              // L18764
	0x0739: {"(精七)圣火护腕", synthSkillTailor, true, true, []synthMat{{22801, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22806},              // L18785
	0x073A: {"(精七)霸王护手", synthSkillTailor, true, true, []synthMat{{22802, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22807},              // L18806
	0x073B: {"(精七)贪狼护腕", synthSkillTailor, true, true, []synthMat{{22803, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22808},              // L18827
	0x073C: {"(精七)战神护手", synthSkillTailor, true, true, []synthMat{{22804, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22809},              // L18848
	0x073D: {"(精七)梦天护手", synthSkillTailor, true, true, []synthMat{{22805, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22810},              // L18869
	0x073E: {"(精八)圣火护腕", synthSkillTailor, true, true, []synthMat{{22806, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22811},              // L18890
	0x073F: {"(精八)霸王护手", synthSkillTailor, true, true, []synthMat{{22807, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22812},              // L18911
	0x0740: {"(精八)贪狼护腕", synthSkillTailor, true, true, []synthMat{{22808, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22813},              // L18932
	0x0741: {"(精八)战神护手", synthSkillTailor, true, true, []synthMat{{22809, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22814},              // L18953
	0x0742: {"(精八)梦天护手", synthSkillTailor, true, true, []synthMat{{22810, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22815},              // L18974
	0x0743: {"(精九)圣火护腕", synthSkillTailor, true, true, []synthMat{{22811, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22816},              // L18995
	0x0744: {"(精九)霸王护手", synthSkillTailor, true, true, []synthMat{{22812, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22817},              // L19016
	0x0745: {"(精九)贪狼护腕", synthSkillTailor, true, true, []synthMat{{22813, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22818},              // L19037
	0x0746: {"(精九)战神护手", synthSkillTailor, true, true, []synthMat{{22814, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22819},              // L19058
	0x0747: {"(精九)梦天护手", synthSkillTailor, true, true, []synthMat{{22815, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22820},              // L19079
	0x0748: {"(精十)圣火护腕", synthSkillTailor, true, true, []synthMat{{22816, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22821},              // L19100
	0x0749: {"(精十)霸王护手", synthSkillTailor, true, true, []synthMat{{22817, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22822},              // L19121
	0x074A: {"(精十)贪狼护腕", synthSkillTailor, true, true, []synthMat{{22818, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22823},              // L19142
	0x074B: {"(精十)战神护手", synthSkillTailor, true, true, []synthMat{{22819, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22824},              // L19163
	0x074C: {"(精十)梦天护手", synthSkillTailor, true, true, []synthMat{{22820, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 22825},              // L19184
	0x074D: {"(精六)灭神盔", synthSkillTailor, true, true, []synthMat{{25075, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25801},   // L16811
	0x074E: {"(精六)天魁帽", synthSkillTailor, true, true, []synthMat{{25076, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25802},   // L16920
	0x074F: {"(精六)黄金凤头钗", synthSkillTailor, true, true, []synthMat{{25077, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25803}, // L17030
	0x0750: {"(精六)玄木簪", synthSkillTailor, true, true, []synthMat{{25078, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25804},   // L17140
	0x0751: {"(精六)飞翔帽", synthSkillTailor, true, true, []synthMat{{25079, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25805},   // L17250
	0x0752: {"(精七)灭神盔", synthSkillTailor, true, true, []synthMat{{25801, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25806},   // L16832
	0x0753: {"(精七)天魁帽", synthSkillTailor, true, true, []synthMat{{25802, 1}, {44015, 1}, {44025, 1}, {44169, 1}, {44333, 1}}, 25807},   // L16942
	0x0754: {"(精七)黄金凤头钗", synthSkillTailor, true, true, []synthMat{{25803, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25808}, // L17052
	0x0755: {"(精七)玄木簪", synthSkillTailor, true, true, []synthMat{{25804, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25809},   // L17162
	0x0756: {"(精七)飞翔帽", synthSkillTailor, true, true, []synthMat{{25805, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25810},   // L17272
	0x0757: {"(精八)灭神盔", synthSkillTailor, true, true, []synthMat{{25806, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25811},   // L16854
	0x0758: {"(精八)天魁帽", synthSkillTailor, true, true, []synthMat{{25807, 1}, {44015, 1}, {44025, 1}, {44169, 1}, {44333, 1}}, 25812},   // L16964
	0x0759: {"(精八)黄金凤头钗", synthSkillTailor, true, true, []synthMat{{25808, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25813}, // L17074
	0x075A: {"(精八)玄木簪", synthSkillTailor, true, true, []synthMat{{25809, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25814},   // L17184
	0x075B: {"(精八)飞翔帽", synthSkillTailor, true, true, []synthMat{{25810, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25815},   // L17294
	0x075C: {"(精九)灭神盔", synthSkillTailor, true, true, []synthMat{{25811, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25816},   // L16876
	0x075D: {"(精九)天魁帽", synthSkillTailor, true, true, []synthMat{{25812, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25817},   // L16986
	0x075E: {"(精九)黄金凤头钗", synthSkillTailor, true, true, []synthMat{{25813, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25818}, // L17096
	0x075F: {"(精九)玄木簪", synthSkillTailor, true, true, []synthMat{{25814, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25819},   // L17206
	0x0760: {"(精九)飞翔帽", synthSkillTailor, true, true, []synthMat{{25815, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25820},   // L17316
	0x0761: {"(精十)灭神盔", synthSkillTailor, true, true, []synthMat{{25816, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25821},   // L16898
	0x0762: {"(精十)天魁帽", synthSkillTailor, true, true, []synthMat{{25817, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25822},   // L17008
	0x0763: {"(精十)黄金凤头钗", synthSkillTailor, true, true, []synthMat{{25818, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25823}, // L17118
	0x0764: {"(精十)玄木簪", synthSkillTailor, true, true, []synthMat{{25819, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25824},   // L17228
	0x0765: {"(精十)飞翔帽", synthSkillTailor, true, true, []synthMat{{25820, 1}, {44333, 1}, {44169, 1}, {44015, 1}, {44025, 1}}, 25825},   // L17338
	0x0766: {"(精六)烈地靴", synthSkillTailor, true, true, []synthMat{{26090, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26801},               // L19205
	0x0767: {"(精六)艮山靴", synthSkillTailor, true, true, []synthMat{{26091, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26802},               // L19226
	0x0768: {"(精六)定心靴", synthSkillTailor, true, true, []synthMat{{26092, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26803},               // L19247
	0x0769: {"(精六)修罗靴", synthSkillTailor, true, true, []synthMat{{26093, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26804},               // L19268
	0x076A: {"(精六)飞马靴", synthSkillTailor, true, true, []synthMat{{26094, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26805},               // L19289
	0x076B: {"(精七)烈地靴", synthSkillTailor, true, true, []synthMat{{26801, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26806},               // L19310
	0x076C: {"(精七)艮山靴", synthSkillTailor, true, true, []synthMat{{26802, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26807},               // L19331
	0x076D: {"(精七)定心靴", synthSkillTailor, true, true, []synthMat{{26803, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26808},               // L19352
	0x076E: {"(精七)修罗靴", synthSkillTailor, true, true, []synthMat{{26804, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26809},               // L19373
	0x076F: {"(精七)飞马靴", synthSkillTailor, true, true, []synthMat{{26805, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26810},               // L19394
	0x0770: {"(精八)烈地靴", synthSkillTailor, true, true, []synthMat{{26806, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26811},               // L19415
	0x0771: {"(精八)艮山靴", synthSkillTailor, true, true, []synthMat{{26807, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26812},               // L19436
	0x0772: {"(精八)定心靴", synthSkillTailor, true, true, []synthMat{{26808, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26813},               // L19457
	0x0773: {"(精八)修罗靴", synthSkillTailor, true, true, []synthMat{{26809, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26814},               // L19478
	0x0774: {"(精八)飞马靴", synthSkillTailor, true, true, []synthMat{{26810, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26815},               // L19499
	0x0775: {"(精九)烈地靴", synthSkillTailor, true, true, []synthMat{{26811, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26816},               // L19520
	0x0776: {"(精九)艮山靴", synthSkillTailor, true, true, []synthMat{{26812, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26817},               // L19541
	0x0777: {"(精九)定心靴", synthSkillTailor, true, true, []synthMat{{26813, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26818},               // L19562
	0x0778: {"(精九)修罗靴", synthSkillTailor, true, true, []synthMat{{26814, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26819},               // L19583
	0x0779: {"(精九)飞马靴", synthSkillTailor, true, true, []synthMat{{26815, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26820},               // L19604
	0x077A: {"(精十)烈地靴", synthSkillTailor, true, true, []synthMat{{26816, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26821},               // L19625
	0x077B: {"(精十)艮山靴", synthSkillTailor, true, true, []synthMat{{26817, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26822},               // L19646
	0x077C: {"(精十)定心靴", synthSkillTailor, true, true, []synthMat{{26818, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26823},               // L19667
	0x077D: {"(精十)修罗靴", synthSkillTailor, true, true, []synthMat{{26819, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26824},               // L19688
	0x077E: {"(精十)飞马靴", synthSkillTailor, true, true, []synthMat{{26820, 1}, {44333, 1}, {44015, 1}, {44025, 2}}, 26825},               // L19709
	0x077F: {"(精六)幻甲", synthSkillTailor, true, true, []synthMat{{27162, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27801},    // L17360
	0x0780: {"(精六)巽风战甲", synthSkillTailor, true, true, []synthMat{{27163, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27802},  // L17382
	0x0781: {"(精六)梦天罗衫", synthSkillTailor, true, true, []synthMat{{27164, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27803},  // L17404
	0x0782: {"(精六)天后幻衣", synthSkillTailor, true, true, []synthMat{{27165, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27804},  // L17426
	0x0783: {"(精六)战魂服", synthSkillTailor, true, true, []synthMat{{27166, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27805},   // L17448
	0x0784: {"(精六)龙王甲", synthSkillTailor, true, true, []synthMat{{27167, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27806},   // L17470
	0x0785: {"(精六)透绿丝袄", synthSkillTailor, true, true, []synthMat{{27168, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27807},  // L17492
	0x0786: {"(精七)幻甲", synthSkillTailor, true, true, []synthMat{{27801, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27808},    // L17514
	0x0787: {"(精七)巽风战甲", synthSkillTailor, true, true, []synthMat{{27802, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27809},  // L17536
	0x0788: {"(精七)梦天罗衫", synthSkillTailor, true, true, []synthMat{{27803, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27810},  // L17558
	0x0789: {"(精七)天后幻衣", synthSkillTailor, true, true, []synthMat{{27804, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27811},  // L17580
	0x078A: {"(精七)战魂服", synthSkillTailor, true, true, []synthMat{{27805, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27812},   // L17602
	0x078B: {"(精七)龙王甲", synthSkillTailor, true, true, []synthMat{{27806, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27813},   // L17624
	0x078C: {"(精七)透绿丝袄", synthSkillTailor, true, true, []synthMat{{27807, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27814},  // L17646
	0x078D: {"(精八)幻甲", synthSkillTailor, true, true, []synthMat{{27808, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27815},    // L17668
	0x078E: {"(精八)巽风战甲", synthSkillTailor, true, true, []synthMat{{27809, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27816},  // L17690
	0x078F: {"(精八)梦天罗衫", synthSkillTailor, true, true, []synthMat{{27810, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27817},  // L17712
	0x0790: {"(精八)天后幻衣", synthSkillTailor, true, true, []synthMat{{27811, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27818},  // L17734
	0x0791: {"(精八)战魂服", synthSkillTailor, true, true, []synthMat{{27812, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27819},   // L17756
	0x0792: {"(精八)龙王甲", synthSkillTailor, true, true, []synthMat{{27813, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27820},   // L17778
	0x0793: {"(精八)透绿丝袄", synthSkillTailor, true, true, []synthMat{{27814, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27821},  // L17800
	0x0794: {"(精九)幻甲", synthSkillTailor, true, true, []synthMat{{27815, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27822},    // L17822
	0x0795: {"(精九)巽风战甲", synthSkillTailor, true, true, []synthMat{{27816, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27823},  // L17844
	0x0796: {"(精九)梦天罗衫", synthSkillTailor, true, true, []synthMat{{27817, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27824},  // L17866
	0x0797: {"(精九)天后幻衣", synthSkillTailor, true, true, []synthMat{{27818, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27825},  // L17888
	0x0798: {"(精九)战魂服", synthSkillTailor, true, true, []synthMat{{27819, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27826},   // L17910
	0x0799: {"(精九)龙王甲", synthSkillTailor, true, true, []synthMat{{27820, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27827},   // L17932
	0x079A: {"(精九)透绿丝袄", synthSkillTailor, true, true, []synthMat{{27821, 1}, {44015, 1}, {44025, 1}, {44333, 1}, {44335, 1}}, 27828},  // L17954
	0x079B: {"(精十)幻甲", synthSkillTailor, true, true, []synthMat{{27822, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27829},    // L17976
	0x079C: {"(精十)巽风战甲", synthSkillTailor, true, true, []synthMat{{27823, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27830},  // L17998
	0x079D: {"(精十)梦天罗衫", synthSkillTailor, true, true, []synthMat{{27824, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27831},  // L18020
	0x079E: {"(精十)天后幻衣", synthSkillTailor, true, true, []synthMat{{27825, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27832},  // L18042
	0x079F: {"(精十)战魂服", synthSkillTailor, true, true, []synthMat{{27826, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27833},   // L18064
	0x07A0: {"(精十)龙王甲", synthSkillTailor, true, true, []synthMat{{27827, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27834},   // L18086
	0x07A1: {"(精十)透绿丝袄", synthSkillTailor, true, true, []synthMat{{27828, 1}, {44333, 1}, {44335, 1}, {44015, 1}, {44025, 1}}, 27835},  // L18108
	0x04EC: {"(精一)聖火护腕", synthSkillTailor, true, false, []synthMat{{22054, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22066},             // L6167
	0x04F0: {"(精一)梦天护手", synthSkillTailor, true, false, []synthMat{{22049, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22070},             // L6231
	0x04F1: {"(精二)聖火护腕", synthSkillTailor, true, false, []synthMat{{22066, 1}, {44333, 1}, {44025, 1}, {44015, 1}}, 22071},             // L6247
	0x0537: {"(精一)幻甲", synthSkillTailor, true, false, []synthMat{{27116, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27134},               // L4001
	0x053E: {"(精二)幻甲", synthSkillTailor, true, false, []synthMat{{27134, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27141},               // L4114
	0x0545: {"(精三)幻甲", synthSkillTailor, true, false, []synthMat{{27141, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27148},               // L4226
	0x054C: {"(精四)幻甲", synthSkillTailor, true, false, []synthMat{{27148, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27155},               // L4338
	0x0553: {"(精五)幻甲", synthSkillTailor, true, false, []synthMat{{27155, 1}, {44333, 1}, {44335, 1}, {44015, 1}}, 27162},               // L4450
	0x05FF: {"(强化)震天披风", synthSkillTailor, true, false, []synthMat{{20050, 1}, {44333, 4}, {44335, 1}}, 20083},                         // L5541
	0x0600: {"(强化)震天护手", synthSkillTailor, true, false, []synthMat{{22059, 1}, {44025, 1}, {44333, 4}}, 22092},                         // L6568
	0x0603: {"(强化)震天盔", synthSkillTailor, true, false, []synthMat{{25048, 1}, {44333, 4}, {44169, 1}}, 25081},                          // L2625
	0x0604: {"(强化)震天靴", synthSkillTailor, true, false, []synthMat{{26063, 1}, {44333, 4}, {44025, 1}}, 26096},                          // L7525
	0x0605: {"(强化)震天甲", synthSkillTailor, true, false, []synthMat{{27127, 1}, {44333, 2}, {44335, 4}}, 27170},                          // L4562
	0x0526: {"(精二)修罗靴", synthSkillTailor, true, false, []synthMat{{26073, 1}, {44015, 1}, {44333, 1}, {44025, 1}}, 26078},              // L7250

	// ---- 铸剑：槽 07 铸剑，先涨熟练度再判定 ----
	// 私服 `合成物品.ecode:70-24720`。材料量取 `合成技能删除物品` 的实际扣除数；
	// 私服若干分支的 `查询物品 <N` 与扣除数不一致（如 93 01 拳击手套），本服按实际扣除记。
	// 重复配方号按私服 .判断 链只保留第一条可达分支（如 C4 01 归裁缝「正气披风」）。
	0x0078: {"匕首", synthSkillSword, true, false, []synthMat{{44021, 1}, {44157, 2}}, 12001},              // L70
	0x0002: {"卜刀", synthSkillSword, true, false, []synthMat{{44021, 1}, {44157, 3}}, 11002},              // L7540
	0x018D: {"手指虎", synthSkillSword, true, false, []synthMat{{44021, 5}, {44157, 5}}, 18001},             // L7554
	0x018E: {"掌心虎", synthSkillSword, true, false, []synthMat{{44020, 2}, {44021, 8}, {44157, 5}}, 18002}, // L7568
	0x018F: {"铁爪", synthSkillSword, true, false, []synthMat{{44020, 7}, {44021, 4}, {44157, 5}}, 18003},  // L7583
	0x0190: {"钢爪", synthSkillSword, true, false,
		[]synthMat{{44019, 1}, {44020, 7}, {44157, 5}, {44021, 2}}, 18004}, // L7598
	0x0191: {"搏击手套", synthSkillSword, true, false,
		[]synthMat{{44019, 5}, {44018, 3}, {44157, 5}, {44021, 4}}, 18005}, // L7614
	0x0192: {"混元爪", synthSkillSword, true, false,
		[]synthMat{{44016, 7}, {44017, 5}, {44018, 3}, {44158, 5}}, 18006}, // L7630
	0x0193: {"拳击手套", synthSkillSword, true, false,
		[]synthMat{{44015, 2}, {44017, 5}, {44018, 5}, {44016, 5}, {44158, 5}}, 18007}, // L7646
	0x0194: {"流星指", synthSkillSword, true, false,
		[]synthMat{{44015, 4}, {44017, 1}, {44018, 1}, {44016, 7}, {44160, 5}}, 18008}, // L7663
	0x0195: {"万劫指", synthSkillSword, true, false,
		[]synthMat{{44015, 6}, {44016, 4}, {44017, 2}, {44018, 1}, {44161, 5}}, 18009}, // L7680
	0x01A1: {"灵犀指", synthSkillSword, true, false,
		[]synthMat{{44015, 1}, {44017, 5}, {44018, 5}, {44016, 5}, {44158, 5}}, 18024}, // L7697
	0x01A2: {"金龙爪", synthSkillSword, true, false,
		[]synthMat{{44015, 6}, {44017, 5}, {44018, 2}, {44016, 8}, {44160, 5}}, 18025}, // L7714
	0x01A3: {"木龙爪", synthSkillSword, true, false,
		[]synthMat{{44015, 5}, {44017, 5}, {44018, 3}, {44016, 8}, {44160, 5}}, 18026}, // L7731
	0x01A4: {"水龙爪", synthSkillSword, true, false,
		[]synthMat{{44015, 4}, {44017, 1}, {44018, 1}, {44016, 7}, {44160, 5}}, 18027}, // L7748
	0x01A5: {"火龙爪", synthSkillSword, true, false,
		[]synthMat{{44015, 3}, {44017, 6}, {44018, 4}, {44016, 6}, {44160, 5}}, 18028}, // L7765
	0x01A6: {"土龙爪", synthSkillSword, true, false,
		[]synthMat{{44015, 2}, {44016, 5}, {44017, 5}, {44018, 5}, {44158, 5}}, 18029}, // L7782
	0x01A7: {"五尊爪", synthSkillSword, true, false,
		[]synthMat{{44015, 10}, {44016, 10}, {44017, 8}, {44018, 7}, {44158, 5}}, 18030}, // L7799
	0x01A8: {"(强化)搏击手套", synthSkillSword, true, false, []synthMat{{18005, 1}, {44025, 3}, {44170, 5}}, 18032}, // L7816
	0x01AA: {"(强化)拳击手套", synthSkillSword, true, false, []synthMat{{18007, 1}, {44025, 3}, {44170, 5}}, 18034}, // L7831
	0x01AC: {"(强化)万劫指", synthSkillSword, true, false, []synthMat{{18009, 1}, {44025, 3}, {44170, 5}}, 18036},  // L7846
	0x01A9: {"(强化)混元爪", synthSkillSword, true, false, []synthMat{{18006, 1}, {44025, 3}, {44170, 5}}, 18033},  // L7862
	0x01AB: {"(强化)流星指", synthSkillSword, true, false, []synthMat{{18008, 1}, {44025, 3}, {44170, 5}}, 18035},  // L7877
	0x01AD: {"(强化)修罗爪", synthSkillSword, true, false, []synthMat{{18011, 1}, {44025, 3}, {44170, 5}}, 18037},  // L7893
	0x01AE: {"(强化)破军爪", synthSkillSword, true, false, []synthMat{{18013, 1}, {44025, 3}, {44170, 5}}, 18038},  // L7908
	0x01AF: {"(强化)贪狼爪", synthSkillSword, true, false, []synthMat{{18014, 1}, {44025, 3}, {44170, 5}}, 18039},  // L7923
	0x01B0: {"(强化)天魁爪", synthSkillSword, true, false, []synthMat{{18015, 1}, {44025, 3}, {44170, 5}}, 18040},  // L7938
	0x01B1: {"(强化)艮山爪", synthSkillSword, true, false, []synthMat{{18016, 1}, {44025, 3}, {44170, 5}}, 18041},  // L7953
	0x01B2: {"(强化)巽风爪", synthSkillSword, true, false, []synthMat{{18017, 1}, {44025, 3}, {44170, 5}}, 18042},  // L7968
	0x01B3: {"(强化)玄武爪", synthSkillSword, true, false, []synthMat{{18018, 1}, {44025, 3}, {44170, 5}}, 18043},  // L7983
	0x01B4: {"(强化)朱雀爪", synthSkillSword, true, false, []synthMat{{18019, 1}, {44025, 3}, {44170, 5}}, 18044},  // L7998
	0x01B5: {"(强化)白虎爪", synthSkillSword, true, false, []synthMat{{18020, 1}, {44025, 3}, {44170, 5}}, 18045},  // L8013
	0x01B7: {"(强化)青龙爪", synthSkillSword, true, false, []synthMat{{18022, 1}, {44025, 3}, {44170, 5}}, 18047},  // L8028
	0x01B8: {"(强化)天宝爪", synthSkillSword, true, false, []synthMat{{18023, 1}, {44025, 3}, {44170, 5}}, 18048},  // L8044
	0x01B9: {"(强化)灵犀指", synthSkillSword, true, false, []synthMat{{18024, 1}, {44025, 3}, {44170, 5}}, 18049},  // L8061
	0x01BA: {"(强化)金龙爪", synthSkillSword, true, false, []synthMat{{18025, 1}, {44025, 3}, {44170, 5}}, 18050},  // L8076
	0x01BB: {"(强化)木龙爪", synthSkillSword, true, false, []synthMat{{18026, 1}, {44025, 3}, {44170, 5}}, 18051},  // L8091
	0x01BC: {"(强化)水龙爪", synthSkillSword, true, false, []synthMat{{18027, 1}, {44025, 3}, {44170, 5}}, 18052},  // L8106
	0x01BF: {"(强化)五尊爪", synthSkillSword, true, false, []synthMat{{18030, 1}, {44025, 3}, {44170, 5}}, 18055},  // L8121
	0x04AF: {"阴阳爪", synthSkillSword, true, false,
		[]synthMat{{44015, 4}, {18026, 1}, {23014, 1}, {23015, 1}, {44161, 5}}, 18067}, // L8136
	0x04B0: {"无极爪", synthSkillSword, true, true,
		[]synthMat{{44015, 4}, {18026, 1}, {23010, 1}, {23007, 1}, {44161, 5}}, 18068}, // L8153
	0x04B1: {"枯荣爪", synthSkillSword, true, false,
		[]synthMat{{44015, 4}, {18026, 1}, {23012, 1}, {23006, 1}, {44161, 5}}, 18069}, // L8170
	0x0596: {"(精一)阴阳爪", synthSkillSword, true, true,
		[]synthMat{{18067, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18079}, // L8187
	0x0598: {"(精一)枯荣爪", synthSkillSword, true, true,
		[]synthMat{{18069, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18081}, // L8203
	0x0597: {"(精一)无极爪", synthSkillSword, true, false,
		[]synthMat{{18068, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18080}, // L8220
	0x0599: {"(精二)阴阳爪", synthSkillSword, true, true,
		[]synthMat{{18079, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18082}, // L8236
	0x059A: {"(精二)无极爪", synthSkillSword, true, false,
		[]synthMat{{18080, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18083}, // L8252
	0x059B: {"(精二)枯荣爪", synthSkillSword, true, false,
		[]synthMat{{18081, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18084}, // L8269
	0x059C: {"(精三)阴阳爪", synthSkillSword, true, true,
		[]synthMat{{18082, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18085}, // L8285
	0x059D: {"(精三)无极爪", synthSkillSword, true, true,
		[]synthMat{{18083, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18086}, // L8301
	0x059E: {"(精三)枯荣爪", synthSkillSword, true, true,
		[]synthMat{{18084, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18087}, // L8317
	0x059F: {"(精四)阴阳爪", synthSkillSword, true, true,
		[]synthMat{{18085, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18088}, // L8334
	0x05A0: {"(精四)无极爪", synthSkillSword, true, true,
		[]synthMat{{18086, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18089}, // L8350
	0x05A1: {"(精四)枯荣爪", synthSkillSword, true, true,
		[]synthMat{{18087, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18090}, // L8366
	0x05A2: {"(精五)阴阳爪", synthSkillSword, true, true,
		[]synthMat{{18088, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18091}, // L8382
	0x05A3: {"(精五)无极爪", synthSkillSword, true, true,
		[]synthMat{{18089, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18092}, // L8398
	0x05A4: {"(精五)枯荣爪", synthSkillSword, true, true,
		[]synthMat{{18090, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18093}, // L8414
	0x05F0: {"(精一)五尊爪", synthSkillSword, true, false,
		[]synthMat{{18055, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18094}, // L8430
	0x05F1: {"(精一)金龙爪", synthSkillSword, true, false,
		[]synthMat{{18050, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18095}, // L8446
	0x05F2: {"(精一)万劫指", synthSkillSword, true, false,
		[]synthMat{{18036, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18096}, // L8462
	0x05F3: {"(精二)五尊爪", synthSkillSword, true, false,
		[]synthMat{{18094, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18097}, // L8478
	0x05F4: {"(精二)金龙爪", synthSkillSword, true, false,
		[]synthMat{{18095, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18098}, // L8494
	0x05F5: {"(精二)万劫指", synthSkillSword, true, false,
		[]synthMat{{18096, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18099}, // L8510
	0x05F6: {"(精三)五尊爪", synthSkillSword, true, false,
		[]synthMat{{18097, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18100}, // L8526
	0x05F7: {"(精三)金龙爪", synthSkillSword, true, false,
		[]synthMat{{18098, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18101}, // L8542
	0x05F8: {"(精三)万劫指", synthSkillSword, true, false,
		[]synthMat{{18099, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18102}, // L8558
	0x05F9: {"(精四)五尊爪", synthSkillSword, true, false,
		[]synthMat{{18100, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18103}, // L8574
	0x05FA: {"(精四)金龙爪", synthSkillSword, true, false,
		[]synthMat{{18101, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18104}, // L8590
	0x05FB: {"(精四)万劫指", synthSkillSword, true, false,
		[]synthMat{{18102, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18105}, // L8606
	0x05FC: {"(精五)五尊爪", synthSkillSword, true, false,
		[]synthMat{{18103, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18106}, // L8622
	0x05FD: {"(精五)金龙爪", synthSkillSword, true, false,
		[]synthMat{{18104, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18107}, // L8638
	0x05FE: {"(精五)万劫指", synthSkillSword, true, false,
		[]synthMat{{18105, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 18108}, // L8654
	0x007A: {"铁剑", synthSkillSword, true, false, []synthMat{{44020, 1}, {44021, 1}, {44157, 5}}, 12003}, // L8684
	0x007B: {"新月匕首", synthSkillSword, true, false, []synthMat{{44020, 2}, {44157, 5}}, 12004},           // L8699
	0x007C: {"秦剑", synthSkillSword, true, false, []synthMat{{44021, 2}, {44020, 2}, {44158, 5}}, 12005}, // L8713
	0x007D: {"黑剑", synthSkillSword, true, false, []synthMat{{44019, 1}, {44020, 2}, {44158, 5}}, 12006}, // L8728
	0x007E: {"金柄匕首", synthSkillSword, true, false,
		[]synthMat{{44019, 3}, {44020, 1}, {44021, 2}, {44159, 5}}, 12007}, // L8743
	0x007F: {"冷凝剑", synthSkillSword, true, false,
		[]synthMat{{44019, 3}, {44020, 2}, {44021, 1}, {44159, 5}}, 12008}, // L8760
	0x0080: {"玉石短剑", synthSkillSword, true, false,
		[]synthMat{{44018, 3}, {44019, 1}, {44020, 2}, {44159, 5}}, 12009}, // L8776
	0x0082: {"楚王剑", synthSkillSword, true, false,
		[]synthMat{{44018, 3}, {44019, 2}, {44020, 2}, {44159, 5}}, 12011}, // L8808
	0x0083: {"白龙剑", synthSkillSword, true, false,
		[]synthMat{{44017, 1}, {44018, 3}, {44020, 2}, {44159, 5}}, 12012}, // L8824
	0x0084: {"夫差剑", synthSkillSword, true, false,
		[]synthMat{{44016, 5}, {44017, 3}, {44018, 2}, {44019, 1}, {44160, 5}}, 12013}, // L8840
	0x0085: {"龙泉剑", synthSkillSword, true, false,
		[]synthMat{{44016, 6}, {44017, 4}, {44018, 2}, {44019, 1}, {44160, 5}}, 12014}, // L8857
	0x0086: {"工布剑", synthSkillSword, true, false,
		[]synthMat{{44015, 3}, {44016, 3}, {44017, 6}, {44160, 5}}, 12015}, // L8874
	0x0087: {"真武剑", synthSkillSword, true, false,
		[]synthMat{{44015, 3}, {44016, 5}, {44017, 2}, {44018, 3}, {44160, 5}}, 12016}, // L8890
	0x008D: {"西洋剑", synthSkillSword, true, false,
		[]synthMat{{44015, 3}, {44018, 5}, {44019, 2}, {44160, 5}}, 12022}, // L8907
	0x008F: {"回部古剑", synthSkillSword, true, false,
		[]synthMat{{44159, 5}, {44020, 3}, {44018, 3}, {44019, 2}}, 12024}, // L8923
	0x0090: {"湛卢剑", synthSkillSword, true, false,
		[]synthMat{{44015, 6}, {44016, 3}, {44017, 2}, {44018, 2}, {44161, 5}}, 12025}, // L8939
	0x0091: {"纯钧剑", synthSkillSword, true, false,
		[]synthMat{{44015, 6}, {44016, 2}, {44017, 4}, {44018, 2}, {44161, 5}}, 12026}, // L8956
	0x0092: {"胜邪剑", synthSkillSword, true, false,
		[]synthMat{{44015, 4}, {12025, 1}, {23004, 1}, {23005, 1}, {44161, 5}}, 12027}, // L8973
	0x0093: {"巨阙剑", synthSkillSword, true, false,
		[]synthMat{{44015, 3}, {44016, 3}, {44017, 5}, {44018, 1}, {44160, 5}}, 12028}, // L8990
	0x0094: {"鱼肠剑", synthSkillSword, true, false,
		[]synthMat{{44015, 3}, {44016, 5}, {44017, 3}, {44018, 2}, {44160, 5}}, 12029}, // L9007
	0x0095: {"烈焰剑", synthSkillSword, true, false,
		[]synthMat{{44017, 1}, {44018, 3}, {44020, 2}, {44159, 5}}, 12030}, // L9024
	0x0096: {"龙火剑", synthSkillSword, true, false,
		[]synthMat{{44016, 5}, {44017, 4}, {44018, 2}, {44019, 2}, {44160, 5}}, 12031}, // L9040
	0x0098: {"白剑", synthSkillSword, true, false,
		[]synthMat{{44018, 1}, {44019, 2}, {44020, 2}, {44159, 5}}, 12033}, // L9057
	0x0099: {"墨剑", synthSkillSword, true, false,
		[]synthMat{{44018, 1}, {44019, 2}, {44020, 2}, {44159, 5}}, 12034}, // L9073
	0x009A: {"松纹剑", synthSkillSword, true, false, []synthMat{{44020, 2}, {44021, 1}, {44158, 5}}, 12035}, // L9089
	0x009B: {"碧水剑", synthSkillSword, true, false, []synthMat{{44020, 3}, {44158, 5}}, 12036},             // L9104
	0x009C: {"干将剑", synthSkillSword, true, false,
		[]synthMat{{44015, 4}, {12017, 1}, {23006, 1}, {23007, 1}, {44161, 5}}, 12037}, // L9118
	0x009D: {"莫邪剑", synthSkillSword, true, false,
		[]synthMat{{44015, 4}, {12018, 1}, {23008, 1}, {23009, 1}, {44161, 5}}, 12038}, // L9135
	0x009E: {"泰阿剑", synthSkillSword, true, false,
		[]synthMat{{44015, 4}, {12026, 1}, {23010, 1}, {23011, 1}, {44161, 5}}, 12039}, // L9152
	0x009F: {"龙渊剑", synthSkillSword, true, false,
		[]synthMat{{44015, 4}, {12025, 1}, {23012, 1}, {23013, 1}, {44161, 5}}, 12040}, // L9169
	0x00A0: {"玉剑", synthSkillSword, true, false, []synthMat{{44020, 1}, {44021, 1}, {44157, 4}}, 12041}, // L9186
	0x00A1: {"白虹剑", synthSkillSword, true, false,
		[]synthMat{{44016, 6}, {44017, 4}, {44018, 1}, {44019, 1}, {44160, 5}}, 12042}, // L9201
	0x00AF: {"金钱剑", synthSkillSword, true, false,
		[]synthMat{{44017, 2}, {44018, 3}, {44020, 4}, {44159, 5}}, 12067}, // L9218
	0x00B0: {"碧磷剑", synthSkillSword, true, false,
		[]synthMat{{44016, 5}, {44017, 3}, {44018, 2}, {44019, 1}, {44160, 5}}, 12068}, // L9234
	0x00B1: {"紫金剑", synthSkillSword, true, false,
		[]synthMat{{44016, 6}, {44017, 4}, {44018, 3}, {44019, 2}, {44160, 5}}, 12069}, // L9251
	0x00B2: {"破邪魔剑", synthSkillSword, true, false,
		[]synthMat{{44015, 8}, {44016, 8}, {44017, 10}, {44018, 6}, {44160, 5}}, 12070}, // L9268
	0x00B3: {"天师除魔剑", synthSkillSword, true, false,
		[]synthMat{{44015, 10}, {44016, 12}, {44017, 6}, {44018, 6}, {44160, 5}}, 12071}, // L9285
	0x00B4: {"软剑", synthSkillSword, true, false,
		[]synthMat{{44016, 6}, {44017, 4}, {44018, 2}, {44019, 1}, {44160, 5}}, 12072}, // L9302
	0x00B5: {"白雲剑", synthSkillSword, true, false,
		[]synthMat{{44015, 3}, {44016, 3}, {44017, 6}, {44160, 5}}, 12073}, // L9319
	0x00B6: {"魂飞剑", synthSkillSword, true, false,
		[]synthMat{{44015, 3}, {44016, 5}, {44017, 2}, {44018, 3}, {44160, 5}}, 12074}, // L9336
	0x00B7: {"青雲剑", synthSkillSword, true, false,
		[]synthMat{{44015, 6}, {44016, 2}, {44017, 4}, {44018, 2}, {44161, 5}}, 12075}, // L9353
	0x00B8: {"凝雪剑", synthSkillSword, true, false,
		[]synthMat{{44015, 6}, {44016, 3}, {44017, 2}, {44018, 2}, {44161, 5}}, 12076}, // L9370
	0x00B9: {"(强化)羊角匕首", synthSkillSword, true, false, []synthMat{{12010, 1}, {44025, 3}, {44170, 5}}, 12077},  // L9387
	0x00BA: {"(强化)楚王剑", synthSkillSword, true, false, []synthMat{{12011, 1}, {44025, 3}, {44170, 5}}, 12078},   // L9402
	0x00BB: {"(强化)白龙剑", synthSkillSword, true, false, []synthMat{{12012, 1}, {44025, 3}, {44170, 5}}, 12079},   // L9417
	0x00BC: {"(强化)夫差剑", synthSkillSword, true, false, []synthMat{{12013, 1}, {44025, 3}, {44170, 5}}, 12080},   // L9432
	0x00BD: {"(强化)龙泉剑", synthSkillSword, true, false, []synthMat{{12014, 1}, {44025, 3}, {44170, 5}}, 12081},   // L9447
	0x00BE: {"(强化)工布剑", synthSkillSword, true, false, []synthMat{{12015, 1}, {44025, 3}, {44170, 5}}, 12082},   // L9462
	0x00BF: {"(强化)真武剑", synthSkillSword, true, false, []synthMat{{12016, 1}, {44025, 3}, {44170, 5}}, 12083},   // L9477
	0x00C0: {"(强化)西洋剑", synthSkillSword, true, false, []synthMat{{12022, 1}, {44025, 3}, {44170, 5}}, 12084},   // L9492
	0x00C1: {"(强化)回部古剑", synthSkillSword, true, false, []synthMat{{12024, 1}, {44025, 3}, {44170, 5}}, 12085},  // L9507
	0x00C2: {"(强化)湛卢剑", synthSkillSword, true, false, []synthMat{{12025, 1}, {44025, 3}, {44170, 5}}, 12086},   // L9522
	0x00C3: {"(强化)纯钧剑", synthSkillSword, true, false, []synthMat{{12026, 1}, {44025, 3}, {44170, 5}}, 12087},   // L9537
	0x00C4: {"(强化)巨阙剑", synthSkillSword, true, false, []synthMat{{12028, 1}, {44025, 3}, {44170, 5}}, 12088},   // L9552
	0x00C5: {"(强化)鱼肠剑", synthSkillSword, true, false, []synthMat{{12029, 1}, {44025, 3}, {44170, 5}}, 12089},   // L9567
	0x00C6: {"(强化)烈焰剑", synthSkillSword, true, false, []synthMat{{12030, 1}, {44025, 3}, {44170, 5}}, 12090},   // L9582
	0x00C7: {"(强化)龙火剑", synthSkillSword, true, false, []synthMat{{12031, 1}, {44025, 3}, {44170, 5}}, 12091},   // L9597
	0x00C8: {"(强化)白剑", synthSkillSword, true, false, []synthMat{{12033, 1}, {44025, 3}, {44170, 5}}, 12092},    // L9612
	0x00C9: {"(强化)墨剑", synthSkillSword, true, false, []synthMat{{12034, 1}, {44025, 3}, {44170, 5}}, 12093},    // L9627
	0x00CA: {"(强化)碧水剑", synthSkillSword, true, false, []synthMat{{12036, 1}, {44025, 3}, {44170, 5}}, 12094},   // L9642
	0x00CB: {"(强化)白虹剑", synthSkillSword, true, false, []synthMat{{12042, 1}, {44025, 3}, {44170, 5}}, 12095},   // L9657
	0x00CC: {"(强化)罗煞剑", synthSkillSword, true, false, []synthMat{{12047, 1}, {44025, 3}, {44170, 5}}, 12096},   // L9672
	0x00CD: {"(强化)修罗剑", synthSkillSword, true, false, []synthMat{{12049, 1}, {44025, 3}, {44170, 5}}, 12097},   // L9687
	0x00CE: {"(强化)龙王剑", synthSkillSword, true, false, []synthMat{{12050, 1}, {44025, 3}, {44170, 5}}, 12098},   // L9702
	0x00CF: {"(强化)风魔剑", synthSkillSword, true, false, []synthMat{{12053, 1}, {44025, 3}, {44170, 5}}, 12099},   // L9717
	0x00D0: {"(强化)锋剑", synthSkillSword, true, false, []synthMat{{12054, 1}, {44025, 3}, {44170, 5}}, 12100},    // L9732
	0x00D1: {"(强化)罗雲剑", synthSkillSword, true, false, []synthMat{{12055, 1}, {44025, 3}, {44170, 5}}, 12101},   // L9747
	0x00D2: {"(强化)破军剑", synthSkillSword, true, false, []synthMat{{12057, 1}, {44025, 3}, {44170, 5}}, 12102},   // L9762
	0x00D3: {"(强化)贪狼剑", synthSkillSword, true, false, []synthMat{{12058, 1}, {44025, 3}, {44170, 5}}, 12103},   // L9777
	0x00D4: {"(强化)天魁剑", synthSkillSword, true, false, []synthMat{{12059, 1}, {44025, 3}, {44170, 5}}, 12104},   // L9792
	0x00D5: {"(强化)艮山剑", synthSkillSword, true, false, []synthMat{{12060, 1}, {44025, 3}, {44170, 5}}, 12105},   // L9807
	0x00D6: {"(强化)巽风剑", synthSkillSword, true, false, []synthMat{{12061, 1}, {44025, 3}, {44170, 5}}, 12106},   // L9822
	0x00D7: {"(强化)玄武剑", synthSkillSword, true, false, []synthMat{{12062, 1}, {44025, 3}, {44170, 5}}, 12107},   // L9837
	0x00D8: {"(强化)朱雀剑", synthSkillSword, true, false, []synthMat{{12063, 1}, {44025, 3}, {44170, 5}}, 12108},   // L9852
	0x00D9: {"(强化)白虎剑", synthSkillSword, true, false, []synthMat{{12064, 1}, {44025, 3}, {44170, 5}}, 12109},   // L9867
	0x00DA: {"(强化)麒麟剑", synthSkillSword, true, false, []synthMat{{12065, 1}, {44025, 3}, {44170, 5}}, 12110},   // L9882
	0x00DB: {"(强化)青龙剑", synthSkillSword, true, false, []synthMat{{12066, 1}, {44025, 3}, {44170, 5}}, 12111},   // L9897
	0x00DC: {"(强化)金钱剑", synthSkillSword, true, false, []synthMat{{12067, 1}, {44025, 3}, {44170, 5}}, 12112},   // L9912
	0x00DD: {"(强化)碧磷剑", synthSkillSword, true, false, []synthMat{{12068, 1}, {44025, 3}, {44170, 5}}, 12113},   // L9927
	0x00DE: {"(强化)紫金剑", synthSkillSword, true, false, []synthMat{{12069, 1}, {44025, 3}, {44170, 5}}, 12114},   // L9942
	0x00DF: {"(强化)破邪魔剑", synthSkillSword, true, false, []synthMat{{12070, 1}, {44025, 3}, {44170, 5}}, 12115},  // L9957
	0x00E0: {"(强化)天师除魔剑", synthSkillSword, true, false, []synthMat{{12071, 1}, {44025, 3}, {44170, 5}}, 12116}, // L9972
	0x00E1: {"(强化)软剑", synthSkillSword, true, false, []synthMat{{12072, 1}, {44025, 3}, {44170, 5}}, 12117},    // L9987
	0x00E2: {"(强化)白雲剑", synthSkillSword, true, false, []synthMat{{12073, 1}, {44025, 3}, {44170, 5}}, 12118},   // L10002
	0x00E3: {"(强化)魂飞剑", synthSkillSword, true, false, []synthMat{{12074, 1}, {44025, 3}, {44170, 5}}, 12119},   // L10017
	0x00E4: {"(强化)青雲剑", synthSkillSword, true, false, []synthMat{{12075, 1}, {44025, 3}, {44170, 5}}, 12120},   // L10032
	0x00E5: {"(强化)凝雪剑", synthSkillSword, true, false, []synthMat{{12076, 1}, {44025, 3}, {44170, 5}}, 12121},   // L10047
	0x04C1: {"振威剑", synthSkillSword, true, false,
		[]synthMat{{44015, 2}, {44025, 2}, {44170, 2}, {44034, 1}}, 12132}, // L10062
	0x04C9: {"强化振威剑", synthSkillSword, true, false,
		[]synthMat{{12132, 1}, {44015, 1}, {44025, 1}, {44170, 1}}, 12136}, // L10078
	0x0569: {"(精一)胜邪剑", synthSkillSword, true, true,
		[]synthMat{{12027, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12138}, // L10094
	0x056A: {"(精一)泰阿剑", synthSkillSword, true, false,
		[]synthMat{{12039, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12139}, // L10110
	0x056B: {"(精一)龙渊剑", synthSkillSword, true, false,
		[]synthMat{{12040, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12140}, // L10126
	0x056C: {"(精二)胜邪剑", synthSkillSword, true, false,
		[]synthMat{{12138, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12141}, // L10142
	0x056D: {"(精二)泰阿剑", synthSkillSword, true, true,
		[]synthMat{{12139, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12142}, // L10158
	0x056E: {"(精二)龙渊剑", synthSkillSword, true, true,
		[]synthMat{{12140, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12143}, // L10174
	0x056F: {"(精三)胜邪剑", synthSkillSword, true, true,
		[]synthMat{{12141, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12144}, // L10190
	0x0570: {"(精三)泰阿剑", synthSkillSword, true, true,
		[]synthMat{{12142, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12145}, // L10206
	0x0571: {"(精三)龙渊剑", synthSkillSword, true, true,
		[]synthMat{{12143, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12146}, // L10222
	0x0572: {"(精四)胜邪剑", synthSkillSword, true, true,
		[]synthMat{{12144, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12147}, // L10238
	0x0573: {"(精四)泰阿剑", synthSkillSword, true, true,
		[]synthMat{{12145, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12148}, // L10254
	0x0574: {"(精四)龙渊剑", synthSkillSword, true, false,
		[]synthMat{{12146, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12149}, // L10270
	0x0575: {"(精五)胜邪剑", synthSkillSword, true, true,
		[]synthMat{{12147, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12150}, // L10286
	0x0576: {"(精五)泰阿剑", synthSkillSword, true, true,
		[]synthMat{{12148, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12151}, // L10302
	0x0577: {"(精五)龙渊剑", synthSkillSword, true, true,
		[]synthMat{{12149, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12152}, // L10318
	0x05C3: {"(精一)凝雪剑", synthSkillSword, true, false,
		[]synthMat{{12121, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12153}, // L10334
	0x05C4: {"(精一)天师除魔剑", synthSkillSword, true, false,
		[]synthMat{{12116, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12154}, // L10350
	0x05C5: {"(精一)破邪魔剑", synthSkillSword, true, false,
		[]synthMat{{12115, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12155}, // L10366
	0x05C6: {"(精二)凝雪剑", synthSkillSword, true, false,
		[]synthMat{{12153, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12156}, // L10382
	0x05C7: {"(精二)天师除魔剑", synthSkillSword, true, false,
		[]synthMat{{12154, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12157}, // L10398
	0x05C8: {"(精二)破邪魔剑", synthSkillSword, true, false,
		[]synthMat{{12155, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12158}, // L10414
	0x05C9: {"(精三)凝雪剑", synthSkillSword, true, false,
		[]synthMat{{12156, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12159}, // L10430
	0x05CA: {"(精三)天师除魔剑", synthSkillSword, true, false,
		[]synthMat{{12157, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12160}, // L10446
	0x05CB: {"(精三)破邪魔剑", synthSkillSword, true, false,
		[]synthMat{{12158, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12161}, // L10462
	0x05CC: {"(精四)凝雪剑", synthSkillSword, true, false,
		[]synthMat{{12159, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12162}, // L10478
	0x05CD: {"(精四)天师除魔剑", synthSkillSword, true, false,
		[]synthMat{{12160, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12163}, // L10494
	0x05CE: {"(精四)破邪魔剑", synthSkillSword, true, false,
		[]synthMat{{12161, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12164}, // L10510
	0x05CF: {"(精五)凝雪剑", synthSkillSword, true, false,
		[]synthMat{{12162, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12165}, // L10526
	0x05D0: {"(精五)天师除魔剑", synthSkillSword, true, false,
		[]synthMat{{12163, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12166}, // L10542
	0x05D1: {"(精五)破邪魔剑", synthSkillSword, true, false,
		[]synthMat{{12164, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 12167}, // L10558
	0x00E6: {"狼牙棒", synthSkillSword, true, false, []synthMat{{44019, 3}, {44020, 1}, {44159, 5}}, 13001}, // L11628
	0x00E7: {"铁枴", synthSkillSword, true, false,
		[]synthMat{{44018, 3}, {44019, 2}, {44020, 3}, {44159, 5}}, 13002}, // L11643
	0x00E8: {"禅杖", synthSkillSword, true, false,
		[]synthMat{{44018, 3}, {44019, 3}, {44020, 3}, {44159, 5}}, 13003}, // L11659
	0x00E9: {"单拐", synthSkillSword, true, false, []synthMat{{44019, 3}, {44020, 2}, {44159, 5}}, 13004}, // L11675
	0x00EA: {"金蛇杖", synthSkillSword, true, false,
		[]synthMat{{44016, 6}, {44017, 2}, {44018, 6}, {44160, 5}}, 13005}, // L11690
	0x00EB: {"龙头枴杖", synthSkillSword, true, false,
		[]synthMat{{44016, 6}, {44017, 4}, {44018, 5}, {44160, 5}}, 13006}, // L11706
	0x00EC: {"龙头钢杖", synthSkillSword, true, false,
		[]synthMat{{44015, 3}, {44016, 3}, {44018, 3}, {44160, 5}}, 13007}, // L11722
	0x00ED: {"铁禅杖", synthSkillSword, true, false,
		[]synthMat{{44017, 1}, {44018, 2}, {44019, 2}, {44020, 3}, {44159, 5}}, 13008}, // L11738
	0x00EE: {"转轮杖", synthSkillSword, true, false,
		[]synthMat{{44015, 1}, {44016, 6}, {44018, 5}, {44160, 5}}, 13009}, // L11755
	0x00EF: {"蟠龙棍", synthSkillSword, true, false,
		[]synthMat{{44017, 5}, {44016, 6}, {44018, 2}, {44019, 1}, {44160, 5}}, 13010}, // L11771
	0x00F0: {"黄金棍", synthSkillSword, true, false,
		[]synthMat{{44017, 3}, {44016, 5}, {44018, 2}, {44015, 6}, {44161, 5}}, 13011}, // L11788
	0x00F1: {"铁棒", synthSkillSword, true, false,
		[]synthMat{{44019, 3}, {44020, 2}, {44021, 2}, {44159, 5}}, 13012}, // L11805
	0x00F2: {"蛇杖", synthSkillSword, true, false,
		[]synthMat{{44015, 4}, {13011, 1}, {23012, 1}, {23013, 1}, {44161, 5}}, 13013}, // L11821
	0x00F3: {"三节棍", synthSkillSword, true, false,
		[]synthMat{{44019, 3}, {44020, 3}, {44021, 2}, {44159, 5}}, 13014}, // L11838
	0x00F4: {"哭丧棒", synthSkillSword, true, false, []synthMat{{44021, 4}, {44157, 5}}, 13015},            // L11854
	0x00F5: {"铁尺", synthSkillSword, true, false, []synthMat{{44020, 1}, {44021, 3}, {44158, 5}}, 13016}, // L11868
	0x00F7: {"黑木权杖", synthSkillSword, true, false,
		[]synthMat{{13011, 1}, {23014, 1}, {23015, 1}, {44161, 5}, {44015, 4}}, 13018}, // L11883
	0x0104: {"(强化)狼牙棒", synthSkillSword, true, false, []synthMat{{13001, 1}, {44025, 3}, {44170, 5}}, 13035},  // L11900
	0x0105: {"(强化)铁枴", synthSkillSword, true, false, []synthMat{{13002, 1}, {44025, 3}, {44170, 5}}, 13036},   // L11915
	0x0106: {"(强化)禅杖", synthSkillSword, true, false, []synthMat{{13003, 1}, {44025, 3}, {44170, 5}}, 13037},   // L11930
	0x0107: {"(强化)单拐", synthSkillSword, true, false, []synthMat{{13004, 1}, {44025, 3}, {44170, 5}}, 13038},   // L11945
	0x0108: {"(强化)金蛇杖", synthSkillSword, true, false, []synthMat{{13005, 1}, {44025, 3}, {44170, 5}}, 13039},  // L11960
	0x0109: {"(强化)龙头枴杖", synthSkillSword, true, false, []synthMat{{13006, 1}, {44025, 3}, {44170, 5}}, 13040}, // L11975
	0x010A: {"(强化)龙头钢杖", synthSkillSword, true, false, []synthMat{{13007, 1}, {44025, 3}, {44170, 5}}, 13041}, // L11990
	0x010B: {"(强化)铁禅杖", synthSkillSword, true, false, []synthMat{{13008, 1}, {44025, 3}, {44170, 5}}, 13042},  // L12005
	0x010C: {"(强化)转轮杖", synthSkillSword, true, false, []synthMat{{13009, 1}, {44025, 3}, {44170, 5}}, 13043},  // L12020
	0x010D: {"(强化)蟠龙棍", synthSkillSword, true, false, []synthMat{{13010, 1}, {44025, 3}, {44170, 5}}, 13044},  // L12035
	0x010E: {"(强化)黄金棍", synthSkillSword, true, false, []synthMat{{13011, 1}, {44025, 3}, {44170, 5}}, 13045},  // L12050
	0x010F: {"(强化)铁棒", synthSkillSword, true, false, []synthMat{{13012, 1}, {44025, 3}, {44170, 5}}, 13046},   // L12065
	0x0110: {"(强化)三节棍", synthSkillSword, true, false, []synthMat{{13014, 1}, {44025, 3}, {44170, 5}}, 13047},  // L12080
	0x0111: {"(强化)修罗棍", synthSkillSword, true, false, []synthMat{{13021, 1}, {44025, 3}, {44170, 5}}, 13048},  // L12095
	0x0112: {"(强化)破军杖", synthSkillSword, true, false, []synthMat{{13024, 1}, {44025, 3}, {44170, 5}}, 13049},  // L12110
	0x0113: {"(强化)贪狼杖", synthSkillSword, true, false, []synthMat{{13025, 1}, {44025, 3}, {44170, 5}}, 13050},  // L12125
	0x0114: {"(强化)天魁杖", synthSkillSword, true, false, []synthMat{{13026, 1}, {44025, 3}, {44170, 5}}, 13051},  // L12140
	0x0115: {"(强化)艮山杖", synthSkillSword, true, false, []synthMat{{13027, 1}, {44025, 3}, {44170, 5}}, 13052},  // L12155
	0x0116: {"(强化)巽风杖", synthSkillSword, true, false, []synthMat{{13028, 1}, {44025, 3}, {44170, 5}}, 13053},  // L12170
	0x0117: {"(强化)玄武杖", synthSkillSword, true, false, []synthMat{{13029, 1}, {44025, 3}, {44170, 5}}, 13054},  // L12185
	0x0118: {"(强化)朱雀杖", synthSkillSword, true, false, []synthMat{{13030, 1}, {44025, 3}, {44170, 5}}, 13055},  // L12200
	0x0119: {"(强化)白虎杖", synthSkillSword, true, false, []synthMat{{13031, 1}, {44025, 3}, {44170, 5}}, 13056},  // L12215
	0x011A: {"(强化)麒麟杖", synthSkillSword, true, false, []synthMat{{13032, 1}, {44025, 3}, {44170, 5}}, 13057},  // L12230
	0x011B: {"(强化)青龙杖", synthSkillSword, true, false, []synthMat{{13033, 1}, {44025, 3}, {44170, 5}}, 13058},  // L12245
	0x011C: {"(强化)碧竹棒", synthSkillSword, true, false, []synthMat{{13034, 1}, {44025, 3}, {44170, 5}}, 13059},  // L12260
	0x04AC: {"天神手杖", synthSkillSword, true, false,
		[]synthMat{{13011, 1}, {44015, 4}, {23010, 1}, {23011, 1}, {44161, 5}}, 13065}, // L12275
	0x04C2: {"振威杖", synthSkillSword, true, false,
		[]synthMat{{44025, 2}, {44015, 2}, {44170, 2}, {44034, 1}}, 13068}, // L12292
	0x04CA: {"强化振威杖", synthSkillSword, true, false,
		[]synthMat{{13068, 1}, {44025, 1}, {44015, 1}, {44170, 1}}, 13072}, // L12308
	0x0578: {"(精一)蛇杖", synthSkillSword, true, true,
		[]synthMat{{13013, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 13073}, // L12324
	0x0579: {"(精一)黑木权杖", synthSkillSword, true, false,
		[]synthMat{{13018, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 13074}, // L12340
	0x057A: {"(精一)天神手杖", synthSkillSword, true, false,
		[]synthMat{{13065, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 13075}, // L12356
	0x057B: {"(精二)蛇杖", synthSkillSword, true, false,
		[]synthMat{{13073, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 13076}, // L12372
	0x057C: {"(精二)黑木权杖", synthSkillSword, true, true,
		[]synthMat{{13074, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 13077}, // L12388
	0x057D: {"(精二)天神手杖", synthSkillSword, true, true,
		[]synthMat{{13075, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 13078}, // L12404
	0x057E: {"(精三)蛇杖", synthSkillSword, true, false,
		[]synthMat{{13076, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 13079}, // L12420
	0x057F: {"(精三)黑木权杖", synthSkillSword, true, true,
		[]synthMat{{13077, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 13080}, // L12436
	0x0580: {"(精三)天神手杖", synthSkillSword, true, true,
		[]synthMat{{13078, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 13081}, // L12452
	0x0581: {"(精四)蛇杖", synthSkillSword, true, true,
		[]synthMat{{13079, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 13082}, // L12468
	0x0582: {"(精四)黑木权杖", synthSkillSword, true, true,
		[]synthMat{{13080, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 13083}, // L12484
	0x0583: {"(精四)天神手杖", synthSkillSword, true, true,
		[]synthMat{{13081, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 13084}, // L12500
	0x0584: {"(精五)蛇杖", synthSkillSword, true, true,
		[]synthMat{{13082, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 13085}, // L12517
	0x0585: {"(精五)黑木权杖", synthSkillSword, true, true,
		[]synthMat{{13083, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 13086}, // L12533
	0x0586: {"(精五)天神手杖", synthSkillSword, true, true,
		[]synthMat{{13084, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 13087}, // L12549
	0x011D: {"方便铲", synthSkillSword, true, false,
		[]synthMat{{44018, 3}, {44019, 2}, {44020, 4}, {44159, 5}}, 14001}, // L12566
	0x011E: {"猎虎叉", synthSkillSword, true, false,
		[]synthMat{{44016, 6}, {44017, 2}, {44018, 6}, {44160, 5}}, 14002}, // L12582
	0x011F: {"长矛", synthSkillSword, true, false, []synthMat{{44020, 1}, {44021, 3}, {44158, 5}}, 14003}, // L12598
	0x0120: {"枪", synthSkillSword, true, false,
		[]synthMat{{44019, 2}, {44020, 1}, {44021, 2}, {44159, 5}}, 14004}, // L12613
	0x0121: {"铁枪", synthSkillSword, true, false,
		[]synthMat{{44019, 2}, {44020, 2}, {44021, 2}, {44159, 5}}, 14005}, // L12629
	0x0122: {"大枪", synthSkillSword, true, false,
		[]synthMat{{44019, 3}, {44020, 3}, {44018, 3}, {44159, 5}}, 14006}, // L12645
	0x0123: {"吴勾", synthSkillSword, true, false,
		[]synthMat{{44015, 1}, {44016, 6}, {44018, 5}, {44160, 5}}, 14007}, // L12661
	0x0124: {"铁勾", synthSkillSword, true, false,
		[]synthMat{{44017, 1}, {44020, 2}, {44019, 2}, {44018, 3}, {44159, 5}}, 14008}, // L12677
	0x0125: {"阴阳勾", synthSkillSword, true, false,
		[]synthMat{{44015, 3}, {44016, 3}, {44018, 3}, {44160, 5}}, 14009}, // L12694
	0x0126: {"链子短枪", synthSkillSword, true, false,
		[]synthMat{{44017, 1}, {44018, 2}, {44019, 2}, {44020, 3}, {44159, 5}}, 14010}, // L12710
	0x0127: {"纯钢扁担", synthSkillSword, true, false,
		[]synthMat{{44021, 1}, {44019, 2}, {44020, 2}, {44159, 5}}, 14011}, // L12727
	0x0128: {"不二枪", synthSkillSword, true, false,
		[]synthMat{{44015, 5}, {44016, 5}, {44017, 3}, {44161, 5}}, 14012}, // L12743
	0x012A: {"毁天灭地枪", synthSkillSword, true, false,
		[]synthMat{{44015, 4}, {14012, 1}, {23004, 1}, {23005, 1}, {44161, 5}}, 14014}, // L12759
	0x0135: {"(强化)猎虎叉", synthSkillSword, true, false, []synthMat{{14002, 1}, {44025, 3}, {44170, 5}}, 14029},  // L12776
	0x0136: {"(强化)大枪", synthSkillSword, true, false, []synthMat{{14006, 1}, {44025, 3}, {44170, 5}}, 14030},   // L12791
	0x0137: {"(强化)吴?", synthSkillSword, true, false, []synthMat{{14007, 1}, {44025, 3}, {44170, 5}}, 14031},   // L12806
	0x0138: {"(强化)铁勾", synthSkillSword, true, false, []synthMat{{14008, 1}, {44025, 3}, {44170, 5}}, 14032},   // L12821
	0x0139: {"(强化)阴阳勾", synthSkillSword, true, false, []synthMat{{14009, 1}, {44025, 3}, {44170, 5}}, 14033},  // L12836
	0x013A: {"(强化)链子短枪", synthSkillSword, true, false, []synthMat{{14010, 1}, {44025, 3}, {44170, 5}}, 14034}, // L12851
	0x013B: {"(强化)不二枪", synthSkillSword, true, false, []synthMat{{14012, 1}, {44025, 3}, {44170, 5}}, 14035},  // L12866
	0x013C: {"(强化)方天正枪", synthSkillSword, true, false, []synthMat{{14015, 1}, {44025, 3}, {44170, 5}}, 14036}, // L12881
	0x013D: {"(强化)落虎枪", synthSkillSword, true, false, []synthMat{{14016, 1}, {44025, 3}, {44170, 5}}, 14037},  // L12896
	0x013E: {"(强化)月犽枪", synthSkillSword, true, false, []synthMat{{14017, 1}, {44025, 3}, {44170, 5}}, 14038},  // L12911
	0x013F: {"(强化)七绘枪", synthSkillSword, true, false, []synthMat{{14018, 1}, {44025, 3}, {44170, 5}}, 14039},  // L12926
	0x0140: {"(强化)破军枪", synthSkillSword, true, false, []synthMat{{14019, 1}, {44025, 3}, {44170, 5}}, 14040},  // L12941
	0x0141: {"(强化)贪狼枪", synthSkillSword, true, false, []synthMat{{14020, 1}, {44025, 3}, {44170, 5}}, 14041},  // L12956
	0x0142: {"(强化)天魁枪", synthSkillSword, true, false, []synthMat{{14021, 1}, {44025, 3}, {44170, 5}}, 14042},  // L12971
	0x0143: {"(强化)艮山枪", synthSkillSword, true, false, []synthMat{{14022, 1}, {44025, 3}, {44170, 5}}, 14043},  // L12986
	0x0144: {"(强化)巽风枪", synthSkillSword, true, false, []synthMat{{14023, 1}, {44025, 3}, {44170, 5}}, 14044},  // L13001
	0x0145: {"(强化)玄武枪", synthSkillSword, true, false, []synthMat{{14024, 1}, {44025, 3}, {44170, 5}}, 14045},  // L13016
	0x0146: {"(强化)朱雀枪", synthSkillSword, true, false, []synthMat{{14025, 1}, {44025, 3}, {44170, 5}}, 14046},  // L13031
	0x0147: {"(强化)白虎枪", synthSkillSword, true, false, []synthMat{{14026, 1}, {44025, 3}, {44170, 5}}, 14047},  // L13046
	0x0148: {"(强化)麒麟枪", synthSkillSword, true, false, []synthMat{{14027, 1}, {44025, 3}, {44170, 5}}, 14048},  // L13062
	0x0149: {"(强化)青龙枪", synthSkillSword, true, false, []synthMat{{14028, 1}, {44025, 3}, {44170, 5}}, 14049},  // L13077
	0x04AD: {"黄泉枪", synthSkillSword, true, false,
		[]synthMat{{44015, 4}, {14012, 1}, {23012, 1}, {23013, 1}, {44161, 5}}, 14052}, // L13092
	0x04AE: {"碧落枪", synthSkillSword, true, false,
		[]synthMat{{44015, 4}, {14012, 1}, {23010, 1}, {23011, 1}, {44161, 5}}, 14054}, // L13109
	0x04C3: {"振威枪", synthSkillSword, true, false,
		[]synthMat{{44015, 2}, {44025, 2}, {44170, 2}, {44034, 1}}, 14058}, // L13126
	0x04CB: {"强化振威枪", synthSkillSword, true, false,
		[]synthMat{{44015, 1}, {44025, 1}, {14058, 1}, {44170, 1}}, 14062}, // L13142
	0x05A5: {"(精一)毁天灭地枪", synthSkillSword, true, false,
		[]synthMat{{44015, 2}, {44025, 1}, {14014, 1}, {44170, 1}}, 14063}, // L13158
	0x05A6: {"(精一)黄泉枪", synthSkillSword, true, false,
		[]synthMat{{44015, 2}, {44025, 1}, {14052, 1}, {44170, 1}}, 14064}, // L13174
	0x05A7: {"(精一)碧落枪", synthSkillSword, true, true,
		[]synthMat{{44015, 2}, {44025, 1}, {14054, 1}, {44170, 1}}, 14065}, // L13190
	0x05A8: {"(精二)毁天灭地枪", synthSkillSword, true, true,
		[]synthMat{{44015, 2}, {44025, 1}, {14063, 1}, {44170, 1}}, 14066}, // L13206
	0x05A9: {"(精二)黄泉枪", synthSkillSword, true, true,
		[]synthMat{{44015, 2}, {44025, 1}, {14064, 1}, {44170, 1}}, 14067}, // L13222
	0x05AA: {"(精二)碧落枪", synthSkillSword, true, false,
		[]synthMat{{44015, 2}, {44025, 1}, {14065, 1}, {44170, 1}}, 14068}, // L13238
	0x05AB: {"(精三)毁天灭地枪", synthSkillSword, true, true,
		[]synthMat{{44015, 2}, {44025, 1}, {14066, 1}, {44170, 1}}, 14069}, // L13254
	0x05AC: {"(精三)黄泉枪", synthSkillSword, true, true,
		[]synthMat{{44015, 2}, {44025, 1}, {14067, 1}, {44170, 1}}, 14070}, // L13270
	0x05AD: {"(精三)碧落枪", synthSkillSword, true, true,
		[]synthMat{{44015, 2}, {44025, 1}, {14068, 1}, {44170, 1}}, 14071}, // L13286
	0x05AE: {"(精四)毁天灭地枪", synthSkillSword, true, true,
		[]synthMat{{44015, 2}, {44025, 1}, {14069, 1}, {44170, 1}}, 14072}, // L13302
	0x05AF: {"(精四)黄泉枪", synthSkillSword, true, false,
		[]synthMat{{44015, 2}, {44025, 1}, {14070, 1}, {44170, 1}}, 14073}, // L13318
	0x05B0: {"(精四)碧落枪", synthSkillSword, true, false,
		[]synthMat{{44015, 2}, {44025, 1}, {14071, 1}, {44170, 1}}, 14074}, // L13334
	0x05B1: {"(精五)毁天灭地枪", synthSkillSword, true, true,
		[]synthMat{{44015, 2}, {44025, 1}, {14072, 1}, {44170, 1}}, 14075}, // L13350
	0x05B2: {"(精五)黄泉枪", synthSkillSword, true, false,
		[]synthMat{{44015, 2}, {44025, 1}, {14073, 1}, {44170, 1}}, 14076}, // L13366
	0x05B3: {"(精五)碧落枪", synthSkillSword, true, true,
		[]synthMat{{44015, 2}, {44025, 1}, {14074, 1}, {44170, 1}}, 14077}, // L13382
	0x05DC: {"(精一)不二枪", synthSkillSword, true, false,
		[]synthMat{{44015, 2}, {44025, 1}, {14035, 1}, {44170, 1}}, 14078}, // L13398
	0x05DD: {"(精一)阴阳勾", synthSkillSword, true, false,
		[]synthMat{{44015, 2}, {44025, 1}, {14033, 1}, {44170, 1}}, 14079}, // L13414
	0x05DE: {"(精二)不二枪", synthSkillSword, true, false,
		[]synthMat{{44015, 2}, {44025, 1}, {14078, 1}, {44170, 1}}, 14080}, // L13430
	0x05DF: {"(精二)阴阳勾", synthSkillSword, true, false,
		[]synthMat{{44015, 2}, {44025, 1}, {14079, 1}, {44170, 1}}, 14081}, // L13446
	0x05E0: {"(精三)不二枪", synthSkillSword, true, false,
		[]synthMat{{44015, 2}, {44025, 1}, {14080, 1}, {44170, 1}}, 14082}, // L13462
	0x05E1: {"(精三)阴阳勾", synthSkillSword, true, false,
		[]synthMat{{44015, 2}, {44025, 1}, {14081, 1}, {44170, 1}}, 14083}, // L13478
	0x05E2: {"(精四)不二枪", synthSkillSword, true, false,
		[]synthMat{{44015, 2}, {44025, 1}, {14082, 1}, {44170, 1}}, 14084}, // L13494
	0x05E3: {"(精四)阴阳勾", synthSkillSword, true, false,
		[]synthMat{{44015, 2}, {44025, 1}, {14083, 1}, {44170, 1}}, 14085}, // L13510
	0x05E4: {"(精五)不二枪", synthSkillSword, true, false,
		[]synthMat{{44015, 2}, {44025, 1}, {14084, 1}, {44170, 1}}, 14086}, // L13526
	0x05E5: {"(精五)阴阳勾", synthSkillSword, true, false,
		[]synthMat{{44015, 2}, {44025, 1}, {14085, 1}, {44170, 1}}, 14087}, // L13542
	0x0003: {"单刀", synthSkillSword, true, false, []synthMat{{44021, 2}, {44157, 3}}, 11003},              // L13558
	0x0004: {"钢刀", synthSkillSword, true, false, []synthMat{{44021, 1}, {44020, 1}, {44157, 5}}, 11004},  // L13572
	0x0005: {"直刀", synthSkillSword, true, false, []synthMat{{44021, 2}, {44020, 1}, {44157, 5}}, 11005},  // L13587
	0x0006: {"雁翎刀", synthSkillSword, true, false, []synthMat{{44021, 1}, {44020, 2}, {44158, 5}}, 11006}, // L13602
	0x0007: {"天竺弯刀", synthSkillSword, true, false, []synthMat{{44020, 3}, {44158, 5}}, 11007},            // L13617
	0x0008: {"苗刀", synthSkillSword, true, false,
		[]synthMat{{44021, 1}, {44020, 1}, {44019, 1}, {44158, 5}}, 11008}, // L13631
	0x0009: {"刑刀", synthSkillSword, true, false, []synthMat{{44020, 1}, {44019, 1}, {44158, 5}}, 11009}, // L13647
	0x0011: {"百辟刀", synthSkillSword, true, false,
		[]synthMat{{44015, 1}, {44017, 6}, {44018, 3}, {44160, 5}}, 11017}, // L13662
	0x0013: {"银弧刀", synthSkillSword, true, false,
		[]synthMat{{44015, 6}, {44016, 2}, {44017, 2}, {44018, 1}, {44161, 5}}, 11019}, // L13678
	0x0012: {"浦元神刀", synthSkillSword, true, false,
		[]synthMat{{44015, 3}, {44017, 4}, {44018, 2}, {44019, 1}, {44160, 5}}, 11018}, // L13695
	0x0014: {"虎头金刀", synthSkillSword, true, false,
		[]synthMat{{44015, 6}, {44016, 3}, {44017, 2}, {44018, 2}, {44161, 5}}, 11020}, // L13712
	0x0015: {"鸳鸯刀", synthSkillSword, true, false,
		[]synthMat{{44015, 4}, {23004, 1}, {23005, 1}, {11019, 1}, {44161, 5}}, 11021}, // L13729
	0x0016: {"紫金刀", synthSkillSword, true, false,
		[]synthMat{{44015, 4}, {23006, 1}, {23007, 1}, {11037, 1}, {44161, 5}}, 11022}, // L13746
	0x001D: {"斩马刀", synthSkillSword, true, false,
		[]synthMat{{44017, 5}, {44018, 1}, {44019, 1}, {44020, 1}, {44159, 5}}, 11029}, // L13808
	0x001E: {"穿雲刀", synthSkillSword, true, false,
		[]synthMat{{44018, 1}, {44019, 1}, {44020, 2}, {44159, 5}}, 11030}, // L13825
	0x001F: {"鸣鸿刀", synthSkillSword, true, false,
		[]synthMat{{44018, 1}, {44019, 2}, {44020, 1}, {44159, 5}}, 11031}, // L13841
	0x0021: {"子母刀", synthSkillSword, true, false,
		[]synthMat{{44016, 5}, {44017, 4}, {44018, 2}, {44160, 5}}, 11033}, // L13857
	0x0022: {"石刀", synthSkillSword, true, false, []synthMat{{44021, 1}, {44157, 3}}, 11034},  // L13873
	0x0023: {"青铜刀", synthSkillSword, true, false, []synthMat{{44021, 3}, {44158, 5}}, 11035}, // L13887
	0x0024: {"百鍊宝刀", synthSkillSword, true, false,
		[]synthMat{{44015, 1}, {44016, 4}, {44017, 4}, {44018, 2}, {44160, 5}}, 11036}, // L13901
	0x0025: {"破风刀", synthSkillSword, true, false,
		[]synthMat{{44015, 6}, {44016, 1}, {44017, 2}, {44018, 2}, {44161, 5}}, 11037}, // L13918
	0x0026: {"步战砍刀", synthSkillSword, true, false,
		[]synthMat{{44017, 6}, {44018, 2}, {44019, 1}, {44159, 5}}, 11038}, // L13936
	0x0027: {"金刀", synthSkillSword, true, false,
		[]synthMat{{44016, 5}, {44017, 4}, {44018, 1}, {44019, 1}, {44160, 5}}, 11039}, // L13952
	0x0028: {"绿波香露刀", synthSkillSword, true, false,
		[]synthMat{{44016, 5}, {44017, 3}, {44018, 2}, {44019, 1}, {44160, 5}}, 11040}, // L13969
	0x0029: {"宿铁刀", synthSkillSword, true, false,
		[]synthMat{{44015, 3}, {44017, 4}, {44019, 6}, {44160, 5}}, 11041}, // L13986
	0x002A: {"不二刀", synthSkillSword, true, false,
		[]synthMat{{44015, 4}, {23010, 1}, {23011, 1}, {11019, 1}, {44161, 5}}, 11042}, // L14002
	0x002B: {"布刀", synthSkillSword, true, false, []synthMat{{44021, 1}, {44157, 2}}, 11043}, // L14019
	0x002C: {"金貂刀", synthSkillSword, true, false,
		[]synthMat{{44015, 3}, {44016, 4}, {44017, 1}, {44018, 2}, {44160, 5}}, 11044}, // L14033
	0x002D: {"狮头宝刀", synthSkillSword, true, false,
		[]synthMat{{44015, 3}, {44016, 5}, {44017, 2}, {44018, 2}, {44160, 5}}, 11045}, // L14050
	0x002E: {"龙王刀", synthSkillSword, true, false,
		[]synthMat{{11020, 1}, {23008, 1}, {23009, 1}, {44015, 4}, {44161, 5}}, 11046}, // L14067
	0x0035: {"欣悦刀", synthSkillSword, true, false, []synthMat{{44019, 2}, {44020, 1}, {44159, 5}}, 11053}, // L14084
	0x0036: {"新月刀", synthSkillSword, true, false, []synthMat{{44019, 2}, {44020, 2}, {44159, 5}}, 11054}, // L14099
	0x0037: {"冰雪刀", synthSkillSword, true, false, []synthMat{{44019, 2}, {44020, 3}, {44159, 5}}, 11055}, // L14114
	0x0038: {"暴雨刀", synthSkillSword, true, false,
		[]synthMat{{44017, 4}, {44018, 1}, {44019, 2}, {44159, 5}}, 11056}, // L14129
	0x0039: {"狂风刀", synthSkillSword, true, false,
		[]synthMat{{44017, 4}, {44018, 2}, {44019, 1}, {44159, 5}}, 11057}, // L14145
	0x003A: {"无名刀", synthSkillSword, true, false,
		[]synthMat{{44016, 5}, {44017, 2}, {44018, 1}, {44019, 1}, {44160, 5}}, 11058}, // L14161
	0x003B: {"武魂刀", synthSkillSword, true, false,
		[]synthMat{{44016, 5}, {44017, 3}, {44018, 2}, {44160, 5}}, 11059}, // L14178
	0x003C: {"战神刀", synthSkillSword, true, false,
		[]synthMat{{44016, 5}, {44017, 3}, {44018, 1}, {44019, 1}, {44160, 5}}, 11060}, // L14194
	0x0047: {"金龙刀", synthSkillSword, true, false,
		[]synthMat{{44015, 6}, {44016, 8}, {44017, 5}, {44018, 2}, {44160, 5}}, 11078}, // L14211
	0x0048: {"木龙刀", synthSkillSword, true, false,
		[]synthMat{{44015, 5}, {44016, 8}, {44017, 5}, {44018, 3}, {44160, 5}}, 11079}, // L14228
	0x0049: {"水龙刀", synthSkillSword, true, false,
		[]synthMat{{44015, 4}, {44016, 7}, {44017, 1}, {44018, 1}, {44160, 5}}, 11080}, // L14245
	0x004A: {"火龙刀", synthSkillSword, true, false,
		[]synthMat{{44015, 3}, {44016, 6}, {44017, 6}, {44018, 4}, {44160, 5}}, 11081}, // L14262
	0x004B: {"土龙刀", synthSkillSword, true, false,
		[]synthMat{{44015, 2}, {44016, 5}, {44017, 5}, {44018, 5}, {44158, 5}}, 11082}, // L14279
	0x004C: {"五帝尊刀", synthSkillSword, true, false,
		[]synthMat{{44015, 10}, {44016, 12}, {44017, 6}, {44018, 6}, {44160, 5}}, 11083}, // L14296
	0x004D: {"(强化)鬼头刀", synthSkillSword, true, false, []synthMat{{11014, 1}, {44025, 3}, {44170, 5}}, 11084},   // L14313
	0x004E: {"(强化)金背大刀", synthSkillSword, true, false, []synthMat{{11015, 1}, {44025, 3}, {44170, 5}}, 11085},  // L14328
	0x004F: {"(强化)锯齿刀", synthSkillSword, true, false, []synthMat{{11016, 1}, {44025, 3}, {44170, 5}}, 11086},   // L14343
	0x0050: {"(强化)百辟刀", synthSkillSword, true, false, []synthMat{{11017, 1}, {44025, 3}, {44170, 5}}, 11087},   // L14358
	0x0051: {"(强化)浦元神刀", synthSkillSword, true, false, []synthMat{{11018, 1}, {44025, 3}, {44170, 5}}, 11088},  // L14373
	0x0052: {"(强化)银弧刀", synthSkillSword, true, false, []synthMat{{11019, 1}, {44025, 3}, {44170, 5}}, 11089},   // L14388
	0x0053: {"(强化)虎头金刀", synthSkillSword, true, false, []synthMat{{11020, 1}, {44025, 3}, {44170, 5}}, 11090},  // L14403
	0x0054: {"(强化)倭刀", synthSkillSword, true, false, []synthMat{{11028, 1}, {44025, 3}, {44170, 5}}, 11091},    // L14418
	0x0055: {"(强化)斩马刀", synthSkillSword, true, false, []synthMat{{11029, 1}, {44025, 3}, {44170, 5}}, 11092},   // L14433
	0x0056: {"(强化)关刀", synthSkillSword, true, false, []synthMat{{11032, 1}, {44025, 3}, {44170, 5}}, 11093},    // L14448
	0x0057: {"(强化)子母刀", synthSkillSword, true, false, []synthMat{{11033, 1}, {44025, 3}, {44170, 5}}, 11094},   // L14463
	0x0058: {"(强化)百鍊宝刀", synthSkillSword, true, false, []synthMat{{11036, 1}, {44025, 3}, {44170, 5}}, 11095},  // L14478
	0x0059: {"(强化)破风刀", synthSkillSword, true, false, []synthMat{{11037, 1}, {44025, 3}, {44170, 5}}, 11096},   // L14493
	0x005A: {"(强化)步战砍刀", synthSkillSword, true, false, []synthMat{{11038, 1}, {44025, 3}, {44170, 5}}, 11097},  // L14508
	0x005B: {"(强化)金刀", synthSkillSword, true, false, []synthMat{{11039, 1}, {44025, 3}, {44170, 5}}, 11098},    // L14523
	0x005C: {"(强化)绿波香露刀", synthSkillSword, true, false, []synthMat{{11040, 1}, {44025, 3}, {44170, 5}}, 11099}, // L14538
	0x005D: {"(强化)宿铁刀", synthSkillSword, true, false, []synthMat{{11041, 1}, {44025, 3}, {44170, 5}}, 11100},   // L14553
	0x005E: {"(强化)金貂刀", synthSkillSword, true, false, []synthMat{{11044, 1}, {44025, 3}, {44170, 5}}, 11101},   // L14568
	0x005F: {"(强化)狮头宝刀", synthSkillSword, true, false, []synthMat{{11045, 1}, {44025, 3}, {44170, 5}}, 11102},  // L14583
	0x0060: {"(强化)快意刀", synthSkillSword, true, false, []synthMat{{11052, 1}, {44025, 3}, {44170, 5}}, 11103},   // L14598
	0x0061: {"(强化)暴雨刀", synthSkillSword, true, false, []synthMat{{11056, 1}, {44025, 3}, {44170, 5}}, 11104},   // L14613
	0x0062: {"(强化)狂风刀", synthSkillSword, true, false, []synthMat{{11057, 1}, {44025, 3}, {44170, 5}}, 11105},   // L14628
	0x0063: {"(强化)无名刀", synthSkillSword, true, false, []synthMat{{11058, 1}, {44025, 3}, {44170, 5}}, 11106},   // L14658
	0x0064: {"(强化)武魂刀", synthSkillSword, true, false, []synthMat{{11059, 1}, {44025, 3}, {44170, 5}}, 11107},   // L14673
	0x0065: {"(强化)战神刀", synthSkillSword, true, false, []synthMat{{11060, 1}, {44025, 3}, {44170, 5}}, 11108},   // L14688
	0x0066: {"(强化)修罗刀", synthSkillSword, true, false, []synthMat{{11062, 1}, {44025, 3}, {44170, 5}}, 11109},   // L14703
	0x0067: {"(强化)魂念刀", synthSkillSword, true, false, []synthMat{{11064, 1}, {44025, 3}, {44170, 5}}, 11110},   // L14718
	0x0068: {"(强化)破军刀", synthSkillSword, true, false, []synthMat{{11068, 1}, {44025, 3}, {44170, 5}}, 11111},   // L14733
	0x0069: {"(强化)贪狼刀", synthSkillSword, true, false, []synthMat{{11069, 1}, {44025, 3}, {44170, 5}}, 11112},   // L14748
	0x006A: {"(强化)天魁刀", synthSkillSword, true, false, []synthMat{{11070, 1}, {44025, 3}, {44170, 5}}, 11113},   // L14763
	0x006B: {"(强化)艮山刀", synthSkillSword, true, false, []synthMat{{11071, 1}, {44025, 3}, {44170, 5}}, 11114},   // L14778
	0x006C: {"(强化)巽风刀", synthSkillSword, true, false, []synthMat{{11072, 1}, {44025, 3}, {44170, 5}}, 11115},   // L14793
	0x006D: {"(强化)玄武刀", synthSkillSword, true, false, []synthMat{{11073, 1}, {44025, 3}, {44170, 5}}, 11116},   // L14808
	0x006E: {"(强化)朱雀刀", synthSkillSword, true, false, []synthMat{{11074, 1}, {44025, 3}, {44170, 5}}, 11117},   // L14823
	0x006F: {"(强化)白虎刀", synthSkillSword, true, false, []synthMat{{11075, 1}, {44025, 3}, {44170, 5}}, 11118},   // L14838
	0x0070: {"(强化)麒麟刀", synthSkillSword, true, false, []synthMat{{11076, 1}, {44025, 3}, {44170, 5}}, 11119},   // L14853
	0x0071: {"(强化)青龙刀", synthSkillSword, true, false, []synthMat{{11077, 1}, {44025, 3}, {44170, 5}}, 11120},   // L14868
	0x0072: {"(强化)金龙刀", synthSkillSword, true, false, []synthMat{{11078, 1}, {44025, 3}, {44170, 5}}, 11121},   // L14883
	0x0073: {"(强化)木龙刀", synthSkillSword, true, false, []synthMat{{11079, 1}, {44025, 3}, {44170, 5}}, 11122},   // L14898
	0x0074: {"(强化)水龙刀", synthSkillSword, true, false, []synthMat{{11080, 1}, {44025, 3}, {44170, 5}}, 11123},   // L14913
	0x0075: {"(强化)火龙刀", synthSkillSword, true, false, []synthMat{{11081, 1}, {44025, 3}, {44170, 5}}, 11124},   // L14928
	0x0076: {"(强化)土龙刀", synthSkillSword, true, false, []synthMat{{11082, 1}, {44025, 3}, {44170, 5}}, 11125},   // L14943
	0x0077: {"(强化)五帝尊刀", synthSkillSword, true, false, []synthMat{{11083, 1}, {44025, 3}, {44170, 5}}, 11126},  // L14958
	0x04C0: {"振威刀", synthSkillSword, true, false,
		[]synthMat{{44015, 2}, {44025, 2}, {44170, 2}, {44034, 1}}, 11136}, // L14973
	0x04C8: {"强化振威刀", synthSkillSword, true, false,
		[]synthMat{{44015, 1}, {44025, 1}, {44170, 1}, {11136, 1}}, 11140}, // L14989
	0x055A: {"(精一)紫金刀", synthSkillSword, true, true,
		[]synthMat{{11022, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11141}, // L15005
	0x055B: {"(精一)鸳鸯刀", synthSkillSword, true, false,
		[]synthMat{{11021, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11142}, // L15021
	0x055C: {"(精一)不二刀", synthSkillSword, true, true,
		[]synthMat{{11042, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11143}, // L15037
	0x055D: {"(精二)紫金刀", synthSkillSword, true, false,
		[]synthMat{{11141, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11144}, // L15053
	0x055E: {"(精二)鸳鸯刀", synthSkillSword, true, false,
		[]synthMat{{11142, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11145}, // L15069
	0x055F: {"(精二)不二刀", synthSkillSword, true, false,
		[]synthMat{{11143, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11146}, // L15086
	0x0560: {"(精三)紫金刀", synthSkillSword, true, true,
		[]synthMat{{11144, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11147}, // L15102
	0x0561: {"(精三)鸳鸯刀", synthSkillSword, true, true,
		[]synthMat{{11145, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11148}, // L15118
	0x0562: {"(精三)不二刀", synthSkillSword, true, true,
		[]synthMat{{11146, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11149}, // L15134
	0x0563: {"(精四)紫金刀", synthSkillSword, true, true,
		[]synthMat{{11147, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11150}, // L15150
	0x0564: {"(精四)鸳鸯刀", synthSkillSword, true, true,
		[]synthMat{{11148, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11151}, // L15166
	0x0565: {"(精四)不二刀", synthSkillSword, true, true,
		[]synthMat{{11149, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11152}, // L15182
	0x0566: {"(精五)紫金刀", synthSkillSword, true, true,
		[]synthMat{{11150, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11153}, // L15198
	0x0567: {"(精五)鸳鸯刀", synthSkillSword, true, false,
		[]synthMat{{11151, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11154}, // L15214
	0x0568: {"(精五)不二刀", synthSkillSword, true, true,
		[]synthMat{{11152, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11155}, // L15230
	0x05B4: {"(精一)龙王刀", synthSkillSword, true, false,
		[]synthMat{{11046, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11156}, // L15246
	0x05B5: {"(精一)五帝尊刀", synthSkillSword, true, false,
		[]synthMat{{11126, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11157}, // L15262
	0x05B6: {"(精一)金龙刀", synthSkillSword, true, false,
		[]synthMat{{11121, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11158}, // L15278
	0x05B7: {"(精二)龙王刀", synthSkillSword, true, false,
		[]synthMat{{11156, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11159}, // L15294
	0x05B8: {"(精二)五帝尊刀", synthSkillSword, true, false,
		[]synthMat{{11157, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11160}, // L15310
	0x05B9: {"(精二)金龙刀", synthSkillSword, true, false,
		[]synthMat{{11158, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11161}, // L15326
	0x05BA: {"(精三)龙王刀", synthSkillSword, true, false,
		[]synthMat{{11159, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11162}, // L15342
	0x05BB: {"(精三)五帝尊刀", synthSkillSword, true, false,
		[]synthMat{{11160, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11163}, // L15358
	0x05BC: {"(精三)金龙刀", synthSkillSword, true, false,
		[]synthMat{{11161, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11164}, // L15374
	0x05BD: {"(精四)龙王刀", synthSkillSword, true, false,
		[]synthMat{{11162, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11165}, // L15390
	0x05BE: {"(精四)五帝尊刀", synthSkillSword, true, false,
		[]synthMat{{11163, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11166}, // L15406
	0x05BF: {"(精四)金龙刀", synthSkillSword, true, false,
		[]synthMat{{11164, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11167}, // L15422
	0x05C0: {"(精五)龙王刀", synthSkillSword, true, false,
		[]synthMat{{11165, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11168}, // L15438
	0x05C1: {"(精五)五帝尊刀", synthSkillSword, true, false,
		[]synthMat{{11166, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11169}, // L15454
	0x05C2: {"(精五)金龙刀", synthSkillSword, true, false,
		[]synthMat{{11167, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 11170}, // L15471
	0x014A: {"钢铸软鞭", synthSkillSword, true, false,
		[]synthMat{{44015, 3}, {44016, 3}, {44017, 1}, {44018, 1}}, 15001}, // L15487
	0x014B: {"九节鞭", synthSkillSword, true, false,
		[]synthMat{{44015, 3}, {44016, 4}, {44017, 2}, {44018, 2}}, 15002}, // L15503
	0x014C: {"流星锤", synthSkillSword, true, false,
		[]synthMat{{44015, 3}, {44016, 3}, {44017, 2}, {44018, 1}}, 15003}, // L15519
	0x014D: {"钢鞭", synthSkillSword, true, false,
		[]synthMat{{44015, 3}, {44016, 4}, {44017, 1}, {44320, 1}}, 15004}, // L15535
	0x014E: {"鳄尾鞭", synthSkillSword, true, false, []synthMat{{44015, 5}, {44021, 4}, {44320, 3}}, 15005}, // L15551
	0x014F: {"毒龙鞭", synthSkillSword, true, false,
		[]synthMat{{44015, 5}, {44016, 1}, {44021, 4}, {44320, 3}}, 15006}, // L15566
	0x0150: {"金丝软鞭", synthSkillSword, true, false,
		[]synthMat{{44015, 5}, {44016, 1}, {44021, 4}, {44320, 3}}, 15007}, // L15582
	0x0151: {"软虹蛛索", synthSkillSword, true, false,
		[]synthMat{{44015, 5}, {44016, 4}, {44017, 3}, {44320, 2}}, 15008}, // L15598
	0x0152: {"金龙鞭", synthSkillSword, true, false,
		[]synthMat{{44015, 4}, {15005, 1}, {23004, 1}, {23005, 1}, {44161, 5}}, 15009}, // L15614
	0x0153: {"蝎尾鞭", synthSkillSword, true, false,
		[]synthMat{{44015, 4}, {15007, 1}, {23012, 1}, {23013, 1}, {44161, 5}}, 15010}, // L15631
	0x0154: {"毒龙鞭(银)", synthSkillSword, true, false,
		[]synthMat{{44015, 4}, {15006, 1}, {23010, 1}, {23011, 1}, {44161, 5}}, 15011}, // L15648
	0x0155: {"拂尘", synthSkillSword, true, false, []synthMat{{44020, 1}, {44330, 1}, {44156, 1}}, 15012},  // L15665
	0x0156: {"珠索", synthSkillSword, true, false, []synthMat{{44019, 2}, {44329, 3}, {44018, 2}}, 15013},  // L15680
	0x0157: {"马鞭", synthSkillSword, true, false, []synthMat{{44328, 5}}, 15014},                          // L15695
	0x0158: {"铁鍊", synthSkillSword, true, false, []synthMat{{44020, 2}, {44021, 3}}, 15015},              // L15708
	0x0163: {"断魂索", synthSkillSword, true, false, []synthMat{{44018, 4}, {44019, 3}, {44159, 3}}, 15031}, // L15721
	0x0164: {"金锻软鞭", synthSkillSword, true, false,
		[]synthMat{{44017, 4}, {44018, 2}, {44019, 1}, {44159, 5}}, 15032}, // L15736
	0x0165: {"灵玉短鞭", synthSkillSword, true, false,
		[]synthMat{{44017, 1}, {44018, 3}, {44020, 2}, {44159, 5}}, 15033}, // L15752
	0x0166: {"凤凰鞭", synthSkillSword, true, false,
		[]synthMat{{44017, 2}, {44018, 3}, {44020, 4}, {44159, 5}}, 15034}, // L15768
	0x0167: {"黑蝶邪鞭", synthSkillSword, true, false,
		[]synthMat{{44016, 5}, {44017, 3}, {44018, 2}, {44019, 1}, {44160, 5}}, 15035}, // L15784
	0x0168: {"血鞭", synthSkillSword, true, false,
		[]synthMat{{44016, 5}, {44017, 4}, {44018, 3}, {44019, 2}, {44160, 5}}, 15036}, // L15801
	0x0169: {"新月索", synthSkillSword, true, false,
		[]synthMat{{44016, 5}, {44017, 5}, {44018, 5}, {44019, 3}}, 15037}, // L15818
	0x016A: {"飞凤鞭", synthSkillSword, true, false,
		[]synthMat{{44016, 6}, {44017, 5}, {44018, 5}, {44160, 6}}, 15038}, // L15834
	0x016B: {"黑髮拂尘", synthSkillSword, true, false,
		[]synthMat{{44016, 6}, {44017, 5}, {44018, 5}, {44160, 5}}, 15039}, // L15850
	0x016C: {"紫缎软索", synthSkillSword, true, false,
		[]synthMat{{44016, 6}, {44017, 6}, {44018, 4}, {44019, 4}, {44160, 5}}, 15040}, // L15866
	0x016D: {"(强化)钢铸软鞭", synthSkillSword, true, false, []synthMat{{15001, 1}, {44025, 3}, {44170, 5}}, 15041}, // L15883
	0x016E: {"(强化)九节鞭", synthSkillSword, true, false, []synthMat{{15002, 1}, {44025, 3}, {44170, 5}}, 15042},  // L15898
	0x016F: {"(强化)流星锤", synthSkillSword, true, false, []synthMat{{15003, 1}, {44025, 3}, {44170, 5}}, 15043},  // L15913
	0x0170: {"(强化)钢鞭", synthSkillSword, true, false, []synthMat{{15004, 1}, {44025, 3}, {44170, 5}}, 15044},   // L15928
	0x0171: {"(强化)鳄尾鞭", synthSkillSword, true, false, []synthMat{{15005, 1}, {44025, 3}, {44170, 5}}, 15045},  // L15943
	0x0172: {"(强化)毒龙鞭", synthSkillSword, true, false, []synthMat{{15006, 1}, {44025, 3}, {44170, 5}}, 15046},  // L15958
	0x0173: {"(强化)金丝软鞭", synthSkillSword, true, false, []synthMat{{15007, 1}, {44025, 3}, {44170, 5}}, 15047}, // L15973
	0x0174: {"(强化)软虹蛛索", synthSkillSword, true, false, []synthMat{{15008, 1}, {44025, 3}, {44170, 5}}, 15048}, // L15988
	0x0175: {"(强化)珠索", synthSkillSword, true, false, []synthMat{{15013, 1}, {44025, 3}, {44170, 5}}, 15049},   // L16003
	0x0176: {"(强化)软鞭", synthSkillSword, true, false, []synthMat{{15017, 1}, {44025, 3}, {44170, 5}}, 15050},   // L16018
	0x0177: {"(强化)短鞭", synthSkillSword, true, false, []synthMat{{15018, 1}, {44025, 3}, {44170, 5}}, 15051},   // L16033
	0x0178: {"(强化)龙王鞭", synthSkillSword, true, false, []synthMat{{15019, 1}, {44025, 3}, {44170, 5}}, 15052},  // L16048
	0x0179: {"(强化)破军鞭", synthSkillSword, true, false, []synthMat{{15020, 1}, {44025, 3}, {44170, 5}}, 15053},  // L16063
	0x017A: {"(强化)贪狼鞭", synthSkillSword, true, false, []synthMat{{15021, 1}, {44025, 3}, {44170, 5}}, 15054},  // L16078
	0x017B: {"(强化)天魁鞭", synthSkillSword, true, false, []synthMat{{15022, 1}, {44025, 3}, {44170, 5}}, 15055},  // L16093
	0x017C: {"(强化)艮山鞭", synthSkillSword, true, false, []synthMat{{15023, 1}, {44025, 3}, {44170, 5}}, 15056},  // L16108
	0x017D: {"(强化)巽风鞭", synthSkillSword, true, false, []synthMat{{15024, 1}, {44025, 3}, {44170, 5}}, 15057},  // L16123
	0x017E: {"(强化)玄武鞭", synthSkillSword, true, false, []synthMat{{15025, 1}, {44025, 3}, {44170, 5}}, 15058},  // L16138
	0x017F: {"(强化)朱雀鞭", synthSkillSword, true, false, []synthMat{{15026, 1}, {44025, 3}, {44170, 5}}, 15059},  // L16153
	0x0180: {"(强化)白虎鞭", synthSkillSword, true, false, []synthMat{{15027, 1}, {44025, 3}, {44170, 5}}, 15060},  // L16168
	0x0181: {"(强化)麒麟鞭", synthSkillSword, true, false, []synthMat{{15028, 1}, {44025, 3}, {44170, 5}}, 15061},  // L16183
	0x0182: {"(强化)青龙鞭", synthSkillSword, true, false, []synthMat{{15029, 1}, {44025, 3}, {44170, 5}}, 15062},  // L16198
	0x0183: {"(强化)断魂索", synthSkillSword, true, false, []synthMat{{15031, 1}, {44025, 3}, {44170, 5}}, 15063},  // L16213
	0x0184: {"(强化)金锻软鞭", synthSkillSword, true, false, []synthMat{{15032, 1}, {44025, 3}, {44170, 5}}, 15064}, // L16228
	0x0185: {"(强化)灵玉短鞭", synthSkillSword, true, false, []synthMat{{15033, 1}, {44025, 3}, {44170, 5}}, 15065}, // L16243
	0x0186: {"(强化)凤凰鞭", synthSkillSword, true, false, []synthMat{{15034, 1}, {44025, 3}, {44170, 5}}, 15066},  // L16258
	0x0187: {"(强化)黑蝶邪鞭", synthSkillSword, true, false, []synthMat{{15035, 1}, {44025, 3}, {44170, 5}}, 15067}, // L16273
	0x0188: {"(强化)血鞭", synthSkillSword, true, false, []synthMat{{15036, 1}, {44025, 3}, {44170, 5}}, 15068},   // L16288
	0x0189: {"(强化)新月索", synthSkillSword, true, false, []synthMat{{15037, 1}, {44025, 3}, {44170, 5}}, 15069},  // L16303
	0x018A: {"(强化)飞凤鞭", synthSkillSword, true, false, []synthMat{{15038, 1}, {44025, 3}, {44170, 5}}, 15070},  // L16318
	0x018B: {"(强化)黑髮拂尘", synthSkillSword, true, false, []synthMat{{15039, 1}, {44025, 3}, {44170, 5}}, 15071}, // L16333
	0x018C: {"(强化)紫缎软索", synthSkillSword, true, false, []synthMat{{15040, 1}, {44025, 3}, {44170, 5}}, 15072}, // L16348
	0x04CC: {"强化振威鞭", synthSkillSword, true, false,
		[]synthMat{{44015, 1}, {44025, 1}, {44170, 1}, {15082, 1}}, 15086}, // L16379
	0x0587: {"(精一)金龙鞭", synthSkillSword, true, true,
		[]synthMat{{15009, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15087}, // L16395
	0x0588: {"(精一)蝎尾鞭", synthSkillSword, true, false,
		[]synthMat{{15010, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15088}, // L16411
	0x0589: {"(精一)毒龙鞭", synthSkillSword, true, false,
		[]synthMat{{15011, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15089}, // L16427
	0x058A: {"(精二)金龙鞭", synthSkillSword, true, true,
		[]synthMat{{15087, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15090}, // L16443
	0x058B: {"(精二)蝎尾鞭", synthSkillSword, true, false,
		[]synthMat{{15088, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15091}, // L16459
	0x058C: {"(精二)毒龙鞭", synthSkillSword, true, false,
		[]synthMat{{15089, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15092}, // L16475
	0x058D: {"(精三)金龙鞭", synthSkillSword, true, true,
		[]synthMat{{15090, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15093}, // L16491
	0x058E: {"(精三)蝎尾鞭", synthSkillSword, true, true,
		[]synthMat{{15091, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15094}, // L16507
	0x058F: {"(精三)毒龙鞭(银)", synthSkillSword, true, true,
		[]synthMat{{15092, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15095}, // L16523
	0x0590: {"(精四)金龙鞭", synthSkillSword, true, true,
		[]synthMat{{15093, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15096}, // L16539
	0x0591: {"(精四)蝎尾鞭", synthSkillSword, true, true,
		[]synthMat{{15094, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15097}, // L16555
	0x0592: {"(精四)毒龙鞭(银)", synthSkillSword, true, true,
		[]synthMat{{15095, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15098}, // L16571
	0x0593: {"(精五)金龙鞭", synthSkillSword, true, true,
		[]synthMat{{15096, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15099}, // L16587
	0x0594: {"(精五)蝎尾鞭", synthSkillSword, true, true,
		[]synthMat{{15097, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15100}, // L16603
	0x0595: {"(精五)毒龙鞭(银)", synthSkillSword, true, true,
		[]synthMat{{15098, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15101}, // L16619
	0x05E6: {"(精一)软虹蛛索", synthSkillSword, true, false,
		[]synthMat{{15048, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15102}, // L16635
	0x05E7: {"(精一)毒龙鞭", synthSkillSword, true, false,
		[]synthMat{{15046, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15103}, // L16651
	0x05E8: {"(精二)软虹蛛索", synthSkillSword, true, false,
		[]synthMat{{15102, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15104}, // L16667
	0x05E9: {"(精二)毒龙鞭", synthSkillSword, true, false,
		[]synthMat{{15103, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15105}, // L16683
	0x05EA: {"(精三)软虹蛛索", synthSkillSword, true, false,
		[]synthMat{{15104, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15106}, // L16699
	0x05EB: {"(精三)毒龙鞭", synthSkillSword, true, false,
		[]synthMat{{15105, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15107}, // L16715
	0x05EC: {"(精四)软虹蛛索", synthSkillSword, true, false,
		[]synthMat{{15106, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15108}, // L16731
	0x05ED: {"(精四)毒龙鞭", synthSkillSword, true, false,
		[]synthMat{{15107, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15109}, // L16747
	0x05EE: {"(精五)软虹蛛索", synthSkillSword, true, false,
		[]synthMat{{15108, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15110}, // L16763
	0x05EF: {"(精五)毒龙鞭", synthSkillSword, true, false,
		[]synthMat{{15109, 1}, {44025, 1}, {44170, 1}, {44015, 2}}, 15111}, // L16779
	0x0645: {"(精六)紫金刀", synthSkillSword, true, true,
		[]synthMat{{11153, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11801}, // L19730
	0x0646: {"(精六)鸳鸯刀", synthSkillSword, true, true,
		[]synthMat{{11154, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11802}, // L19751
	0x0647: {"(精六)不二刀", synthSkillSword, true, true,
		[]synthMat{{11155, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11803}, // L19772
	0x0648: {"(精七)紫金刀", synthSkillSword, true, true,
		[]synthMat{{11801, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11804}, // L19793
	0x0649: {"(精七)鸳鸯刀", synthSkillSword, true, true,
		[]synthMat{{11802, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11805}, // L19814
	0x064A: {"(精七)不二刀", synthSkillSword, true, true,
		[]synthMat{{11803, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11806}, // L19835
	0x064B: {"(精八)紫金刀", synthSkillSword, true, true,
		[]synthMat{{11804, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11807}, // L19856
	0x064C: {"(精八)鸳鸯刀", synthSkillSword, true, true,
		[]synthMat{{11805, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11808}, // L19877
	0x064D: {"(精八)不二刀", synthSkillSword, true, true,
		[]synthMat{{11806, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11809}, // L19898
	0x064E: {"(精九)紫金刀", synthSkillSword, true, true,
		[]synthMat{{11807, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11810}, // L19919
	0x064F: {"(精九)鸳鸯刀", synthSkillSword, true, true,
		[]synthMat{{11808, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11811}, // L19940
	0x0650: {"(精九)不二刀", synthSkillSword, true, true,
		[]synthMat{{11809, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11812}, // L19961
	0x0651: {"(精十)紫金刀", synthSkillSword, true, true,
		[]synthMat{{11810, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11813}, // L19982
	0x0652: {"(精十)鸳鸯刀", synthSkillSword, true, true,
		[]synthMat{{11811, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11814}, // L20003
	0x0653: {"(精十)不二刀", synthSkillSword, true, true,
		[]synthMat{{11812, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11815}, // L20024
	0x0654: {"(精六)龙王刀", synthSkillSword, true, true,
		[]synthMat{{11168, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11816}, // L20045
	0x0655: {"(精六)五帝尊刀", synthSkillSword, true, true,
		[]synthMat{{11169, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11817}, // L20066
	0x0656: {"(精六)金龙刀", synthSkillSword, true, true,
		[]synthMat{{11170, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11818}, // L20087
	0x0657: {"(精七)龙王刀", synthSkillSword, true, true,
		[]synthMat{{11816, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11819}, // L20108
	0x0658: {"(精七)五帝尊刀", synthSkillSword, true, true,
		[]synthMat{{11817, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11820}, // L20129
	0x0659: {"(精七)金龙刀", synthSkillSword, true, true,
		[]synthMat{{11818, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11821}, // L20150
	0x065A: {"(精八)龙王刀", synthSkillSword, true, true,
		[]synthMat{{11819, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11822}, // L20171
	0x065B: {"(精八)五帝尊刀", synthSkillSword, true, true,
		[]synthMat{{11820, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11823}, // L20192
	0x065C: {"(精八)金龙刀", synthSkillSword, true, true,
		[]synthMat{{11821, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11824}, // L20213
	0x065D: {"(精九)龙王刀", synthSkillSword, true, true,
		[]synthMat{{11822, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11825}, // L20234
	0x065E: {"(精九)五帝尊刀", synthSkillSword, true, true,
		[]synthMat{{11823, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11826}, // L20255
	0x065F: {"(精九)金龙刀", synthSkillSword, true, true,
		[]synthMat{{11824, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11827}, // L20276
	0x0660: {"(精十)龙王刀", synthSkillSword, true, true,
		[]synthMat{{11825, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11828}, // L20297
	0x0661: {"(精十)五帝尊刀", synthSkillSword, true, true,
		[]synthMat{{11826, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11829}, // L20318
	0x0662: {"(精十)金龙刀", synthSkillSword, true, true,
		[]synthMat{{11827, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 11830}, // L20339
	0x0663: {"(精六)胜邪剑", synthSkillSword, true, true,
		[]synthMat{{12150, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12801}, // L20360
	0x0664: {"(精六)泰阿剑", synthSkillSword, true, true,
		[]synthMat{{12151, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12802}, // L20381
	0x0665: {"(精六)龙渊剑", synthSkillSword, true, true,
		[]synthMat{{12152, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12803}, // L20402
	0x0666: {"(精七)胜邪剑", synthSkillSword, true, true,
		[]synthMat{{12801, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12804}, // L20423
	0x0667: {"(精七)泰阿剑", synthSkillSword, true, true,
		[]synthMat{{12802, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12805}, // L20444
	0x0668: {"(精七)龙渊剑", synthSkillSword, true, true,
		[]synthMat{{12803, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12806}, // L20465
	0x0669: {"(精八)胜邪剑", synthSkillSword, true, true,
		[]synthMat{{12804, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12807}, // L20486
	0x066A: {"(精八)泰阿剑", synthSkillSword, true, true,
		[]synthMat{{12805, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12808}, // L20507
	0x066B: {"(精八)龙渊剑", synthSkillSword, true, true,
		[]synthMat{{12806, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12809}, // L20528
	0x066C: {"(精九)胜邪剑", synthSkillSword, true, true,
		[]synthMat{{12807, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12810}, // L20549
	0x066D: {"(精九)泰阿剑", synthSkillSword, true, true,
		[]synthMat{{12808, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12811}, // L20570
	0x066E: {"(精九)龙渊剑", synthSkillSword, true, true,
		[]synthMat{{12809, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12812}, // L20591
	0x066F: {"(精十)胜邪剑", synthSkillSword, true, true,
		[]synthMat{{12810, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12813}, // L20612
	0x0670: {"(精十)泰阿剑", synthSkillSword, true, true,
		[]synthMat{{12811, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12814}, // L20633
	0x0671: {"(精十)龙渊剑", synthSkillSword, true, true,
		[]synthMat{{12812, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12815}, // L20654
	0x0672: {"(精六)凝雪剑", synthSkillSword, true, true,
		[]synthMat{{12165, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12816}, // L20675
	0x0673: {"(精六)天师除魔剑", synthSkillSword, true, true,
		[]synthMat{{12166, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12817}, // L20696
	0x0674: {"(精六)破邪魔剑", synthSkillSword, true, true,
		[]synthMat{{12167, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12818}, // L20717
	0x0675: {"(精七)凝雪剑", synthSkillSword, true, true,
		[]synthMat{{12816, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12819}, // L20738
	0x0676: {"(精七)天师除魔剑", synthSkillSword, true, true,
		[]synthMat{{12817, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12820}, // L20759
	0x0677: {"(精七)破邪魔剑", synthSkillSword, true, true,
		[]synthMat{{12818, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12821}, // L20780
	0x0678: {"(精八)凝雪剑", synthSkillSword, true, true,
		[]synthMat{{12819, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12822}, // L20801
	0x0679: {"(精八)天师除魔剑", synthSkillSword, true, true,
		[]synthMat{{12820, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12823}, // L20822
	0x067A: {"(精八)破邪魔剑", synthSkillSword, true, true,
		[]synthMat{{12821, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12824}, // L20843
	0x067B: {"(精九)凝雪剑", synthSkillSword, true, true,
		[]synthMat{{12822, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12825}, // L20864
	0x067C: {"(精九)天师除魔剑", synthSkillSword, true, true,
		[]synthMat{{12823, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12826}, // L20885
	0x067D: {"(精九)破邪魔剑", synthSkillSword, true, true,
		[]synthMat{{12824, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12827}, // L20906
	0x067E: {"(精十)凝雪剑", synthSkillSword, true, true,
		[]synthMat{{12825, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12828}, // L20927
	0x067F: {"(精十)天师除魔剑", synthSkillSword, true, true,
		[]synthMat{{12826, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12829}, // L20948
	0x0680: {"(精十)破邪魔剑", synthSkillSword, true, true,
		[]synthMat{{12827, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 12830}, // L20969
	0x0681: {"(精六)蛇杖", synthSkillSword, true, true,
		[]synthMat{{13085, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13801}, // L20990
	0x0682: {"(精六)黑木权杖", synthSkillSword, true, true,
		[]synthMat{{13086, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13802}, // L21011
	0x0683: {"(精六)天神手杖", synthSkillSword, true, true,
		[]synthMat{{13087, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13803}, // L21032
	0x0684: {"(精七)蛇杖", synthSkillSword, true, true,
		[]synthMat{{13801, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13804}, // L21053
	0x0685: {"(精七)黑木权杖", synthSkillSword, true, true,
		[]synthMat{{13802, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13805}, // L21074
	0x0686: {"(精七)天神手杖", synthSkillSword, true, true,
		[]synthMat{{13803, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13806}, // L21095
	0x0687: {"(精八)蛇杖", synthSkillSword, true, true,
		[]synthMat{{13804, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13807}, // L21116
	0x0688: {"(精八)黑木权杖", synthSkillSword, true, true,
		[]synthMat{{13805, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13808}, // L21137
	0x0689: {"(精八)天神手杖", synthSkillSword, true, true,
		[]synthMat{{13806, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13809}, // L21158
	0x068A: {"(精九)蛇杖", synthSkillSword, true, true,
		[]synthMat{{13807, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13810}, // L21179
	0x068B: {"(精九)黑木权杖", synthSkillSword, true, true,
		[]synthMat{{13808, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13811}, // L21200
	0x068C: {"(精九)天神手杖", synthSkillSword, true, true,
		[]synthMat{{13809, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13812}, // L21221
	0x068D: {"(精十)蛇杖", synthSkillSword, true, true,
		[]synthMat{{13810, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13813}, // L21242
	0x068E: {"(精十)黑木权杖", synthSkillSword, true, true,
		[]synthMat{{13811, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13814}, // L21263
	0x068F: {"(精十)天神手杖", synthSkillSword, true, true,
		[]synthMat{{13812, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13815}, // L21284
	0x0690: {"(精六)黄金棍", synthSkillSword, true, true,
		[]synthMat{{13096, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13816}, // L21305
	0x0691: {"(精六)龙头钢杖", synthSkillSword, true, true,
		[]synthMat{{13097, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13817}, // L21326
	0x0692: {"(精七)黄金棍", synthSkillSword, true, true,
		[]synthMat{{13816, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13818}, // L21347
	0x0693: {"(精七)龙头钢杖", synthSkillSword, true, true,
		[]synthMat{{13817, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13819}, // L21368
	0x0694: {"(精八)黄金棍", synthSkillSword, true, true,
		[]synthMat{{13818, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13820}, // L21389
	0x0695: {"(精八)龙头钢杖", synthSkillSword, true, true,
		[]synthMat{{13819, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13821}, // L21410
	0x0696: {"(精九)黄金棍", synthSkillSword, true, true,
		[]synthMat{{13820, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13822}, // L21431
	0x0697: {"(精九)龙头钢杖", synthSkillSword, true, true,
		[]synthMat{{13821, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13823}, // L21452
	0x0698: {"(精十)黄金棍", synthSkillSword, true, true,
		[]synthMat{{13822, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13824}, // L21473
	0x0699: {"(精十)龙头钢杖", synthSkillSword, true, true,
		[]synthMat{{13823, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 13825}, // L21494
	0x069A: {"(精六)毁天灭地枪", synthSkillSword, true, true,
		[]synthMat{{14075, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14801}, // L21515
	0x069B: {"(精六)黄泉枪", synthSkillSword, true, true,
		[]synthMat{{14076, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14802}, // L21536
	0x069C: {"(精六)碧落枪", synthSkillSword, true, true,
		[]synthMat{{14077, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14803}, // L21557
	0x069D: {"(精七)毁天灭地枪", synthSkillSword, true, true,
		[]synthMat{{14801, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14804}, // L21578
	0x069E: {"(精七)黄泉枪", synthSkillSword, true, true,
		[]synthMat{{14802, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14805}, // L21599
	0x069F: {"(精七)碧落枪", synthSkillSword, true, true,
		[]synthMat{{14803, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14806}, // L21620
	0x06A0: {"(精八)毁天灭地枪", synthSkillSword, true, true,
		[]synthMat{{14804, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14807}, // L21641
	0x06A1: {"(精八)黄泉枪", synthSkillSword, true, true,
		[]synthMat{{14805, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14808}, // L21662
	0x06A2: {"(精八)碧落枪", synthSkillSword, true, true,
		[]synthMat{{14806, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14809}, // L21683
	0x06A3: {"(精九)毁天灭地枪", synthSkillSword, true, true,
		[]synthMat{{14807, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14810}, // L21704
	0x06A4: {"(精九)黄泉枪", synthSkillSword, true, true,
		[]synthMat{{14808, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14811}, // L21725
	0x06A5: {"(精九)碧落枪", synthSkillSword, true, true,
		[]synthMat{{14809, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14812}, // L21746
	0x06A6: {"(精十)毁天灭地枪", synthSkillSword, true, true,
		[]synthMat{{14810, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14813}, // L21767
	0x06A7: {"(精十)黄泉枪", synthSkillSword, true, true,
		[]synthMat{{14811, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14814}, // L21787
	0x06A8: {"(精十)碧落枪", synthSkillSword, true, true,
		[]synthMat{{14812, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14815}, // L21808
	0x06A9: {"(精六)不二枪", synthSkillSword, true, true,
		[]synthMat{{14086, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14816}, // L21829
	0x06AA: {"(精六)阴阳勾", synthSkillSword, true, true,
		[]synthMat{{14087, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14817}, // L21850
	0x06AB: {"(精七)不二枪", synthSkillSword, true, true,
		[]synthMat{{14816, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14818}, // L21871
	0x06AC: {"(精七)阴阳勾", synthSkillSword, true, true,
		[]synthMat{{14817, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14819}, // L21892
	0x06AD: {"(精八)不二枪", synthSkillSword, true, true,
		[]synthMat{{14818, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14820}, // L21913
	0x06AE: {"(精八)阴阳勾", synthSkillSword, true, true,
		[]synthMat{{14819, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14821}, // L21934
	0x06AF: {"(精九)不二枪", synthSkillSword, true, true,
		[]synthMat{{14820, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14822}, // L21955
	0x06B0: {"(精九)阴阳勾", synthSkillSword, true, true,
		[]synthMat{{14821, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14823}, // L21976
	0x06B1: {"(精十)不二枪", synthSkillSword, true, true,
		[]synthMat{{14822, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14824}, // L21997
	0x06B2: {"(精十)阴阳勾", synthSkillSword, true, true,
		[]synthMat{{14823, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 14825}, // L22018
	0x06B3: {"(精六)金龙鞭", synthSkillSword, true, true,
		[]synthMat{{15099, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15801}, // L22039
	0x06B4: {"(精六)蝎尾鞭", synthSkillSword, true, true,
		[]synthMat{{15100, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15802}, // L22060
	0x06B5: {"(精六)毒龙鞭(银)", synthSkillSword, true, true,
		[]synthMat{{15101, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15803}, // L22081
	0x06B6: {"(精七)金龙鞭", synthSkillSword, true, true,
		[]synthMat{{15801, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15804}, // L22102
	0x06B7: {"(精七)蝎尾鞭", synthSkillSword, true, true,
		[]synthMat{{15802, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15805}, // L22123
	0x06B8: {"(精七)毒龙鞭(银)", synthSkillSword, true, true,
		[]synthMat{{15803, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15806}, // L22144
	0x06B9: {"(精八)金龙鞭", synthSkillSword, true, true,
		[]synthMat{{15804, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15807}, // L22165
	0x06BA: {"(精八)蝎尾鞭", synthSkillSword, true, true,
		[]synthMat{{15805, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15808}, // L22186
	0x06BB: {"(精八)毒龙鞭(银)", synthSkillSword, true, true,
		[]synthMat{{15806, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15809}, // L22207
	0x06BC: {"(精九)金龙鞭", synthSkillSword, true, true,
		[]synthMat{{15807, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15810}, // L22228
	0x06BD: {"(精九)蝎尾鞭", synthSkillSword, true, true,
		[]synthMat{{15808, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15811}, // L22249
	0x06BE: {"(精九)毒龙鞭(银)", synthSkillSword, true, true,
		[]synthMat{{15809, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15812}, // L22270
	0x06BF: {"(精十)金龙鞭", synthSkillSword, true, true,
		[]synthMat{{15810, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15813}, // L22291
	0x06C0: {"(精十)蝎尾鞭", synthSkillSword, true, true,
		[]synthMat{{15811, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15814}, // L22312
	0x06C1: {"(精十)毒龙鞭(银)", synthSkillSword, true, true,
		[]synthMat{{15812, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15815}, // L22333
	0x06C2: {"(精六)软虹蛛索", synthSkillSword, true, true,
		[]synthMat{{15110, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15816}, // L22354
	0x06C3: {"(精六)毒龙鞭", synthSkillSword, true, true,
		[]synthMat{{15111, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15817}, // L22375
	0x06C4: {"(精七)软虹蛛索", synthSkillSword, true, true,
		[]synthMat{{15816, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15818}, // L22396
	0x06C5: {"(精七)毒龙鞭", synthSkillSword, true, true,
		[]synthMat{{15817, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15819}, // L22417
	0x06C6: {"(精八)软虹蛛索", synthSkillSword, true, true,
		[]synthMat{{15818, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15820}, // L22438
	0x06C7: {"(精八)毒龙鞭", synthSkillSword, true, true,
		[]synthMat{{15819, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15821}, // L22459
	0x06C8: {"(精九)软虹蛛索", synthSkillSword, true, true,
		[]synthMat{{15820, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15822}, // L22480
	0x06C9: {"(精九)毒龙鞭", synthSkillSword, true, true,
		[]synthMat{{15821, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15823}, // L22501
	0x06CA: {"(精十)软虹蛛索", synthSkillSword, true, true,
		[]synthMat{{15822, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15824}, // L22522
	0x06CB: {"(精十)毒龙鞭", synthSkillSword, true, true,
		[]synthMat{{15823, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 15825}, // L22543
	0x06CC: {"(精六)阴阳爪", synthSkillSword, true, true,
		[]synthMat{{18091, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18801}, // L22564
	0x06CD: {"(精六)无极爪", synthSkillSword, true, true,
		[]synthMat{{18092, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18802}, // L22585
	0x06CE: {"(精六)枯荣爪", synthSkillSword, true, true,
		[]synthMat{{18093, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18803}, // L22606
	0x06CF: {"(精七)阴阳爪", synthSkillSword, true, true,
		[]synthMat{{18801, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18804}, // L22627
	0x06D0: {"(精七)无极爪", synthSkillSword, true, true,
		[]synthMat{{18802, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18805}, // L22648
	0x06D1: {"(精七)枯荣爪", synthSkillSword, true, true,
		[]synthMat{{18803, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18806}, // L22669
	0x06D2: {"(精八)阴阳爪", synthSkillSword, true, true,
		[]synthMat{{18804, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18807}, // L22690
	0x06D3: {"(精八)无极爪", synthSkillSword, true, true,
		[]synthMat{{18805, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18808}, // L22711
	0x06D4: {"(精八)枯荣爪", synthSkillSword, true, true,
		[]synthMat{{18806, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18809}, // L22732
	0x06D5: {"(精九)阴阳爪", synthSkillSword, true, true,
		[]synthMat{{18807, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18810}, // L22753
	0x06D6: {"(精九)无极爪", synthSkillSword, true, true,
		[]synthMat{{18808, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18811}, // L22774
	0x06D7: {"(精九)枯荣爪", synthSkillSword, true, true,
		[]synthMat{{18809, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18812}, // L22795
	0x06D8: {"(精十)阴阳爪", synthSkillSword, true, true,
		[]synthMat{{18810, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18813}, // L22816
	0x06D9: {"(精十)无极爪", synthSkillSword, true, true,
		[]synthMat{{18811, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18814}, // L22837
	0x06DA: {"(精十)枯荣爪", synthSkillSword, true, true,
		[]synthMat{{18812, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18815}, // L22858
	0x06DB: {"(精六)五尊爪", synthSkillSword, true, true,
		[]synthMat{{18106, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18816}, // L22879
	0x06DC: {"(精六)金龙爪", synthSkillSword, true, true,
		[]synthMat{{18107, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18817}, // L22900
	0x06DD: {"(精六)万劫指", synthSkillSword, true, true,
		[]synthMat{{18108, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18818}, // L22921
	0x06DE: {"(精七)五尊爪", synthSkillSword, true, true,
		[]synthMat{{18816, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18819}, // L22942
	0x06DF: {"(精七)金龙爪", synthSkillSword, true, true,
		[]synthMat{{18817, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18820}, // L22963
	0x06E0: {"(精七)万劫指", synthSkillSword, true, true,
		[]synthMat{{18818, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18821}, // L22984
	0x06E1: {"(精八)五尊爪", synthSkillSword, true, true,
		[]synthMat{{18819, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18822}, // L23005
	0x06E2: {"(精八)金龙爪", synthSkillSword, true, true,
		[]synthMat{{18820, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18823}, // L23026
	0x06E3: {"(精八)万劫指", synthSkillSword, true, true,
		[]synthMat{{18821, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18824}, // L23047
	0x06E4: {"(精九)五尊爪", synthSkillSword, true, true,
		[]synthMat{{18822, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18825}, // L23068
	0x06E5: {"(精九)金龙爪", synthSkillSword, true, true,
		[]synthMat{{18823, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18826}, // L23089
	0x06E6: {"(精九)万劫指", synthSkillSword, true, true,
		[]synthMat{{18824, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18827}, // L23110
	0x06E7: {"(精十)五尊爪", synthSkillSword, true, true,
		[]synthMat{{18825, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18828}, // L23131
	0x06E8: {"(精十)金龙爪", synthSkillSword, true, true,
		[]synthMat{{18826, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18829}, // L23152
	0x06E9: {"(精十)万劫指", synthSkillSword, true, true,
		[]synthMat{{18827, 1}, {44025, 2}, {44170, 1}, {44015, 2}}, 18830}, // L23173
	0x05D2: {"(精一)黄金棍", synthSkillSword, true, false,
		[]synthMat{{13045, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 13088}, // L24562
	0x05D3: {"(精一)龙头钢杖", synthSkillSword, true, false,
		[]synthMat{{13041, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 13089}, // L24578
	0x05D4: {"(精二)黄金棍", synthSkillSword, true, false,
		[]synthMat{{13088, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 13090}, // L24594
	0x05D5: {"(精二)龙头钢杖", synthSkillSword, true, false,
		[]synthMat{{13089, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 13091}, // L24610
	0x05D6: {"(精三)黄金棍", synthSkillSword, true, false,
		[]synthMat{{13090, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 13092}, // L24626
	0x05D7: {"(精三)龙头钢杖", synthSkillSword, true, false,
		[]synthMat{{13091, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 13093}, // L24642
	0x05D8: {"(精四)黄金棍", synthSkillSword, true, false,
		[]synthMat{{13092, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 13094}, // L24658
	0x05D9: {"(精四)龙头钢杖", synthSkillSword, true, false,
		[]synthMat{{13093, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 13095}, // L24674
	0x05DA: {"(精五)黄金棍", synthSkillSword, true, false,
		[]synthMat{{13094, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 13096}, // L24690
	0x05DB: {"(精五)龙头钢杖", synthSkillSword, true, true,
		[]synthMat{{13095, 1}, {44015, 2}, {44025, 1}, {44170, 1}}, 13097}, // L24706
	// ---- 工匠：槽 01 工匠，先涨熟练度再判定 ----
	// 私服 `合成物品.ecode:699-24720` 中所有**未注释**的 `变更技能等级和熟练度(工匠)` 分支，共 71 条。
	// 首两条（木刀/木剑）私服手写 0x64 + 物品保存，不走 `合成技能得到物品`，本服统一按同一条 0x64 帧发出。
	// 材料量取 `合成技能删除物品` 的实际扣除数；被注释的神威/上古分支不算工匠合成。
	0x0001: {"合成木刀", synthSkillArtisan, true, false, []synthMat{{44156, 3}, {44157, 1}}, 11001},                // L699
	0x00A4: {"合成木剑", synthSkillArtisan, true, false, []synthMat{{44156, 2}, {44155, 1}}, 12048},                // L713
	0x00F8: {"合成木杖", synthSkillArtisan, true, false, []synthMat{{44155, 10}, {44154, 5}, {44158, 2}}, 13019},   // L727
	0x00F9: {"合成玄木杖", synthSkillArtisan, true, false, []synthMat{{44154, 10}, {44153, 10}, {44159, 6}}, 13020}, // L742
	0x0196: {"合成木爪", synthSkillArtisan, true, false, []synthMat{{44155, 10}, {44154, 10}, {44158, 10}}, 18010}, // L757
	0x01FA: {"木灵护腕", synthSkillArtisan, true, false, []synthMat{{44155, 10}, {44154, 10}, {44158, 6}}, 22022},  // L772
	0x0228: {"木宝异戒", synthSkillArtisan, true, false,
		[]synthMat{{44153, 5}, {44152, 5}, {44159, 4}, {44160, 1}}, 23023}, // L787
	0x023A: {"木制护颈", synthSkillArtisan, true, false, []synthMat{{44152, 5}, {44151, 5}, {44161, 4}}, 24019},   // L803
	0x023B: {"斗笠", synthSkillArtisan, true, false, []synthMat{{44156, 1}, {44155, 1}}, 25001},                 // L818
	0x0246: {"木簪", synthSkillArtisan, true, false, []synthMat{{44156, 1}, {44155, 1}}, 25012},                 // L832
	0x024E: {"玄木簪", synthSkillArtisan, true, false, []synthMat{{44152, 5}, {44151, 5}, {44161, 4}}, 25020},    // L846
	0x04B4: {"震天戒", synthSkillArtisan, true, false, []synthMat{{44015, 2}, {44025, 1}, {24004, 1}}, 23037},    // L861
	0x04B5: {"震天护颈", synthSkillArtisan, true, false, []synthMat{{44015, 2}, {44025, 1}, {24005, 1}}, 24029},   // L876
	0x04BB: {"七彩异戒", synthSkillArtisan, true, false, []synthMat{{23023, 1}, {44029, 1}}, 23038},               // L892
	0x04BC: {"七彩护颈", synthSkillArtisan, true, false, []synthMat{{24019, 1}, {44030, 1}}, 24030},               // L906
	0x0601: {"强化震天戒", synthSkillArtisan, true, false, []synthMat{{23037, 1}, {44015, 2}, {44025, 1}}, 23044},  // L920
	0x0602: {"强化震天护颈", synthSkillArtisan, true, false, []synthMat{{24029, 1}, {44015, 2}, {44025, 1}}, 24041}, // L935
	0x0615: {"至尊弥补宝戒", synthSkillArtisan, true, false, []synthMat{{23024, 1}, {44129, 3}}, 23107},             // L950
	0x0616: {"至尊弥补指环", synthSkillArtisan, true, false, []synthMat{{23107, 1}, {44129, 5}}, 23108},             // L964
	0x0617: {"(悟一)至尊弥补指环", synthSkillArtisan, true, false,
		[]synthMat{{23108, 1}, {44037, 6}, {44129, 3}, {48935, 1}}, 23109}, // L978
	0x0618: {"(悟二)至尊弥补指环", synthSkillArtisan, true, false,
		[]synthMat{{23109, 1}, {44037, 6}, {44129, 3}, {48935, 1}}, 23110}, // L994
	0x0619: {"(悟三)至尊弥补指环", synthSkillArtisan, true, false,
		[]synthMat{{23110, 1}, {44037, 6}, {44129, 3}, {48935, 1}}, 23111}, // L1010
	0x061A: {"(悟四)至尊弥补指环", synthSkillArtisan, true, false,
		[]synthMat{{23111, 1}, {44037, 6}, {44129, 3}, {48935, 1}}, 23112}, // L1026
	0x061B: {"(悟五)至尊弥补指环", synthSkillArtisan, true, false,
		[]synthMat{{23112, 1}, {44037, 8}, {44129, 4}, {48935, 1}}, 23113}, // L1042
	0x061C: {"(悟六)至尊弥补指环", synthSkillArtisan, true, false,
		[]synthMat{{23113, 1}, {44037, 8}, {44129, 4}, {48935, 2}}, 23114}, // L1058
	0x061D: {"(悟七)至尊弥补指环", synthSkillArtisan, true, false,
		[]synthMat{{23114, 1}, {44037, 8}, {44129, 4}, {48935, 2}}, 23115}, // L1074
	0x061E: {"(悟八)至尊弥补指环", synthSkillArtisan, true, false,
		[]synthMat{{23115, 1}, {44037, 8}, {44129, 4}, {48935, 2}}, 23116}, // L1090
	0x061F: {"(悟九)至尊弥补指环", synthSkillArtisan, true, false,
		[]synthMat{{23116, 1}, {44037, 10}, {44129, 5}, {48935, 2}}, 23117}, // L1106
	0x0620: {"(悟十)至尊弥补指环", synthSkillArtisan, true, false,
		[]synthMat{{23117, 1}, {44037, 10}, {44129, 5}, {48935, 2}}, 23118}, // L1122
	0x062D: {"武罡心镜", synthSkillArtisan, true, false, []synthMat{{61221, 1}, {44034, 3}, {44129, 5}}, 48969}, // L1138
	0x062E: {"至尊武罡心镜", synthSkillArtisan, true, false,
		[]synthMat{{48969, 1}, {61221, 1}, {44034, 3}, {44129, 5}}, 48970}, // L1153
	0x062F: {"(强一)至尊武罡心镜", synthSkillArtisan, true, true,
		[]synthMat{{48970, 1}, {44015, 2}, {48991, 1}, {44129, 2}}, 48971}, // L1169
	0x0630: {"(强二)至尊武罡心镜", synthSkillArtisan, true, true,
		[]synthMat{{48971, 1}, {44015, 2}, {48991, 1}, {44129, 2}}, 48972}, // L1185
	0x0631: {"(强三)至尊武罡心镜", synthSkillArtisan, true, true,
		[]synthMat{{48972, 1}, {44015, 2}, {48991, 1}, {44129, 2}}, 48973}, // L1201
	0x0632: {"(强四)至尊武罡心镜", synthSkillArtisan, true, true,
		[]synthMat{{48973, 1}, {44015, 2}, {48991, 1}, {44129, 2}}, 48974}, // L1217
	0x0633: {"(强五)至尊武罡心镜", synthSkillArtisan, true, true,
		[]synthMat{{48974, 1}, {44015, 2}, {48991, 1}, {44129, 2}}, 48975}, // L1233
	0x0634: {"(强六)至尊武罡心镜", synthSkillArtisan, true, true,
		[]synthMat{{48975, 1}, {44015, 3}, {48991, 2}, {44129, 3}}, 48976}, // L1249
	0x0635: {"(强七)至尊武罡心镜", synthSkillArtisan, true, true,
		[]synthMat{{48976, 1}, {44015, 3}, {48991, 2}, {44129, 3}}, 48977}, // L1265
	0x0636: {"(强八)至尊武罡心镜", synthSkillArtisan, true, true,
		[]synthMat{{48977, 1}, {44015, 3}, {48991, 2}, {44129, 3}}, 48978}, // L1281
	0x0637: {"(强九)至尊武罡心镜", synthSkillArtisan, true, true,
		[]synthMat{{48978, 1}, {44015, 3}, {48991, 2}, {44129, 3}}, 48979}, // L1297
	0x0638: {"(强十)至尊武罡心镜", synthSkillArtisan, true, true,
		[]synthMat{{48979, 1}, {44015, 3}, {48991, 2}, {44129, 3}}, 48980}, // L1313
	0x06EA: {"五行天珠", synthSkillArtisan, true, false, []synthMat{{44123, 30}, {37535, 10}}, 37766},    // L1329
	0x0709: {"至尊天命之魂(刀)", synthSkillArtisan, true, false, []synthMat{{37493, 1}, {44129, 5}}, 48950}, // L1343
	0x070A: {"至尊天命之魂(剑)", synthSkillArtisan, true, false, []synthMat{{37494, 1}, {44129, 5}}, 48951}, // L1357
	0x070B: {"至尊天命之魂(杖)", synthSkillArtisan, true, false, []synthMat{{37495, 1}, {44129, 5}}, 48952}, // L1371
	0x070C: {"至尊天命之魂(枪)", synthSkillArtisan, true, false, []synthMat{{37496, 1}, {44129, 5}}, 48953}, // L1385
	0x070D: {"至尊天命之魂(鞭)", synthSkillArtisan, true, false, []synthMat{{37497, 1}, {44129, 5}}, 48954}, // L1399
	0x070E: {"至尊天命之魂(爪)", synthSkillArtisan, true, false, []synthMat{{37498, 1}, {44129, 5}}, 48955}, // L1413
	0x070F: {"(强化)至尊天命之魂(刀)", synthSkillArtisan, true, false,
		[]synthMat{{48950, 1}, {44015, 2}, {44025, 2}, {44129, 3}}, 48956}, // L1427
	0x0710: {"(强化)至尊天命之魂(剑)", synthSkillArtisan, true, false,
		[]synthMat{{48951, 1}, {44015, 2}, {44025, 2}, {44129, 3}}, 48957}, // L1443
	0x0711: {"(强化)至尊天命之魂(杖)", synthSkillArtisan, true, false,
		[]synthMat{{48952, 1}, {44015, 2}, {44025, 2}, {44129, 3}}, 48958}, // L1459
	0x0712: {"(强化)至尊天命之魂(枪)", synthSkillArtisan, true, false,
		[]synthMat{{48953, 1}, {44015, 2}, {44025, 2}, {44129, 3}}, 48959}, // L1475
	0x0713: {"(强化)至尊天命之魂(鞭)", synthSkillArtisan, true, false,
		[]synthMat{{48954, 1}, {44015, 2}, {44025, 2}, {44129, 3}}, 48960}, // L1491
	0x0714: {"(强化)至尊天命之魂(爪)", synthSkillArtisan, true, false,
		[]synthMat{{48955, 1}, {44015, 2}, {44025, 2}, {44129, 3}}, 48961}, // L1507
	0x07A2: {"青龙暴麟甲", synthSkillArtisan, true, false,
		[]synthMat{{61221, 1}, {48934, 2}, {44074, 5}, {44129, 5}}, 48931}, // L1523
	0x07A3: {"玄武御龟甲", synthSkillArtisan, true, false,
		[]synthMat{{61221, 1}, {48998, 2}, {44073, 5}, {44129, 5}}, 48995}, // L1539
	0x07A4: {"白虎霸武甲", synthSkillArtisan, true, false,
		[]synthMat{{61221, 1}, {48359, 2}, {44072, 5}, {44129, 5}}, 48356}, // L1555
	0x07A5: {"麒麟慧心甲", synthSkillArtisan, true, false,
		[]synthMat{{61221, 1}, {48939, 2}, {44075, 5}, {44129, 5}}, 48936}, // L1571
	0x07A6: {"朱雀天羽甲", synthSkillArtisan, true, false,
		[]synthMat{{61221, 1}, {48354, 2}, {44071, 5}, {44129, 5}}, 48351}, // L1587
	0x07CD: {"(精一)至尊武罡心镜", synthSkillArtisan, true, true,
		[]synthMat{{48980, 1}, {44025, 3}, {48991, 3}, {44129, 4}}, 48981}, // L1603
	0x07CE: {"(精二)至尊武罡心镜", synthSkillArtisan, true, true,
		[]synthMat{{44025, 3}, {44129, 4}, {48981, 1}, {48991, 3}}, 48982}, // L1619
	0x07CF: {"(精三)至尊武罡心镜", synthSkillArtisan, true, true,
		[]synthMat{{48982, 1}, {44025, 3}, {48991, 3}, {44129, 4}}, 48983}, // L1635
	0x07D0: {"(精四)至尊武罡心镜", synthSkillArtisan, true, true,
		[]synthMat{{48983, 1}, {44025, 3}, {48991, 3}, {44129, 4}}, 48984}, // L1651
	0x07D1: {"(精五)至尊武罡心镜", synthSkillArtisan, true, true,
		[]synthMat{{48984, 1}, {44025, 3}, {48991, 3}, {44129, 4}}, 48985}, // L1667
	0x07D2: {"(精六)至尊武罡心镜", synthSkillArtisan, true, true,
		[]synthMat{{44025, 4}, {44129, 5}, {48985, 1}, {48991, 4}}, 48986}, // L1683
	0x07D3: {"(精七)至尊武罡心镜", synthSkillArtisan, true, true,
		[]synthMat{{44025, 4}, {44129, 5}, {48986, 1}, {48991, 4}}, 48987}, // L1699
	0x07D4: {"(精八)至尊武罡心镜", synthSkillArtisan, true, true,
		[]synthMat{{44025, 4}, {44129, 5}, {48987, 1}, {48991, 4}}, 48988}, // L1715
	0x07D5: {"(精九)至尊武罡心镜", synthSkillArtisan, true, true,
		[]synthMat{{44025, 4}, {44129, 5}, {48988, 1}, {48991, 4}}, 48989}, // L1731
	0x07D6: {"(精十)至尊武罡心镜", synthSkillArtisan, true, true,
		[]synthMat{{44025, 4}, {44129, 5}, {48989, 1}, {48991, 4}}, 48990}, // L1747
	0x07DC: {"二阶上古升星石", synthSkillArtisan, true, false, []synthMat{{48250, 3}}, 48251}, // L1763
	0x07DD: {"三阶上古升星石", synthSkillArtisan, true, false, []synthMat{{48251, 3}}, 48252}, // L1776
	// ---- 2026-12-14 按客户端 cmpnent.dat 补齐（原私服源码未实现）----
	// 配方号 = 表内索引 + 1；技能取每条 [17] 字段（58929 + 10×技能槽），
	// 材料/产物照抄客户端表。原表里材料为空壳的 220 条（客户端占位）与
	// 技能不属于这九门（药类 169 条）的配方不在此列。
	// 工匠
	0x03DF: {"木制箭塔", synthSkillArtisan, true, false, []synthMat{{36001, 1000}, {44014, 20}, {44156, 50}, {44157, 700}}, 49001},
	0x03E0: {"石制箭塔", synthSkillArtisan, true, false, []synthMat{{36001, 5000}, {44007, 60}, {44014, 50}, {44156, 20}, {44157, 1300}}, 49002},
	0x03E1: {"木箭坑", synthSkillArtisan, true, false, []synthMat{{36001, 50}, {44007, 5}, {44014, 10}, {44156, 5}, {44157, 200}}, 49003},
	0x03E2: {"火龙阵", synthSkillArtisan, true, false, []synthMat{{36001, 50}, {44007, 5}, {44014, 10}, {44156, 5}, {44157, 200}}, 49004},
	0x03E3: {"落石海", synthSkillArtisan, true, false, []synthMat{{36001, 50}, {44007, 5}, {44014, 10}, {44156, 5}, {44157, 200}}, 49005},
	0x03E4: {"木墙", synthSkillArtisan, true, false, []synthMat{{36001, 300}, {44007, 2}, {44014, 2}, {44156, 6}, {44157, 100}}, 49006},
	0x03E5: {"石墙", synthSkillArtisan, true, false, []synthMat{{36001, 35000}, {44007, 1000}, {44014, 40}, {44156, 20}, {44157, 10}}, 49007},
	0x03E6: {"木制城门", synthSkillArtisan, true, false, []synthMat{{36001, 2000}, {44007, 10}, {44014, 10}, {44156, 80}, {44157, 1000}}, 49008},
	0x03E7: {"石制城门", synthSkillArtisan, true, false, []synthMat{{36001, 100000}, {44007, 3000}, {44014, 40}, {44156, 20}, {44157, 10}}, 49009},
	0x03E8: {"茶几", synthSkillArtisan, true, false, []synthMat{{36001, 10}, {44014, 0}, {44156, 1}, {44157, 10}}, 49010},
	0x03E9: {"矮几", synthSkillArtisan, true, false, []synthMat{{36001, 20}, {44014, 0}, {44156, 2}, {44157, 20}}, 49011},
	0x03EA: {"圆桌", synthSkillArtisan, true, false, []synthMat{{36001, 30}, {44014, 0}, {44156, 3}, {44157, 30}}, 49012},
	0x03EB: {"方桌", synthSkillArtisan, true, false, []synthMat{{36001, 40}, {44014, 0}, {44156, 4}, {44157, 40}}, 49013},
	0x03EC: {"长桌", synthSkillArtisan, true, false, []synthMat{{36001, 50}, {44014, 0}, {44156, 5}, {44157, 50}}, 49014},
	0x03ED: {"竹制方桌", synthSkillArtisan, true, false, []synthMat{{36001, 60}, {44014, 0}, {44156, 6}, {44157, 60}}, 49015},
	0x03EE: {"大理石长桌", synthSkillArtisan, true, false, []synthMat{{36001, 70}, {44014, 0}, {44156, 7}, {44157, 70}}, 49016},
	0x03EF: {"圆椅", synthSkillArtisan, true, false, []synthMat{{36001, 10}, {44014, 0}, {44156, 1}, {44157, 10}}, 49017},
	0x03F0: {"方椅", synthSkillArtisan, true, false, []synthMat{{36001, 20}, {44014, 0}, {44156, 2}, {44157, 20}}, 49018},
	0x03F1: {"两人坐长椅（石制）", synthSkillArtisan, true, false, []synthMat{{36001, 30}, {44014, 0}, {44156, 3}, {44157, 30}}, 49019},
	0x03F2: {"两人坐长椅（木制）", synthSkillArtisan, true, false, []synthMat{{36001, 40}, {44014, 0}, {44156, 4}, {44157, 40}}, 49020},
	0x03F3: {"太师椅", synthSkillArtisan, true, false, []synthMat{{36001, 50}, {44014, 0}, {44156, 5}, {44157, 50}}, 49021},
	0x03F4: {"龙椅", synthSkillArtisan, true, false, []synthMat{{36001, 60}, {44014, 0}, {44156, 6}, {44157, 60}}, 49022},
	0x03F5: {"单人床", synthSkillArtisan, true, false, []synthMat{{36001, 100}, {44014, 1}, {44156, 1}, {44157, 20}}, 49025},
	0x03F6: {"双人床", synthSkillArtisan, true, false, []synthMat{{36001, 200}, {44014, 2}, {44156, 2}, {44157, 30}}, 49026},
	0x0411: {"大型置物柜", synthSkillArtisan, true, false, []synthMat{{44015, 1}, {44151, 10}, {44152, 10}, {44329, 5}, {44331, 3}}, 49501},
	0x0412: {"小型木柜", synthSkillArtisan, true, false, []synthMat{{44016, 3}, {44152, 10}, {44153, 10}, {44329, 3}, {44331, 1}}, 49502},
	0x0413: {"木板床", synthSkillArtisan, true, false, []synthMat{{44016, 8}, {44152, 6}, {44153, 16}, {44329, 2}, {44331, 1}}, 49503},
	0x0414: {"雕花木纹床", synthSkillArtisan, true, false, []synthMat{{44016, 15}, {44151, 24}, {44152, 8}, {44329, 10}, {44331, 4}}, 49504},
	0x0415: {"围棋盘", synthSkillArtisan, true, false, []synthMat{{44015, 1}, {44016, 6}, {44151, 10}, {44152, 8}, {44153, 12}}, 49505},
	0x0416: {"大型书柜", synthSkillArtisan, true, false, []synthMat{{44015, 3}, {44016, 12}, {44151, 16}, {44152, 16}, {44153, 20}}, 49506},
	0x0417: {"书架", synthSkillArtisan, true, false, []synthMat{{44016, 10}, {44017, 8}, {44151, 5}, {44152, 10}, {44153, 18}}, 49507},
	0x0418: {"贩卖摊", synthSkillArtisan, true, false, []synthMat{{44016, 12}, {44017, 8}, {44152, 12}, {44153, 10}, {44331, 3}}, 49508},
	0x0419: {"收购摊", synthSkillArtisan, true, false, []synthMat{{44016, 12}, {44017, 8}, {44152, 12}, {44153, 10}, {44331, 3}}, 49509},
	0x041C: {"木制屏风", synthSkillArtisan, true, false, []synthMat{{44153, 2}, {44154, 10}, {44155, 12}, {44156, 20}}, 49512},
	0x041D: {"锦缎屏风", synthSkillArtisan, true, false, []synthMat{{44151, 6}, {44152, 6}, {44153, 8}, {44329, 5}, {44331, 5}}, 49513},
	0x041E: {"翠绿瓷器", synthSkillArtisan, true, false, []synthMat{{44016, 5}, {44017, 5}, {44018, 4}, {44019, 3}, {44020, 6}}, 49514},
	0x041F: {"柳树春仲", synthSkillArtisan, true, false, []synthMat{{44016, 20}, {44017, 16}, {44018, 8}, {44019, 6}, {44020, 8}}, 49515},
	0x0420: {"杉松木桌", synthSkillArtisan, true, false, []synthMat{{44153, 4}, {44154, 10}, {44155, 10}, {44156, 16}, {44329, 3}}, 49516},
	0x0421: {"红桧木桌", synthSkillArtisan, true, false, []synthMat{{44151, 4}, {44152, 12}, {44153, 12}, {44154, 20}, {44329, 6}}, 49517},
	0x0422: {"杉松木椅", synthSkillArtisan, true, false, []synthMat{{44017, 8}, {44153, 2}, {44154, 6}, {44329, 5}, {44330, 20}}, 49518},
	0x0423: {"红桧木椅", synthSkillArtisan, true, false, []synthMat{{44016, 8}, {44151, 2}, {44152, 6}, {44329, 6}, {44331, 2}}, 49519},
	0x0424: {"武器装饰柜", synthSkillArtisan, true, false, []synthMat{{44016, 10}, {44017, 12}, {44152, 6}, {44153, 12}, {44154, 20}}, 49520},
	0x0425: {"桧木装饰柜", synthSkillArtisan, true, false, []synthMat{{44016, 10}, {44151, 4}, {44152, 10}, {44329, 6}, {44331, 2}}, 49521},
	0x0426: {"镜子", synthSkillArtisan, true, false, []synthMat{{44016, 6}, {44017, 10}, {44018, 10}, {44151, 2}, {44152, 8}}, 49522},
	0x04CE: {"玄武项炼", synthSkillArtisan, true, false, []synthMat{{24019, 1}, {44170, 3}, {44329, 0}, {44335, 2}}, 24034},
	0x04CF: {"朱雀项炼", synthSkillArtisan, true, false, []synthMat{{44015, 3}, {44170, 3}, {44329, 1}, {44333, 2}}, 24035},
	0x04D0: {"白虎项炼", synthSkillArtisan, true, false, []synthMat{{24002, 1}, {44170, 3}, {44329, 1}, {44335, 2}}, 24036},
	0x04D1: {"麒麟项炼", synthSkillArtisan, true, false, []synthMat{{44015, 3}, {44025, 1}, {44170, 3}, {44331, 2}}, 24037},
	0x04D2: {"青龙项炼", synthSkillArtisan, true, false, []synthMat{{44015, 2}, {44170, 3}, {44329, 1}, {44333, 2}}, 24038},
	0x060E: {"木墙", synthSkillArtisan, true, false, []synthMat{{36001, 50000}, {44007, 10}, {44014, 40}, {44156, 1000}, {44157, 10}}, 49064},
	0x060F: {"石墙", synthSkillArtisan, true, false, []synthMat{{36001, 100000}, {44007, 3000}, {44014, 40}, {44156, 20}, {44157, 10}}, 49065},
	0x0610: {"喷火柱", synthSkillArtisan, true, false, []synthMat{{36001, 500000}, {44007, 5000}, {44014, 8000}, {44156, 3000}, {44157, 10000}}, 49066},
	0x0611: {"毒气柱", synthSkillArtisan, true, false, []synthMat{{36001, 500000}, {44007, 8000}, {44014, 8000}, {44156, 3000}, {44157, 8000}}, 49067},
	0x0612: {"箭塔", synthSkillArtisan, true, false, []synthMat{{36001, 180000}, {44007, 500}, {44014, 300}, {44156, 2000}, {44157, 1000}}, 49068},
	0x0613: {"火箭塔", synthSkillArtisan, true, false, []synthMat{{36001, 300000}, {44007, 8000}, {44014, 3000}, {44156, 1000}, {44157, 5000}}, 49069},
	0x0614: {"冰箭塔", synthSkillArtisan, true, false, []synthMat{{36001, 300000}, {44007, 10000}, {44014, 3000}, {44156, 800}, {44157, 3000}}, 49070},
	0x0639: {"一级练功木偶", synthSkillArtisan, true, false, []synthMat{{36001, 800}, {44014, 8}, {44156, 8}, {44157, 120}}, 49058},
	0x063A: {"二级练功木偶", synthSkillArtisan, true, false, []synthMat{{36001, 1600}, {44014, 80}, {44156, 80}, {44157, 360}}, 49059},
	0x063B: {"三级练功木偶", synthSkillArtisan, true, false, []synthMat{{36001, 3600}, {44014, 240}, {44156, 480}, {44157, 1620}}, 49060},
	0x063C: {"四级练功木偶", synthSkillArtisan, true, false, []synthMat{{36001, 4800}, {44014, 360}, {44156, 1200}, {44157, 3240}}, 49061},
	0x063D: {"五级练功木偶", synthSkillArtisan, true, false, []synthMat{{36001, 8000}, {44014, 640}, {44156, 3200}, {44157, 6480}}, 49062},
	0x063E: {"六级练功木偶", synthSkillArtisan, true, false, []synthMat{{36001, 9600}, {44014, 800}, {44156, 4800}, {44157, 8000}}, 49063},
	0x0715: {"(精化)至尊天命魂(刀)", synthSkillArtisan, true, false, []synthMat{{44015, 5}, {44025, 5}, {44129, 6}, {48956, 1}, {48999, 6}}, 48962},
	0x0716: {"(精化)至尊天命魂(剑)", synthSkillArtisan, true, false, []synthMat{{44015, 5}, {44025, 5}, {44129, 6}, {48957, 1}, {48999, 6}}, 48963},
	0x0717: {"(精化)至尊天命魂(杖)", synthSkillArtisan, true, false, []synthMat{{44015, 5}, {44025, 5}, {44129, 6}, {48958, 1}, {48999, 6}}, 48964},
	0x0718: {"(精化)至尊天命魂(枪)", synthSkillArtisan, true, false, []synthMat{{44015, 5}, {44025, 5}, {44129, 6}, {48959, 1}, {48999, 6}}, 48965},
	0x0719: {"(精化)至尊天命魂(鞭)", synthSkillArtisan, true, false, []synthMat{{44015, 5}, {44025, 5}, {44129, 6}, {48960, 1}, {48999, 6}}, 48966},
	0x071A: {"(精化)至尊天命魂(爪)", synthSkillArtisan, true, false, []synthMat{{44015, 5}, {44025, 5}, {44129, 6}, {48961, 1}, {48999, 6}}, 48967},
	0x07AA: {"神威青龙项鍊", synthSkillArtisan, true, false, []synthMat{{24041, 1}, {44015, 3}, {44025, 2}, {44170, 2}, {48236, 1}}, 24071},
	0x07AB: {"神威青龙戒", synthSkillArtisan, true, false, []synthMat{{23044, 1}, {44015, 3}, {44025, 2}, {44170, 2}, {48236, 1}}, 23070},
	0x07B1: {"神威白虎项炼", synthSkillArtisan, true, false, []synthMat{{24071, 1}, {44015, 3}, {44025, 2}, {44170, 2}, {48237, 1}}, 24072},
	0x07B2: {"神威白虎戒", synthSkillArtisan, true, false, []synthMat{{23070, 1}, {44015, 3}, {44025, 2}, {44170, 2}, {48237, 1}}, 23071},
	0x07B8: {"神威朱雀项炼", synthSkillArtisan, true, false, []synthMat{{24072, 1}, {44015, 4}, {44025, 3}, {44170, 3}, {48238, 1}}, 24073},
	0x07B9: {"神威朱雀戒", synthSkillArtisan, true, false, []synthMat{{23071, 1}, {44015, 4}, {44025, 3}, {44170, 3}, {48238, 1}}, 23072},
	0x07BF: {"神威玄武项炼", synthSkillArtisan, true, false, []synthMat{{24073, 1}, {44015, 5}, {44025, 4}, {44170, 4}, {48239, 1}}, 24074},
	0x07C0: {"神威玄武戒", synthSkillArtisan, true, false, []synthMat{{23072, 1}, {44015, 5}, {44025, 4}, {44170, 4}, {48239, 1}}, 23073},
	0x07C6: {"神威麒麟项炼", synthSkillArtisan, true, false, []synthMat{{24074, 1}, {44015, 7}, {44025, 6}, {44170, 6}, {48240, 1}}, 24075},
	0x07C7: {"神威麒麟戒", synthSkillArtisan, true, false, []synthMat{{23073, 1}, {44015, 7}, {44025, 6}, {44170, 6}, {48240, 1}}, 23074},
	0x07CA: {"绝内武学读本(一般)", synthSkillArtisan, true, false, []synthMat{{41801, 5}, {44129, 3}}, 41802},
	0x07CB: {"绝内武学读本(平装)", synthSkillArtisan, true, false, []synthMat{{41802, 1}, {41805, 1}, {44015, 2}, {44129, 3}}, 41803},
	0x07CC: {"绝内武学读本(精装)", synthSkillArtisan, true, false, []synthMat{{41802, 1}, {41805, 3}, {44025, 2}, {44129, 5}}, 41804},
	0x07D7: {"玄天石(金)", synthSkillArtisan, true, false, []synthMat{{37535, 10}, {48193, 20}, {48198, 10}}, 48186},
	0x07D8: {"玄天石(木)", synthSkillArtisan, true, false, []synthMat{{37535, 10}, {48194, 20}, {48199, 10}}, 48187},
	0x07D9: {"玄天石(水)", synthSkillArtisan, true, false, []synthMat{{37535, 10}, {48195, 20}, {48200, 10}}, 48188},
	0x07DA: {"玄天石(火)", synthSkillArtisan, true, false, []synthMat{{37535, 10}, {48196, 20}, {48201, 10}}, 48189},
	0x07DB: {"玄天石(土)", synthSkillArtisan, true, false, []synthMat{{37535, 10}, {48197, 20}, {48202, 10}}, 48190},
	0x07DE: {"四阶上古升星石", synthSkillArtisan, true, false, []synthMat{{48252, 3}}, 48253},
	0x07DF: {"五阶上古升星石", synthSkillArtisan, true, false, []synthMat{{48253, 3}}, 48254},
	0x07E6: {"48368", synthSkillArtisan, true, false, []synthMat{{44074, 5}, {44129, 5}, {48934, 2}, {61221, 1}}, 48368},
	0x07E7: {"48365", synthSkillArtisan, true, false, []synthMat{{44073, 5}, {44129, 5}, {48998, 2}, {61221, 1}}, 48365},
	0x07E8: {"48371", synthSkillArtisan, true, false, []synthMat{{44072, 5}, {44129, 5}, {48359, 2}, {61221, 1}}, 48371},
	0x07E9: {"48374", synthSkillArtisan, true, false, []synthMat{{44075, 5}, {44129, 5}, {48939, 2}, {61221, 1}}, 48374},
	0x07EA: {"48362", synthSkillArtisan, true, false, []synthMat{{44071, 5}, {44129, 5}, {48354, 2}, {61221, 1}}, 48362},
	0x07ED: {"41960", synthSkillArtisan, true, false, []synthMat{{41959, 6}, {41961, 6}, {44015, 6}, {44025, 6}}, 41960},
	0x07EE: {"41961", synthSkillArtisan, true, false, []synthMat{{41958, 6}, {41962, 6}, {44015, 6}, {44025, 6}}, 41961},
	0x07EF: {"41962", synthSkillArtisan, true, false, []synthMat{{41957, 6}, {44015, 6}, {44025, 6}}, 41962},
	0x07F4: {"龙攻石", synthSkillArtisan, true, false, []synthMat{{37802, 1}}, 37803},
	0x07F5: {"青龙之翼(金)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44074, 10}, {48193, 10}, {48198, 5}, {48802, 1}}, 48824},
	0x07F6: {"青龙之翼(木)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44074, 10}, {48194, 10}, {48199, 5}, {48802, 1}}, 48825},
	0x07F7: {"青龙之翼(水)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44074, 10}, {48195, 10}, {48200, 5}, {48802, 1}}, 48826},
	0x07F8: {"青龙之翼(火)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44074, 10}, {48196, 10}, {48201, 5}, {48802, 1}}, 48827},
	0x07F9: {"青龙之翼(土)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44074, 10}, {48197, 10}, {48202, 5}, {48802, 1}}, 48828},
	0x07FA: {"麒麟之翼(金)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44075, 10}, {48193, 10}, {48198, 5}, {48802, 1}}, 48819},
	0x07FB: {"麒麟之翼(木)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44075, 10}, {48194, 10}, {48199, 5}, {48802, 1}}, 48820},
	0x07FC: {"麒麟之翼(水)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44075, 10}, {48195, 10}, {48200, 5}, {48802, 1}}, 48821},
	0x07FD: {"麒麟之翼(火)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44075, 10}, {48196, 10}, {48201, 5}, {48802, 1}}, 48822},
	0x07FE: {"麒麟之翼(土)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44075, 10}, {48197, 10}, {48202, 5}, {48802, 1}}, 48823},
	0x07FF: {"白虎之翼(金)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44072, 10}, {48193, 10}, {48198, 5}, {48802, 1}}, 48814},
	0x0800: {"白虎之翼(木)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44072, 10}, {48194, 10}, {48199, 5}, {48802, 1}}, 48815},
	0x0801: {"白虎之翼(水)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44072, 10}, {48195, 10}, {48200, 5}, {48802, 1}}, 48816},
	0x0802: {"白虎之翼(火)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44072, 10}, {48196, 10}, {48201, 5}, {48802, 1}}, 48817},
	0x0803: {"白虎之翼(土)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44072, 10}, {48197, 10}, {48202, 5}, {48802, 1}}, 48818},
	0x0804: {"朱雀之翼(金)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44071, 10}, {48193, 10}, {48198, 5}, {48802, 1}}, 48809},
	0x0805: {"朱雀之翼(木)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44071, 10}, {48194, 10}, {48199, 5}, {48802, 1}}, 48810},
	0x0806: {"朱雀之翼(水)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44071, 10}, {48195, 10}, {48200, 5}, {48802, 1}}, 48811},
	0x0807: {"朱雀之翼(火)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44071, 10}, {48196, 10}, {48201, 5}, {48802, 1}}, 48812},
	0x0808: {"朱雀之翼(土)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44071, 10}, {48197, 10}, {48202, 5}, {48802, 1}}, 48813},
	0x0809: {"玄武之翼(金)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44073, 10}, {48193, 10}, {48198, 5}, {48802, 1}}, 48804},
	0x080A: {"玄武之翼(木)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44073, 10}, {48194, 10}, {48199, 5}, {48802, 1}}, 48805},
	0x080B: {"玄武之翼(水)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44073, 10}, {48195, 10}, {48200, 5}, {48802, 1}}, 48806},
	0x080C: {"玄武之翼(火)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44073, 10}, {48196, 10}, {48201, 5}, {48802, 1}}, 48807},
	0x080D: {"玄武之翼(土)", synthSkillArtisan, true, false, []synthMat{{37535, 3}, {44073, 10}, {48197, 10}, {48202, 5}, {48802, 1}}, 48808},
	0x080E: {"45557", synthSkillArtisan, true, false, []synthMat{{48804, 1}, {48809, 1}, {48814, 1}, {48819, 1}, {48824, 1}}, 45557},
	0x080F: {"45558", synthSkillArtisan, true, false, []synthMat{{48805, 1}, {48810, 1}, {48815, 1}, {48820, 1}, {48825, 1}}, 45558},
	0x0810: {"45559", synthSkillArtisan, true, false, []synthMat{{48806, 1}, {48811, 1}, {48816, 1}, {48821, 1}, {48826, 1}}, 45559},
	0x0811: {"45560", synthSkillArtisan, true, false, []synthMat{{48807, 1}, {48812, 1}, {48817, 1}, {48822, 1}, {48827, 1}}, 45560},
	0x0812: {"45561", synthSkillArtisan, true, false, []synthMat{{48808, 1}, {48813, 1}, {48818, 1}, {48823, 1}, {48828, 1}}, 45561},
	0x0813: {"45541", synthSkillArtisan, true, false, []synthMat{{37767, 1}, {37804, 1}, {45557, 1}, {48186, 1}}, 45541},
	0x0814: {"45542", synthSkillArtisan, true, false, []synthMat{{37768, 1}, {37805, 1}, {45558, 1}, {48187, 1}}, 45542},
	0x0815: {"45544", synthSkillArtisan, true, false, []synthMat{{37769, 1}, {37806, 1}, {45559, 1}, {48188, 1}}, 45544},
	0x0816: {"45545", synthSkillArtisan, true, false, []synthMat{{37770, 1}, {37807, 1}, {45560, 1}, {48189, 1}}, 45545},
	0x0817: {"45543", synthSkillArtisan, true, false, []synthMat{{37771, 1}, {37808, 1}, {45561, 1}, {48190, 1}}, 45543},
	0x0818: {"45548", synthSkillArtisan, true, false, []synthMat{{45529, 2}, {45543, 1}, {45551, 5}, {48833, 1}}, 45548},
	0x0819: {"45550", synthSkillArtisan, true, false, []synthMat{{45529, 2}, {45545, 1}, {45551, 5}, {48832, 1}}, 45550},
	0x081A: {"45549", synthSkillArtisan, true, false, []synthMat{{45529, 2}, {45544, 1}, {45551, 5}, {48831, 1}}, 45549},
	0x081B: {"45547", synthSkillArtisan, true, false, []synthMat{{45529, 2}, {45542, 1}, {45551, 5}, {48830, 1}}, 45547},
	0x081C: {"45546", synthSkillArtisan, true, false, []synthMat{{45529, 2}, {45541, 1}, {45551, 5}, {48829, 1}}, 45546},
	// 裁缝
	0x01D6: {"破军披风", synthSkillTailor, true, false, []synthMat{{20014, 5}, {44015, 5}, {44317, 5}, {44324, 5}, {44331, 8}}, 20028},
	0x01FB: {"贪狼护腕", synthSkillTailor, true, false, []synthMat{{22012, 2}, {44015, 8}, {44160, 5}}, 22028},
	0x024F: {"天魁帽", synthSkillTailor, true, false, []synthMat{{25019, 8}, {44015, 3}, {44324, 8}}, 25026},
	0x027A: {"艮山靴", synthSkillTailor, true, false, []synthMat{{26014, 2}, {44015, 2}, {44325, 8}, {44331, 8}}, 26034},
	0x02C6: {"巽风战甲", synthSkillTailor, true, false, []synthMat{{27045, 2}, {44015, 5}, {44324, 10}}, 27078},
	0x0621: {"(悟一)至尊破军披风", synthSkillTailor, true, false, []synthMat{{20028, 1}, {44037, 7}, {44129, 4}, {48935, 1}}, 20093},
	0x0622: {"(悟二)至尊破军披风", synthSkillTailor, true, false, []synthMat{{20093, 1}, {44037, 7}, {44129, 4}, {48935, 1}}, 20094},
	0x0623: {"(悟三)至尊破军披风", synthSkillTailor, true, false, []synthMat{{20094, 1}, {44037, 8}, {44129, 5}, {48935, 1}}, 20095},
	0x0624: {"(悟四)至尊破军披风", synthSkillTailor, true, false, []synthMat{{20095, 1}, {44037, 8}, {44129, 5}, {48935, 1}}, 20096},
	0x0625: {"(悟五)至尊破军披风", synthSkillTailor, true, false, []synthMat{{20096, 1}, {44037, 9}, {44129, 6}, {48935, 1}}, 20097},
	0x0626: {"(悟六)至尊破军披风", synthSkillTailor, true, false, []synthMat{{20097, 1}, {44037, 9}, {44129, 6}, {48935, 3}}, 20098},
	0x0627: {"(悟七)至尊破军披风", synthSkillTailor, true, false, []synthMat{{20098, 1}, {44037, 9}, {44129, 6}, {48935, 3}}, 20099},
	0x0628: {"(悟八)至尊破军披风", synthSkillTailor, true, false, []synthMat{{20099, 1}, {44037, 10}, {44129, 7}, {48935, 3}}, 20100},
	0x0629: {"(悟九)至尊破军披风", synthSkillTailor, true, false, []synthMat{{20100, 1}, {44037, 10}, {44129, 7}, {48935, 3}}, 20101},
	0x062A: {"(悟十)至尊破军披风", synthSkillTailor, true, false, []synthMat{{20101, 1}, {44037, 10}, {44129, 7}, {48935, 3}}, 20102},
	0x062B: {"至尊狂神护腕", synthSkillTailor, true, false, []synthMat{{22058, 1}, {44129, 3}}, 22826},
	0x062C: {"至尊狂神战腕", synthSkillTailor, true, false, []synthMat{{22826, 1}, {44129, 5}}, 22827},
	0x07A7: {"神威青龙战甲", synthSkillTailor, true, false, []synthMat{{27830, 1}, {44015, 3}, {44025, 2}, {44335, 2}, {48236, 3}}, 27177},
	0x07A8: {"神威青龙盔", synthSkillTailor, true, false, []synthMat{{25821, 1}, {44015, 3}, {44025, 2}, {44335, 2}, {48236, 2}}, 25087},
	0x07A9: {"神威青龙靴", synthSkillTailor, true, false, []synthMat{{26821, 1}, {44015, 3}, {44025, 2}, {44335, 2}, {48236, 2}}, 26104},
	0x07AC: {"神威青龙护腕", synthSkillTailor, true, false, []synthMat{{22822, 1}, {44015, 3}, {44025, 2}, {44333, 2}, {48236, 2}}, 22098},
	0x07AD: {"神威青龙披风", synthSkillTailor, true, false, []synthMat{{20821, 1}, {44015, 3}, {44025, 2}, {44333, 2}, {48236, 2}}, 20088},
	0x07AE: {"神威白虎战甲", synthSkillTailor, true, false, []synthMat{{27177, 1}, {44015, 3}, {44025, 2}, {44335, 2}, {48237, 3}}, 27178},
	0x07AF: {"神威白虎盔", synthSkillTailor, true, false, []synthMat{{25087, 1}, {44015, 3}, {44025, 2}, {44335, 2}, {48237, 2}}, 25088},
	0x07B0: {"神威白虎靴", synthSkillTailor, true, false, []synthMat{{26104, 1}, {44015, 3}, {44025, 2}, {44335, 2}, {48237, 2}}, 26105},
	0x07B3: {"神威白虎护腕", synthSkillTailor, true, false, []synthMat{{22098, 1}, {44015, 3}, {44025, 2}, {44333, 2}, {48237, 2}}, 22099},
	0x07B4: {"神威白虎披风", synthSkillTailor, true, false, []synthMat{{20088, 1}, {44015, 3}, {44025, 2}, {44333, 2}, {48237, 2}}, 20089},
	0x07B5: {"神威朱雀战甲", synthSkillTailor, true, false, []synthMat{{27178, 1}, {44015, 4}, {44025, 3}, {44335, 3}, {48238, 3}}, 27179},
	0x07B6: {"神威朱雀盔", synthSkillTailor, true, false, []synthMat{{25088, 1}, {44015, 4}, {44025, 3}, {44335, 3}, {48238, 2}}, 25089},
	0x07B7: {"神威朱雀靴", synthSkillTailor, true, false, []synthMat{{26105, 1}, {44015, 4}, {44025, 3}, {44335, 3}, {48238, 2}}, 26106},
	0x07BA: {"神威朱雀护腕", synthSkillTailor, true, false, []synthMat{{22099, 1}, {44015, 4}, {44025, 3}, {44333, 3}, {48238, 2}}, 22100},
	0x07BB: {"神威朱雀披风", synthSkillTailor, true, false, []synthMat{{20089, 1}, {44015, 4}, {44025, 3}, {44333, 3}, {48238, 2}}, 20090},
	0x07BC: {"神威玄武战甲", synthSkillTailor, true, false, []synthMat{{27179, 1}, {44015, 5}, {44025, 4}, {44335, 4}, {48239, 3}}, 27180},
	0x07BD: {"神威玄武盔", synthSkillTailor, true, false, []synthMat{{25089, 1}, {44015, 5}, {44025, 4}, {44335, 4}, {48239, 2}}, 25090},
	0x07BE: {"神威玄武靴", synthSkillTailor, true, false, []synthMat{{26106, 1}, {44015, 5}, {44025, 4}, {44335, 4}, {48239, 2}}, 26107},
	0x07C1: {"神威玄武护腕", synthSkillTailor, true, false, []synthMat{{22100, 1}, {44015, 5}, {44025, 4}, {44333, 4}, {48239, 2}}, 22101},
	0x07C2: {"神威玄武披风", synthSkillTailor, true, false, []synthMat{{20090, 1}, {44015, 5}, {44025, 4}, {44333, 4}, {48239, 2}}, 20091},
	0x07C3: {"神威麒麟战甲", synthSkillTailor, true, false, []synthMat{{27180, 1}, {44015, 7}, {44025, 6}, {44335, 6}, {48240, 3}}, 27181},
	0x07C4: {"神威麒麟盔", synthSkillTailor, true, false, []synthMat{{25090, 1}, {44015, 7}, {44025, 6}, {44335, 6}, {48240, 2}}, 25091},
	0x07C5: {"神威麒麟靴", synthSkillTailor, true, false, []synthMat{{26107, 1}, {44015, 7}, {44025, 6}, {44335, 6}, {48240, 2}}, 26108},
	0x07C8: {"神威麒麟护腕", synthSkillTailor, true, false, []synthMat{{22101, 1}, {44015, 7}, {44025, 6}, {44333, 6}, {48240, 2}}, 22102},
	0x07C9: {"神威麒麟披风", synthSkillTailor, true, false, []synthMat{{20091, 1}, {44015, 7}, {44025, 6}, {44333, 6}, {48240, 2}}, 20092},
	// 铸剑
	0x001A: {"柴刀", synthSkillSword, true, false, []synthMat{{44021, 1}, {44157, 3}}, 11026},
	0x001B: {"菜刀", synthSkillSword, true, false, []synthMat{{44021, 1}, {44157, 3}}, 11027},
	0x001C: {"倭刀", synthSkillSword, true, false, []synthMat{{44016, 4}, {44017, 2}, {44018, 2}, {44019, 3}, {44160, 5}}, 11028},
	0x003D: {"破军刀", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 11068},
	0x003E: {"贪狼刀", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 11069},
	0x003F: {"天魁刀", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 11070},
	0x0040: {"艮山刀", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 11071},
	0x0041: {"巽风刀", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 11072},
	0x0042: {"玄武刀", synthSkillSword, true, false, []synthMat{{11068, 2}, {44015, 10}, {44160, 10}}, 11073},
	0x0043: {"朱雀刀", synthSkillSword, true, false, []synthMat{{11069, 2}, {44015, 10}, {44160, 10}}, 11074},
	0x0044: {"白虎刀", synthSkillSword, true, false, []synthMat{{11070, 2}, {44015, 10}, {44160, 10}}, 11075},
	0x0045: {"麒麟刀", synthSkillSword, true, false, []synthMat{{11071, 2}, {44015, 10}, {44160, 10}}, 11076},
	0x0046: {"青龙刀", synthSkillSword, true, false, []synthMat{{11072, 2}, {44015, 10}, {44160, 10}}, 11077},
	0x0079: {"青铜短剑", synthSkillSword, true, false, []synthMat{{44021, 2}, {44157, 3}}, 12002},
	0x0081: {"羊角匕首", synthSkillSword, true, false, []synthMat{{44018, 3}, {44019, 2}, {44020, 1}, {44159, 5}}, 12010},
	0x00A5: {"破军剑", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 12057},
	0x00A6: {"贪狼剑", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 12058},
	0x00A7: {"天魁剑", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 12059},
	0x00A8: {"艮山剑", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 12060},
	0x00A9: {"巽风剑", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 12061},
	0x00AA: {"玄武剑", synthSkillSword, true, false, []synthMat{{12057, 2}, {44015, 10}, {44160, 10}}, 12062},
	0x00AB: {"朱雀剑", synthSkillSword, true, false, []synthMat{{12058, 2}, {44015, 10}, {44160, 10}}, 12063},
	0x00AC: {"白虎剑", synthSkillSword, true, false, []synthMat{{12059, 2}, {44015, 10}, {44160, 10}}, 12064},
	0x00AD: {"麒麟剑", synthSkillSword, true, false, []synthMat{{12060, 2}, {44015, 10}, {44160, 10}}, 12065},
	0x00AE: {"青龙剑", synthSkillSword, true, false, []synthMat{{12061, 2}, {44015, 10}, {44160, 10}}, 12066},
	0x00FA: {"破军杖", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 13024},
	0x00FB: {"贪狼杖", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 13025},
	0x00FC: {"天魁杖", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 13026},
	0x00FD: {"艮山杖", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 13027},
	0x00FE: {"巽风杖", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 13028},
	0x00FF: {"玄武杖", synthSkillSword, true, false, []synthMat{{13024, 2}, {44015, 10}, {44160, 10}}, 13029},
	0x0100: {"朱雀杖", synthSkillSword, true, false, []synthMat{{13025, 2}, {44015, 10}, {44160, 10}}, 13030},
	0x0101: {"白虎杖", synthSkillSword, true, false, []synthMat{{13026, 2}, {44015, 10}, {44160, 10}}, 13031},
	0x0102: {"麒麟杖", synthSkillSword, true, false, []synthMat{{13027, 2}, {44015, 10}, {44160, 10}}, 13032},
	0x0103: {"青龙杖", synthSkillSword, true, false, []synthMat{{13028, 2}, {44015, 10}, {44160, 10}}, 13033},
	0x012B: {"破军枪", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 14019},
	0x012C: {"贪狼枪", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 14020},
	0x012D: {"天魁枪", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 14021},
	0x012E: {"艮山枪", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 14022},
	0x012F: {"巽风枪", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 14023},
	0x0130: {"玄武枪", synthSkillSword, true, false, []synthMat{{14019, 2}, {44015, 10}, {44160, 10}}, 14024},
	0x0131: {"朱雀枪", synthSkillSword, true, false, []synthMat{{14020, 2}, {44015, 10}, {44160, 10}}, 14025},
	0x0132: {"白虎枪", synthSkillSword, true, false, []synthMat{{14021, 2}, {44015, 10}, {44160, 10}}, 14026},
	0x0133: {"麒麟枪", synthSkillSword, true, false, []synthMat{{14022, 2}, {44015, 10}, {44160, 10}}, 14027},
	0x0134: {"青龙枪", synthSkillSword, true, false, []synthMat{{14023, 2}, {44015, 10}, {44160, 10}}, 14028},
	0x0159: {"破军鞭", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 15020},
	0x015A: {"贪狼鞭", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 15021},
	0x015B: {"天魁鞭", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 15022},
	0x015C: {"艮山鞭", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 15023},
	0x015D: {"巽风鞭", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 15024},
	0x015E: {"玄武鞭", synthSkillSword, true, false, []synthMat{{15020, 2}, {44015, 10}, {44160, 10}}, 15025},
	0x015F: {"朱雀鞭", synthSkillSword, true, false, []synthMat{{15021, 2}, {44015, 10}, {44160, 10}}, 15026},
	0x0160: {"白虎鞭", synthSkillSword, true, false, []synthMat{{15022, 2}, {44015, 10}, {44160, 10}}, 15027},
	0x0161: {"麒麟鞭", synthSkillSword, true, false, []synthMat{{15023, 2}, {44015, 10}, {44160, 10}}, 15028},
	0x0162: {"青龙鞭", synthSkillSword, true, false, []synthMat{{15024, 2}, {44015, 10}, {44160, 10}}, 15029},
	0x0197: {"破军爪", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 18013},
	0x0198: {"贪狼爪", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 18014},
	0x0199: {"天魁爪", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 18015},
	0x019A: {"艮山爪", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 18016},
	0x019B: {"巽风爪", synthSkillSword, true, false, []synthMat{{44015, 3}, {44016, 7}, {44017, 2}, {44018, 2}, {44160, 5}}, 18017},
	0x019C: {"玄武爪", synthSkillSword, true, false, []synthMat{{18013, 2}, {44015, 10}, {44160, 10}}, 18018},
	0x019D: {"朱雀爪", synthSkillSword, true, false, []synthMat{{18014, 2}, {44015, 10}, {44160, 10}}, 18019},
	0x019E: {"白虎爪", synthSkillSword, true, false, []synthMat{{18015, 2}, {44015, 10}, {44160, 10}}, 18020},
	0x019F: {"麒麟爪", synthSkillSword, true, false, []synthMat{{18016, 2}, {44015, 10}, {44160, 10}}, 18021},
	0x01A0: {"青龙爪", synthSkillSword, true, false, []synthMat{{18017, 2}, {44015, 10}, {44160, 10}}, 18022},
	0x01B6: {"(强化)麒麟爪", synthSkillSword, true, false, []synthMat{{18021, 1}, {44025, 3}, {44170, 5}}, 18046},
	0x01BD: {"(强化)火龙爪", synthSkillSword, true, false, []synthMat{{18028, 1}, {44025, 3}, {44170, 5}}, 18053},
	0x01BE: {"(强化)土龙爪", synthSkillSword, true, false, []synthMat{{18029, 1}, {44025, 3}, {44170, 5}}, 18054},
	0x04C4: {"振威鞭", synthSkillSword, true, false, []synthMat{{44015, 2}, {44025, 2}, {44034, 1}, {44170, 2}}, 15082},
	0x04C5: {"振威爪", synthSkillSword, true, false, []synthMat{{44015, 2}, {44025, 2}, {44034, 1}, {44170, 2}}, 18074},
	0x04CD: {"强化振威爪", synthSkillSword, true, false, []synthMat{{18074, 1}, {44015, 1}, {44025, 1}, {44170, 1}}, 18078},
	0x063F: {"天命爪", synthSkillSword, true, false, []synthMat{{44015, 2}, {44025, 1}, {44129, 1}, {44170, 1}}, 18126},
	0x0640: {"天命刀", synthSkillSword, true, false, []synthMat{{44015, 2}, {44025, 1}, {44129, 1}, {44170, 1}}, 11186},
	0x0641: {"天命枪", synthSkillSword, true, false, []synthMat{{44015, 2}, {44025, 1}, {44129, 1}, {44170, 1}}, 14101},
	0x0642: {"天命剑", synthSkillSword, true, false, []synthMat{{44015, 2}, {44025, 1}, {44129, 1}, {44170, 1}}, 12187},
	0x0643: {"天命鞭", synthSkillSword, true, false, []synthMat{{44015, 2}, {44025, 1}, {44129, 1}, {44170, 1}}, 15125},
	0x0644: {"天命杖", synthSkillSword, true, false, []synthMat{{44015, 2}, {44025, 1}, {44129, 1}, {44170, 1}}, 13111},
	0x06EB: {"上古贪狼爪", synthSkillSword, true, false, []synthMat{{18014, 1}, {44025, 2}, {44038, 4}, {44071, 3}, {44170, 2}}, 18120},
	0x06EC: {"上古天魁爪", synthSkillSword, true, false, []synthMat{{18015, 1}, {44025, 2}, {44039, 4}, {44072, 3}, {44170, 2}}, 18121},
	0x06ED: {"上古破军爪", synthSkillSword, true, false, []synthMat{{18013, 1}, {44025, 2}, {44037, 4}, {44073, 3}, {44170, 2}}, 18122},
	0x06EE: {"上古巽风爪", synthSkillSword, true, false, []synthMat{{18017, 1}, {44025, 2}, {44041, 4}, {44074, 3}, {44170, 2}}, 18123},
	0x06EF: {"上古艮山爪", synthSkillSword, true, false, []synthMat{{18016, 1}, {44025, 2}, {44040, 4}, {44075, 3}, {44170, 2}}, 18124},
	0x06F0: {"上古贪狼刀", synthSkillSword, true, false, []synthMat{{11069, 1}, {44025, 2}, {44038, 4}, {44071, 3}, {44170, 2}}, 11180},
	0x06F1: {"上古天魁刀", synthSkillSword, true, false, []synthMat{{11070, 1}, {44025, 2}, {44039, 4}, {44072, 3}, {44170, 2}}, 11181},
	0x06F2: {"上古破军刀", synthSkillSword, true, false, []synthMat{{11068, 1}, {44025, 2}, {44037, 4}, {44073, 3}, {44170, 2}}, 11182},
	0x06F3: {"上古巽风刀", synthSkillSword, true, false, []synthMat{{11072, 1}, {44025, 2}, {44041, 4}, {44074, 3}, {44170, 2}}, 11183},
	0x06F4: {"上古艮山刀", synthSkillSword, true, false, []synthMat{{11071, 1}, {44025, 2}, {44040, 4}, {44075, 3}, {44170, 2}}, 11184},
	0x06F5: {"上古贪狼枪", synthSkillSword, true, false, []synthMat{{14020, 1}, {44025, 2}, {44038, 4}, {44071, 3}, {44170, 2}}, 14095},
	0x06F6: {"上古天魁枪", synthSkillSword, true, false, []synthMat{{14021, 1}, {44025, 2}, {44039, 4}, {44072, 3}, {44170, 2}}, 14096},
	0x06F7: {"上古破军枪", synthSkillSword, true, false, []synthMat{{14019, 1}, {44025, 2}, {44037, 4}, {44073, 3}, {44170, 2}}, 14097},
	0x06F8: {"上古巽风枪", synthSkillSword, true, false, []synthMat{{14023, 1}, {44025, 2}, {44041, 4}, {44074, 3}, {44170, 2}}, 14098},
	0x06F9: {"上古艮山枪", synthSkillSword, true, false, []synthMat{{14022, 1}, {44025, 2}, {44040, 4}, {44075, 3}, {44170, 2}}, 14099},
	0x06FA: {"上古贪狼剑", synthSkillSword, true, false, []synthMat{{12058, 1}, {44025, 2}, {44038, 4}, {44071, 3}, {44170, 2}}, 12181},
	0x06FB: {"上古天魁剑", synthSkillSword, true, false, []synthMat{{12059, 1}, {44025, 2}, {44039, 4}, {44072, 3}, {44170, 2}}, 12182},
	0x06FC: {"上古破军剑", synthSkillSword, true, false, []synthMat{{12057, 1}, {44025, 2}, {44037, 4}, {44073, 3}, {44170, 2}}, 12183},
	0x06FD: {"上古巽风剑", synthSkillSword, true, false, []synthMat{{12061, 1}, {44025, 2}, {44041, 4}, {44074, 3}, {44170, 2}}, 12184},
	0x06FE: {"上古艮山剑", synthSkillSword, true, false, []synthMat{{12060, 1}, {44025, 2}, {44040, 4}, {44075, 3}, {44170, 2}}, 12185},
	0x06FF: {"上古贪狼鞭", synthSkillSword, true, false, []synthMat{{15021, 1}, {44025, 2}, {44038, 4}, {44071, 3}, {44170, 2}}, 15119},
	0x0700: {"上古天魁鞭", synthSkillSword, true, false, []synthMat{{15022, 1}, {44025, 2}, {44039, 4}, {44072, 3}, {44170, 2}}, 15120},
	0x0701: {"上古破军鞭", synthSkillSword, true, false, []synthMat{{15020, 1}, {44025, 2}, {44037, 4}, {44073, 3}, {44170, 2}}, 15121},
	0x0702: {"上古巽风鞭", synthSkillSword, true, false, []synthMat{{15024, 1}, {44025, 2}, {44041, 4}, {44074, 3}, {44170, 2}}, 15122},
	0x0703: {"上古艮山鞭", synthSkillSword, true, false, []synthMat{{15023, 1}, {44025, 2}, {44040, 4}, {44075, 3}, {44170, 2}}, 15123},
	0x0704: {"上古贪狼杖", synthSkillSword, true, false, []synthMat{{13025, 1}, {44025, 2}, {44038, 4}, {44071, 3}, {44170, 2}}, 13105},
	0x0705: {"上古天魁杖", synthSkillSword, true, false, []synthMat{{13026, 1}, {44025, 2}, {44039, 4}, {44072, 3}, {44170, 2}}, 13106},
	0x0706: {"上古破军杖", synthSkillSword, true, false, []synthMat{{13024, 1}, {44025, 2}, {44037, 4}, {44073, 3}, {44170, 2}}, 13107},
	0x0707: {"上古巽风杖", synthSkillSword, true, false, []synthMat{{13028, 1}, {44025, 2}, {44041, 4}, {44074, 3}, {44170, 2}}, 13108},
	0x0708: {"上古艮山杖", synthSkillSword, true, false, []synthMat{{13027, 1}, {44025, 2}, {44040, 4}, {44075, 3}, {44170, 2}}, 13109},
	// 厨师
	0x02FF: {"鲜菱荷叶羹", synthSkillCook, true, false, []synthMat{{32002, 1}, {33001, 2}, {44352, 2}, {44353, 2}}, 31016},
	0x07E0: {"31256", synthSkillCook, true, false, []synthMat{{28196, 2}, {28205, 3}, {48279, 1}}, 31256},
	0x07E1: {"31260", synthSkillCook, true, false, []synthMat{{28196, 2}, {28205, 3}, {48280, 1}}, 31260},
	0x07E2: {"31257", synthSkillCook, true, false, []synthMat{{28196, 4}, {28205, 6}, {31256, 1}, {48279, 2}}, 31257},
	0x07E3: {"31261", synthSkillCook, true, false, []synthMat{{28196, 4}, {28205, 6}, {31260, 1}, {48280, 2}}, 31261},
	0x07E4: {"31258", synthSkillCook, true, false, []synthMat{{28196, 4}, {28205, 6}, {31257, 1}, {48282, 4}}, 31258},
	0x07E5: {"31262", synthSkillCook, true, false, []synthMat{{28196, 4}, {28205, 6}, {31261, 1}, {48283, 4}}, 31262},
	0x07EB: {"31259", synthSkillCook, true, false, []synthMat{{28196, 4}, {28205, 6}, {31258, 1}, {48294, 4}}, 31259},
	0x07EC: {"31263", synthSkillCook, true, false, []synthMat{{28196, 4}, {28205, 6}, {31262, 1}, {48295, 4}}, 31263},
	0x07F0: {"万毒蛇王胆", synthSkillCook, true, false, []synthMat{{28254, 1}, {28268, 1}, {28345, 1}, {31081, 20}}, 31165},
	0x07F1: {"31299", synthSkillCook, true, false, []synthMat{{31298, 1}, {45529, 2}, {45536, 3}, {45537, 2}}, 31299},
	0x07F2: {"31300", synthSkillCook, true, false, []synthMat{{31299, 1}, {45529, 4}, {45536, 5}, {45537, 4}}, 31300},
	0x07F3: {"31301", synthSkillCook, true, false, []synthMat{{31300, 1}, {45529, 6}, {45536, 10}, {45537, 6}}, 31301},
}

// handleSynth1B 处理 C→S 0x1B 合成技能（打铁 / 铸剑 / 工匠 / 烧炭 / 矿类 / 织布 / 裁缝 / 厨师 / 猎人）。
func handleSynth1B(c *Conn, args []byte) {
	if !cfg.SynthEnabled || len(args) < 2 {
		return
	}
	recipe, ok := synthRecipes[binary.LittleEndian.Uint16(args[0:2])]
	if !ok {
		// 客户端表里还有 220 条「只填了产物、材料全空」的占位记录，以及 169 条
		// 归属制药类技能的配方（技能不属于这九门，0x64 没有对应槽位）。这两类
		// 本服不实现，静默丢弃，保持私服「认不出就什么都不做」的表现。
		return
	}

	// 材料与神都先查、后扣。
	//
	// 私服是「先扣神，再查材料，不足就 `_Lib0Cmd13()` 静默返回」，本服有意偏离：
	// 材料不足时客户端会连续重发（实机 2026-12-11 22:09 复现：每 2.5 秒一帧、
	// 神从 140 一路白扣到 130），所以这里改成
	//   1) 材料不足 → 不扣神，回一帧 0x64 失败结果，让客户端把这一轮当失败收尾；
	//   2) 神不足   → 同样回失败帧，不扣任何东西。
	// 这样玩家不会白白损失神，客户端也有明确反馈。
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	enough := true
	for _, m := range recipe.mats {
		if c.evState.Items[int(m.id)] < m.n {
			enough = false
			break
		}
	}
	level := c.evState.Attrs[recipe.skill.name]
	exp := c.evState.Attrs[recipe.skill.name+"熟练度"]
	fortune := c.evState.Attrs["富源"]
	c.mu.Unlock()

	if !enough {
		c.sendGather64Result(recipe.skill, 0, 0x00, level, exp)
		c.log.Infof("[#%d] 合成 %s：材料不足（未扣神）", c.id, recipe.name)
		return
	}
	// 私服 `如果真 (当前神 - 1 > 0)`：神 ≥ 2 才允许动手，扣 1。
	if v := c.vSnapshot(); v.Shen < 2 {
		c.sendGather64Result(recipe.skill, 0, 0x00, level, exp)
		c.log.Infof("[#%d] 合成 %s：神不足（未扣神）", c.id, recipe.name)
		return
	}
	c.spendVitals(vitalsDelta{Shen: 1})

	// 扣材料：服务端记账 + 客户端 0x6B ×N。
	c.mu.Lock()
	lefts := make([]int, len(recipe.mats))
	for i, m := range recipe.mats {
		left := c.evState.Items[int(m.id)] - m.n
		if left <= 0 {
			delete(c.evState.Items, int(m.id))
			left = 0
		} else {
			c.evState.Items[int(m.id)] = left
		}
		lefts[i] = left
	}
	c.mu.Unlock()

	for i, m := range recipe.mats {
		c.saveItem(int(m.id), lefts[i])
		c.sendItemDel6B(m.id, m.n)
	}

	// 打铁类：先涨熟练度（私服 `变更技能等级和熟练度` 在判定之前），失败也涨。
	if recipe.gain {
		gain := c.vitWuxing() * cfg.CollectSkillExpMul
		if gain < 0 {
			gain = 0
		}
		level, exp = c.gatherGrow(recipe.skill, level, exp, gain)
	}

	// 几率 = 取随机数(1,110)/5，0..22；`几率 < 基准` 成功。
	roll := synthRoll()
	chance := roll / 5
	ref := fortune
	if recipe.jing {
		ref = synthJingChance
	}

	if chance < ref {
		dur := loginItemDurability(uint32(recipe.prod))
		c.addItem(recipe.prod, dur, 1)
		c.sendGather64Result(recipe.skill, recipe.prod, 0x01, level, exp)
		c.log.Infof("[#%d] 合成 %s 成功：roll=%d 几率=%d 基准=%d → 产物 %d（%s %d 级 %d）",
			c.id, recipe.name, roll, chance, ref, recipe.prod, recipe.skill.name, level, exp)
		return
	}
	c.sendGather64Result(recipe.skill, 0, 0x00, level, exp)
	c.log.Infof("[#%d] 合成 %s 失败：roll=%d 几率=%d 基准=%d（材料已消耗）",
		c.id, recipe.name, roll, chance, ref)
}

// sendItemDel6B 按私服 `合成物品.ecode:24889 合成技能删除物品` 删背包物品。
//
// 私服发的是 `F5 B3 0B 00 6B <u32 物品ID><u8 耐久><u8 01>`；本服 buildItemIn
// 拼的是 `<u16 id><00 00><耐久><01>`，在 id < 65536 时两者逐字节相同，所以直接复用。
//
// 注意不要改用 removeItemFrames（0x0B）：那是「使用物品」帧，农夫那边沿用的旧写法；
// 合成私服明确走 0x6B（`合成技能删除物品` 与 `辅助.ecode` 的通用 `技能删除物品`
// 不是同一个子程序——后者发帧那行是注释掉的，只改服务端记账）。
func (c *Conn) sendItemDel6B(itemID uint16, count int) {
	dura := loginItemDurability(uint32(itemID))
	p := buildItemIn(itemID, dura, 1)
	for i := 0; i < count; i++ {
		if err := c.send(cmdItemDel6B, p); err != nil {
			c.log.Errorf("[#%d] 合成删除材料 %d 帧失败: %v", c.id, itemID, err)
			return
		}
	}
}

// sendSynthOnLogin 登录时补发打铁/铸剑/工匠/织布/裁缝/厨师/猎人等级与熟练度。
// 伐木/采矿/捕鱼已在 sendCollectOnLogin 里发过（它们在 collectDefs 中），这里只补这七门。
func (c *Conn) sendSynthOnLogin() {
	for _, def := range []collectDef{synthSkillSmith, synthSkillSword, synthSkillArtisan, synthSkillWeave, synthSkillTailor, synthSkillCook, synthSkillHunt} {
		c.mu.Lock()
		if c.evState == nil {
			c.mu.Unlock()
			return
		}
		lv := c.evState.Attrs[def.name]
		ex := c.evState.Attrs[def.name+"熟练度"]
		c.mu.Unlock()
		if lv == 0 && ex == 0 {
			continue
		}
		c.sendGather76(def, 0x01, lv)
		c.sendGather76(def, 0x02, ex)
	}
}
