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
	cmdBoundary6F = 0x6F // 实测：客户端「走到地图边界换图」——u32 ?, u16 地图, u16 x, u16 y（与 0x5D 同类，另一种触发）
	cmdSetPos08   = 0x08 // 实测：服务端回「设置角色地图/坐标」——u16 地图, u16 x, u16 y, u8 标志
	cmdMenuAck7D  = 0x7D // 实测：点功能性 NPC 的菜单回执——回显 0x6B 的 @6 与 @21
	cmdEnter08    = 0x08 // 实测：客户端「请求落地/进入地图」——u32 ?, u16 地图, u16 x, u16 y, u8 flag
	cmdShop09     = 0x09 // 实测：请求商品列表；S→C 用同号回 u8 0 + N×(u32 id, u32 价)
	cmdLearn5E    = 0x5E // 实测+私服反编译：消点（师傅 u16, 武功 u16, 投入点数 u16, …）
	cmdAck82      = 0x82 // 官服在「打开/关闭对话框」后约 110ms 必回：u32 常量 + u16 状态（0=开 / 9=关）
	cmdBuy0A      = 0x0A // 实测：购买——u32 物品id, u32 数量；S→C 回 u8 状态 + u32 id + u32 0
	cmdUseItem0B  = 0x0B // 候选：使用物品（S→C 0x0B 有独立 handler，C→S 同号也挂上）
	cmdUseItem0C  = 0x0C // 候选：使用物品（文档 11：0x0C 只有 C→S 方向）
	cmdUseItem0E  = 0x0E // 候选：使用物品（同上）
	cmdReply88    = 0x88 // 实测：点实体后服务端唯一的响应（6 字节，无文本）
)

// markJingchengWuguan 是京城武馆 300 两拜师费写入的标记（事件 2824/3）。
// 与 main.go 里历史常量 markAdmitted(50564) 不同：50505 才是用户存档里实际持有的那个。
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
		c.log.Printf("[#%d] 移动报点 0x06 太短（%d 字节）", c.id, len(args))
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
		return b.String()
	}
	if res == nil || len(res.Applied) == 0 {
		b.WriteString("无事发生")
	} else {
		b.WriteString(strings.Join(res.Applied, "、"))
	}
	if len(res.Unknown) > 0 {
		b.WriteString("（未识别：" + strings.Join(res.Unknown, "、") + "）")
	}
	return b.String()
}

// runEvent 查 (地图, 事件id) 对应的事件并**执行**它，再把结果回给客户端。
func (c *Conn) runEvent(ent uint32) { c.runEventOn(eventMapDefault, ent) }

// buildSkill70 构造 S→C 0x70 武学面板更新包（12 字节）。
//
// 客户端 handler FUN_0067a600 的读法（已反编译坐实）：
//
//	u16 @0 → 全局 DAT+0x52（含义待定，先填技能 id，实测不对再改）
//	u16 @2 → 全局 DAT+0x4a（含义待定，先填 0）
//	u16 @4 → 技能 id（8001~8015=基本技能，其它=进阶表 50 项×9 字节）
//	u16 @6 → 等级
//	u32 @8 → 熟练度
//
// 技能 id 与 `武学系数.csv` 的 ID 一致（师傅.csv 的「武功代码」就是它）。
func buildSkill70(skillID uint16, level uint16, exp uint32) []byte {
	a, b := skillID, uint16(0)
	p := make([]byte, 12)
	p[0], p[1] = byte(a), byte(a>>8)
	p[2], p[3] = byte(b), byte(b>>8)
	p[4], p[5] = byte(skillID), byte(skillID>>8)
	p[6], p[7] = byte(level), byte(level>>8)
	p[8] = byte(exp)
	p[9] = byte(exp >> 8)
	p[10] = byte(exp >> 16)
	p[11] = byte(exp >> 24)
	return p
}

// registerMasterSkills 把师傅教的武功「注册」进角色技能表，返回技能名列表。
//
// D0 实测（2026-11-26）：Skills 存的是角色实际等级（少林长拳 3 级、少林身法 39 级），
// 师傅.csv 的 Level 是该师傅能教的**上限**，不是初始等级。
// 旧代码直接 `Skills[skill] = sk.Level` 会把新武功设成 100 级，
// 于是 handleLearn5E 立刻判「已达上限」，永远消不了点。
// 因此：已有存档等级必须保留，新武功从 0 起步；上限由 handleLearn5E
// 从 setup.masterSkills 的 Level 独立校验。
func registerMasterSkills(st *jyevents.State, skills []masterSkill) []string {
	names := make([]string, 0, len(skills))
	if st == nil {
		return names
	}
	if st.Skills == nil {
		st.Skills = make(map[int]int)
	}
	for _, sk := range skills {
		if _, exists := st.Skills[int(sk.SkillCode)]; !exists {
			st.Skills[int(sk.SkillCode)] = 0
		}
		names = append(names, sk.SkillName)
	}
	return names
}

