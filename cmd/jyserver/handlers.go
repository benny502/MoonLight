package main

import (
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
	"jyserver/internal/jystore"
)

// 命令字派发与各命令处理。
//
// 已实现的流程（对照真实服务端日志的顺序）：
//   C->S 0x01 登录        →  S->C 0x01 登录成功
//   C->S 0x74 角色数据块   （只记录）
//   C->S 0x18 数值三连     （只记录）
//   C->S 0x19 就绪        →  S->C 0x1E 角色数据
//                          →  S->C 0x02 实体属性流（空载荷 = 无操作）
//                          →  S->C 0x89 场景切换标记（sub=1 + u32 地图/场景 id）
//                          →  S->C 0x31 场景初始化完成
//
// 0x02 / 0x89 的真实结构见 逆向分析-12-S2C载荷布局.md（由客户端 handler 反推）：
//   0x02 = 96 字节/条：u32 实体id + u16 地图 + 90 字节状态块（块头 4 字节是 x/y）
//   0x89 = 1 字节子命令：1 → u32(@2)；2 → 无参数
//
// 其余命令先记录，回复留空 —— 等抓到更多样本再补。

// 命令字常量
const (
	cmdCharData   = 0x1E
	cmdGameTime   = 0x33 // S→C 游戏时间同步：8 字节 <u32 计数器><u32 计时>，官服每 75s 一条
	cmdEntityStat = 0x02 // 实体状态流：96 字节/条（id + 地图 + x/y + 90 字节状态）
	cmdSceneEnts  = 0x40 // 场景实体名册：id + 名字 + 称号 + 8 字节外观
	cmdSceneMark  = 0x89 // 场景切换标记（sub=1 带 u32 地图/场景 id）
	cmdSceneOK    = 0x31
	cmdReady      = 0x19
	cmdStats      = 0x18
	cmdCharBlk    = 0x74
	cmdPasswd     = 0x58
	cmdAck16      = 0x16
	cmdAccount    = 0x14
	cmdInfo20     = 0x20
	cmdAck25      = 0x25
	cmdClick6B    = 0x6B
	cmdClick71    = 0x71 // 实测：客户端「点实体」真正的请求包（官服抓包确认）
	cmdMove06     = 0x06 // 实测：客户端移动/位置上报（u16 x, y, x2, y2, ?, dir）
	cmdTeleport5D = 0x5D // 实测：客户端「请求换地图」——u16 地图, u16 x, u16 y（走路过界/传送员都走它）
	cmdFeitian99  = 0x99 // 官服真帧：飞天行空——22 04 点传送请求 / 2D <u32 序号> 落地目标（开窗选点纯客户端）
	cmdBoundary6F = 0x6F // 实测：客户端「走到地图边界换图」——u32 ?, u16 地图, u16 x, u16 y（与 0x5D 同类，另一种触发）
	cmdSetPos08   = 0x08 // 实测：服务端回「设置角色地图/坐标」——u16 地图, u16 x, u16 y, u8 标志
	cmdMenuAck7D  = 0x7D // 实测：点功能性 NPC 的菜单回执——回显 0x6B 的 @6 与 @21
	cmdEnter08    = 0x08 // 实测：客户端「请求落地/进入地图」——u32 ?, u16 地图, u16 x, u16 y, u8 flag
	cmdShop09     = 0x09 // 实测：请求商品列表；S→C 用同号回 u8 0 + N×(u32 id, u32 价)
	cmdLearn5E    = 0x5E // 实测+私服反编译：消点（师傅 u16, 武功 u16, 投入点数 u16, …）
	cmdAck82      = 0x82 // 官服在「打开/关闭对话框」后约 110ms 必回：u32 常量 + u16 状态（0=开 / 9=关）
	cmdBuy0A      = 0x0A // 实测：购买——u32 物品id, u32 数量；S→C 回 u8 状态 + u32 id + u32 0
	cmdSell32     = 0x32 // 官服真帧：商店卖出——N×9B <u32 id><u8 耐久><u32 卖出价>；曾被误列心跳
	cmdItemDel34  = 0x34 // S→C 卖出删物品：N×(u8 01 + u32 id + u8 耐久 + u32 seq)
	cmdUseItem0B  = 0x0B // 候选：使用物品（S→C 0x0B 有独立 handler，C→S 同号也挂上）
	cmdUseItem0C  = 0x0C // 候选：使用物品（文档 11：0x0C 只有 C→S 方向）
	cmdUseItem0E  = 0x0E // 候选：使用物品（同上）
	cmdReply88    = 0x88 // 实测：点实体后服务端唯一的响应（6 字节，无文本）
)

// markJingchengWuguan 是京城武馆 300 两拜师费写入的标记（事件 2824/3）。
//
// 2026-12-06 定案：**50505 才是「已拜师」标记**。早期 main.go 里的
// markAdmitted = 50564 是错的 —— 50564 在 data/标记.csv 里叫「山居学武标记」，
// 归属 1501 山居，与京城武馆无关，那个常量已删除。
const markJingchengWuguan uint32 = 50505

// handleMove06 处理 cmd=0x06 —— 客户端移动报点。
//
// 官服抓包实测格式（12 字节）：
//
//	u16 x, u16 y, u16 x2, u16 y2, u16 ?, u16 dir
//
// 前两个 u16 就是**当前坐标**（样本 3E 12 22 06 → (0x123E,0x0622) = (4670,1570)，
// 与客户端左下角显示的坐标完全一致）。
func handleMove06(c *Conn, args []byte) {
	if len(args) < 8 {
		c.log.Debugf("[#%d] 移动报点 0x06 太短（%d 字节）", c.id, len(args))
		return
	}
	x := uint16(args[0]) | uint16(args[1])<<8
	y := uint16(args[2]) | uint16(args[3])<<8
	x2 := uint16(args[4]) | uint16(args[5])<<8
	y2 := uint16(args[6]) | uint16(args[7])<<8
	c.mu.Lock()
	c.lastX, c.lastY = x, y
	curMap := c.lastMap
	c.mu.Unlock()

	// 实时落库（节流到每 2 秒最多一次）：下次登录（甚至服务端重启后）都能回到这里
	c.persistPos(curMap, x2, y2)

	// 操作扣精入口（默认 0 = 不扣；规则未实测，见 config.ini [vitals]）
	c.spendVitals(vitalsDelta{Jing: cfg.CostMoveJing})
}

// applyEvent 执行一条事件，并生成一句给玩家看的反馈。
//
// 事件脚本（data/事件.csv）只有「标记/物品/属性/武功/验证」这类**效果**，
// 没有台词。所以这里返回的是"发生了什么"，不是对白。
func applyEvent(st *jyevents.State, e *jyevents.Event) string {
	text, _, _ := applyEventResult(st, e)
	return text
}

// applyEventResult 除反馈文本外，还返回结构化变更，供存档层按域增量落盘。
// 第三个返回值表示事件是否真的执行了：false = 结果里的 验证: 守卫没过。
func applyEventResult(st *jyevents.State, e *jyevents.Event) (string, []jyevents.Change, bool) {
	name := e.Name
	if name == "" {
		name = fmt.Sprintf("事件%d", e.Key.EventID)
	}
	res, err := st.Run(e)
	var b strings.Builder
	b.WriteString("【" + name + "】")
	if err != nil {
		if res != nil && res.Guard != "" {
			b.WriteString("条件不满足：" + res.Guard)
		} else {
			b.WriteString("执行失败：" + err.Error())
		}
		return b.String(), nil, false
	}
	if res == nil || len(res.Applied) == 0 {
		b.WriteString("无事发生")
	} else {
		b.WriteString(strings.Join(res.Applied, "、"))
	}
	if len(res.Unknown) > 0 {
		b.WriteString("（未识别：" + strings.Join(res.Unknown, "、") + "）")
	}
	if res == nil {
		return b.String(), nil, true
	}
	return b.String(), res.Changes, true
}

// runEvent 查 (地图, 事件id) 对应的事件并**执行**它，再把结果回给客户端。
func (c *Conn) runEvent(ent uint32) { c.runEventOn(eventMapDefault, ent) }

// buildSkill70 构造 S→C 0x70 武学面板更新包（12 字节）。
//
// 客户端 handler FUN_0067a600 的读法（反汇编坐实）：
//
//	u16 @0 → 玩家 +0x52 = 当前学点（与 0x7B attr 0x28 同一字段，FUN_007fe004 case 0x28）
//	u16 @2 → 玩家 +0x4a = 当前精（与 0x7B attr 0x16 同一字段，FUN_007fe004 case 0x16）
//	u16 @4 → 技能 id（8001~8015=基本技能，其它=进阶表 50 项×9 字节）
//	u16 @6 → 等级
//	u32 @8 → 熟练度
//
// ⚠️ @0/@2 不是填充位，而是覆盖写入客户端全局角色对象：@2 填 0 会把当前精清零
// （2026-12-14 小游戏「精被扣光」的直接原因），@0 填技能 id 会把学点改成技能号。
// 调用方必须传服务端当前的学点与精（用 skill70PanelState 取）。
//
// 技能 id 与 `武学系数.csv` 的 ID 一致（师傅.csv 的「武功代码」就是它）。
func buildSkill70(skillID, study, jing, level uint16, exp uint32) []byte {
	p := make([]byte, 12)
	p[0], p[1] = byte(study), byte(study>>8)
	p[2], p[3] = byte(jing), byte(jing>>8)
	p[4], p[5] = byte(skillID), byte(skillID>>8)
	p[6], p[7] = byte(level), byte(level>>8)
	p[8] = byte(exp)
	p[9] = byte(exp >> 8)
	p[10] = byte(exp >> 16)
	p[11] = byte(exp >> 24)
	return p
}

// skill70PanelState 取 0x70 前两个字段要回填的当前学点与当前精。
//
// 客户端 FUN_0067a600 直接把它们写进 +0x52 / +0x4a，所以每次发 0x70 都必须带真实值，
// 否则一次刷新就会把客户端面板的学点或精改错。两项客户端的字段都是 u16，这里夹住。
func (c *Conn) skill70PanelState() (study, jing uint16) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v := c.vitalsLocked() // 顺带保证 evState 非空
	study = clampU16(studyPointsOf(c.evState.Attrs))
	jing = clampU16(v.Jing)
	return study, jing
}

func clampU16(v int) uint16 {
	if v < 0 {
		return 0
	}
	if v > 0xffff {
		return 0xffff
	}
	return uint16(v)
}

