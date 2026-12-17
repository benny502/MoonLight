package main

// === 修炼内功（C→S 0x62）===
//
// 症状：在武功灯笼里点「修炼」（内页），客户端发 0x62，服务端一帧不回，
// 面板上的内力/内功进度都不动，玩家看到的就是「修炼没反应」。
//
// 历史结论要更正：文档 51/48/53 曾写「官服也不回 0x62」，那句话的真实依据是
// **私服**（D0 服务端.exe）——私服把修炼收益整体挪到了消点，所以它对 0x62 静默。
// 2026-12-02 21:22:45 的官服抓包（neigong_snapshot.pcapng，密钥 0x13，未换键）
// 证明官服是回包的，而且是一组五帧：
//
//	21:22:45.117  C→S 0x62  01 16 00 00 00 5C      type=1 内功=0x16，6 字节
//	21:22:45.221  S→C 0x7B  18 01 68 01 00 00      气 = 360（单 attr）
//	21:22:45.221  S→C 0x76  64 05 01 01 06 00 00 00
//	                         64 05 02 01 08 01 00 00    两条 8 字节记录
//	21:22:45.221  S→C 0x7B  16 01 2F 01 00 00 | 18 01 68 01 00 00 |
//	                         1A 01 6F 01 00 00 | 1B 01 1E 00 00 00
//	                         精 303 / 气 360 / 神 367 / 内力 30（一帧四 attr）
//	21:22:45.221  S→C 0x6F  68 01 00 00 | 1E 00 00 00 | 1E 00 00 00 | 00 00
//	                         气 360 / 内力 30 / 内力上限 30 / u16 0
//	21:22:45.221  S→C 0x80  51 0F 02 00 06 00 00 00    内功 3921 等级 2 熟练度 6
//
// 第二份官服样本（2026-12-02 21:26:12，combo_snapshot.pcapng，内功编号 0x49=73）帧序相同：
//
//	0x7B 气400 → 0x76 (8/134) → 0x7B 气上限450 → 0x7B 精193/气400/神367/内力40 → 0x6F (400/40/40) → 0x80 (3921 2级 10)
//
// 同一窗口里的 `S→C 0x07`（.188）和 `S→C 0x62`（.424）**不是修炼回包**：
// 两者的首个 u32 都是 378738，是同一个场景实体 —— 0x07 是实体位置更新
// （FUN_0065ed30 读 u32 eid + u16 + u16 + u8），0x62 是按 u32 删实体
// （FUN_00661e84 → FUN_007d7e7c），跟修炼无关，别把这两帧当协议一部分。
//
// 分帧要点（两样本对比出来的）：
//   - 0x7B 气（单 attr）在前，0x7B 四项在后，中间夹 0x76；
//   - 第二份样本多了一帧 `0x7B 0x17`（气上限 450），说明修炼可能同时抬上限 ——
//     但第一份没有，规则不明，本实现**不发**这帧（宁缺勿造），见文档 64 §5；
//   - 0x62 是 6 字节，第二份 `01 49 00 00 00 6E` 再次印证（尾字节换成了 0x6E）。
//
// 客户端侧逐帧有处理函数（loginp_unpacked.exe 反编译）：
//
//	0x76 FUN_006656c8  8 字节一条：u8 0x64, u8 0x05, u8 序号(1/2), u8 0x01, u32 值
//	                   → FUN_007fee7c(角色, 0x64, 0x05, 值, ?, 序号)  ← 刷内功面板的两个数
//	0x6F FUN_0067a388  u32@0 → +0x124，u32@4 → +0x128，u32@8 → +0x12C，u16@0xC → +0x7182；
//	                   随后把 +0x128 拼成「內力:%d」发到聊天框；
//	                   若 +0x128 与收包前相同，再发一句「基本內功等級不足」
//	                   （字符串表 0x67a5c0 = 「內力:」、0x67a5d0 = 「基本內功等級不足」）
//	0x80 FUN_00688c18  u16 武学 id / u16 等级 / u32 熟练度 → FUN_0080554c
//	                   （与 0xAA 每条的 8 字节布局完全一致）
//
// 已证 / 未证（写代码时严格遵守这条界线）：
//
//	已证：0x62 是 6 字节（不是资料里的 8 字节）；官服在「灯笼里已指定内功」时回上面五帧；
//	      五帧的字节形状、顺序、长度全部来自抓包；0x76 序号 1 = 内力上限 ÷ 5（两样本 30→6、40→8）。
//	未证：① 0x76 序号 2 的语义（264 / 134，两点不足定关系）→ 本实现发 0 占位；
//	      ② 0x6F 的 v2/v3 两样本都同值（30/30、40/40），无法区分「内力/内力上限」，
//	          这里按「客户端把 v2 打成『內力:』」取 v2 = 当前内力、v3 = 内力上限；
//	      ③ 修炼到底涨不涨熟练度、扣不扣内力、抬不抬气上限：第一份样本四项完全没变，
//	          第二份多了 `0x7B 0x17`（气上限 450）却又看不出是本次修炼造成的，
//	          所以默认 **不涨不扣不抬**，只复刻回包；
//	          真要给收益就改 config.ini 的 neigong_gain / neigong_nei_cost。
//
// 因此本文件的默认行为是「协议对齐」而不是「玩法发明」：面板会刷新、会打印
// 「內力:xxx」，但不会凭空送熟练度。