// learnFromMaster 处理「向师傅学武」：把该师傅在 师傅.csv 里的武功记进事件状态
// （存档会持久化），发一条系统讯息，并用 0x70 把武学面板写进客户端。
func (c *Conn) learnFromMaster(m *master) {
	if m == nil {
		return
	}
	skills := setup.masterSkills[m.ItemID]
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	// 金钱必须以「下发给客户端的 0x1E 里那个值」为准，否则两边不一致：
	// 事件引擎从 0 开始被扣成负数，而客户端面板显示 100000。
	if setup.money >= 0 {
		c.evState.Attrs["金钱"] = int(setup.money)
	}
	names := registerMasterSkills(c.evState, skills)
	if len(skills) == 0 {
		key := int(m.ItemID)
		if key == 0 {
			key = int(m.EventID)
		}
		c.evState.Skills[key] = 1
	}
	c.mu.Unlock()

	if len(skills) > 0 {
		c.log.Printf("[#%d] 学武：%s（师傅 ID %d）教了 %d 门：%s",
			c.id, m.Name, m.ItemID, len(skills), strings.Join(names, "、"))
	} else {
		c.log.Printf("[#%d] 学武：%s（师傅 ID %d）在 师傅.csv 里没有记录", c.id, m.Name, m.ItemID)
	}

	// 客户端是 Big5，发出去的文本必须是繁体，否则会整条发不出去。
	// 名字优先用 师傅.csv 里的（= 客户端显示的名字）。
	displayName := m.Name
	if len(skills) > 0 && skills[0].MasterName != "" {
		displayName = skills[0].MasterName
	}
	text := "【師傅】" + displayName + "　傳你"
	if len(names) > 0 {
		text += strings.Join(names, "、")
	} else {
		text += "一式"
	}
	text += "，已記入武學。"
	_ = c.sendPossessionChange(jyproto.DialogSubSystem, text)

	// 关键：整表重发一次「已学武学」（0xAA + 0x70），否则客户端面板与
	// 消点窗口右栏都不会出现刚学到的武功（见 skillsync.go）。
	c.sendSkillList()

	// 立刻落库：只靠断线存档的话，玩家直接关窗口就白学了。
	c.saveNow("学武")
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
// === D0 私服实测（2026-11-26，账号 332211 在少林点慧真 10029）===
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
		c.log.Printf("[#%d] 0x5E 消点包太短（%d 字节）", c.id, len(args))
		return
	}
	masterID := uint32(args[0]) | uint32(args[1])<<8
	skill := uint32(args[2]) | uint32(args[3])<<8
	pts := int(uint16(args[4]) | uint16(args[5])<<8)

	tgt, terr := resolveLearnTarget(setup.masterSkills[masterID], c.lastMap, skill,
		skillNameOf(skill), skillMaxLevelOf(skill))
	switch terr {
	case nil:
	case errNoSuchMaster:
		c.log.Printf("[#%d] 0x5E 拒绝：无此师傅代码 %d（师傅.csv 查不到）", c.id, masterID)
		return
	case errLearnWrongMap:
		c.log.Printf("[#%d] 0x5E 拒绝：消点地图不对（师傅 %s 不在当前地图 %d）",
			c.id, tgt.MasterName, c.lastMap)
		return
	default:
		c.log.Printf("[#%d] 0x5E 拒绝：未知武功 %d（武学系数.csv 查不到，无法定上限）", c.id, skill)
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
	left, has := c.evState.Attrs["学习点数"]
	if !has {
		left = studyPoints
	}
	c.mu.Unlock()

	if pts <= 0 {
		pts = 1
	}
	if tgt.Limit > 0 && cur >= tgt.Limit {
		c.log.Printf("[#%d] 0x5E 拒绝：%s 已达消点上限 %d 级", c.id, tgt.SkillName, tgt.Limit)
		return
	}
	if left < pts {
		c.log.Printf("[#%d] 0x5E 拒绝：学习点数不足（剩 %d，要 %d）", c.id, left, pts)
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
	c.evState.Attrs["学习点数"] = left
	c.mu.Unlock()

	// 0x68 末 2 字节回的是「当前精」，客户端拿它刷新面板。
	// 早期当成固定 0xDB92，导致一消点面板精就变成 56210（上限仍是 260）。
	jing := ja.Jing
	p := buildSkill68(uint16(skill), uint16(next), uint32(expLeft), uint16(left),
		uint16(clampInt(jing, 0, 0xFFFF)))
	if err := c.send(0x68, p); err != nil {
		c.log.Printf("[#%d] 回 0x68 失败: %v", c.id, err)
		return
	}
	capSrc := "师傅课表"
	if !tgt.Taught {
		capSrc = "武学系数上限"
	}
	c.log.Printf("[#%d] 消点 %s（%d，上限 %d，%s）：投 %d 点 × 悟性 %d / 2 = 熟练度 +%d（系数 %.2f，%d 级需 %d）→ %d → %d 级，熟练度 %d，剩学习点数 %d",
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
		c.log.Printf("[#%d] 消点不扣精/神 %s（%s模型，投 %d 点）：精 %d 神 %d 不变",
			c.id, tgt.SkillName, costSrc, pts, ja.Jing, ja.Shen)
	} else {
		c.log.Printf("[#%d] 消点耗精 %s：精 %d → %d（-%d，%s模型，投 %d 点）神 %d → %d（-%d）",
			c.id, tgt.SkillName, jb.Jing, ja.Jing, jCost, costSrc, pts, jb.Shen, ja.Shen, sCost)
	}

	// 私服改动（文档 48 §1.3，2026-11-29 17:44 真服抓包）：消「基本內功 8006」时
	// 直接抬高精/气/神/内力上限，0x68 之后按真服格式回 4 帧单 attr 0x7B。
	// 只抬上限、不补当前值。必须在 saveNow 之前，让新上限随这次消点一起落库。
	c.applyLearnCaps(skill, cur, next)

	// 免费魔改路径的权威回填：必须放在 applyLearnCaps 的 4 帧上限之后，
	// 否则客户端处理上限变化时会把先到的当前值清成 0（文档 72 §21）。
	// 扣精路径（jCost>0）照官服 21:03 样本只回 0x68，不额外推 0x7B。
	if jCost == 0 && sCost == 0 {
		c.sendLearnVitalsBurst()
	}

	// 消点结果立刻落库（等级 + 熟练度 + 剩余学点 + 新上限都在 evState 里）。
	c.saveNow("消点")

	// 真 bug 修复（2026-12-04，文档 72 §13）：消点成功后此前只回 0x68，
	// 从不重发已学武功整表。拜师（handleLearnMaster）与登录路径都已调用
	// sendSkillList，唯独这里遗漏 —— 同一会话内刚学到的武功在客户端
	// 0xAA（进阶 50 槽）/ 0x70（基本 15 槽）两张表里始终缺席。
	// 蒋家心法 3921 属进阶槽，必须走 0xAA；基本内功 8006 走 0x70。
	c.sendSkillList()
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
	if m := masters[0].Map; m != 0 && playerMap != 0 && m != playerMap {
		return t, errLearnWrongMap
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
		c.log.Printf("[#%d] 事件表里没有 map=%d id=%d", c.id, mapID, ent)
		return
	}
	if !e.Enabled {
		c.log.Printf("[#%d] 事件 map=%d id=%d「%s」未启用，不触发", c.id, e.Key.MapID, e.Key.EventID, e.Name)
		return
	}
	// applyEvent 会直接写 evState 的 5 张 map（标记/物品/属性/武学），
	// 必须与状态 tick、定时存档同在 c.mu 下，否则会撞出 fatal error：
	// concurrent map iteration and map write（Go 不可 recover，进程直接退出）。
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	text := applyEvent(c.evState, e)
	c.mu.Unlock()
	c.log.Printf("[#%d] 执行事件 map=%d id=%d「%s」→ %s", c.id, e.Key.MapID, e.Key.EventID, e.Name, text)

	// 反馈走 0x14 sub=3（系统讯息，已实测可显示）
	if err := c.sendPossessionChange(jyproto.DialogSubSystem, text); err != nil {
		c.log.Printf("[#%d] 事件反馈发送失败: %v", c.id, err)
	}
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
		c.log.Printf("[#%d] 回 0x08 失败: %v", c.id, err)
		return
	}
	_ = c.send(0x3D, nil)
	_ = c.send(0x42, nil)
	_ = c.send(0xB9, []byte{0x01})
	_ = c.send(cmdSceneOK, nil) // 31 场景就绪（最后）

	c.mu.Lock()
	c.prevMap = c.lastMap
	c.lastSceneAt = time.Now()
	c.lastMap = mapID
	c.lastX, c.lastY = x, y
	c.mu.Unlock()
	c.log.Printf("[#%d] 已下发落地序列：地图 %d (%d,%d) flag=0x%02X",
		c.id, mapID, x, y, flag)
}