// handleLearn5E 处理 C→S 0x5E —— 消点（向师傅学武 / 投入学习点数）。
//
// 为什么确定 0x5E 是消点：私服 `服务端.exe` 的收包分派器 FUN_005f8f04 在
// 第 1778 行 `strcmp(字段[3], "5E")` 命中后唯一调用 FUN_006ef0f0，而该函数里的
// 字符串是「消点地图不对！」「超过消点级数」「无此师傅代码..」「已达到消点最大等级」
// 「超过熟练度最大天书!」——见 逆向分析-32 §十、_re/out/sf_xiaodian_FUN_006ef0f0.c。
//
// 字段布局（官服 learn6.pcapng 63.06s 那一帧，11 字节，与私服解析顺序一致）：
//
//	DA 59 → u16@0 = 23002 = 马钰（师傅.csv 的 ID）
//	46 1F → u16@2 = 8006  = 基本内功（马钰确实教它；且落在私服判断的
//	                        0x1F41~0x1F51「基本武学」区间内）
//	01 00 → u16@4 = 1     = 本次投入点数
//	51 01 → u16@6 = 337   = 语义未定（剩余点数？熟练度？）→ 不读、不依赖
//	00 00 00               = 尾部 3 字节，语义未定
//
// 回包 0x68（12 字节）也被同一份抓包坐实：服务端 63.16s 回
//
//	46 1F | 02 00 | 09 00 00 00 | 62 00 | FD 00
//	武功    等级 2   熟练度 9      剩余 98  未定 253
//
// 即「武功代码 / 消点后等级 / 熟练度 u32 / 剩余学习点数 / 记录+0x88」。
//
// === D0 私服实测（2026-11-26，测试账号在少林点慧真 10029）===
// 两次消点、两组不同会话密钥，字段布局与官服逐字节吻合：
//
//	C→S 0x5E  2d 27 | eb 03 | 01 00 | 2c 00 00 00 6e
//	            师傅10029  少林身法1003  投1
//	S→C 0x68  eb 03 | 27 00 | 1c 86 00 00 | c7 af | 92 db
//	            少林身法  等级39   熟练度34332   剩余44999  固定0xDB92
//
//	C→S 0x5E  2d 27 | ee 03 | 01 00 | 31 00 00 00 20
//	            师傅10029  少林长拳1006  投1
//	S→C 0x68  ee 03 | 03 00 | 34 00 00 00 | c6 af | 92 db
//	            少林长拳  等级3    熟练度52     剩余44998  固定0xDB92
//
// 由此坐实：u16@0=师傅代码(=DB master)、u16@2=武功代码(=武学系数.csv ID)、u16@4=投点；
// 0x68 的 u16@8=剩余点数 0xAFC7=44999→0xAFC6=44998（每消1点减1，基线=study_count=45000）、
// u16@10=**当前精**（D0 两次都是 0xDB92=56210，因为那角色当时精就是 56210；
// 官服样本 0xFD=253 同理。早期误判为「固定 0xDB92」，硬发会让面板精跳到 56210）。
//
// 0x68 的 u32@4 不是「武功存量」而是**本级剩余熟练度**：投点先按「悟性/2」换成熟练度，
// 够 need(级)=（级+1)³×武学系数 才升 1 级并扣掉该级阈值。公式与三组真机样本
// 逐项吻合，见 learn.go 顶部注释与 learn_test.go。0x5E u16@6（44→49）语义仍未定，不读、不依赖。
func handleLearn5E(c *Conn, args []byte) {
	if len(args) < 6 {
		c.log.Infof("[#%d] 0x5E 消点包太短（%d 字节）", c.id, len(args))
		return
	}
	masterID := uint32(args[0]) | uint32(args[1])<<8
	skill := uint32(args[2]) | uint32(args[3])<<8
	pts := int(uint16(args[4]) | uint16(args[5])<<8)
	skill = normalizeLearnSkillID(skill)

	tgt, terr := resolveLearnTarget(setup.masterSkills[masterID], c.lastMap, skill,
		skillNameOf(skill), skillMaxLevelOf(skill))
	switch terr {
	case nil:
	case errNoSuchMaster:
		c.log.Debugf("[#%d] 0x5E 拒绝：无此师傅代码 %d（师傅.csv 查不到）", c.id, masterID)
		return
	case errLearnWrongMap:
		c.log.Infof("[#%d] 0x5E 拒绝：消点地图不对（师傅 %s 不在当前地图 %d）",
			c.id, tgt.MasterName, c.lastMap)
		return
	default:
		c.log.Errorf("[#%d] 0x5E 拒绝：未知武功 %d（武学系数.csv 查不到，无法定上限）", c.id, skill)
		return
	}

	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	cur, ok := c.evState.Skills[int(skill)]
	if !ok {
		cur = 0
	}
	left := studyPointsOf(c.evState.Attrs)
	c.mu.Unlock()

	if pts <= 0 {
		pts = 1
	}
	if tgt.Limit > 0 && cur >= tgt.Limit {
		c.log.Infof("[#%d] 0x5E 拒绝：%s 已达消点上限 %d 级", c.id, tgt.SkillName, tgt.Limit)
		return
	}
	if left < pts {
		c.log.Debugf("[#%d] 0x5E 拒绝：学习点数不足（剩 %d，要 %d）", c.id, left, pts)
		return
	}

	// 官服：投点先换成熟练度（每点 = 悟性/2），熟练度攒够本级阈值才升 1 级。
	// 旧实现「1 点 1 级」是错的，见 learn.go 顶部的静态依据与三个真机样本。
	wis := c.wisdom()
	gain := learnGain(pts, wis)
	coef := skillCoefOf(skill)

	// 扣精放在全部校验之后：官服拒绝消点时不扣（文档 63）。
	// 精走 0x68 回执、不额外推 0x7B，与官服 21:03 样本逐帧一致。
	jCost, sCost, costSrc := learnCost(pts, wis, coef)
	jb := c.vSnapshot()
	c.spendLearnVitals(jCost, sCost)
	ja := c.vSnapshot()

	expKey := skillExpKey(int(skill))
	c.mu.Lock()
	exp0 := c.evState.Attrs[expKey]
	c.mu.Unlock()

	next, expLeft := applyLearnExpFor(cur, exp0, gain, tgt.Limit, coef, skill)
	left -= pts

	c.mu.Lock()
	c.evState.Skills[int(skill)] = next
	c.evState.Attrs[expKey] = expLeft
	c.evState.Attrs[attrStudyPoints] = left
	c.mu.Unlock()

	// 0x68 末 2 字节回的是「当前精」，客户端拿它刷新面板。
	// 早期当成固定 0xDB92，导致一消点面板精就变成 56210（上限仍是 260）。
	jing := ja.Jing
	p := buildSkill68(clientLearnSkillID(skill), uint16(next), uint32(expLeft), uint16(left),
		uint16(clampInt(jing, 0, 0xFFFF)))
	if err := c.send(0x68, p); err != nil {
		c.log.Errorf("[#%d] 回 0x68 失败: %v", c.id, err)
		return
	}
	capSrc := "师傅课表"
	if !tgt.Taught {
		capSrc = "武学系数上限"
	}
	c.log.Infof("[#%d] 消点 %s（%d，上限 %d，%s）：投 %d 点 × 悟性 %d / 2 = 熟练度 +%d（系数 %.2f，%d 级需 %d）→ %d → %d 级，熟练度 %d，剩学习点数 %d",
		c.id, tgt.SkillName, skill, tgt.Limit, capSrc, pts, wis, gain, coef,
		cur, skillNeedExpFor(skill, cur, coef), cur, next, expLeft, left)
	if jCost == 0 && sCost == 0 {
		// 2026-12-04 用户指定：按私服魔改方案，消点不扣精/神。日志说清是配置意图，
		// 免得再看日志时误以为「扣了 0」是记账失败。
		//
		// 客户端在点消点时会本地扣精且不上报（文档 48），所以只靠 0x68 的末字段
		// 不足以让面板回到真实值 —— 用户实测 1000+ 精消 1 点面板就见底。
		//
		// 回填帧必须在 applyLearnCaps 的 4 帧上限**之后**发（文档 72 §21）：
		// 21:22 真帧里当前值帧在上限帧之前发，客户端处理上限变化后把当前值清成 0，
		// 直到 15s tick 重发才恢复。改为官服登录 #86/#87/#88 同款 2×48B 全量 + 24B 当前，
		// 让「上限+当前」在同一帧原子到达，连发两遍做吞帧容错。
		c.log.Infof("[#%d] 消点不扣精/神 %s（%s模型，投 %d 点）：精 %d 神 %d 不变",
			c.id, tgt.SkillName, costSrc, pts, ja.Jing, ja.Shen)
	} else {
		c.log.Infof("[#%d] 消点耗精 %s：精 %d → %d（-%d，%s模型，投 %d 点）神 %d → %d（-%d）",
			c.id, tgt.SkillName, jb.Jing, ja.Jing, jCost, costSrc, pts, jb.Shen, ja.Shen, sCost)
	}

	// 私服改动（文档 48 §1.3，2026-11-29 17:44 真服抓包）：消「基本內功 8006」时
	// 直接抬高精/气/神/内力上限，0x68 之后按真服格式回 4 帧单 attr 0x7B。
	// 只抬上限、不补当前值。必须在 saveNow 之前，让新上限随这次消点一起落库。
	c.applyLearnCaps(skill, cur, next)

	// 消点结果按域落盘：武学等级、熟练度/学习点数各走自己的入口；
	// 上限变化已由 applyLearnCaps 在属性域写入。
	// 必须先落盘，下面的 sendSkillList 才能读到新等级/新熟练度。
	c.saveSkill(int(skill), next)
	c.saveAttrs(map[string]int{expKey: expLeft, attrStudyPoints: left})

	// 基本功跨整十（9→10 / 19→20 …）时，对应的七维成长当场刷新面板。
	c.maybeSendGrowthRefresh(int(skill), cur, next)

	// 消点后**不重发**已学武功整表（0xAA/0x70）。
	//
	// 2026-12-04 曾在这里加过 sendSkillList()，动机是「同一会话内刚学的武功在
	// 客户端表里缺席」。但那属于「拜师新增一门武功」的场景，拜师路径已单独处理；
	// 消点只是改一门已有武功的等级/熟练度，0x68 那一帧
	// （武功 / 新等级 / 熟练度 / 剩学点 / 当前精）已经带全，客户端自己会回显。
	//
	// 2026-12-06 实测（临时跳过这一帧）：新学的搏击格斗在武学面板
	// 正常出现、基本内功的等级与熟练度即时更新、精稳定在 450 —— 三项全对。
	// 而且这一帧若排在 sendLearnVitalsBurst 之后，客户端处理武功表时会重建
	// 武功对象、连带重算精气神，把刚回填的精冲成 0（本日「消点扣光精」的根因）。
	// 官服 clearpoint 抓包里消点后也确实没有 0x70/0xAA。
	//
	// 免费魔改路径的权威回填：必须放在最后，覆盖前面所有帧（4 帧上限等）
	// 对精气神的影响，否则客户端重算后会把当前值清成 0。
	// 扣精路径（jCost>0）照官服 21:03 样本只回 0x68，不额外推 0x7B。
	if jCost == 0 && sCost == 0 {
		c.sendLearnVitalsBurst()
	}
}

// 消点请求的三种拒绝原因（对应私服 FUN_006ef0f0 里的三句提示）。
var (
	errNoSuchMaster  = errors.New("无此师傅代码")
	errLearnWrongMap = errors.New("消点地图不对")
	errUnknownSkill  = errors.New("武学系数.csv 无此武功")
)

// learnTarget 是一次 0x5E 消点请求解析后的结果。
type learnTarget struct {
	MasterName string
	SkillName  string
	Limit      int  // 等级上限，0 = 不限
	Taught     bool // 该武功是否列在这位师傅的授课清单里
}

// normalizeLearnSkillID 把客户端消点窗口上报的特殊技能代码归一到武学系数 ID。
//
// 客户端点「读书识字」时 0x5E 上报的是 0xD903（55555），不是 8017（0x1F51）。
// 私服 `FUN_006ef0f0` 在 0x6f01xx 处同样先做 `if (skill == 0xd903) skill = 0x1f51;`
// （见 逆向分析-30 / `_re/out/sf_xiaodian_FUN_006ef0f0.c:513`），否则会查不到这门武功。
func normalizeLearnSkillID(skill uint32) uint32 {
	if skill == 0xD903 {
		return 8017
	}
	return skill
}

// clientLearnSkillID 是 normalizeLearnSkillID 的反向映射：内部武学 ID → 0x68 回执给客户端的技能代码。
//
// 客户端 0x68 处理器 FUN_007fff48 对 0xD903 有专属分支，写角色 +0x5E（等级 u16）
// 与 +0x160（熟练度 u32）；属性栏/消点列表的固定「讀書識字」行就读这两个字段
// （渲染代码在 0x851e63 附近，非 0 才显示）。若回 8017，客户端会把它当普通进阶
// 武学写进 50 槽表，专属字段仍为 0，于是界面显示 0 级 0 熟练度（2026-12-17 真机）。
func clientLearnSkillID(skill uint32) uint16 {
	if skill == 8017 {
		return 0xD903
	}
	return uint16(skill)
}

// resolveLearnTarget 判定「这次消点能不能投、最多投到几级」。
//
// 只校验三件事：师傅存在、师傅与玩家同图、能查到这门武功的等级上限。
// **不再校验「这位师傅教不教这门武功」**——消点是给**已学武学**投学点：
// 客户端消点窗口右栏列的是全部已学武学（0xAA 那张表），玩家在任意师傅处都能
// 给它们投点，基本武功尤其如此（蒋从良教 8004/8006/8008/8015，玩家却可以拿
// 8014 基本暗器来投）。私服 FUN_006ef0f0 的错误串也只有「无此师傅代码 /
// 消点地图不对 / 超过消点级数 / 已达到消点最大等级 / 超过熟练度最大天书」，
// 没有「此师傅不教该武功」这一类，说明原版本来就不做这个组合校验。
//
// 上限来源：师傅.csv 列了这一课 → 用该行的级数（准确，代表师傅能带到的层次）；
// 没列 → 用 武学系数.csv 的 MaxLevel 兜底。
func resolveLearnTarget(masters []masterSkill, playerMap uint16, skill uint32,
	skillName string, skillMaxLevel int) (learnTarget, error) {
	if len(masters) == 0 {
		return learnTarget{}, errNoSuchMaster
	}
	t := learnTarget{MasterName: masters[0].MasterName, SkillName: skillName}
	// 同一师傅代码可能出现在多个城市（例：四城私塾的落第书生共用 39032），
	// 任意一行地图与玩家当前地图相同即放行；全不匹配才拒绝。
	if playerMap != 0 {
		hasMap, matched := false, false
		for i := range masters {
			if m := masters[i].Map; m != 0 {
				hasMap = true
				if m == playerMap {
					matched = true
					break
				}
			}
		}
		if hasMap && !matched {
			return t, errLearnWrongMap
		}
	}
	for i := range masters {
		if masters[i].SkillCode == skill {
			t.Taught = true
			t.Limit = masters[i].Level
			if masters[i].SkillName != "" {
				t.SkillName = masters[i].SkillName
			}
			return t, nil
		}
	}
	if skillMaxLevel <= 0 {
		return t, errUnknownSkill
	}
	t.Limit = skillMaxLevel
	return t, nil
}

// skillMaxLevelOf 取 武学系数.csv 的 MaxLevel；查不到返回 0。
func skillMaxLevelOf(skill uint32) int {
	if setup.tables == nil {
		return 0
	}
	if sc, ok := setup.tables.Skill(skill); ok && sc != nil {
		return int(sc.MaxLevel)
	}
	return 0
}

// skillNameOf 取 武学系数.csv 里的武功名（日志用），查不到退回编号。
func skillNameOf(skill uint32) string {
	if setup.tables != nil {
		if sc, ok := setup.tables.Skill(skill); ok && sc != nil {
			if sc.Name != "" {
				return sc.Name
			}
			if sc.GBKName != "" {
				return sc.GBKName
			}
		}
	}
	return fmt.Sprintf("武功%d", skill)
}

// buildSkill68 构造 S→C 0x68 消点结果包（12 字节）。
// 字段：u16 武功代码 / u16 新等级 / u32 熟练度 / u16 剩余学习点数 / u16 当前精
func buildSkill68(skillID, level uint16, exp uint32, ptsLeft, jing uint16) []byte {
	p := make([]byte, 12)
	p[0], p[1] = byte(skillID), byte(skillID>>8)
	p[2], p[3] = byte(level), byte(level>>8)
	p[4], p[5] = byte(exp), byte(exp>>8)
	p[6], p[7] = byte(exp>>16), byte(exp>>24)
	p[8], p[9] = byte(ptsLeft), byte(ptsLeft>>8)
	p[10], p[11] = byte(jing), byte(jing>>8)
	return p
}

// basicSkillUpdate 是一次「基本:xxx:N」事件对某门基本武功的结算结果。
type basicSkillUpdate struct {
	ID       int
	OldLevel int
	Level    int
	Exp      int
}

// settleBasicSkillsLocked 把事件引擎记下的 basic 域变更换算成等级/剩余熟练度。
// 调用方必须持 c.mu。
//
// 私服 事件程序.ecode:842-1104 对「基本」的处理：增量加到该武功熟练度，
// 按 (等级+1)³ × 武学系数 逐级扣阈值升级，最后回一帧 0x68 刷新客户端面板。
// 系数与等级上限来自 武学系数.csv，所以换算放在服务端这层，事件引擎只记累计值。
// 同一门武功在一次事件里出现多条指令时只结算一次（引擎已把增量累加到 Attrs）。
func (c *Conn) settleBasicSkillsLocked(st *jyevents.State, changes []jyevents.Change) ([]basicSkillUpdate, []jyevents.Change) {
	var updates []basicSkillUpdate
	var derived []jyevents.Change
	seen := map[int]bool{}
	for _, ch := range changes {
		if ch.Domain != "basic" {
			continue
		}
		id, err := strconv.Atoi(ch.Key)
		if err != nil || id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		expKey := skillExpKey(id)
		expNow := st.Attrs[expKey]
		cur := st.Skills[id]
		coef := skillCoefOf(uint32(id))
		limit := skillMaxLevelOf(uint32(id))
		level, left := applyLearnExpFor(cur, expNow, 0, limit, coef, uint32(id))
		if left < 0 {
			left = 0
		}
		st.Skills[id] = level
		st.Attrs[expKey] = left
		updates = append(updates, basicSkillUpdate{ID: id, OldLevel: cur, Level: level, Exp: left})
		derived = append(derived,
			jyevents.Change{Domain: "attr", Key: expKey, Val: left},
			jyevents.Change{Domain: "basicskill", Key: itoa(id), Val: level},
		)
	}
	return updates, derived
}

// sendBasicSkill68 对每门被事件改动的基本武功下发一帧 0x68。
// 客户端 0x68 处理器按武功 id 回显新等级/熟练度（与消点回执同一帧）。
func (c *Conn) sendBasicSkill68(updates []basicSkillUpdate) {
	for _, u := range updates {
		study, jing := c.skill70PanelState()
		p := buildSkill68(uint16(u.ID), uint16(u.Level), uint32(u.Exp), study, jing)
		if err := c.send(0x68, p); err != nil {
			c.log.Errorf("[#%d] 事件基本武功 %d 发 0x68 失败: %v", c.id, u.ID, err)
			continue
		}
		c.log.Infof("[#%d] 事件基本武功 %d → 等级 %d 熟练度 %d（0x68）", c.id, u.ID, u.Level, u.Exp)
		c.maybeSendGrowthRefresh(u.ID, u.OldLevel, u.Level)
	}
}

// skillExpKey 返回某武功熟练度在 evState.Attrs 里的键。
// D0 实测 0x68 的熟练度是「该武功独立存量」（不同武功值完全不同），
// 故按武功代码分开存，随 Attrs 一起持久化；新武功没有记录时为 0。
func skillExpKey(skill int) string {
	return "熟练度_" + itoa(skill)
}