import (
	"fmt"
	"strings"

	"jyserver/internal/jyevents"
)

const (
	cmdNeigong62    = 0x62 // C→S 修炼内功
	cmdNeigong76    = 0x76 // S→C 内功进度块（两条 8 字节）
	cmdNeigongBox6F = 0x6F // S→C 内力框（注意：C→S 的 0x6F 是场景事件，同号不同义）
	cmdSkillOne80   = 0x80 // S→C 单条武学（id/等级/熟练度）
)

// neigongReq 是一次 0x62 请求解析后的结果。
type neigongReq struct {
	Type  byte // 恒 1（内功），样本只有这一种
	Inner byte // 内功编号，官服样本 0x16 = 22；私服历史样本出现过 02/03/07/08/09/10
	Tail  byte // 尾字节（样本 0x5C），私服样本也各不相同，疑为校验，不读
}

// parseNeigong62 解 0x62。官服样本 6 字节：`01 16 00 00 00 5C`。
//
// 资料里曾记成 8 字节，那是把 0x5E 的形态套过来的误记；这里只要求 ≥6，
// 多出来的字节忽略（旧客户端可能带 padding）。
func parseNeigong62(args []byte) (neigongReq, bool) {
	if len(args) < 6 {
		return neigongReq{}, false
	}
	return neigongReq{Type: args[0], Inner: args[1], Tail: args[5]}, true
}

// heartSkill 取灯笼里已装备的「内功（心法）」。
//
// 0x62 只带一个内功编号（0x16），我们手上没有「编号 → 武学 id」的对照表，
// 但客户端发 0x62 的前提是玩家在灯笼里选了内功（否则客户端自己就拦了，
// 文档 51 §1.7 实机验证过）。所以这里按装备槽反查：
// 取第一个 装备位置 含「心」的槽，就是玩家在「内」页勾选的那门。
func (c *Conn) heartSkill() (uint16, bool) {
	if setup.tables == nil {
		return 0, false
	}
	for _, id := range equippedSlots(c) {
		if id == 0 {
			continue
		}
		if sc, ok := setup.tables.Skill(uint32(id)); ok && sc != nil &&
			strings.Contains(sc.EquipPos, "心") {
			return id, true
		}
	}
	return 0, false
}