// bounceBlocked 判断这次换图请求是不是「刚落地就想弹回上一张图」的振荡。
//
// 客户端落到门上会立刻发反向 0x5D（实测 20ms），这里给它 1 秒冷静期。
func (c *Conn) bounceBlocked(mp uint16) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.prevMap != 0 && mp == c.prevMap && time.Since(c.lastSceneAt) < time.Second {
		return true
	}
	return false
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
		c.log.Printf("[#%d] 落地请求 0x08 太短（%d 字节）", c.id, len(args))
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
		c.log.Printf("[#%d] 换地图请求 0x5D 太短（%d 字节）", c.id, len(args))
		return
	}
	mp := uint16(args[0]) | uint16(args[1])<<8
	x := uint16(args[2]) | uint16(args[3])<<8
	y := uint16(args[4]) | uint16(args[5])<<8
	flag := byte(0x01)
	if len(args) > 6 {
		flag = args[6] // 官服实测：0x08 的末字节就是这个
	}
	if c.bounceBlocked(mp) {
		c.log.Printf("[#%d] 换图请求 0x5D → 地图 %d 被防振荡拦下（刚落地就想弹回）", c.id, mp)
		return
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
		c.log.Printf("[#%d] 换图请求 0x5D → 地图 %d (%d,%d) 800ms 内重复，忽略", c.id, mp, x, y)
		return
	}
	// 关菜单兜底：下发 NPC 菜单后 2 秒内，客户端可能因为「離開」而顺手发一次换图
	//（角色走到门口）。实测这会把人弹出地图，所以这段时间内的换图请求直接忽略。
	c.mu.Lock()
	menuAgo := time.Since(c.menuSentAt)
	c.mu.Unlock()
	if !c.menuSentAt.IsZero() && menuAgo < 2*time.Second {
		c.log.Printf("[#%d] 换图请求 0x5D → 地图 %d 被拦下（刚下发菜单 %v 前，疑似關菜單副作用）",
			c.id, mp, menuAgo.Round(time.Millisecond))
		return
	}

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
		c.log.Printf("[#%d] 换图请求 0x6F 太短（%d 字节）", c.id, len(args))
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
	if cfg.BattleEnabled && sameMap {
		ev := uint32(args[0]) | uint32(args[1])<<8 | uint32(args[2])<<16 | uint32(args[3])<<24
		// 新版服务端只保留明雷：客户端旧逻辑仍会为暗雷发同图 0x6F，服务端直接不认。
		// 不在白名单里的事件只记日志，不置 battleFrom6F、不回包；
		// handleBattleStart30 会连带忽略紧随其后的 0x30(tgt=0)，避免「走着走着进战斗」。
		if cfg.SuppressAmbush && !isAllowedSceneEvent(mp, ev, x) {
			c.mu.Lock()
			c.battleFrom6F = false
			c.ambushSuppressed = true
			c.ambushSuppressedAt = time.Now()
			c.mu.Unlock()
			c.log.Printf("[#%d] 同图 0x6F 事件 %d（地图 %d 点 %d）不在明雷白名单：按新版服务端屏蔽暗雷，不回包、忽略后续 0x30",
				c.id, ev, mp, x)
			return
		}
		c.mu.Lock()
		c.battleFrom6F = true
		c.ambushSuppressed = false
		c.mu.Unlock()
		c.log.Printf("[#%d] 同图 0x6F：明雷点触发（事件 %d，地图 %d 点 %d），不回 0x08，等 0x30 进战斗",
			c.id, ev, mp, x)
		return
	}

	if c.bounceBlocked(mp) {
		c.log.Printf("[#%d] 换图请求 0x6F → 地图 %d 被防振荡拦下（刚落地就想弹回）", c.id, mp)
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
	if err := c.send(cmdReply88, []byte{0x01, 0x00, 0x00, 0x00, 0x00, 0x00}); err != nil {
		c.log.Printf("[#%d] 回 0x88 失败: %v", c.id, err)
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
// 字段（2026-11-28 复核：私服真机 4 帧 + 本服 2 帧，逐字节对齐）：
//
//	@0  u32  会话对象        每次点击都变，不是 NPC 身份
//	@4  u16  地图
//	@6  u16  页面/事件 id    客户端"我要哪一页"，服务端必须原样回进 0x7D
//	@8  u32  会话内点击序号  递增，不是身份键（见 clicktable.go 顶部）
//	@16 i16  层级            -3/-6/-2 = 菜单页；0 = 末级（可执行事件表）
//	@18 u8   已走过的层数
//	@19 ...  u16 选项 id 列表（末尾 0 是结束标记，中间的 0 = 離開）
type clickReq struct {
	MapID  uint16
	PageID uint16
	Depth  int16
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
	if len(args) >= 18 {
		r.Depth = int16(uint16(args[16]) | uint16(args[17])<<8)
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
	if len(r.List) > 0 {
		r.List = r.List[:len(r.List)-1]
	}
	for len(r.List) > 0 && r.List[len(r.List)-1] == 0 {
		r.List = r.List[:len(r.List)-1]
	}
	if r.PathN > len(r.List) {
		r.PathN = len(r.List)
	}
	return r
}

// pageOptions 是"这一页还剩哪些选项"：跳过客户端已经走过的 PathN 层。
//
// 私服真机四帧逐字节吻合：
//   - 西夏 1311 关框后 @6=5、@18=0、列表 [7] → 回 [7]
//   - 西夏 1311 末级 @6=6、@18=2、列表 [6,7,8,9,10] → 回 [8,9,10]
//   - 京城 2824 顶菜单 @6=4、@18=2、列表 [2,3,6] → 回 [6]
func (r clickReq) pageOptions() []uint16 {
	return append([]uint16(nil), r.List[r.PathN:]...)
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

// paidBranchPage 把「未拜师树」的 0x6B 页改写成官服 L1 已拜师树。
//
// ⚠️ DEPRECATED（2026-12-05 18:20，文档72 §34/§35）：本函数已不再被 handleClick6B
// 调用。官服真帧证明服务端只回显 0x6B 请求的页，对话树由客户端本地持有物列表决定：
// 50505 通过 0x77 入包（付款当场）/ 0x1E 物品区（重登）写入。0x7D 改写只是表现层
// workaround，页4 能显示但点「我想学武」客户端仍发页1，已推翻。保留仅供旧测试编译。
//
// 定案证据（clearpoint_reference.log 21:03，账号已带 50505）：
//
//	C→S 0x6B 页4 → S→C 0x7D 04 00 06 00
//	C→S 0x6B 页5 → S→C 0x7D 05 00 07 00 08 00
//
// 本服存档号 101750 的客户端本地没有标记，重登后仍从 0x6B 页1→2→3 走付款树，
// 即便两轮 0x14 sub=08 标记同步也不翻树。于是服务端在 0x6B→0x7D 处改写：
// 页1「恳准拜师」→ 页4「我想跟师父学武」（只需选项6）；
// 页2/页3（付款确认）→ 页5 学习入口（选项7/8）。
//
// 只在 map=2824 且标记 50505 非 0 时生效，cfg.PaidBranchByMark 可关掉回落旧行为。
// 不执行 (2824,3) 收费事件——那一步本就不该发生；账本侧 paidMarkOf 仍保留兜底。
//
// 2026-12-05 17:12 修正（文档 72 §30）：页4 显示成功，但客户端点「我想学武」
// 后**仍发 0x6B 页1**（seq 由 04 递增到 07，列表还是 [0 1 1]，从未出现页5）。
// 也就是说 0x7D 只改显示文本，不改客户端本地树。stage 由服务端记录：
// 发过页4 之后的下一次页1 请求直接推进成页5（官服 L1 的 05 00 07 00 08 00）。
func paidBranchPage(mapID uint16, req clickReq, hasMark bool, stage uint8) (uint16, []uint16, bool) {
	if !hasMark || !cfg.PaidBranchByMark || mapID != 2824 {
		return req.PageID, req.pageOptions(), false
	}
	switch req.PageID {
	case 1:
		// 客户端本地树永远停在页1；靠服务端推进状态区分「刚进对话」与「点了学武」。
		if stage >= 1 {
			return 5, []uint16{7, 8}, true
		}
		return 4, []uint16{6}, true
	case 2, 3:
		return 5, []uint16{7, 8}, true
	case 4, 5:
		// 客户端已经翻到已付费树：原样回显，但必须压住 (2824,5) 的拜师收费事件。
		// 否则玩家点「我想跟师父学武」那一下会被事件表当成第一次拜师再扣 300。
		return req.PageID, req.pageOptions(), true
	default:
		return req.PageID, req.pageOptions(), false
	}
}

// paidTreeStageTTL 超过这个时间没再推进，视为玩家重新点 NPC，从页4重新走。
const paidTreeStageTTL = 60 * time.Second

// handleClick6B 处理 cmd=0x6B —— 点 NPC，或选中某一项对话选项。
//
// 2026-11-28 定案（旧实现最大的错就在这里）：
// **客户端每选一次选项都会发一条 0x6B**，@6 = 它要的下一页、@16 = 层级、
// @19 起 = 选项表。服务端要做的只是"把 @6 连同它给的选项回成 0x7D"，
// 末级（@16==0）再执行事件表。
//
// 旧实现把「0x24 05 02 关框」当成"玩家选了"，在关框的同一毫秒抢发付款页；
// 此时客户端窗口正在销毁，这一页被丢掉，于是停在原页"点了没反应"。
// 真机私服的时间线是：05 02（关框）→ 20~50ms 后 0x6B（选择）→ 2ms 后 0x7D。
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
		c.log.Printf("[#%d] 0x6B 载荷重复，忽略（页 %d）", c.id, req.PageID)
		return
	}

	// 0x6B 永远原样回显客户端请求的页/选项（文档72 §34/§35）。
	// 旧版 paidBranchPage/stage 改写 0x7D 是 workaround：官服服务端只回显，
	// 对话树由客户端本地持有物列表决定——50505 已通过 0x77 入包 / 0x1E 物品区
	// 在付款当场与重登时写入，客户端自己会发已付费树的页4/页5 请求。
	replyPage := req.PageID
	opts := req.pageOptions()
	// ⚠️ 绝不能给空选项兜底 [1,1]（2026-12-05 18:30 官服 L1 定案，文档72 §36）。
	// 官服在「不需要」这类末级点击（层级0、列表空）回的 0x7D 只有页ID：
	//   C→S 0x6B 页31(49) 层级0 列表=[] → S→C 0x7D len=2 payload=31 00
	// 客户端收到零选项就**关闭对话框**。旧代码兜底成 [1,1]，客户端把这两个
	// 假选项渲染成菜单，跳回拜师页（用户 18:24 实测截图）。选项数必须如实回显。
	c.log.Printf("[#%d] 0x6B 选页：map=%d 页=%d 层级=%d 已走=%d 列表=%v → 选项 %v（原样回显，文档72 §34/§36）",
		c.id, req.MapID, req.PageID, req.Depth, req.PathN, req.List, opts)

	// 官服在 0x6B 之后、0x7D 之前先发一条 0x82 状态=9。
	c.sendAck82(0x09)

	// 末级：先执行事件表（扣钱 / 给物品 / 打标记 + 0x7B / 0x77 刷新），页面最后发。
	// execClickEvent 内部的 paidMarkOf 检查会在标记已存在时跳过重复扣钱。
	if isFinalClick(req.Depth) {
		c.execClickEvent(req.MapID, req.PageID)
	}

	if err := c.send(cmdMenuAck7D, buildPage7D(replyPage, opts)); err != nil {
		c.log.Printf("[#%d] 回 0x7D 失败: %v", c.id, err)
		return
	}
	c.mu.Lock()
	c.menuSentAt = time.Now()
	c.lastDlgID = replyPage
	c.mu.Unlock()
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

// execClickEvent 在末级点击（@16==0）时执行 (地图, 页id) 对应的事件表条目。
//
// 私服真机对照（西夏 1311 @6=6 → 0x7B + 文本 + 0x7D）：末级点击的副作用
// 完全由事件表决定 —— 服务端不认 NPC、不认对话框，只认 (地图, @6)。
func (c *Conn) execClickEvent(mapID, pageID uint16) {
	e, ok := eventByID(mapID, uint32(pageID))
	if !ok {
		c.log.Printf("[#%d] 末级点击 map=%d 页=%d：事件表无此项，只回页面", c.id, mapID, pageID)
		return
	}
	if !e.Enabled {
		c.log.Printf("[#%d] 末级点击 map=%d 页=%d「%s」未启用", c.id, mapID, pageID, e.Name)
		return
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
		c.log.Printf("[#%d] 末级点击 map=%d 页=%d 条件不满足：%s", c.id, mapID, pageID, why)
		c.sendSysText("【" + e.Name + "】" + why)
		return
	}

	// 收费事件用「结果」里的标记记录已付费状态（原表条件列全空）。
	// 标记已经存在就直接返回，不再扣第二遍钱。
	//
	// 2026-12-05 修正：官方/私服的真实流程是「客户端识别到标记后走另一棵对话树，
	// 根本不会发原付款页的 0x6B」，所以这里**不发任何提示**。
	// 旧版发的「已繳費，無需重複繳納。」是自造文本，官服没有，已删除。
	// 本分支只作为账本侧的最后一道保险：即使客户端因状态不同步误发付款页，也只跳过扣款。
	if markID, ok := paidMarkOf(e); ok && marks[markID] != 0 {
		c.log.Printf("[#%d] 末级点击 map=%d 页=%d：标记 %d 已存在，跳过重复收费（不发提示）",
			c.id, mapID, pageID, markID)
		return
	}

	// 收费类事件（属:金钱:-300）原表没写条件，这里补一道：钱不够就不执行，
	// 免得服务端账被扣成负数（客户端余额不会变，两边就对不上了）。
	if need := moneyCost(e); need > 0 && money < need {
		c.log.Printf("[#%d] 末级点击 map=%d 页=%d：需要 %d 两，现有 %d，拒绝",
			c.id, mapID, pageID, need, money)
		c.sendSysText("【" + e.Name + "】需要 " + strconv.Itoa(need) + " 兩，你的銀兩不夠。")
		return
	}

	// 同上：事件引擎写 st 的 5 张 map，必须在 c.mu 内执行；
	// 顺带把「回写金钱」放进同一锁段，避免中间被 tick 插入读到半更新状态。
	c.mu.Lock()
	text := applyEvent(st, e)
	if v, ok := st.Attrs["金钱"]; ok {
		c.moneyNow = v
	}
	money = c.moneyNow
	// 找出本次「新获得」的标记（写入前为 0、写入后非 0）。已存在的标记
	// 说明客户端本地也早有了，不必再同步——真机也只有新号首次付费才发。
	newMarks := make([]uint32, 0, len(st.Marks))
	for id, v := range st.Marks {
		if v != 0 && marks[uint32(id)] == 0 {
			newMarks = append(newMarks, uint32(id))
		}
	}
	c.mu.Unlock()

	c.log.Printf("[#%d] 执行事件 map=%d 页=%d → %s（余 %d 两）", c.id, mapID, pageID, text, money)
	// 私服真机顺序：末级点击先来一条 0x7B（客户端靠它刷新金钱显示），
	// 再走 0x14 sub=08 的持有物变更（金钱/标记），最后是事件文本。
	_ = c.sendAttrRefresh(map[string]int{"金钱": money})
	// 官服真帧顺序（pay_snapshot.log 18:06:02）：
	//   0x7B 金钱 → 0x77 标记入包 → 0x7D 对话页。
	// 50505 这类有 L1 证据的标记走 0x77 物品入包，客户端据此当场翻对话树；
	// 其它标记没有入包真帧，沿用 0x14 sub=08 文本提示。
	for _, id := range newMarks {
		if c.sendMarkItemIn(id) {
			continue
		}
		c.sendMarkGain(id)
	}
	c.sendSysText(text)
}

// Handler 是 C→S 命令的处理函数。
type Handler func(c *Conn, args []byte)

// serverSetup 是全局启动配置（写死的常量 + data/ 下读出来的表）。
type serverSetup struct {
	handlers     map[byte]Handler
	replyOK      []byte
	replyFail    []byte
	saveDir      string
	store        *jystore.Store
	money        int64
	masters      []master
	masterSkills map[uint32][]masterSkill
	masterByMap  map[uint16][]uint32
	shops        map[uint16][]shopItem
	shopNames    map[uint16]string
	events       *jyevents.Script
	tables       *jydata.Tables // S2：10 张静态数据表（装备/武学/药品/掉落/MOB/…）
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
	c.log.Printf("[#%d] 未实现 cmd=0x%02X（%d 字节）", c.id, p.Cmd, len(p.Payload))
}

// handleLogin 处理 cmd=0x01：账号 u32 LE + 校验 u32 LE + 口令 ASCII
func handleLogin(c *Conn, args []byte) {
	acc, chk, pw, err := jyproto.ParseLogin(args)
	if err != nil {
		c.log.Printf("[#%d] 登录包异常: %v", c.id, err)
		return
	}

	calc := jyproto.LoginChecksum(acc, []byte(pw))
	if calc != chk {
		c.log.Printf("[#%d] 登录校验不符：账号=%d 包里 0x%08X 算得 0x%08X",
			c.id, acc, chk, calc)
		c.sendReply(false)
		return
	}

	c.mu.Lock()
	c.authed = true
	c.account = acc
	c.mu.Unlock()

	c.log.Printf("[#%d] 登录校验通过：账号=%d", c.id, acc)
	c.sendReply(true)
}

// handleReady 处理 cmd=0x19（客户端准备就绪）。
// 真实服务端的顺序：收到 0x19 之后才开始下发角色数据与场景初始化。
func handleReady(c *Conn, args []byte) {
	c.log.Printf("[#%d] 客户端就绪，开始下发角色数据与场景", c.id)

	c.loadPlayerState() // 必须先载入，0x1E 才会用上次的位置
	// 从这一刻起本连接才有「完整状态」，才允许写存档（见 Conn.entered）。
	c.mu.Lock()
	c.entered = true
	c.mu.Unlock()
	c.startAutosave()
	c.sendCharData()
	// 精气神/内力：0x1E 里是模板值，存档里的真实值要用 0x7B 追一次（vitals.go）
	v := c.initVitals()
	if err := c.sendVitals(v); err != nil {
		c.log.Printf("[#%d] 登录下发精气神 0x7B 失败: %v", c.id, err)
	}
	// 定时恢复（饱食度 → 精气神），见 regen.go
	c.startVitalsTick()
	// 已学武学整表：0xAA（进阶 50 槽）+ 0x70（基本 15 槽）。
	// 不发这条，消点窗口右栏（等级/熟练度）登录后一直是空的，见 skillsync.go。
	c.sendSkillList()

	// 0x02 空载荷：客户端 handler 的循环立刻退出，等价于无操作
	if err := c.send(cmdEntityStat, nil); err != nil {
		c.log.Printf("[#%d] 发 0x02 失败: %v", c.id, err)
		return
	}
	// 0x89 sub=1 + u32（实证样本 F4 44 09 89 01 49 B2 01 00 → u32 = 0x1B249）
	if err := c.send(cmdSceneMark, []byte{0x01, 0x49, 0xB2, 0x01, 0x00}); err != nil {
		c.log.Printf("[#%d] 发 0x89 失败: %v", c.id, err)
		return
	}
	// 实证：F4 44 04 31（空参数）
	if err := c.send(cmdSceneOK, nil); err != nil {
		c.log.Printf("[#%d] 发 0x31 失败: %v", c.id, err)
	}
	// 官服 17:49 登录抓包定案：S→C 0x31（场景就绪）后 32ms 连发两帧 48B 八项全量
	// + 一帧 24B 当前值（#86/#87/#88），客户端 C→S 0x31 回包还要晚 424ms。
	// 补发锚点必须是这里的服务端 0x31，不能是客户端回包（详见 vitals.go sendLoginVitalsBurst）。
	c.sendLoginVitalsBurst()
	// 存档已有标记要同步给客户端：客户端本地标记重登即空，不发就会走付款分支
	// （paidMarkOf 只在账本侧拦扣钱，改不了客户端对话树）。见 sendLoginMarks。
	c.sendLoginMarks()
	// 登录探针（实验开关，默认空）：登录末尾按序下发额外帧，用于 A/B 定位
	// 「官服客户端不发暗雷」到底是登录期哪个配置帧造成的。见 parseLoginProbe。
	c.sendLoginProbe()
}

// parseLoginProbe 解析 `login_probe=cmd:HEX;cmd:HEX`。
// 例：`a9:960000000000000000000100000000;c2:0601000200030004`。
// cmd 为 1~2 位十六进制，HEX 为偶数长度；任一段非法则跳过该段并继续。
func parseLoginProbe(spec string) []struct {
	cmd     byte
	payload []byte
} {
	type frame = struct {
		cmd     byte
		payload []byte
	}
	var out []frame
	for _, part := range strings.Split(spec, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		cs, hs, ok := strings.Cut(part, ":")
		if !ok {
			continue
		}
		cmd, err := strconv.ParseUint(strings.TrimSpace(cs), 16, 8)
		if err != nil {
			continue
		}
		payload, err := hex.DecodeString(strings.TrimSpace(hs))
		if err != nil {
			continue
		}
		out = append(out, frame{byte(cmd), payload})
	}
	return out
}

func (c *Conn) sendLoginProbe() {
	frames := parseLoginProbe(cfg.LoginProbe)
	for _, f := range frames {
		if err := c.send(f.cmd, f.payload); err != nil {
			c.log.Printf("[#%d] 登录探针下发 0x%02X 失败: %v", c.id, f.cmd, err)
			continue
		}
		c.log.Printf("[#%d] 登录探针下发 cmd=0x%02X len=%d payload=%X", c.id, f.cmd, len(f.payload), f.payload)
	}
	if len(frames) > 0 {
		c.log.Printf("[#%d] 登录探针共下发 %d 帧", c.id, len(frames))
	}
}

func (c *Conn) sendReply(ok bool) {
	args := setup.replyFail
	if ok {
		args = setup.replyOK
	}
	if err := c.send(jyproto.CmdLogin, args); err != nil {
		c.log.Printf("[#%d] 回登录响应失败: %v", c.id, err)
	}
}

// handleClientInit 处理 C->S 0x31：客户端场景初始化完成。
//
// 实测 payload：59 0C "192.168.1.49" + Big5 服务器名。
// 关键是**它比 0x19 晚约 0.9 秒**，是"客户端真的能显示了"的信号。
func handleClientInit(c *Conn, args []byte) {
	ip := ""
	if len(args) >= 2 {
		n := int(args[1])
		if 2+n <= len(args) {
			ip = string(args[2 : 2+n])
		}
	}
	c.log.Printf("[#%d] 客户端初始化完成 ip=%q", c.id, ip)

	// 强制落点：客户端有时不采纳 0x1E 里的坐标（用本地缓存的旧位置），
	// 登录流程走完后再用 0x08 明确告诉它"你在哪"。
	c.mu.Lock()
	mp, px, py := c.lastMap, c.lastX, c.lastY
	c.mu.Unlock()
	if mp != 0 {
		c.sendSceneEntry(mp, px, py, 0x01)
	} else {
		// 存档没加载出来 → 客户端会停在本地缓存的 (0,0) 空地图上。
		c.log.Printf("[#%d] 警告：存档位置是 0（未加载？），无法强制落点", c.id)
	}

	// 灯笼装备表登录回填（文档 51 §1.6）：0x19 下发的 0x1E 已经解析完、
	// 客户端真的能显示了，此刻用 0x6E 逐槽补发存档里的装备，重登才保持勾选。
	// 真服是把 16 槽塞在 0x1E 里，但那是 1965 字节布局，Go 服 1413 模板不能套。
	c.sendEquipSlotsOnLogin()

	// 标记：50505 已由登录 0x1E 物品区承载（sendCharData 内 patchCharDataMarks），
	// 官服 18:10 重登真帧只有那一次 0x1E，没有额外补发。0x14 sub=08 文本补发
	// 实测两轮都翻不了对话树，已废弃（文档72 §34/§35）。
	// 其它非物品载体标记（如西夏武馆 50058）仍沿用 0x14 文本，在此补发一次。
	c.sendLoginMarks()

	// 精气神补发不在这里：官服 17:49 抓包证明锚点是服务端 S→C 0x31（#55），
	// 客户端 C→S 0x31 回包（#219）还要晚 424ms。补发已移到 handleReady 的 0x31 之后。
}

// buildCharPayload 用当前客户端的 1413 字节新布局构造 0x1E 载荷。
//
// 所有字段都按「距包尾」定位（见 jyproto/chardata_patch.go）：
// 金钱在 len-778（1413 → 0x27B），名字/称号/坐标在 len-907/890/873。
// 绝不能退回 NewCharData()+BuildCharData()：那条路用的是旧 1199 字节模板，
// 字段整体错位 0x155，客户端会把钱显示成 0、名字显示成乱码。
func buildCharPayload(name, title []byte, mapID, x, y uint16, money int64) ([]byte, error) {
	p := jyproto.CharPatch{}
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
func (c *Conn) sendCharData() {
	c.mu.Lock()
	name, title := c.charName, c.charTitle
	mapID, x, y := c.lastMap, c.lastX, c.lastY
	c.mu.Unlock()

	payload, err := buildCharPayload(name, title, mapID, x, y, setup.money)
	if err != nil {
		c.log.Printf("[#%d] 构造角色数据失败: %v", c.id, err)
		return
	}
	// 重登时把存档里已有的标记写进 0x1E 物品区（文档72 §35）。
	// 官服 18:10 重登真帧：50505 在 1493 字节包的 0x214 槽；Go 1413 模板物品区起点
	// 同为 0x7，用按槽扫描找空槽写入，兼容两种长度。
	c.mu.Lock()
	st := c.evState
	c.mu.Unlock()
	if n, err := patchCharDataMarks(payload, st); err != nil {
		c.log.Printf("[#%d] 0x1E 写入标记失败: %v", c.id, err)
	} else if n > 0 {
		c.log.Printf("[#%d] 0x1E 物品区写入 %d 个存档标记（重登后客户端据此翻对话树，文档72 §35）", c.id, n)
	}
	if err := c.send(cmdCharData, payload); err != nil {
		c.log.Printf("[#%d] 发角色数据失败: %v", c.id, err)
		return
	}
	c.log.Printf("[#%d] 已下发角色数据：模板=%d字节 名称=%s 称号=%s 地图=%d 坐标=(%d,%d) 钱=%d（偏移0x27B）",
		c.id, len(payload), dispStr(string(name)), dispStr(string(title)), mapID, x, y, setup.money)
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
		c.log.Printf("[#%d] 回 0x16 失败: %v", c.id, err)
	}
}

// handleAccount 处理 cmd=0x14（账号/密码信息，改密流程的第二步）。
// 官方时序：收到 0x14 后回第二个 0x16(01)。
func handleAccount(c *Conn, args []byte) {
	if err := c.send(cmdAck16, []byte{0x01}); err != nil {
		c.log.Printf("[#%d] 回 0x16 失败: %v", c.id, err)
		return
	}
	c.log.Printf("[#%d] 改密流程完成", c.id)
}

// handleInfo20 处理 cmd=0x20（客户端信息上报）。
// 实证：官服回一个 0x25，参数 00。
func handleInfo20(c *Conn, args []byte) {
	if err := c.send(cmdAck25, []byte{0x00}); err != nil {
		c.log.Printf("[#%d] 回 0x25 失败: %v", c.id, err)
	}
}

// handleDialogDone72 处理 C→S 0x72（0 字节）—— 客户端关掉对话/界面。
//
// 机制（FUN_00688a90 反编译确认，2026-10-31）：
//
//	0x7D 只有 2 字节（N=0）时，客户端**不看 npcId**，而是把当前对话记录的行游标
//	(obj+0x19ee4) +1，继续播下一行，直到某行要求等待（obj+0x19f01）。
//	玩家按 ▶ → 客户端发 0x72 → 服务端必须回这条 N=0 的 0x7D，否则永远停在第一句。
func handleDialogDone72(c *Conn, args []byte) {
	c.mu.Lock()
	dlgID := c.lastDlgID
	c.mu.Unlock()
	if dlgID == 0 {
		c.log.Printf("[#%d] 0x72 对话翻页：没有待推进的对话", c.id)
		return
	}
	adv := []byte{byte(dlgID), byte(dlgID >> 8)}
	if err := c.send(cmdMenuAck7D, adv); err != nil {
		c.log.Printf("[#%d] 翻页 0x7D 发送失败: %v", c.id, err)
	}
}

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
//	54.157 C>S 0x24 05 01 → 54.263 S>C 0x82 76 8d 01 00 00 00
//	54.043 C>S 0x6B      → 54.153 S>C 0x82 76 8d 01 00 09 00（随后才是 0x7D）
//	58.797 C>S 0x24 05 02 → 58.910 S>C 0x82 76 8d 01 00 09 00
//
// 前 4 字节是**账号 jyid**：官服抓包 `76 8d 01 00`=101750，
// 私服 D0 抓包 `b3 11 05 00`=332211（2026-11-26 实测），两次都等于当次登录账号。
// 所以这里固定用当前连接的账号；账号未知（尚未登录）时发 0。
func (c *Conn) sendAck82(flag uint16) {
	p := make([]byte, 6)
	c.mu.Lock()
	e := c.account
	c.mu.Unlock()
	p[0], p[1], p[2], p[3] = byte(e), byte(e>>8), byte(e>>16), byte(e>>24)
	p[4], p[5] = byte(flag), byte(flag>>8)
	if err := c.send(cmdAck82, p); err != nil {
		c.log.Printf("[#%d] 发 0x82 失败: %v", c.id, err)
	}
}

// sendPage 发「带选项的对话页」0x7D [id][opt...]。
func (c *Conn) sendPage(id uint16, opts []uint16, tag string) {
	pkt := []byte{byte(id), byte(id >> 8)}
	for _, o := range opts {
		pkt = append(pkt, byte(o), byte(o>>8))
	}
	if err := c.send(cmdMenuAck7D, pkt); err != nil {
		c.log.Printf("[#%d] 发页面 id=%d 失败: %v", c.id, id, err)
		return
	}
	c.mu.Lock()
	c.menuSentAt = time.Now()
	c.lastDlgID = id
	c.mu.Unlock()
	c.log.Printf("[#%d] 发对话页 0x7D（%s，id=%d，选项=%v）", c.id, tag, id, opts)
}

// sendDialogID 发「纯对话包」0x7D [id]（只有 2 字节，N=0）——
// 客户端会播该 id 对应的台词（N==0 分支），不发菜单。
func (c *Conn) sendDialogID(id uint16, tag string) {
	pkt := []byte{byte(id), byte(id >> 8)}
	if err := c.send(cmdMenuAck7D, pkt); err != nil {
		c.log.Printf("[#%d] 发对话 id=%d 失败: %v", c.id, id, err)
		return
	}
	c.mu.Lock()
	c.menuSentAt = time.Now()
	c.mu.Unlock()
	c.log.Printf("[#%d] 发对话 0x7D（%s，id=%d，无选项）", c.id, tag, id)
}

// sendSysMsg 发一条系统讯息（0x14 副通道），自动做 Big5 规范化。
func (c *Conn) sendSysMsg(text string) {
	_ = c.sendPossessionChange(jyproto.DialogSubSystem, text)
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
		c.log.Printf("[#%d] 标记 %d 在标记表里无名字，跳过 0x14 同步", c.id, markID)
		return
	}
	if err := c.sendPossessionChange(jyproto.DialogSubItemChange, "得到標記﹕"+m.Name); err != nil {
		c.log.Printf("[#%d] 标记 %d 同步失败: %v", c.id, markID, err)
	}
}

// sendLoginMarks 登录时把服务端存档里**已有**的标记同步给客户端。
//
// 为什么需要：客户端的本地标记只在会话内有效，重登即空；而我们的服务端存档
// 保留了标记。登录流程原本不发标记，于是「存档已付费、客户端却没标记」的账号
// 会继续走付款对话树——即使 paidMarkOf 已在账本侧拦住重复扣钱（2026-12-05
// 15:46 实测：日志显示跳过收费，界面仍弹出 300 两付款页）。
//
// 帧格式复用 sendMarkGain 的 0x14 sub=08「得到標記﹕<名> 」——私服付费真帧已
// 证明客户端认这条通道并翻转分支。登录期重发属工程补齐：官服已付费账号登录
// 的 L1 抓包里没有这类帧（客户端本地已有），但我们的客户端本地是空的，必须补。
// 按证据分级不宣称官服逐字节同构，只保证「接得住客户端」。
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
		c.log.Printf("[#%d] 登录标记同步：遍历 %d 个已有标记（0x14 sub=08；无名字的表项会跳过）", c.id, len(ids))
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