// runEventOn 与 runEvent 相同，但地图 id 由调用方给（0x6B 包里带着当前地图）。
func (c *Conn) runEventOn(mapID int, ent uint32) {
	if setup.events == nil {
		return
	}
	e, ok := setup.events.Get(mapID, int(ent))
	if !ok {
		c.log.Infof("[#%d] 事件表里没有 map=%d id=%d", c.id, mapID, ent)
		return
	}
	if !e.Enabled {
		c.log.Infof("[#%d] 事件 map=%d id=%d「%s」未启用，不触发", c.id, e.Key.MapID, e.Key.EventID, e.Name)
		return
	}
	// applyEvent 会直接写 evState 的 5 张 map（标记/物品/属性/武学），
	// 必须与状态 tick、定时存档同在 c.mu 下，否则会撞出 fatal error：
	// concurrent map iteration and map write（Go 不可 recover，进程直接退出）。
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	text, changes, _ := applyEventResult(c.evState, e)
	var basicUpdates []basicSkillUpdate
	if len(changes) > 0 {
		var basicDerived []jyevents.Change
		basicUpdates, basicDerived = c.settleBasicSkillsLocked(c.evState, changes)
		changes = append(changes, basicDerived...)
	}
	c.mu.Unlock()
	c.saveEventChanges(changes)
	c.sendBasicSkill68(basicUpdates)
	// 2026-12-09 用户定案：事件匹配/执行结果只在日志里记，不发玩家。
	c.log.Infof("[#%d] 执行事件 map=%d id=%d「%s」→ %s", c.id, e.Key.MapID, e.Key.EventID, e.Name, text)
}

// buildSetPos08 构造 cmd=0x08 —— 官服实测 `f1 0a 3e 12 22 06 01`：
// u16 地图, u16 x, u16 y, u8 0x01。换场景后由它把角色放到落点。
// flag 是末字节：官服两次样本分别是 01 和 05，实测**回显 0x5D 请求的第 7 个字节**。
func buildSetPos08(mapID, x, y uint16, flag byte) []byte {
	return []byte{
		byte(mapID), byte(mapID >> 8),
		byte(x), byte(x >> 8),
		byte(y), byte(y >> 8),
		flag,
	}
}

// sendSceneEntry 下发"落地"序列。
//
// 顺序取自 npc_live3 抓包 / 逆向分析-29：
//
//	89(02) → 08(地图,x,y,flag) → 3D → 42 → B9(01) → 31
//
// 语义上 0x89 是「场景切换开始」，0x31 是「场景就绪」，就绪必须最后发。
// （旧的 legacy 顺序把 0x31 提前，客户端可能在拿到落点前就认为场景已就绪，
// 从而一直停在门口反复请求换图，所以那条分支已删除。）
func (c *Conn) sendSceneEntry(mapID, x, y uint16, flag byte) {
	pos := buildSetPos08(mapID, x, y, flag)
	_ = c.send(cmdSceneMark, []byte{0x02}) // 89(02) 场景切换开始
	if err := c.send(cmdSetPos08, pos); err != nil {
		c.log.Errorf("[#%d] 回 0x08 失败: %v", c.id, err)
		return
	}
	_ = c.send(0x3D, nil)
	_ = c.send(0x42, nil)
	_ = c.send(0xB9, []byte{0x01})
	_ = c.send(cmdSceneOK, nil) // 31 场景就绪（最后）

	c.mu.Lock()
	c.lastMap = mapID
	c.lastX, c.lastY = x, y
	worldMap := !c.battleActive
	c.mu.Unlock()
	if worldMap {
		// 换图是离散事件：地图和落点各写各的字段，不等 2 秒位置节流。
		c.saveMap(mapID)
		c.savePosition(mapID, x, y)
	}
	c.log.Debugf("[#%d] 已下发落地序列：地图 %d (%d,%d) flag=0x%02X",
		c.id, mapID, x, y, flag)

	// 押镖途中每次落地官服都紧跟一帧 0x86(镖车)：官服 escort6 抓包里 9 次换图，
	// 每次 0x08 后同毫秒都有一条 0x86 带同一个镖车号。客户端靠它把镖车/NPC
	// 带到新地图并继续跟随，漏发就会「人过去了，镖车留在上一张图」。
	// 登录后第一次落地还要额外重放 0x4C，否则客户端本地没有「运镖进行中」，
	// 任务栏空白、交镖入口不出现（见 syncEscortOnScene）。
	c.syncEscortOnScene()

	// 进地图补发地上物品（私服 `进地图发地上物品封包`）：
	// 落地序列（0x31 场景就绪）之后才能画地面物件，所以放最后。
	// 顺序上 0x31 仍是「就绪」的收尾信号，这里发的都是同图物件，不改变其语义。
	if n := c.sendGroundDrops(mapID); n > 0 {
		c.log.Debugf("[#%d] 补发地上丢弃物 %d 件（地图 %d）", c.id, n, mapID)
	}
	// 白骨也属同图物件：落地后才能画，所以同样放在 0x31 之后。
	if n := c.sendTombstones(mapID); n > 0 {
		c.log.Debugf("[#%d] 补发白骨物品 %d 件（地图 %d）", c.id, n, mapID)
	}
}

// handleEnter08 处理 **C→S `0x08`** —— 客户端"请求落地/进入地图"。
//
// 官服实测载荷（12 字节）：
//
//	u32 ?（16/20，原因未定）│ u16 地图 │ u16 x │ u16 y │ u8 flag │ u8 ?
//
// 选传送目的地后客户端就发它（例如古墓派：地图 4000，坐标 4872,1656）。
func handleEnter08(c *Conn, args []byte) {
	if len(args) < 11 {
		c.log.Debugf("[#%d] 落地请求 0x08 太短（%d 字节）", c.id, len(args))
		return
	}
	mp := uint16(args[4]) | uint16(args[5])<<8
	x := uint16(args[6]) | uint16(args[7])<<8
	y := uint16(args[8]) | uint16(args[9])<<8
	flag := args[10]
	c.sendSceneEntry(mp, x, y, flag)
}

// handleTeleport5D 处理 cmd=0x5D —— 客户端**请求换地图**。
//
// 官服实测（走路过界那次）：
//
//	C→S  5D f1 0a 3e 12 22 06 01 02 00 00 00 73   → 目的地 地图 2801 (4670,1570)
//	S→C  89(02) → 08(f1 0a 3e 12 22 06 01) → 3D → 42 → B9(01) → 31
//
// 这条链路同时覆盖"走路到地图边界"和"点传送员"两种情况。
func handleTeleport5D(c *Conn, args []byte) {
	if len(args) < 6 {
		c.log.Debugf("[#%d] 换地图请求 0x5D 太短（%d 字节）", c.id, len(args))
		return
	}
	mp := uint16(args[0]) | uint16(args[1])<<8
	x := uint16(args[2]) | uint16(args[3])<<8
	y := uint16(args[4]) | uint16(args[5])<<8
	flag := byte(0x01)
	if len(args) > 6 {
		flag = args[6] // 官服实测：0x08 的末字节就是这个
	}
	// 客户端会把同一个换图请求连发两次（实测间隔 120ms）。两次都回整串落地序列
	// 会让客户端重载两次场景（看起来就是「闪一下/被弹一下」），所以去重。
	c.mu.Lock()
	dup := !c.last5DAt.IsZero() && time.Since(c.last5DAt) < 800*time.Millisecond &&
		c.last5DMap == mp && c.last5DX == x && c.last5DY == y
	if !dup {
		c.last5DAt, c.last5DMap, c.last5DX, c.last5DY = time.Now(), mp, x, y
	}
	c.mu.Unlock()
	if dup {
		c.log.Infof("[#%d] 换图请求 0x5D → 地图 %d (%d,%d) 800ms 内重复，忽略", c.id, mp, x, y)
		return
	}
	// 曾经在这里加过「下发菜单后 2 秒内忽略 0x5D」的兜底，理由是猜客户端关菜单
	// 会顺手发换图。2026-12-11 实机证明它误伤真实传送：点传送点（0x07）后紧接的
	// 0x5D 被拦，客户端卡 20 秒靠自己重发才进去。没有确证的副作用不该靠拦包兜底，
	// 已移除；换图只保留上面的 0x5D 去重（那条有实机依据）。

	// 默认**原样回显** —— 官服实测就是回显：
	//   C→S 0x5D f2 0a 6e 00 72 01 05（地图 2802 坐标 110,370）
	//   S→C 0x08 f2 0a 6e 00 72 01 05（完全相同）
	// 把"触发点"翻译成板块表的"落点"会让角色被丢到地图外的坐标上卡死。
	c.sendSceneEntry(mp, x, y, flag)
}

// handleBoundary6F 处理 cmd=0x6F —— 走到地图边界，请求切换地图。
//
// 实测（用户会话 #2，野外走到边界触发）：
//
//	C→S 0x6F  BE 02 00 00 │ B8 0B │ E1 00 │ 07 00 │ 00 00 36 DD 00 00 00
//	           u32 ?=702  │ 地图 3000 │ x=225 │ y=7    │ 尾 7 字节
//
// 结构 = u32 ? │ u16 地图 │ u16 x │ u16 y │ 尾……（地图/x/y 偏移与 0x08 一致）。
func handleBoundary6F(c *Conn, args []byte) {
	if len(args) < 10 {
		c.log.Infof("[#%d] 换图请求 0x6F 太短（%d 字节）", c.id, len(args))
		return
	}
	mp := uint16(args[4]) | uint16(args[5])<<8
	x := uint16(args[6]) | uint16(args[7])<<8
	y := uint16(args[8]) | uint16(args[9])<<8

	// ⚠️ 文档 55 §3.1 / §5.1：**同图 0x6F 不是换图请求**。
	// 三份主动切磋抓包（L670 / L1112）都是「同图 0x6F(17B) → 客户端直接发 0x30 进战斗」，
	// 真服对这条 0x6F **零回包**，整场战斗也没有一条 0x08 落地帧。
	// 旧实现一律走 sendSceneEntry，会把角色传送到 (x,y) 并打断战斗。
	// 只有「目标地图 != 当前地图」才继续沿用原来的边界换图逻辑。
	c.mu.Lock()
	sameMap := c.lastMap == mp
	c.mu.Unlock()
	if sameMap {
		ev := uint32(args[0]) | uint32(args[1])<<8 | uint32(args[2])<<16 | uint32(args[3])<<24
		// 2026-12-02 20:09 官服抓包：服务端对走路暗雷也完整响应，
		// 同图 0x6F 一律只置等待标记、不回 0x08，让紧随其后的 0x30 进战斗。
		c.mu.Lock()
		c.battleFrom6F = true
		c.mu.Unlock()
		c.log.Debugf("[#%d] 同图 0x6F（事件 %d，地图 %d 点 %d）：不回 0x08，等 0x30 进战斗",
			c.id, ev, mp, x)
		return
	}

	c.sendSceneEntry(mp, x, y, 0x01)
}

// handleClick71 处理 cmd=0x71 —— **实测的「点实体」请求**。
//
// 官服抓包（`逆向分析-25`）：客户端发 `71 01 00`，服务端 60ms 后回
// `88 01 00 00 00 00`，之后再无文本包。所以：
//   - 0x88 是点实体的唯一响应
//   - 对话框正文由客户端本地按 id 查表渲染
func handleClick71(c *Conn, args []byte) {
	// 钱庄存物品前的问价也是 0x71，靠载荷长度区分：
	// 官服 `71 62 92 00 00 C8`（5B）→ `88 62 92 00 00 C8 14 00 00 00`（9B，费用）。
	// 点实体是 2~3B，回 6B 0x88。别把问价当点击，否则 runEvent 会拿物品 id 查事件表。
	if len(args) == 5 {
		handleBankFeeQuery71(c, args)
		return
	}
	if err := c.send(cmdReply88, []byte{0x01, 0x00, 0x00, 0x00, 0x00, 0x00}); err != nil {
		c.log.Errorf("[#%d] 回 0x88 失败: %v", c.id, err)
		return
	}
	// 载荷里带 4 字节实体 id 时，顺手查一次事件表（0x71 通常只有 2 字节）
	if len(args) >= 4 {
		ent := uint32(args[0]) | uint32(args[1])<<8 | uint32(args[2])<<16 | uint32(args[3])<<24
		c.runEvent(ent)
	}
}

// clickReq 是 C→S 0x6B（点 NPC / 选对话项）的结构化视图。
//
// 字段（2026-12-18 官服反编译 FUN_00ac0510 + 9 条官服真帧逐字节回放定案，
// 见 docs/无头客户端.md §5、docs/事件机制.md §2）：
//
//	@0  u32  chk        = sum(payload[4:])；客户端自算，服务端不读
//	@4  u16  地图
//	@6  u16  页面/事件 id  客户端"我要哪一页"，服务端必须原样回进 0x7D
//	@8  u32  counter    连接计数器，每次点击 += rand(5)+1；客户端自算，不读
//	@12 u8   localE     12 分支校验字节；客户端自算，不读
//	@13 u8   total 符号 非负 1 / 负 0；客户端自算，不读
//	@14 i32  total      菜单项数值和 + 随机分量；客户端自算，不读
//	@18 u8   已走过的层数（pathN）
//	@19 ...  u16 选项 id 列表（0 = 離開，是真实选项；只有末位 u16 是协议尾巴）
//
// 服务端只读 @4/@6/@18/@19 起四项。@0/@8/@12..17 全是客户端组包时自行算出的，
// 服务端既不重算也不校验 —— 解明算法是为了让本端能伪造合法点击（见 internal/jyclient），
// 不是为了让服务端拿这些字段做门禁。
type clickReq struct {
	MapID  uint16
	PageID uint16
	PathN  int
	List   []uint16
}

// parseClick6B 解析 0x6B 载荷。纯函数。
func parseClick6B(args []byte) clickReq {
	r := clickReq{MapID: uint16(eventMapDefault)}
	if len(args) >= 6 {
		r.MapID = uint16(args[4]) | uint16(args[5])<<8
	}
	if len(args) >= 8 {
		r.PageID = uint16(args[6]) | uint16(args[7])<<8
	}
	if len(args) >= 19 {
		r.PathN = int(args[18])
	}
	for off := 19; off+1 < len(args); off += 2 {
		r.List = append(r.List, uint16(args[off])|uint16(args[off+1])<<8)
	}
	// 末位 u16 是协议尾巴，不是选项。
	//
	// 2026-12-05 官服 L1（clearpoint_reference.log #807/#849）：
	//   @19 起 [4,6,0x049C] / [5,7,8,0x049C]，尾巴 0x049C 必须丢，
	//   官服 0x7D 只回 [6] / [7,8]。
	// 私服旧帧尾巴是 0（[2,3,6,0] 等），旧代码靠"trim trailing zero"碰巧 works；
	// 官服尾巴非 0 时那个写法会把 0x049C 当成一个选项多发。
	//
	// 2026-12-18 修正（少林 2400/9 普知真帧 official_puzhi_2400_20261218.pcap #15）：
	//   @19 起 [9,8,0,0x0BEF]，尾巴 0x0BEF 丢掉后列表是 [9,8,0]——
	//   其中末尾的 0 是**真实的「離開」选项**，不是第二个尾巴。
	//   旧的 "trim trailing zero" 循环会把它吃掉变成 [9,8]，
	//   type=2 倒取就回成 [9,8]，0x7D = `09 00 09 00 08 00`，客户端卡在门口进不了少林。
	//   官服 L1 #85 回的是 `09 00 08 00 00 00`（选项 [8,0]），随后 #89 落 2401。
	//   私服 ecode `封包[长-3/长-2]`、`[长-5/长-4]` 只倒取 type 个 u16，
	//   倒数第二的 0 本来就会被取到，故这里**禁止再 trim trailing zero**。
	//   协议尾巴恒为末位 1 个 u16，丢一次即可；此前多丢的 0 是有效选项。
	if len(r.List) > 0 {
		r.List = r.List[:len(r.List)-1]
	}
	if r.PathN > len(r.List) {
		r.PathN = len(r.List)
	}
	return r
}