// buildNeigong76 组 0x76：两条 8 字节记录 `<u8 0x64><u8 0x05><u8 序号><u8 0x01><u32 值>`。
//
// 两帧官服样本（这才是判断依据，别再拿「等于熟练度」凑）：
//
//	21:22:45  内力上限 30   → 64 05 01 01 06 00 00 00 | 64 05 02 01 08 01 00 00   (6 / 264)
//	21:26:12  内力上限 40   → 64 05 01 01 08 00 00 00 | 64 05 02 01 86 00 00 00   (8 / 134)
//
// 序号 1 与「内力上限 ÷ 5」两样本精确吻合（30→6、40→8）；第一帧当时恰好等于
// 3921 的熟练度 6，是巧合 —— 第二帧熟练度已是 10，序号 1 还是 8，所以**不是熟练度**。
// 序号 2（264 / 134）与 0x6F 的内力上限同样随样本变化，但两点不足以定关系，这里发 0
// 占位（客户端只是把这俩数往内功面板上刷，发错最多显示难看，不会崩），见文档 64 §5。
func buildNeigong76(v1, v2 int) []byte {
	p := make([]byte, 0, 16)
	for i, v := range []uint32{uint32(atLeast(v1, 0)), uint32(atLeast(v2, 0))} {
		p = append(p,
			0x64, 0x05, byte(i+1), 0x01,
			byte(v), byte(v>>8), byte(v>>16), byte(v>>24),
		)
	}
	return p
}

// neigong76First 返回 0x76 第一条记录的值：内力上限 ÷ 5。
//
// 依据只有两个样本，但两样本都是整除：内力上限 30 → 6、40 → 8；而同批 0x80 的熟练度
// 是 6 和 10，第二条就对不上了 —— 所以这个位置**不是熟练度**。文档 64 §5 记为待验。
func neigong76First(neiMax int) int { return atLeast(neiMax, 0) / 5 }

// buildNeigongBox6F 组 0x6F（14 字节）：`u32 气 | u32 内力 | u32 内力上限 | u16 0`。
//
// 官服样本三项全是 360/30/30，只有第一项能与 0x7B 的气（360）对上；
// 后两项同值无法区分，按客户端「內力:」打印的是 v2 取「v2 = 当前内力」。
func buildNeigongBox6F(qi, nei, neiMax int) []byte {
	p := make([]byte, 14)
	put := func(off int, v int) {
		u := uint32(atLeast(v, 0))
		p[off], p[off+1], p[off+2], p[off+3] = byte(u), byte(u>>8), byte(u>>16), byte(u>>24)
	}
	put(0, qi)
	put(4, nei)
	put(8, neiMax)
	return p
}

// sendNeigongReply 按官服顺序发那五帧：0x7B(气) → 0x76 → 0x7B(精/气/神/内力) → 0x6F → 0x80。
func (c *Conn) sendNeigongReply(v vitals, skill uint16, level int, exp int) error {
	// ① 单 attr 气：官服第一帧只有 0x18。
	if err := c.send(cmdAttr7B, buildAttrAck7B(AttrEntry{ID: AttrIDQi, Value: int64(v.Qi)})); err != nil {
		return fmt.Errorf("0x7B(气): %w", err)
	}
	// ② 内功进度两条。
	// 序号 1 用「内力上限 ÷ 5」，两样本精确吻合；序号 2 语义未定，发 0（见 buildNeigong76）。
	if err := c.send(cmdNeigong76, buildNeigong76(neigong76First(v.NeiMax), 0)); err != nil {
		return fmt.Errorf("0x76: %w", err)
	}
	// ③ 四项当前值合成一帧（官服 24 字节）。
	if err := c.send(cmdAttr7B, buildAttrAck7B(
		AttrEntry{ID: AttrIDJing, Value: int64(v.Jing)},
		AttrEntry{ID: AttrIDQi, Value: int64(v.Qi)},
		AttrEntry{ID: AttrIDShen, Value: int64(v.Shen)},
		AttrEntry{ID: AttrIDNei, Value: int64(v.Nei)},
	)); err != nil {
		return fmt.Errorf("0x7B(四项): %w", err)
	}
	// ④ 内力框。
	if err := c.send(cmdNeigongBox6F, buildNeigongBox6F(v.Qi, v.Nei, v.NeiMax)); err != nil {
		return fmt.Errorf("0x6F: %w", err)
	}
	// ⑤ 该内功的等级/熟练度。
	if err := c.send(cmdSkillOne80, buildSkillListAA([]skillRow{{
		ID: skill, Level: uint16(clampInt(level, 0, 0xFFFF)), Exp: uint32(atLeast(exp, 0)),
	}})); err != nil {
		return fmt.Errorf("0x80: %w", err)
	}
	return nil
}