// buildPage7D 构造对话页 0x7D = [u16 页面id][选项 id...]，选项个数 = (包长-2)/2。
func buildPage7D(pageID uint16, opts []uint16) []byte {
	pkt := make([]byte, 0, 2+2*len(opts))
	pkt = append(pkt, byte(pageID), byte(pageID>>8))
	for _, o := range opts {
		pkt = append(pkt, byte(o), byte(o>>8))
	}
	return pkt
}

// lastNOptions 按私服 `type` 语义取选项：从请求列表末尾倒取最后 n 个，保持原有顺序。
// 对应 事件程序.ecode 里 `事件确认 = 封包[长-(i*2+1)] + " " + 封包[长-i*2]` 的循环
// （i 从 1 到 type，每次倒取一个 u16 选项并拼到前面）。
// n<=0 或列表为空时返回 nil，即零选项。
func lastNOptions(list []uint16, n int) []uint16 {
	if n <= 0 || len(list) == 0 {
		return nil
	}
	if n > len(list) {
		n = len(list)
	}
	return append([]uint16(nil), list[len(list)-n:]...)
}

// handleClick6B 处理 cmd=0x6B —— 点 NPC，或选中某一项对话选项。
//
// 客户端每选一次选项都会发一条 0x6B：@6 = 它要的下一页、@18 = 已走层数、
// @19 起 = 选项表。服务端按 (地图, @6) 查事件表执行副作用，再把页与选项回成 0x7D。
//
// 2026-11-28 定案：旧实现把「0x24 05 02 关框」当成"玩家选了"，在关框的同一毫秒
// 抢发付款页；此时客户端窗口正在销毁，这一页被丢掉，于是停在原页"点了没反应"。
// 真机私服的时间线是：05 02（关框）→ 20~50ms 后 0x6B（选择）→ 2ms 后 0x7D。
//
// 2026-12-09 定案：不看 @16（层级）。用户实测整条「新手点点明」对话走到底都没
// 出现 0，层级值有 -7/-4/-2/-1/1；私服 事件程序.ecode 也只解析 byte[9..12]
// （地图 + 事件值），byte[16] 从未读取。安全性交给事件自身的守卫与开关。
func handleClick6B(c *Conn, args []byte) {
	req := parseClick6B(args)

	// 同一载荷 200ms 内重复到达 = 客户端重发（TCP 重传 / UI 重复触发），只处理一次。
	c.mu.Lock()
	dup := len(c.last6B) == len(args) &&
		time.Since(c.last6BAt) < 200*time.Millisecond &&
		string(c.last6B) == string(args)
	if !dup {
		c.last6B = append(c.last6B[:0], args...)
		c.last6BAt = time.Now()
	}
	c.mu.Unlock()
	if dup {
		c.log.Debugf("[#%d] 0x6B 载荷重复，忽略（页 %d）", c.id, req.PageID)
		return
	}

	// 5100（灵鹫宫前院）页 0 是客户端踩点自动触发页：表里 type=1，按表回
	// 选项 4 后客户端关框又踩回页 18，形成无限循环（jyserver.log
	// 21:40 / 21:55 / 22:28 三次复现）。官服 2026-12-15 抓包
	// （official_sect_20261215.pcap 95.286s）对 5100/0 固定回
	// `7D 00 00 00 00`（页 0 + 选项 0「離開」），本服照此规避。
	//
	// 页 18 不再拦：官服同批抓包 95.197s 对 5100/18 回**空载荷** `7D len=0`，
	// 与通用 type=0 探针分支一致。私服 JYPanda 把 18/0 一起回 4 字节是私服
	// 行为，不照搬。页 0 这一页事件本身无副作用，故不执行事件表、也不发
	// 0x7B 刷新。
	if req.MapID == 5100 && req.PageID == 0 {
		c.log.Infof("[#%d] 0x6B 5100 自动触发页=0 → 回 0x7D 00 00 00 00（页0+选项0，跳过事件与候选页探测）",
			c.id)
		c.sendAck82(0x09)
		if err := c.send(cmdMenuAck7D, buildPage7D(0, []uint16{0})); err != nil {
			c.log.Errorf("[#%d] 回 0x7D 失败: %v", c.id, err)
		}
		return
	}

	// 页 ID 永远是客户端请求的那一页，服务端不改写对话树。
	// 对话树由客户端本地持有物列表决定 —— 拜师标记 50505 通过 0x77 入包 /
	// 0x1E 物品区在付款当场与重登时写入，客户端自己会发已付费树的页4/页5 请求。
	// 选项个数由事件表 type 决定，见下。
	//
	// 选项数由事件表「奖励数」列（type）决定，不是由客户端 PathN 推导。
	//
	// 私服 事件程序.ecode 原文：
	//
	//	.如果 (奖励数 != "")
	//	    .计次循环首 (到数值 (奖励数), i)
	//	        事件确认 = 封包[长-(i*2+1)] + " " + 封包[长-i*2] + " " + 事件确认
	//	    .计次循环尾 ()
	//	    发出事件封包 = "F5 B3 07 00 7D " + 事件值16 + " " + 事件确认
	//	.否则
	//	    事件确认 = 封包[长-3] + " " + 封包[长-2]      ' 默认回 1 个
	//	    发出事件封包 = "F5 B3 07 00 7D " + 事件值16 + " " + 事件确认
	//	.如果结束
	//
	// 即：从请求列表末尾倒取 type 个 u16（i=1 取 `长-3/长-2` = 倒数第二个 u16，
	// 协议尾巴不算）；type=0 → 零选项；表里没有该行 → 默认 1 个。
	//
	// 2026-12-13 定案（推翻旧的 PathN 回显）：旧实现用 `List[PathN:]` 猜剩余选项，
	// 只在 `PathN == len-List-type` 时与私服一致，探针页（type=0）立刻露馅 ——
	// 2500/2 表里登记 0 个，旧实现却回 `02 00 05 00`（1 个），客户端停在本页显示
	// 「紛爭連連」；改回零选项后客户端按自己的对话树跳到正确拜师页（用户实测通过）。
	// 三条数据自证：2400/70 type=0 → 官服回 len=0；2400/5 type=1 → `05 00 06 00`；
	// 1311/6 type=3 → `[8,9,10]`，全部吻合。
	// 事件表没有这一页时，私服默认回 1 个选项（见上方原文）。但有一类
	// **踩点自动触发页**必须回零选项：客户端走到门口/事件区会自己发 page=0 的
	// 0x6B（层级 -1、列表带一个候选），玩家并没有打开任何菜单。若照默认值回
	// 一个选项，客户端就把候选渲染成菜单 → 关框 → 原地再踩 → 再发，无限循环，
	// 走路与换图帧永远发不出来（2026-12-15 jyserver.log 00:17:46~53 实测：
	// 灵鹫宫 5101 页0 列表[156]，坐标卡在 (2916,2978) 反复关开框）。
	// 私服 JYPanda 对这种自动页回 `7D <事件值>`（只有页 ID、零选项），客户端
	// 收到即关框继续走路。判据：页 0 且事件表无此项 —— 5100 的 0/18 两页已在
	// 上面单独拦截，这里补上其余地图的页 0 踩点。
	tableMiss := false
	nOpts := 1 // 事件表没有这一页时的默认值（私服「默认回 1 个」）
	if e, ok := eventByID(req.MapID, uint32(req.PageID)); ok {
		nOpts = e.Type
	} else {
		tableMiss = true
	}
	gateProbe := tableMiss && req.PageID == 0
	if gateProbe {
		nOpts = 0
	}
	opts := lastNOptions(req.List, nOpts)

	// type=0 且客户端仍带着候选选项 = 「分支点 / 拜师探针」页：这一页没有固定
	// 后续，由客户端按自己的对话树挑下一页，所以回**空载荷** 0x7D，复刻官服
	// official_puzhi_20261212.log #1151 的 `S→C 0x7D len=0`。
	//
	// 2026-12-12 客户端逆向（S→C 0x7D 处理函数 0x647F64）：空载荷时客户端读不到
	// 页号（TStream.ReadBuffer 读 2 字节失败），[ebp-0xC] 保持 0、选项数 0 →
	// 进空回执分支 0x647FF8：先发 C→S 0x24 05 01（0x9E1298 拼 `24 01 05 01`），
	// 再按 [obj+0x19EE0] 数组从 PathN+1 起逐个 call 0x929490 试候选节点
	// （0x9293f8 用玩家自身状态数组校验条件）；试通后**客户端自己**发
	// 0x24 05 02 + 0x6B 请求那一页，服务端回什么就渲染什么。
	// 候选顺序全在客户端，服务端不下发也不该替它决定。
	//
	// 私服此处发的是「页ID + 零选项」，官服发真空包；两者同进 0x647F64 的
	// 「选项数==0」分支，本服取官服形式（已实测通过）。
	probe := nOpts == 0 && len(req.List) > 0 && !gateProbe
	// ⚠️ 绝不能给空选项兜底 [1,1]（2026-12-05 18:30 官服 L1 定案，文档72 §36）。
	// 官服在「不需要」这类选页事件（层级0、列表空）回的 0x7D 只有页ID：
	//   C→S 0x6B 页31(49) 层级0 列表=[] → S→C 0x7D len=2 payload=31 00
	// 客户端收到零选项就**关闭对话框**。旧代码兜底成 [1,1]，客户端把这两个
	// 假选项渲染成菜单，跳回拜师页（用户 18:24 实测截图）。选项数必须如实回显。
	c.log.Debugf("[#%d] 0x6B 选页：map=%d 页=%d 已走=%d 列表=%v 奖励数=%d → 选项 %v（私服 type 倒取，文档72 §34/§36）",
		c.id, req.MapID, req.PageID, req.PathN, req.List, nOpts, opts)

	// 官服在 0x6B 之后、0x7D 之前先发一条 0x82 状态=9。
	c.sendAck82(0x09)

	// 先执行事件表（扣钱 / 给物品 / 打标记 + 0x7B / 0x77 刷新），页面最后发。
	// execClickEvent 内部的 paidMarkOf 检查会在标记已存在时跳过重复扣钱。
	//
	// 2026-12-09 定案：不再用 @16==0 做门禁。用户实测整条「新手点点明」对话
	// 走到底都没出现 0，层级值有 -7/-4/-2/-1/1，正数负数都有；而私服
	// 事件程序.ecode 只解析 byte[9..12]（地图+事件值），byte[16] 从未读取。
	// 服务端只按 (地图, @6) 查事件表，与私服一致。安全性交给事件自身的
	// 验证: 守卫与 e.Enabled，而不是一个语义未明的客户端字段。
	// 事件被守卫/前置条件挡下时，私服回 `F5 B3 07 00 7D <事件值>`——只有页 ID、
	// 零选项，客户端收到就关框（文档72 §36）。本服原先仍原样回显选项，
	// 玩家点了会看到对话框重绘一遍，误以为事件又触发了。
	// 探针页官服只回空 0x7D，不执行事件、不发 0x7B 金钱刷新
	// （official_sect_20261215.pcap 95.197s 5100/18、60.110s 5101/141 实证）。
	// 事件表里 type=0 的行结果列全为空，跳过没有副作用。
	if !probe && !c.execClickEvent(req.MapID, req.PageID) {
		// 守卫/前置条件挡下：私服发 `7D 事件值16`（只有页 ID、零选项）后直接返回，
		// 客户端据此关框。这条不是探针页，不能回空载荷 —— 否则客户端会去试候选页。
		opts = nil
		probe = false
	}

	var page7D []byte
	if gateProbe {
		// 踩点自动触发页：必须和 5100 的 0/18 规避回**同一个包** —— 页0 + 选项0
		// 「離開」（4 字节 `00 00 00 00`）。上一版回「页0 + 零选项」（2 字节
		// `00 00`），客户端不认，继续发 0x24 05 01/02 + 0x6B 探测，原地打转。
		// 只有给出明确的「離開」选项，客户端才关框、继续走路触发换图。
		page7D = buildPage7D(0, []uint16{0})
		c.log.Infof("[#%d] 门口踩点页 map=%d 页=%d → 回 7D 00 00 00 00（页0+选项0 離開）",
			c.id, req.MapID, req.PageID)
	} else if probe {
		// 空载荷 0x7D：不告诉客户端「下一页是谁」，由它自己按对话树挑。
		page7D = nil
		c.log.Infof("[#%d] 分支页 map=%d 页=%d（奖励数 0）→ 回空载荷 0x7D，由客户端自选候选页",
			c.id, req.MapID, req.PageID)
	} else {
		page7D = buildPage7D(req.PageID, opts)
	}
	if err := c.send(cmdMenuAck7D, page7D); err != nil {
		c.log.Errorf("[#%d] 回 0x7D 失败: %v", c.id, err)
	}
}

// moneyCost 是事件里"要花多少钱"：把 属:金钱:-N 的 N 累加起来。
func moneyCost(e *jyevents.Event) int {
	need := 0
	for _, a := range e.Actions {
		if a.Kind != "属" || len(a.Args) < 2 || a.Args[0] != "金钱" {
			continue
		}
		n, err := strconv.Atoi(a.Args[1])
		if err == nil && n < 0 {
			need += -n
		}
	}
	return need
}

// paidMarkOf 返回收费事件里表示「已付费」的标记 id。
// 私服事件表把 属:金钱:-N 与 标记:xxxx:1 写在同一条结果里，
// 而「需要条件/排斥条件」两列全空（1311/6、2824/3、3311/24 都是这样），
// 所以必须由代码识别这个组合：否则每点一次末级都会被扣一遍钱。
// 用户 21:35 实测 2824/3 连点四次、300 两被扣四次。
func paidMarkOf(e *jyevents.Event) (uint32, bool) {
	if moneyCost(e) <= 0 {
		return 0, false
	}
	for _, a := range e.Actions {
		if a.Kind != "标记" || len(a.Args) < 1 {
			continue
		}
		id, err := strconv.ParseUint(strings.TrimSpace(a.Args[0]), 10, 32)
		if err != nil {
			continue
		}
		return uint32(id), true
	}
	return 0, false
}

// execClickEvent 对每次 0x6B 按 (地图, 页id) 查事件表并执行对应条目。
//
// 私服真机对照（西夏 1311 @6=6 → 0x7B + 文本 + 0x7D）：点击的副作用
// 完全由事件表决定 —— 服务端不认 NPC、不认对话框，也不看 @16，只认 (地图, @6)。
// 2026-12-09 起本函数对每次 0x6B 都调用；没有事件表的页会立即返回，无副作用。
// 返回值表示事件是否真的执行了：false = 被守卫/前置条件挡下，
// 调用方应按私服惯例回「只有页 ID、零选项」的 0x7D（客户端据此关框）。
// 事件表里没有这一页、或事件被禁用，仍返回 true（沿用原样回显，不动对话框）。
func (c *Conn) execClickEvent(mapID, pageID uint16) bool {
	e, ok := eventByID(mapID, uint32(pageID))
	if !ok {
		c.log.Infof("[#%d] 选页事件 map=%d 页=%d：事件表无此项，只回页面", c.id, mapID, pageID)
		return true
	}
	if !e.Enabled {
		c.log.Infof("[#%d] 选页事件 map=%d 页=%d「%s」未启用", c.id, mapID, pageID, e.Name)
		return true
	}

	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	if !c.moneyInit {
		c.moneyNow = int(setup.money)
		c.moneyInit = true
	}
	st := c.evState
	st.Attrs["金钱"] = c.moneyNow
	marks := make(map[uint32]int32, len(st.Marks))
	for k, v := range st.Marks {
		marks[uint32(k)] = int32(v)
	}
	money := c.moneyNow
	c.mu.Unlock()

	// 需要条件（拜师 = "无门派"、收费 = "金钱>=300"）在事件表里，逐条求值。
	if ok, why := e.Check(jyevents.CondCtx{Money: int64(money), Marks: marks}); !ok {
		// 2026-12-09 用户定案：事件匹配成功与否都不发玩家，只记日志。
		c.log.Infof("[#%d] 选页事件 map=%d 页=%d 条件不满足：%s", c.id, mapID, pageID, why)
		return false
	}

	// 收费事件用「结果」里的标记记录已付费状态（原表条件列全空）。
	// 标记已经存在就直接返回，不再扣第二遍钱。
	//
	// 2026-12-05 修正：官方/私服的真实流程是「客户端识别到标记后走另一棵对话树，
	// 根本不会发原付款页的 0x6B」，所以这里**不发任何提示**。
	// 旧版发的「已繳費，無需重複繳納。」是自造文本，官服没有，已删除。
	// 本分支只作为账本侧的最后一道保险：即使客户端因状态不同步误发付款页，也只跳过扣款。
	if markID, ok := paidMarkOf(e); ok && marks[markID] != 0 {
		c.log.Infof("[#%d] 选页事件 map=%d 页=%d：标记 %d 已存在，跳过重复收费（不发提示）",
			c.id, mapID, pageID, markID)
		return true // 老流程是「已付费走另一棵对话树」，这里仍回显原页
	}

	// 收费类事件（属:金钱:-300）原表没写条件，这里补一道：钱不够就不执行，
	// 免得服务端账被扣成负数（客户端余额不会变，两边就对不上了）。
	if need := moneyCost(e); need > 0 && money < need {
		// 同上：只记日志，不发玩家。
		c.log.Infof("[#%d] 选页事件 map=%d 页=%d：需要 %d 两，现有 %d，拒绝",
			c.id, mapID, pageID, need, money)
		return false
	}

	// 同上：事件引擎写 st 的 5 张 map，必须在 c.mu 内执行；
	// 顺带把「回写金钱」放进同一锁段，避免中间被 tick 插入读到半更新状态。
	var derived []jyevents.Change
	c.mu.Lock()
	text, changes, executed := applyEventResult(st, e)
	if !executed {
		c.mu.Unlock()
		c.log.Infof("[#%d] 执行事件 map=%d 页=%d → %s", c.id, mapID, pageID, text)
		return false
	}
	// 基本:xxx:N 结算：累计熟练度 → 等级/剩余熟练度（私服 事件程序.ecode:842-1104）。
	basicUpdates, basicDerived := c.settleBasicSkillsLocked(st, changes)
	derived = append(derived, basicDerived...)
	// 门技累计经验（属:门技:N）换算出的面板等级/熟练度要写回账本并落库，
	// 否则本次会话显示正确、重登后 0x1E 模板又把面板冲回 0/0。
	for _, ch := range changes {
		if ch.Domain == "attr" && !ch.Delete && (ch.Key == "门技" || ch.Key == "門技") {
			level, prof := doorSkillPanelAttrs(ch.Val)
			st.Attrs["门技等级"] = level
			st.Attrs["门技熟练度"] = prof
			derived = append(derived,
				jyevents.Change{Domain: "attr", Key: "门技等级", Val: level},
				jyevents.Change{Domain: "attr", Key: "门技熟练度", Val: prof},
			)
		}
	}
	if v, ok := st.Attrs["金钱"]; ok {
		c.moneyNow = v
	}
	money = c.moneyNow
	// 标记值语义：>0 持有，0 从未获得，-1 已清除（数据里写 `标记:X:-1`）。
	// 0 和 -1 在客户端看来都是「没有」，所以状态翻转只看符号：
	//   - 从「没有」变成「持有」才同步得到；从「持有」变成「没有」才同步失去。
	// 只发「得到」不发「失去」，交完任务客户端会一直以为还拿着标记，
	// 永远停在「已领过」那一枝，新手点点明就走不到下一个生活技能。
	// 反过来，清成 -1 后重新领任务若不同步得到，客户端同样不会翻枝。
	// 私服 事件程序.ecode:488-500 有对应的下发。
	newMarks := make([]uint32, 0, len(st.Marks))
	lostMarks := make([]uint32, 0, len(st.Marks))
	for id, v := range st.Marks {
		old := marks[uint32(id)]
		if v > 0 && old <= 0 {
			newMarks = append(newMarks, uint32(id))
		}
		if v <= 0 && old > 0 {
			lostMarks = append(lostMarks, uint32(id))
		}
	}
	c.mu.Unlock()

	if len(derived) > 0 {
		changes = append(changes, derived...)
	}

	// 同一次事件里的标记/物品/属性分别落到各自保存入口，不做全量覆盖。
	c.saveEventChanges(changes)

	c.log.Infof("[#%d] 执行事件 map=%d 页=%d → %s（余 %d 两）", c.id, mapID, pageID, text, money)
	// 私服真机顺序：选页事件先来一条 0x7B（客户端靠它刷新金钱显示），
	// 再走 0x14 sub=08 的持有物变更（金钱/标记），最后是事件文本。
	//
	// 加入门派事件（如 5101/55）还要当场刷新角色属性栏的门派/师承：
	// 私服 事件程序.ecode:563/574 在写 school/master 后立刻发 0x7B 0x41/0x42；
	// 官服 FUN_007fe004 同样把这两个 id 写进客户端门派(u8)/师承(u32)字段。
	// 只挑这两个键，避免把原本「仅金钱」的路径扩大到其它属性。
	attrRefresh := map[string]int{"金钱": money}
	for _, ch := range changes {
		if ch.Domain != "attr" || ch.Delete {
			continue
		}
		if ch.Key == "门派" || ch.Key == "門派" || ch.Key == "师承" || ch.Key == "師承" ||
			ch.Key == "门技等级" || ch.Key == "門技等級" ||
			ch.Key == "门技熟练度" || ch.Key == "門技熟練度" {
			attrRefresh[ch.Key] = ch.Val
		}
		// 门技走的是同一份私服事件执行器的 加门技：账本 Attrs["门技"] 是累计经验，
		// 面板显示的是换算后的等级/熟练度，分别走 0x7B 0x49/0x4A。
		// 账本值本身保持原样，不下发成 attr id。
		if ch.Key == "门技" || ch.Key == "門技" {
			level, prof := doorSkillPanelAttrs(ch.Val)
			attrRefresh["门技等级"] = level
			attrRefresh["门技熟练度"] = prof
		}
	}
	_ = c.sendAttrRefresh(attrRefresh)
	// 基本武功事件（基本:基本内功:500）的客户端刷新：每门发一帧 0x68。
	c.sendBasicSkill68(basicUpdates)
	// 官服真帧顺序（pay_snapshot.log 18:06:02）：
	//   0x7B 金钱 → 0x77 标记入包 → 0x7D 对话页。
	// 50505 这类有 L1 证据的标记走 0x77 物品入包，客户端据此当场翻对话树；
	// 其它标记没有入包真帧，沿用 0x14 sub=08 文本提示。
	for _, id := range newMarks {
		if c.sendMarkItemIn(id) {
			continue // 50505 官服真帧只有 0x77，不带文字
		}
		// 私服 事件程序.ecode:477-483：其它标记也要 0x77 入包，客户端才会翻对话树。
		c.sendMarkItemInForSync(id)
		c.sendMarkGain(id)
	}
	// 失去标记：私服 事件程序.ecode:492-500 先发 0x6B 删物品，再发「失去标记」文字。
	// 只发文字客户端本地持有物列表不变，对话树会一直停在「已领过」那一枝。
	for _, id := range lostMarks {
		c.sendMarkItemDel(id)
		c.sendMarkLoss(id)
	}

	// 物品变更发包：按官服帧序「先删后加」（2026-12-09 23:04 官服抓包实证）。
	//   - 入包 S→C 0x77，逐件发（私服 事件程序.ecode:754 也是逐件）。
	//   - 删除 S→C 0x6B，逐件发（官服真帧 `6B 99 82 00 00 C8 01` = 删 33433）；
	//     私服源码里这条帧是注释掉的，官服才有，以官服为准。
	//   - stateDelta 传 0：applyEventResult 已改 evState.Items 且 saveEventChanges
	//     已落盘，sendItemIn 不能再加一次账，否则数量翻倍。
	//
	// 拆两遍保证顺序：事件脚本里「物品:A:-1;物品:B:1」的删除先于入包发出，
	// 与官服 2802/102 的 0x6B→0x77→0x7D 一致。
	type itemOp struct {
		id    uint16
		dura  byte
		count int
	}
	var dels, adds []itemOp
	for _, ch := range changes {
		if ch.Domain != "item" || ch.Delta == 0 {
			continue
		}
		id64, err := strconv.ParseUint(strings.TrimSpace(ch.Key), 10, 16)
		if err != nil || id64 == 0 || id64 > 65535 {
			c.log.Errorf("[#%d] 事件物品 id 非法：%q", c.id, ch.Key)
			continue
		}
		itemID := uint16(id64)
		dura := c.itemDurability(uint32(itemID))
		if ch.Delta < 0 {
			// ch.Val 是扣减后的值，扣减前持有 = Val - Delta。
			// 事件可能扣得比持有多（如 -5 但只有 2 件），删除帧不能超过真实持有。
			before := ch.Val - ch.Delta
			n := -ch.Delta
			if n > before {
				n = before
			}
			if n > 0 {
				dels = append(dels, itemOp{itemID, dura, n})
			}
		} else {
			adds = append(adds, itemOp{itemID, dura, ch.Delta})
		}
	}

	// 第一遍：删除（S→C 0x6B），逐件。
	for _, op := range dels {
		for i := 0; i < op.count; i++ {
			if err := c.send(cmdItemDel6B, buildItemIn(op.id, op.dura, 1)); err != nil {
				c.log.Errorf("[#%d] 事件物品 0x6B 删除失败 item=%d: %v", c.id, op.id, err)
			}
		}
		c.log.Infof("[#%d] 事件物品删除：item=%d ×%d（S→C 0x6B）", c.id, op.id, op.count)
	}

	// 第二遍：入包（S→C 0x77）+ 0x1B 新物品位 + 0x14 到账提示。
	for _, op := range adds {
		for i := 0; i < op.count; i++ {
			if err := c.sendItemIn(op.id, op.dura, 1, 0); err != nil {
				c.log.Errorf("[#%d] 事件物品 0x77 入包失败 item=%d: %v", c.id, op.id, err)
			}
		}
		// 与 Web 派发/礼盒一致：0x77 只写记录表，补一帧 0x1B 打「新物品」位。
		// 官服事件物品不发 0x1B，但本服保留（用户 2026-12-09 定案不动已有行为）。
		if err := c.sendItemRefresh(itemRefreshEntries(uint32(op.id), op.dura, op.count)); err != nil {
			c.log.Errorf("[#%d] 事件物品 0x1B 标记失败 item=%d: %v", c.id, op.id, err)
		}
		// 到账提示：像 Web 派发那样给玩家一条「获得 XX ×N」（0x14 副通道）。
		// 用户 2026-12-09 定案保留（官服不发，但本服保留）。
		c.sendItemGainMsg(op.id, op.count)
		if op.count >= bagReopenHintMinItems {
			c.log.Infof("[#%d] 事件物品入包 %d ×%d —— %s", c.id, op.id, op.count, bagReopenHint)
		}
		c.log.Infof("[#%d] 事件物品入包：item=%d ×%d 耐久=%d", c.id, op.id, op.count, op.dura)
	}

	// 新增武功要当场下发已学武学整表（0xAA/0x70）。
	// 依据 docs/技能系统.md §6：「sendSkillList 在登录时调用，也在拜师新增武功后调用；
	// 消点后不调用」——加入门派事件（如 5101/55 写 武功:3600:1 / 3604:1）属于新增场景，
	// 客户端靠这张表把门派武功加进武学面板与消点窗口（0 级也要显示）。
	// 消点路径（handleLearn5E）靠 0x68 自己回显、不能调本帧，两者不要混。
	// 这里放在所有物品/标记帧之后：saveEventChanges 已落库，sendSkillList 能读到新等级。
	hasNewSkill := false
	for _, ch := range changes {
		if ch.Domain == "skill" {
			hasNewSkill = true
			break
		}
	}
	if hasNewSkill {
		// 官服 2026-12-15 拜师抓包（official_sect_20261215.pcap，5101/55）：
		// 在 0x7B 门派/师承/门技之后、0x7D 对话页之前，对每门新武功单发一帧
		// S→C 0x80 = <u16 武功><u16 等级><u32 熟练度>，样本两门熟练度均为 1。
		// 0x68 是「消点回执」（官服拜师全程没有），此前按私服 辅助.ecode 发 0x68
		// 虽能触发读条动画，但协议不符；改发官服 0x80。
		for _, ch := range changes {
			if ch.Domain != "skill" || ch.Delete || ch.Val <= 0 {
				continue
			}
			skillID, err := strconv.Atoi(ch.Key)
			if err != nil {
				continue
			}
			row := skillRow{ID: uint16(skillID), Level: uint16(ch.Val), Exp: 1}
			if err := c.send(cmdSkillOne80, buildSkillListAA([]skillRow{row})); err != nil {
				c.log.Errorf("[#%d] 新增武功 0x80 帧发送失败: %v", c.id, err)
			}
			c.log.Debugf("[#%d] 新增武功 %d 级%d → 0x80（熟练度1）",
				c.id, skillID, ch.Val)
		}
		c.sendSkillList()
	}

	// 2026-12-09 用户定案：事件匹配/执行结果只在日志里记，不再发系统文本给玩家。
	// 私服原表也没有对应的提示帧——玩家靠对话树和背包变化自己感知。
	_ = text // 上面 Infof 已记录完整执行结果
	return true
}

// Handler 是 C→S 命令的处理函数。
type Handler func(c *Conn, args []byte)

// serverSetup 是全局启动配置（写死的常量 + data/ 下读出来的表）。
type serverSetup struct {
	handlers     map[byte]Handler
	replyFail    []byte
	store        *jystore.Store
	money        int64
	masters      []master
	masterSkills map[uint32][]masterSkill
	masterByMap  map[uint16][]uint32
	shops        map[uint16][]shopItem
	shopNames    map[uint16]string
	events       *jyevents.Script
	tables       *jydata.Tables // S2：10 张静态数据表（装备/武学/药品/掉落/MOB/…）
	// sessionKey 是客户端登录换键后的密钥（0 = 自动识别）。
	// 来源 config.ini 的 session_key；含义见 servercfg.go 里的注释。
	sessionKey byte
}

var setup serverSetup

func (c *Conn) handle(p jyproto.Packet) {
	if h, ok := setup.handlers[p.Cmd]; ok {
		h(c, p.Payload)
		return
	}
	if noisyCmds[p.Cmd] {
		return // 心跳/同步包只进汇总，不再逐包打「未实现」
	}
	c.log.Debugf("[#%d] 未实现 cmd=0x%02X（%d 字节）", c.id, p.Cmd, len(p.Payload))
}