// handleNeigong62 处理 C→S 0x62 —— 修炼内功。
func handleNeigong62(c *Conn, args []byte) {
	req, ok := parseNeigong62(args)
	if !ok {
		c.log.Debugf("[#%d] 0x62 修炼内功包太短（%d 字节，官服样本 6）", c.id, len(args))
		return
	}

	skill, has := c.heartSkill()
	if !has {
		// 官服在「没有指定内功」时是否静默还没抓到样本（文档 64 §五 待验），
		// 先按「不猜」处理：只记日志，一帧不发，行为与旧版一致。
		c.log.Debugf("[#%d] 0x62 修炼内功：type=%d 内功=%d，但灯笼里没有「心」类装备 → 静默（待验）",
			c.id, req.Type, req.Inner)
		return
	}
	name := skillNameOf(uint32(skill))
	if cfg.NeigongReply == "off" {
		c.log.Debugf("[#%d] 0x62 修炼内功：%s（%d），neigong_reply=off → 不回包", c.id, name, skill)
		return
	}

	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	cur := c.evState.Skills[int(skill)]
	expKey := skillExpKey(int(skill))
	exp0 := c.evState.Attrs[expKey]
	c.mu.Unlock()

	coef := skillCoefOf(uint32(skill))
	limit := skillMaxLevelOf(uint32(skill))

	// 默认 gain/cost 都是 0：样本里四项状态一帧未变，不凭猜给收益（文件头「未证 ③」）。
	gain := cfg.NeigongGain
	next, expLeft := applyLearnExpFor(cur, exp0, gain, limit, coef, uint32(skill))
	changed := next != cur || expLeft != exp0

	if cfg.NeigongNeiCost > 0 {
		if _, ch := c.addVitals(vitalsDelta{Nei: -cfg.NeigongNeiCost}); ch {
			changed = true
		}
	}

	if changed {
		c.mu.Lock()
		c.evState.Skills[int(skill)] = next
		c.evState.Attrs[expKey] = expLeft
		c.mu.Unlock()
	}

	v := c.vSnapshot()
	if err := c.sendNeigongReply(v, skill, next, expLeft); err != nil {
		c.log.Errorf("[#%d] 0x62 修炼内功回包失败: %v", c.id, err)
		return
	}

	c.log.Debugf("[#%d] 0x62 修炼内功：type=%d 内功编号=%d → %s（%d）%d 级 熟练度 %d/%d（系数 %.2f）；"+
		"回 0x7B气→0x76(%d/0)→0x7B四项→0x6F(气%d 内力%d/%d)→0x80；精%d 气%d 神%d",
		c.id, req.Type, req.Inner, name, skill, next, expLeft, skillNeedExpFor(uint32(skill), next, coef), coef,
		neigong76First(v.NeiMax), v.Qi, v.Nei, v.NeiMax, v.Jing, v.Qi, v.Shen)

	if changed {
		c.saveSkill(int(skill), next)
		c.saveAttr(expKey, expLeft)
		// 若揣着的内功正好是带成长的基本功，跨整十时同步刷新七维。
		c.maybeSendGrowthRefresh(int(skill), cur, next)
	}
}