// handleLogin 处理 cmd=0x01：账号 u32 LE + 校验 u32 LE + 口令 ASCII
func handleLogin(c *Conn, args []byte) {
	acc, chk, pw, err := jyproto.ParseLogin(args)
	if err != nil {
		c.log.Errorf("[#%d] 登录包异常: %v", c.id, err)
		return
	}

	calc := jyproto.LoginChecksum(acc, []byte(pw))
	if calc != chk {
		c.log.Infof("[#%d] 登录校验不符：账号=%d 包里 0x%08X 算得 0x%08X",
			c.id, acc, chk, calc)
		c.sendLoginFail()
		return
	}

	// 2026-12-09：补真正的口令校验。上面那条只证明「包没被改」，
	// 不证明口令就是注册时那个 —— 任何人都能按算法重算 checksum。
	// 账号首次登录时登记口令摘要，之后必须一致；Web 管理工具用同一套。
	ok, registered, err := checkAccountPassword(acc, pw)
	if err != nil {
		c.log.Errorf("[#%d] 口令校验读档失败: %v", c.id, err)
	}
	if !ok {
		c.log.Infof("[#%d] 登录口令不符：账号=%d", c.id, acc)
		c.sendLoginFail()
		return
	}
	if !registered {
		c.log.Infof("[#%d] 首次登录，登记口令摘要：账号=%d", c.id, acc)
	}

	c.mu.Lock()
	c.authed = true
	c.account = acc
	c.mu.Unlock()
	// VIP 状态挂在角色存档上，必须在 0x01 应答之前载入（外号前缀要用等级）。
	c.loadVipState()

	// 存档里有角色 → 老号应答（真名/外号/七维）；没有 → 新号应答。
	// 客户端只看这条应答决定是「直接进图」还是「进摇点建角页」（见 newchar.go）。
	pl, hasChar := lookupCharacter(acc)
	c.mu.Lock()
	c.newAccount = !hasChar
	c.mu.Unlock()

	c.log.Infof("[#%d] 登录校验通过：账号=%d", c.id, acc)
	if hasChar {
		c.log.Infof("[#%d] 存档里有角色：名字=%s 外号=%s 七维=%v",
			c.id, dispStr(string(pl.Name)), dispStr(string(pl.Title)), baseAttrsOf(pl.Attrs))
		title := vipTitleBytes(pl.Title, c.effectiveVipLevel()) // 私服 VIP/转身编码只改下发包，不动存档
		if err := c.send(jyproto.CmdLogin, buildLoginReplyExisting(pl.Name, title, baseAttrsOf(pl.Attrs))); err != nil {
			c.log.Errorf("[#%d] 回登录响应失败: %v", c.id, err)
		}
		c.applyPresetSessionKey()
		return
	}
	c.log.Infof("[#%d] 存档里没有角色 → 发新号应答，等客户端进摇点建角页", c.id)
	if err := c.send(jyproto.CmdLogin, buildLoginReplyNewChar()); err != nil {
		c.log.Errorf("[#%d] 回登录响应失败: %v", c.id, err)
	}
	c.applyPresetSessionKey()
}

// applyPresetSessionKey 在 0x01 应答发出后把收发密钥切到目标值。
//
// buildLoginReplyNewChar / buildLoginReplyExisting 已按同一个目标 key 反解
// 0x01 应答前 4 字节（见 newchar.go），所以这里可以直接切，不必 GuessKey。
// 应答本身必须用旧键 0x9F 发完才能切，调用点都在 c.send(CmdLogin, …) 之后。
//
// 配 0（默认）时服务端不预设，仍走 serve() 里的 GuessKey 自动识别；
// 此时应答仍按历史默认 key=0x7D 构造。配 1..216 直接切到该值；
// 配 D9(=217) 表示目标 key 0，其余按 mod 0xD9 归一，避免与客户端失步。
func (c *Conn) applyPresetSessionKey() {
	if setup.sessionKey == 0 {
		return
	}
	key := byte(int(setup.sessionKey) % 0xD9)
	c.keyIn = key
	c.keyOut = key
	c.log.Infof("[#%d] 会话密钥预设 0x%02X（0x01 应答 4 字节由该值反解，不搜索）", c.id, key)
}

// handleReady 处理 cmd=0x19（客户端准备就绪）。// 真实服务端的顺序：收到 0x19 之后才开始下发角色数据与场景初始化。
func handleReady(c *Conn, args []byte) {
	c.log.Infof("[#%d] 客户端就绪，开始下发角色数据与场景", c.id)

	c.loadPlayerState() // 必须先载入，0x1E 才会用上次的位置
	// 新号建角：0x19 带完整载荷时才走这里（老号只发 1 字节 `01`）。
	// 顺序不能动 —— 建角值必须盖在 loadPlayerState 之后、sendCharData 之前。
	if req, ok := parseBuildChar(args); ok {
		c.applyBuildChar(req)
	}
	// (0,0) 不是出生点而是地图角落，会落在房顶卡死；有出生点数据的图就地纠正。
	c.snapZeroPositionToBirthPoint()
	// 标记本连接已进入游戏；存档不再靠这个标志放行，而是各变更域自行落盘。
	c.mu.Lock()
	c.entered = true
	c.mu.Unlock()
	c.ensureAccountSave()
	c.sendCharData()
	// 精气神/内力：0x1E 里是模板值，存档里的真实值要用 0x7B 追一次（vitals.go）
	v := c.initVitals()
	if err := c.sendVitals(v); err != nil {
		c.log.Errorf("[#%d] 登录下发精气神 0x7B 失败: %v", c.id, err)
	}
	// 定时恢复（饱食度 → 精气神），见 regen.go
	c.startVitalsTick()
	// 游戏时间：客户端不自走，按官服每 75s 广播 0x33 推进面板时钟（见 gametime.go）
	c.startGameTimeTick()
	// 已学武学整表：0xAA（进阶 50 槽）+ 0x70（基本 15 槽）。
	// 不发这条，消点窗口右栏（等级/熟练度）登录后一直是空的，见 skillsync.go。
	c.sendSkillList()

	// 农夫等级/熟练度：本服 0x1E 的 17 项生活技能是战斗类，不含农夫，
	// 用两条 0x76 补发（见 farm.go）。没练过则不刷。
	c.sendFarmOnLogin()

	// 伐木/捕鱼/采矿等级熟练度：同农夫，0x1E 不含这三门，用 0x76 补发（见 gather.go）。
	c.sendCollectOnLogin()

	// 打铁等级熟练度：合成技能会涨打铁，同样要补发（见 synth.go）。
	c.sendSynthOnLogin()

	// 0x02 空载荷：客户端 handler 的循环立刻退出，等价于无操作
	if err := c.send(cmdEntityStat, nil); err != nil {
		c.log.Errorf("[#%d] 发 0x02 失败: %v", c.id, err)
		return
	}
	// 0x89 sub=1 + u32（实证样本 F4 44 09 89 01 49 B2 01 00 → u32 = 0x1B249）
	if err := c.send(cmdSceneMark, []byte{0x01, 0x49, 0xB2, 0x01, 0x00}); err != nil {
		c.log.Errorf("[#%d] 发 0x89 失败: %v", c.id, err)
		return
	}
	// 实证：F4 44 04 31（空参数）
	if err := c.send(cmdSceneOK, nil); err != nil {
		c.log.Errorf("[#%d] 发 0x31 失败: %v", c.id, err)
	}
	// 官服 17:49 登录抓包定案：S→C 0x31（场景就绪）后 32ms 连发两帧 48B 八项全量
	// + 一帧 24B 当前值（#86/#87/#88），客户端 C→S 0x31 回包还要晚 424ms。
	// 补发锚点必须是这里的服务端 0x31，不能是客户端回包（详见 vitals.go sendLoginVitalsBurst）。
	c.sendLoginVitalsBurst()
	// 实战/学点/杀气/金钱也要在登录时喂真实绝对值：客户端结算弹窗的「得到 X」
	// 是「新绝对值 − 登录时记住的旧值」，基准错了第一次击杀就弹天文数字
	// （用户实测「得到学点 44756」= 52768 − 模板基准 8012）。见 attrsend.go。
	c.sendLoginScoreBurst()
	// 门技面板（0x49/0x4A）不在 0x1E 模板里维护，重登必须靠 0x7B 补回，
	// 否则灵鹫宫「定性」等门派技能会显示 0/0。
	c.sendLoginDoorSkill()
	// 存档已有标记要同步给客户端：客户端本地标记重登即空，不发就会走付款分支
	// （paidMarkOf 只在账本侧拦扣钱，改不了客户端对话树）。见 sendLoginMarks。
	c.sendLoginMarks()
	// 登录免责声明：每次登录都通过 0x14 sub=03 系统讯息下发。
	c.sendLoginDisclaimer()
	// 角色 VIP 等级文本（私服演示，走 0x14 系统讯息）。
	// 官方客户端的 VIP 等级在实体 +0x323（由 S→C 0xA9 0x97 0x40 写入），
	// 本段演示文本不等于官服下发；见 docs/VIP功能.md。
	c.sendVipLoginStatus()
	// 0xA9 VIP 等级帧不能在此时发——客户端要等收到 S→C 0x08 落地帧
	// 才创建本地实体（entity+0x38），提前发会因为查不到实体而被丢弃。
	// 已改到 handleClientInit（客户端 0x31 初始化完成、落地序列之后）发送。
}

// VIP 状态由 Web 管理工具按角色设置，落在各自存档的属性域里；配置文件不再提供开关。
//
// 客户端等级字段是 1 字节，等级 6..8 才走官方紫钻光影分支（见 docs/VIP功能.md §1.2）。
// 这里只保存角色自己的开关与等级，不再有全局 [vip] / [vipdebug] 合并逻辑。
const (
	attrVipEnabled    = "vip.enabled"
	attrVipLevel      = "vip.level"
	attrVipSecretBook = "vip.secret_book"
)

type vipState struct {
	Enabled    bool `json:"enabled"`
	Level      int  `json:"level"`
	SecretBook bool `json:"secret_book"`
}

func normalizeVipLevel(level int) int {
	if level < 0 {
		return 0
	}
	if level > 255 {
		return 255
	}
	return level
}

func (s vipState) effectiveLevel() int {
	if !s.Enabled {
		return 0
	}
	return normalizeVipLevel(s.Level)
}

// readVipState 从存档读该角色的 VIP 状态；没有设置过就是关闭、等级 0。
func readVipState(account uint32) (vipState, error) {
	if setup.store == nil || account == 0 {
		return vipState{}, nil
	}
	p, ok, err := setup.store.Load(account)
	if err != nil {
		return vipState{}, err
	}
	if !ok || p == nil {
		return vipState{}, nil
	}
	return vipState{
		Enabled:    p.Attrs[attrVipEnabled] != 0,
		Level:      normalizeVipLevel(p.Attrs[attrVipLevel]),
		SecretBook: p.Attrs[attrVipSecretBook] != 0,
	}, nil
}

// writeVipState 只动 VIP 三个属性键，不碰其它存档域（走 UpsertKVs 既有入口）。
func writeVipState(account uint32, st vipState) error {
	if setup.store == nil {
		return fmt.Errorf("存档未初始化")
	}
	st.Level = normalizeVipLevel(st.Level)
	on := 0
	if st.Enabled {
		on = 1
	}
	book := 0
	if st.SecretBook {
		book = 1
	}
	return setup.store.UpsertKVs(account, []jystore.KVChange{
		{Kind: "attr", Key: attrVipEnabled, Val: on},
		{Kind: "attr", Key: attrVipLevel, Val: st.Level},
		{Kind: "attr", Key: attrVipSecretBook, Val: book},
	})
}

// loadVipState 在登录 0x01 应答之前载入，0x1E 的外号前缀与之后的等级帧都读它。
func (c *Conn) loadVipState() {
	st, err := readVipState(c.account)
	if err != nil {
		c.log.Errorf("[#%d] 读取角色 VIP 状态失败: %v", c.id, err)
	}
	c.mu.Lock()
	c.applyVipStateLocked(st)
	c.mu.Unlock()
	if st.Enabled {
		c.log.Infof("[#%d] 角色 VIP 已开启：等级 %d", c.id, st.effectiveLevel())
	}
}

// applyVipStateLocked 在 c.mu 内把新状态应用到会话；自动拾取回到该等级对应的初值。
// 正在游戏的玩家由 Web 管理工具改状态时也走这里，但不会重发 0x1E（中途重发会崩客户端）。
func (c *Conn) applyVipStateLocked(st vipState) {
	c.vipEnabled = st.Enabled
	c.vipLevel = normalizeVipLevel(st.Level)
	c.vipSecretBook = st.SecretBook
	c.vipAuto = cfg.AutoPickup || autoPickupByVIP(st.effectiveLevel())
	if c.evState != nil {
		on := 0
		if st.Enabled {
			on = 1
		}
		book := 0
		if st.SecretBook {
			book = 1
		}
		c.evState.Attrs[attrVipEnabled] = on
		c.evState.Attrs[attrVipLevel] = c.vipLevel
		c.evState.Attrs[attrVipSecretBook] = book
	}
}

func (c *Conn) vipState() vipState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return vipState{Enabled: c.vipEnabled, Level: c.vipLevel, SecretBook: c.vipSecretBook}
}

func (c *Conn) effectiveVipLevel() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return vipState{Enabled: c.vipEnabled, Level: c.vipLevel}.effectiveLevel()
}

// vipTitleBytes 按私服格式把 VIP 等级编进外号：`V<等级>Z<转身>-<原外号>`。
//
// 证据：至尊服 `窗口1程序集.ecode:2818` 在人物数据回馈时把外号改成这个前缀；
// 同一字段随后经 0x01 / 0x1E / 0x60 等包下发（`辅助.ecode` 的封包构造器）。
// 本服尚未实现转身次数，Z 后固定写 0，不伪造未定案字段。
//
// 官方客户端还有一条独立路径：实体 +0x323 由 0xA9 写入，等级 6..8 走紫钻光影
// 分支（`0x814495`）。两条路径一起发：0xA9 给面板/战斗辅助/光影，外号前缀给
// 按称号解析的客户端版本。外号槽只有 10 字节，超出部分按 Big5 双字节边界截掉。
func vipTitleBytes(title []byte, lv int) []byte {
	if lv <= 0 {
		return title
	}
	prefix := []byte(fmt.Sprintf("V%dZ0-", lv))
	if len(prefix) >= jyproto.CharTitleDataLen {
		return title
	}
	out := make([]byte, 0, jyproto.CharTitleDataLen)
	out = append(out, prefix...)
	room := jyproto.CharTitleDataLen - len(prefix)
	if len(title) > room {
		room -= room % 2 // Big5 是双字节，不能切半个字
		if room > 0 {
			out = append(out, title[:room]...)
		}
		return out
	}
	return append(out, title...)
}

// loginDisclaimerText 是登录时下发的免责声明（来源简体，发出前由
// SanitizeForBig5 转繁体 Big5；文本里的 '*' 等非 Big5 字符不得出现）。
const loginDisclaimerText = "本单机服务端内容仅用于个人技术学习、研究交流，完全免费，不以任何形式收费。禁止私自转卖、收费运营、公开架设、传播分发以及任何商业用途。游戏相关知识产权归原著作权人所有。若违规转卖或商用，由此产生的一切法律风险与后果，均由使用者自行承担。"

// sendLoginDisclaimer 在登录收尾把免责声明作为系统讯息（0x14 sub=03）下发。
func (c *Conn) sendLoginDisclaimer() {
	c.sendSysMsg(loginDisclaimerText)
}

// sendVipLoginStatus 在登录收尾发 VIP 等级文本（0x14 sub=03，左边聊天栏）。
//
// 证据：私服源码字符串「VIP等級﹕{n}級﹗」。官方客户端的 VIP 等级字段是
// 实体 +0x323（S→C 0xA9 0x97 0x40 写入），与这条聊天文本独立。
// 赞助/储值点数原来的全局配置已移除，不再拼进登录文本。
func (c *Conn) sendVipLoginStatus() {
	level := c.effectiveVipLevel()
	if level <= 0 {
		return
	}
	c.sendSysMsg(fmt.Sprintf("VIP等級﹕%d級﹗", level))
	c.log.Infof("[#%d] 角色 VIP 已生效：等级 %d", c.id, level)
}

// buildVipLevelPayload 构造官服 VIP 等级帧的 0xA9 载荷：
// 97 40 + 8 字节 ASCII 帐号（右对齐、空格补齐）+ 1 字节等级。
//
// 依据（2026-12-18 官方客户端反汇编）：
//   - S→C 0xA9 → FUN_00622ce8 → FUN_00654f34；case 0x97 再读 1 字节子项，
//     子项 0x40 从缓冲区读 8 字节 ASCII、atoi 得账号，用 FUN_0075ed80 按实体
//     +0x38（归属账号）查找，命中后写 entity+0x323 = 下一个字节（VIP 等级）。
//   - 官方抓包真帧 0xA9 载荷 `97 40 20 20 32 36 35 36 32 35 00` 与该结构逐字节一致
//     （8 字节 `"  265625"` + 等级 0）。
//   - 战斗辅助门槛：CMP byte ptr [entity+0x323], 2 → 需 >= 2（白金）。
func buildVipLevelPayload(account uint32, level byte) []byte {
	id := fmt.Sprintf("%8d", account)
	if len(id) > 8 {
		id = id[len(id)-8:]
	}
	p := make([]byte, 0, 11)
	p = append(p, 0x97, 0x40)
	p = append(p, id...)
	p = append(p, level)
	return p
}

// sendVipLevelFrame 发一条官方同构的 0xA9 / 0x97 / 0x40 帧，把客户端本地实体的
// VIP 等级字节（entity+0x323）设成指定等级。等级 0 用于在 Web 端关闭 VIP 时清掉
// 在线实体的等级；登录时只在等级 >0 才发，没开 VIP 的角色保持原版行为。
func (c *Conn) sendVipLevelFrame(level int) error {
	level = normalizeVipLevel(level)
	payload := buildVipLevelPayload(c.account, byte(level))
	if err := c.send(0xA9, payload); err != nil {
		c.log.Errorf("[#%d] 0xA9 VIP 等级帧发送失败: %v", c.id, err)
		return err
	}
	c.log.Infof("[#%d] 0xA9 VIP 等级帧 account=%d level=%d payload=%s",
		c.id, c.account, level, jyproto.Hex(payload))
	return nil
}

// sendCurrentVipLevelFrame 在客户端落地后按角色当前等级发等级帧。
func (c *Conn) sendCurrentVipLevelFrame() {
	level := c.effectiveVipLevel()
	if level <= 0 {
		return
	}
	_ = c.sendVipLevelFrame(level)
}

// sendLoginFail 回「登录校验不符」（`00 00`）。
//
// 成功路径不走这里：0x01 应答分新号/老号两种，由 newchar.go 的两个构造器生成。
func (c *Conn) sendLoginFail() {
	if err := c.send(jyproto.CmdLogin, setup.replyFail); err != nil {
		c.log.Errorf("[#%d] 回登录响应失败: %v", c.id, err)
	}
}

// handleClientInit 处理 C->S 0x31：客户端场景初始化完成。
//
// 实测 payload：命令字 + 长度 + 内网地址文本 + Big5 服务器名。
// 关键是**它比 0x19 晚约 0.9 秒**，是"客户端真的能显示了"的信号。
func handleClientInit(c *Conn, args []byte) {
	ip := ""
	if len(args) >= 2 {
		n := int(args[1])
		if 2+n <= len(args) {
			ip = string(args[2 : 2+n])
		}
	}
	c.log.Infof("[#%d] 客户端初始化完成 ip=%q", c.id, ip)

	// 强制落点：客户端有时不采纳 0x1E 里的坐标（用本地缓存的旧位置），
	// 登录流程走完后再用 0x08 明确告诉它"你在哪"。
	c.mu.Lock()
	mp, px, py := c.lastMap, c.lastX, c.lastY
	c.mu.Unlock()
	if mp != 0 {
		c.sendSceneEntry(mp, px, py, 0x01)
	} else {
		// 存档没加载出来 → 客户端会停在本地缓存的 (0,0) 空地图上。
		c.log.Errorf("[#%d] 警告：存档位置是 0（未加载？），无法强制落点", c.id)
	}

	// 灯笼装备表登录回填（文档 51 §1.6）：0x19 下发的 0x1E 已经解析完、
	// 客户端真的能显示了，此刻用 0x6E 逐槽补发存档里的装备，重登才保持勾选。
	// 真服是把 16 槽塞在 0x1E 里，但那是 1965 字节布局，Go 服 1413 模板不能套。
	c.sendEquipSlotsOnLogin()
	// 登录自愈：装备槽里的物品若已被删（账本没有），先清槽再回填，
	// 否则重登会显示「背包没有、装备栏还穿着」的幽灵装备。
	c.pruneStaleEquippedItems()
	// 物品装备 8 槽：真服在 0x1E 里带，Go 服模板无可靠槽位，用 0x17 逐槽补发。
	c.sendItemEquipOnLogin()
	// 官服登录 20:45:39 #91 在装备回填后发一帧 0x7B（1F/2F/30/24），
	// 2F/30 带上装备后的功防。没这帧，客户端装备界面只认 0x1E 模板里的 0。
	sendEquipAttrRefreshNow(c)

	// 背包物品已在 sendCharData 的 0x1E 物品区里按来源构造好：
	// 新号用模板（建角时已 seed 进存档），老号用存档。这里不再 0x77 补发，
	// 否则同一件物品会被写两次，客户端背包出现数量翻倍。
	// sendBackpackOnLogin 保留为兜底工具，不再在登录路径调用。

	// 标记：50505 已由登录 0x1E 物品区承载（sendCharData 内 patchCharDataMarks），
	// 官服 18:10 重登真帧只有那一次 0x1E，没有额外补发。
	// 其余标记走 0x14 sub=08「得到標記﹕<名>」补发一次——Go 服自定义行为：
	// 每次得到标记都通知玩家，重登时把存档里已有的标记重新提示一遍。
	c.sendLoginMarks()

	// 精气神补发不在这里：官服 17:49 抓包证明锚点是服务端 S→C 0x31（#55），
	// 客户端 C→S 0x31 回包（#219）还要晚 424ms。补发已移到 handleReady 的 0x31 之后。

	// 成绩四项（实战/学点/杀气/金钱）在这里**再推一次**。
	// 客户端的战斗结算弹窗「得到學點」= 它自己的字段 − 弹窗创建时的快照，
	// 而这个字段在登录早期可能被客户端的本地缓存覆盖（实测出现过 8012 这种
	// 服务端从未下发过的旧值）。等客户端回报"初始化完成"再推一次绝对值，
	// 才能保证之后第一次击杀的差值等于本次真实增量。
	c.sendLoginScoreBurst()
	c.sendLoginDoorSkill()

	// 此时服务端已下发 0x89(02)/0x08 落地序列，客户端本地实体
	// （entity+0x38 = 账号）已建立，再发 0xA9 sub=0x97 sub2=0x40 才能命中。
	c.sendCurrentVipLevelFrame()
}

// buildCharPayload 用当前客户端的 1413 字节新布局构造 0x1E 载荷。
//
// 载荷偏移 1 的游戏时间计数器每次按真实墙钟重算：客户端从 0x1E 读到初值后
// 自己按 75s/刻 推进，所以重登会拿到本该走到的值而不会停在模板里那一刻。
//
// 所有字段都按「距包尾」定位（见 jyproto/chardata_patch.go）：
// 金钱在 len-778（1413 → 0x27B），名字/称号/坐标在 len-907/890/873。
// 绝不能退回 NewCharData()+BuildCharData()：那条路用的是旧 1199 字节模板，
// 字段整体错位 0x155，客户端会把钱显示成 0、名字显示成乱码。
func buildCharPayload(name, title []byte, mapID, x, y uint16, money int64) ([]byte, error) {
	gt := currentGameTimeCounter()
	p := jyproto.CharPatch{GameTime: &gt}
	if len(name) > 0 {
		p.Name = append([]byte(nil), name...)
	}
	if len(title) > 0 {
		p.Title = append([]byte(nil), title...)
	}
	if mapID != 0 {
		mp, px, py := uint32(mapID), uint32(x), uint32(y)
		p.Map, p.X, p.Y = &mp, &px, &py
	}
	if money >= 0 {
		mv := uint32(money)
		p.Money = &mv
	}
	return jyproto.PatchCharData(jyproto.CharTemplateNew(), p)
}

// sendCharData 构造并下发 cmd=0x1E 角色数据包
//
// 【2026-12-07 修正】金钱改读存档账本（旧实现恒用 setup.money 默认值 100000，
// 登录后客户端金钱显示 100000 而存档是 100100），学点/实战/杀气/名声/历练
// 也按存档写进 0x1E —— 与私服登录包拼接串一致，见下方注释。
func (c *Conn) sendCharData() {
	c.mu.Lock()
	name, title := c.charName, c.charTitle
	mapID, x, y := c.lastMap, c.lastX, c.lastY
	st := c.evState
	money := setup.money
	if st != nil {
		if v, ok := st.Attrs["金钱"]; ok {
			money = int64(v)
		}
	}
	c.mu.Unlock()

	title = vipTitleBytes(title, c.effectiveVipLevel()) // 外号槽定宽 10B；存档里的 charTitle 不变
	payload, err := buildCharPayload(name, title, mapID, x, y, money)
	if err != nil {
		c.log.Errorf("[#%d] 构造角色数据失败: %v", c.id, err)
		return
	}
	// 学点/实战/杀气/名声/历练按存档绝对值写进 0x1E —— 私服就是这么做的
	// （`窗口1程序集.ecode:3330` 的拼接串里 xuedian16 / shizhan16 / shaqi16 / mingsheng16
	// 全是登录包字段），这也是它结算弹窗不会弹天文数字的原因：客户端登录时
	// 拿到的就是真值，结算时「当前 − 快照」自然等于本次增量。
	// 距尾偏移与宽度见 attrsend.go attrSlots 的注释（逐字节核对过）。
	if st != nil {
		attrPatch := map[string]int{}
		for _, k := range []string{"实战经验", attrStudyPoints, "杀气", "名声", "历练"} {
			if v, ok := st.Attrs[k]; ok {
				attrPatch[k] = v
			}
		}
		// 七维：建角资质（账本）+ 装备增减 + 基本功每 10 级成长，登录时写有效值。
		for _, k := range jyproto.AttrNames {
			if _, ok := st.Attrs[k]; ok {
				attrPatch[k] = effectiveAttr(st, k)
			}
		}
		// 装备界面的「功/防」读 0x1E 里的武器强度/防具强度。私服登录包也是
		// 直接写「总共武器强度 / 总共防具强度」（窗口1程序集.ecode:3132/3136）。
		// 不写这两处，带装备重登后功防面板一直是 0，直到下次穿脱才被 0x7B 刷新。
		if v, ok := st.Attrs[attrTotalWeaponStrength]; ok {
			attrPatch["武器强度"] = v
		}
		if v, ok := st.Attrs[attrTotalArmorStrength]; ok {
			attrPatch["防具强度"] = v
		}
		// 最大负重 = 60 + 5 × 有效臂力（官服规则 1 臂力=5 负重，见 attr_growth.go）。
		attrPatch["最大负重"] = effectiveMaxLoad(st)
		// 外观：头像/造型/生日/性别，同样是建角时存下来的。
		// 不写这一段，客户端就按模板默认值显示成男角色（2026-12-08 实测问题）。
		for _, k := range appearanceAttrKeys {
			if v, ok := st.Attrs[k]; ok {
				attrPatch[k] = v
			}
		}
		// 门派/师承：加入门派事件写入 school/master 后（如灵鹫宫 5101/55），
		// 必须随 0x1E 下发，角色面板的门派/师承栏才会显示真实值。
		// 这是重登级别的下发——0x1E 是登录期一次性帧，中途不能重发（会崩客户端），
		// 所以当场不刷面板，重登后正确。与武馆拜师标记 50505 的对话树翻转无关。
		for _, k := range []string{"门派", "师承"} {
			if v, ok := st.Attrs[k]; ok {
				attrPatch[k] = v
			}
		}
		if len(attrPatch) > 0 {
			if patched, err := patchCharAttrs(payload, attrPatch); err != nil {
				c.log.Errorf("[#%d] 0x1E 写入属性失败: %v", c.id, err)
			} else {
				payload = patched
				c.log.Debugf("[#%d] 0x1E 写入属性：%s", c.id, describeAttrs(attrPatch))
			}
		}
	}
	// 0x1E 物品区按账号来源构造：新号用模板（首次背包），老号用存档。
	// 模板只在建角那一刻被读一次并 seed 进存档（applyBuildChar），之后不再参与。
	// 老号把存档物品直接写进 0x1E，客户端当场就拿到正确背包，
	// 不再需要 0x31 之后的 0x77 逐件补发（那条路径会造成重复叠加）。
	if patched, err := patchCharDataBackpack(payload, st, c.newAccount); err != nil {
		c.log.Errorf("[#%d] 0x1E 构造物品区失败: %v", c.id, err)
	} else {
		payload = patched
	}
	// 重登时把存档里已有的标记补进 0x1E 物品区（文档72 §35）。
	// 官服 18:10 重登真帧：50505 在 1493 字节包的 0x214 槽；Go 1413 模板物品区起点
	// 同为 0x7，用按槽扫描找空槽写入，兼容两种长度。
	// 官服模板物品区是写满的（1413 样本 90/90），所以这里是「插记录 + 加条数」，
	// 载荷会变长 5 字节/条；其后所有字段都是距尾定位，插入安全。
	if patched, n, err := patchCharDataMarks(payload, st); err != nil {
		c.log.Errorf("[#%d] 0x1E 写入标记失败: %v", c.id, err)
	} else {
		payload = patched
		if n > 0 {
			c.log.Infof("[#%d] 0x1E 物品区插入 %d 个存档标记（重登后客户端据此翻对话树，文档72 §35）", c.id, n)
		}
	}
	// 装备区：私服 0x1E 里本来就带这段，客户端装备栏吃它。
	// 不写的话重登后「纸娃娃穿着、装备栏空着」，见 equipment.go 的 patchCharDataItemEquip。
	// 必须放在标记之后——标记会撑长物品区，装备区起点随之后移。
	if n, err := patchCharDataItemEquip(payload, st); err != nil {
		c.log.Errorf("[#%d] 0x1E 写入装备区失败: %v", c.id, err)
	} else if n > 0 {
		c.log.Debugf("[#%d] 0x1E 装备区写入 %d 件物品装备", c.id, n)
	}
	// 交易之道（生活技能第 17 组）：私服登录包末尾也带这一组，
	// 不写的话客户端只显示模板里的 0，卖 NPC 涨的熟练度要重登也看不见。
	// 偏移按「当前包长 − 1413 模板长」动态补，兼容标记插入导致的前移。
	if patched, err := patchCharDataTradeSkill(payload, st); err != nil {
		c.log.Errorf("[#%d] 0x1E 写入交易之道失败: %v", c.id, err)
	} else {
		payload = patched
	}
	// 读书识字（基本状态第 16 组，len-562）：客户端固定「讀書識字」行读的是
	// 角色 +0x5E/+0x160，不走 0xAA 进阶表；不写则重登后等级/熟练度显示 0。
	if patched, err := patchCharDataReadSkill(payload, st); err != nil {
		c.log.Errorf("[#%d] 0x1E 写入读书识字失败: %v", c.id, err)
	} else {
		payload = patched
	}
	if err := c.send(cmdCharData, payload); err != nil {
		c.log.Errorf("[#%d] 发角色数据失败: %v", c.id, err)
		return
	}
	c.log.Debugf("[#%d] 已下发角色数据：模板=%d字节 名称=%s 称号=%s 地图=%d 坐标=(%d,%d) 钱=%d（偏移0x27B）",
		c.id, len(payload), dispStr(string(name)), dispStr(string(title)), mapID, x, y, money)
}

// dispStr 显示字符串：全是可打印 ASCII 就直接显示，否则（Big5 等）显示十六进制
func dispStr(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7E {
			return "0x" + strings.ToUpper(hex.EncodeToString([]byte(s)))
		}
	}
	return `"` + s + `"`
}

// handlePasswd 处理 cmd=0x58（改密请求）。
//
// 实证：客户端提交改密后会再发一个 0x14（账号/密码信息），
// 官服对这条交互的应答是两个 0x16：
//
//	F4 44 05 16 02
//	F4 44 05 16 01
//
// 我们照抄。参数（新密码）本身不校验，单机版随便填。
func handlePasswd(c *Conn, args []byte) {
	if err := c.send(cmdAck16, []byte{0x02}); err != nil {
		c.log.Errorf("[#%d] 回 0x16 失败: %v", c.id, err)
	}
}

// handleAccount 处理 cmd=0x14（账号/密码信息，改密流程的第二步）。
// 官方时序：收到 0x14 后回第二个 0x16(01)。
func handleAccount(c *Conn, args []byte) {
	if err := c.send(cmdAck16, []byte{0x01}); err != nil {
		c.log.Errorf("[#%d] 回 0x16 失败: %v", c.id, err)
		return
	}
	c.log.Infof("[#%d] 改密流程完成", c.id)
}

// handleInfo20 处理 cmd=0x20（客户端信息上报）。
// 实证：官服回一个 0x25，参数 00。
func handleInfo20(c *Conn, args []byte) {
	if err := c.send(cmdAck25, []byte{0x00}); err != nil {
		c.log.Errorf("[#%d] 回 0x25 失败: %v", c.id, err)
	}
}

// handleDialogDone72 处理 C→S 0x72（0 字节）—— 客户端关掉对话/界面。**空操作**。
//
// 私服对照（2026-12-08 查证，`窗口1程序集.ecode:880`）：
//
//	.判断 (分割封包[4] == “74” || “18” || “2A” || “24” || “72”)
//	    目前未知 ()          ' = _Lib0Cmd13()，返回 HR_OK 的空操作
//
// 私服把 0x72 和 0x74/0x18/0x2A/0x24 归成一组直接丢弃，不回任何帧，
// 也没有对话游标状态。本服与之一致。
//
// 历史：这里曾经回一条 2 字节 0x7D（N=0）让客户端对话游标 +1
// （机制见 FUN_00688a90 反编译，逆向分析-27）。但那条路的前提是服务端下发
// 「纯对话包」——本服 `sendDialogID` 零调用点、每页都发带选项的完整页
// （`sendPage7D`），客户端根本不走游标分支，所以回包永远用不上；
// 反而在玩家关背包/物品栏时因为残留状态误发一条 0x7D。已删除。
//
// 保留注册只为让这个包被认成「已知命令」，不再打「未实现 cmd=0x72」日志。
func handleDialogDone72(c *Conn, args []byte) {}

// handleUI24 处理 C→S 0x24 —— 界面开关。
//
// 实测两种载荷：
//
//	05 01  打开对话框（点 NPC 后）
//	05 02  关闭对话框
//
// 关键：客户端关掉对话框后 **约 20ms** 会自作主张再发一次 0x6B（指向别的 NPC），
// 造成"关一次菜单连带点一次 NPC"的连锁。这里记下关闭时刻，
// 让 handleClick6B 把紧随其后的那次点击吃掉。
func handleUI24(c *Conn, args []byte) {
	// 设置窗口「储存」发的是 26 字节 `(槽位,开关)×13`，与 2 字节对话框开关
	// 共用命令字 0x24。原来这里直接 return，导致 VIP 光影重新打开后客户端
	// 刷不出表现；整表逻辑见 uiflags.go。
	if len(args) >= uiFlagsMinLen {
		c.handleUIFlags24(args)
		return
	}
	if len(args) != 2 || args[0] != 0x05 {
		return
	}
	switch args[1] {
	case 0x01:
		c.sendAck82(0x00)
	case 0x02:
		c.mu.Lock()
		c.uiCloseAt = time.Now()
		c.mu.Unlock()
		c.sendAck82(0x09)
		// 注意（2026-11-28 定案）：**关框不等于选择**。
		// 玩家选某一项时客户端会先发 05 02（关窗）再发一条 0x6B（选择），
		// 下一页由 handleClick6B 按 0x6B 的 @6 回，不在这里抢发。
	}
}

// sendAck82 回 0x82 —— 官服在「打开/关闭对话框」后约 110ms 必发的一条 6 字节包。
//
// 依据（learn6.pcapng）：
//
//	54.157 C>S 0x24 05 01 → 54.263 S>C 0x82 <账号4B> 00 00 00
//	54.043 C>S 0x6B      → 54.153 S>C 0x82 <账号4B> 09 00（随后才是 0x7D）
//	58.797 C>S 0x24 05 02 → 58.910 S>C 0x82 <账号4B> 09 00
//
// 前 4 字节是**账号 jyid**：官服与私服 D0 抓包都等于当次登录账号（2026-11-26 实测）。
// 所以这里固定用当前连接的账号；账号未知（尚未登录）时发 0。
func (c *Conn) sendAck82(flag uint16) {
	p := make([]byte, 6)
	c.mu.Lock()
	e := c.account
	c.mu.Unlock()
	p[0], p[1], p[2], p[3] = byte(e), byte(e>>8), byte(e>>16), byte(e>>24)
	p[4], p[5] = byte(flag), byte(flag>>8)
	if err := c.send(cmdAck82, p); err != nil {
		c.log.Errorf("[#%d] 发 0x82 失败: %v", c.id, err)
	}
}

// sendPage 发「带选项的对话页」0x7D [id][opt...]。
func (c *Conn) sendPage(id uint16, opts []uint16, tag string) {
	pkt := []byte{byte(id), byte(id >> 8)}
	for _, o := range opts {
		pkt = append(pkt, byte(o), byte(o>>8))
	}
	if err := c.send(cmdMenuAck7D, pkt); err != nil {
		c.log.Errorf("[#%d] 发页面 id=%d 失败: %v", c.id, id, err)
		return
	}
	c.log.Infof("[#%d] 发对话页 0x7D（%s，id=%d，选项=%v）", c.id, tag, id, opts)
}

// sendDialogID 发「纯对话包」0x7D [id]（只有 2 字节，N=0）——
// 客户端会播该 id 对应的台词（N==0 分支），不发菜单。
func (c *Conn) sendDialogID(id uint16, tag string) {
	pkt := []byte{byte(id), byte(id >> 8)}
	if err := c.send(cmdMenuAck7D, pkt); err != nil {
		c.log.Errorf("[#%d] 发对话 id=%d 失败: %v", c.id, id, err)
		return
	}
	c.log.Infof("[#%d] 发对话 0x7D（%s，id=%d，无选项）", c.id, tag, id)
}

// sendSysMsg 发一条系统讯息到左边中间聊天栏（0x14 sub=03，客户端显示「系统讯息：…」），
// 自动做 Big5 规范化。⚠️ 要发左上角滚动提示请用 sendSysText（0x1A），别混。
func (c *Conn) sendSysMsg(text string) {
	_ = c.sendPossessionChange(jyproto.DialogSubSystem, text)
}

// sendItemGainMsg 给玩家一条「获得 <名字> ×N」到账提示，走 0x14 副通道，
// 与 Web 派发（giveWebItem）口径一致。
//
// 2026-12-09 用户定案：玩家获得物品时像 Web 端那样发讯息。查名范围同 Web——
// 装备/药品/宝盒三表；查不到就用 itemID 当名字兜底，后续在配置表补物品信息即可显示真名。
// 与「事件流程文本」（验证/扣钱等叙述，用户已要求只记日志不发玩家）是两回事，别混。
func (c *Conn) sendItemGainMsg(itemID uint16, count int) {
	c.sendSysMsg(fmt.Sprintf("获得 %s ×%d", webItemName(uint32(itemID)), count))
}

// webItemName 查物品展示名：装备/药品/宝盒三表，查不到用 ID 兜底。
// 供到账提示与 Web 物品栏共用，保证两处显示的口径一致。
func webItemName(itemID uint32) string {
	if it, ok := webItemByID(itemID); ok && it.Name != "" {
		return it.Name
	}
	return strconv.FormatUint(uint64(itemID), 10)
}

// sendMarkLoss 把「失去標記﹕<标记名> 」写进 0x14 sub=08 通道（持有物变更）。
//
// 与 sendMarkGain 成对：客户端把标记写进本地列表来决定对话树走哪一枝，
// 只有「得到」没有「失去」会让交完任务的玩家卡在旧分支（新手点点明走不到下一环）。
// 私服对应逻辑在 事件程序.ecode:488-500（标记负数分支发 0x6B + 失去标记通知）。
func (c *Conn) sendMarkLoss(markID uint32) {
	// 用 0x77 物品承载的标记，失去时应走 0x6B 删物品；本服目前没有这类标记的删除帧，
	// 先跳过，避免发一条客户端不解析的文本。
	if markAsItemID(markID) != 0 {
		return
	}
	if setup.tables == nil || setup.tables.Marks == nil {
		return
	}
	m := setup.tables.Marks[markID]
	if m == nil || m.Name == "" {
		c.log.Debugf("[#%d] 标记 %d 在标记表里无名字，跳过 0x14 失去同步", c.id, markID)
		return
	}
	if err := c.sendPossessionChange(jyproto.DialogSubItemChange, "失去標記﹕"+m.Name); err != nil {
		c.log.Errorf("[#%d] 标记 %d 失去同步失败: %v", c.id, markID, err)
	}
}

// sendMarkGain 把「得到標記﹕<标记名> 」写进 0x14 sub=08 通道（持有物变更）。
//
// 私服新号首次付费真帧（2026-12-05 14:21:32，map=0x051F 页6）：
//
//	14 08 b1 6f a8 ec bc d0 b0 4f a1 52 a6 e8 ae 4c aa 5a c0 5d bc d0 b0 4f 20
//	=「得到標記﹕西夏武館標記 」（标记表里名字自带尾空格）。
//
// 客户端收到后把标记写进本地，对话树翻到已付费分支，之后不再发付款页 0x6B。
//
// 证据：L3 私服真帧；用户总结「0x14 是玩家物品改变，标记也是一种物品」。
// 之前以为 0x14 不传标记，是因为抓的都是已付费账号——标记早就在客户端本地，
// 服务端自然不会重发；只有新号首次写入时才看得到这条帧。
func (c *Conn) sendMarkGain(markID uint32) {
	// 50505 已由 0x77 物品入包承载（文档72 §34）。官服付款真帧只有 0x77，
	// 没有配套的「得到標記」文本；再发 0x14 反而与官服不符。
	if markAsItemID(markID) != 0 {
		return
	}
	if setup.tables == nil || setup.tables.Marks == nil {
		return
	}
	m := setup.tables.Marks[markID]
	if m == nil || m.Name == "" {
		c.log.Debugf("[#%d] 标记 %d 在标记表里无名字，跳过 0x14 同步", c.id, markID)
		return
	}
	if err := c.sendPossessionChange(jyproto.DialogSubItemChange, "得到標記﹕"+m.Name); err != nil {
		c.log.Errorf("[#%d] 标记 %d 同步失败: %v", c.id, markID, err)
	}
}

// sendLoginMarks 登录时把服务端存档里**已有**的标记同步给客户端。
//
// 为什么需要：客户端的本地标记只在会话内有效，重登即空；而我们的服务端存档
// 保留了标记。登录流程原本不发标记，于是「存档已付费、客户端却没标记」的账号
// 会继续走付款对话树——即使 paidMarkOf 已在账本侧拦住重复扣钱（2026-12-05
// 15:46 实测：日志显示跳过收费，界面仍弹出 300 两付款页）。
//
// 帧格式复用 sendMarkGain 的 0x14 sub=08「得到標記﹕<名> 」。
//
// 这是 Go 服自定义行为：每次得到标记都通知玩家，重登时把存档里已有的标记
// 重新提示一遍。官服已付费账号登录的 L1 抓包里没有这类帧（客户端本地已有），
// 因此不宣称与官服逐字节同构，只保证「接得住客户端」。
//
// 排序只为日志/测试确定性，协议不要求顺序。
func (c *Conn) sendLoginMarks() {
	if c.evState == nil {
		return
	}
	ids := make([]uint32, 0, len(c.evState.Marks))
	for id, v := range c.evState.Marks {
		if v != 0 {
			ids = append(ids, uint32(id))
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		c.sendMarkGain(id)
	}
	if len(ids) > 0 {
		c.log.Debugf("[#%d] 登录标记同步：遍历 %d 个已有标记（0x14 sub=08；无名字的表项会跳过）", c.id, len(ids))
	}
}

// curMoney / spendMoney：服务端自己记的金钱账。
//
// 为什么不直接用 evState.Attrs["金钱"]：那个 map 会被存档持久化，
// 上一次运行被事件扣成负数后会被读回来，导致"客户端显示 100000、服务端认为欠钱"。
// 这里以登录时下发的 0x1E 金钱（moneyDefault）为唯一基准。
func (c *Conn) curMoney() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.moneyInit {
		c.moneyNow = int(setup.money)
		c.moneyInit = true
	}
	return c.moneyNow
}

func (c *Conn) spendMoney(n int) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.moneyInit {
		c.moneyNow = int(setup.money)
		c.moneyInit = true
	}
	c.moneyNow -= n
	return c.moneyNow
}

// adoptSavedMoneyLocked 用存档里的金钱初始化服务端账（**调用方必须已持 c.mu**）。
//
// 2026-12-09 改：旧实现每次登录都从 moneyDefault 重来，商店买完东西扣掉的银子
// 重登就回来了，等于买东西不要钱。现在以存档为准，但仍保留当初唯一的顾虑 ——
// 历史上有过被事件扣成负数的脏值，这种直接不采纳，留给 moneyDefault 兜底。
func (c *Conn) adoptSavedMoneyLocked() {
	if c.evState == nil {
		return
	}
	v, ok := c.evState.Attrs["金钱"]
	if !ok || v < 0 {
		return
	}
	c.moneyNow = v
	c.moneyInit = true
}
