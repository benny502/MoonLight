package main

import (
	"sort"
)

// === 已学武学列表（S→C 0xAA）===
//
// 症状：登录后打开「消点」窗口，右栏（已学武学 / 等级 / 熟练度）是空的；
// 但只要对某门武功消一次点，那门武功就会带着当前等级出现在右栏里。
//
// 根因：客户端有一张「已学武学表」，登录时必须由服务端整表下发，
// 而我们的登录流程从来不发这条帧。
//
// 静态依据（loginp_unpacked.exe）：
//
//	0x659C1B  S2C 0xAA → FUN_0066226c（403 字节）
//	  ① 长度取 (len+7)/8 → 条数，存到 角色+0x27
//	  ② 清空 角色+0x7325 起 0x1C2（450）字节 = 50 槽 × 9 字节
//	  ③ 逐条读 8 字节（Copy 从 1 起）：
//	        u16 @1 → 技能 id     → 写入 角色+槽*9+0x732c
//	        u16 @3 → 等级        → 写入 角色+槽*9+0x7326
//	        u32 @5 → 熟练度      → 写入 角色+槽*9+0x7328
//	     然后 Delete(1, 8) 让游标前进
//
// 同一张表也是 0x70（单个武学更新）写的目标：0x70 用 id 在表里找槽，
// **找不到就什么都不写**（0x67A7FF 的循环没有插入分支）。所以：
//
//   - 0xAA 负责「登录时整表填充」，只能填 50 个「进阶」槽；
//   - 0x70 负责「已有槽的等级/熟练度刷新」，并且额外支持 15 个基本武功槽
//     （id 8001~8015 → 角色+槽*6+0x728F，见 0x67A7C1）。
//
// 因此本文件的分工是：基本武功走 0x70，其余走 0xAA，两边各管一张表，
// 不会让同一门武功在窗口里出现两次。

// cmdSkillListAA 是 S→C「已学武学列表」命令字。
const cmdSkillListAA = 0xAA

// 基本武功的 id 区间，判定与客户端 0x70 处理器完全一致：
// `cmp id,0x1F40 / jle` 与 `cmp id,0x1F50 / jge` ⇒ 8001 ≤ id ≤ 8015。
const (
	basicSkillLo = 0x1F40 // 8000，取不到
	basicSkillHi = 0x1F50 // 8016，取不到
)

// readSkillID 是读书识字在武学系数/存档里的 ID。客户端不走 0xAA/0x70：
// 登录时由 0x1E「基本状态」第 16 组（len-562）带等级/熟练度，消点回执走 0x68
// 的专属代码 0xD903。若混进 0xAA 的 50 槽表会多出一行重复的「讀書識字」。
const readSkillID = 8017

// skillRow 是「已学武学表」里的一条。
type skillRow struct {
	ID    uint16
	Level uint16
	Exp   uint32
}

// isBasicSkill 报告该 id 是否落在客户端的基本武功槽（8001~8015）。
func isBasicSkill(id uint16) bool { return id > basicSkillLo && id < basicSkillHi }

// buildSkillListAA 组 S→C 0xAA 载荷：N 条 × 8 字节 {u16 id, u16 等级, u32 熟练度}，小端。
//
// 客户端条数是 (len+7)/8，所以载荷长度必须正好是 8 的整数倍。
func buildSkillListAA(rows []skillRow) []byte {
	p := make([]byte, 0, len(rows)*8)
	for _, r := range rows {
		p = append(p,
			byte(r.ID), byte(r.ID>>8),
			byte(r.Level), byte(r.Level>>8),
			byte(r.Exp), byte(r.Exp>>8), byte(r.Exp>>16), byte(r.Exp>>24),
		)
	}
	return p
}

// splitSkillRows 把存档里的武学表拆成「基本槽（走 0x70）」与「进阶槽（走 0xAA）」。
//
//   - expOf(id) 取该武功的熟练度（存在 Attrs["熟练度_<id>"]，见 skillExpKey）；
//   - valid(id) 过滤不是武功的键：老存档里可能有师傅 ItemID 之类的假记录
//     （早期拜师注册路径在师傅没有教学记录时拿 ItemID 当键写过一条），不能下发。
//
// **0 级 0 熟练度也要下发**：存档里的武学可以是 0 级 —— 拜师后还没投点时就是 0/0。
// 以前这里把 0/0 过滤掉，结果「下线再上线，学过的武功全没了，只剩投过点的那几门」
// （2026-11-28 真机）。游戏里消点窗口本来就会把门派武功按 0 级列出来，让玩家往里投点。
//
// 排序按「等级从高到低，同级按 id 升序」——与实机右栏的排列一致
// （基本内功 5 / 基本身法 3 / 蒋家心法 3）。客户端是按收到顺序占槽的。
func splitSkillRows(
	skills map[int]int,
	expOf func(id int) int,
	valid func(id int) bool,
) (basics, advanced []skillRow, skipped []int) {
	for id, lv := range skills {
		if id <= 0 || id > 0xFFFF || lv < 0 {
			continue
		}
		if id == readSkillID {
			// 读书识字由 0x1E 第 16 组 / 0x68 0xD903 专属字段承载，不进 0xAA 进阶表。
			continue
		}
		if valid != nil && !valid(id) {
			skipped = append(skipped, id)
			continue
		}
		exp := 0
		if expOf != nil {
			exp = expOf(id)
			if exp < 0 {
				exp = 0
			}
		}
		row := skillRow{ID: uint16(id), Level: uint16(lv), Exp: uint32(exp)}
		if isBasicSkill(row.ID) {
			basics = append(basics, row)
		} else {
			advanced = append(advanced, row)
		}
	}
	sortRows(basics)
	sortRows(advanced)
	sort.Ints(skipped)
	return basics, advanced, skipped
}

func sortRows(rows []skillRow) {
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Level != rows[j].Level {
			return rows[i].Level > rows[j].Level
		}
		return rows[i].ID < rows[j].ID
	})
}

// 客户端两张表的槽位上限：0xAA 只清/填 50 个进阶槽（0x1C2/9），
// 0x70 的基本槽只有 15 个。拜过几个师傅后 0 级武功会越积越多，必须截断，
// 否则越界写会踩客户端内存。
const (
	maxAdvancedSlots = 50
	maxBasicSlots    = 15
)

// sendSkillList 在登录（以及学武之后）把「已学武学」整表下发给客户端。
//
// 先发 0xAA 填进阶槽，再逐个发 0x70 填基本槽。0xAA 的处理器会清空整张
// 进阶表，所以必须在 0x70 之前发，否则刚写进去的进阶槽会被清掉——
// 不过基本槽不在被清范围内，两者互不影响，这里仍按「先整表、后单条」的顺序。
func (c *Conn) sendSkillList() {
	// 取一份私有快照再遍历：evState 的 map 会被 tick / 存档 / 事件并发改写，
	// 锁外持有 map 引用是 "concurrent map iteration and map write" 的温床。
	c.mu.Lock()
	snap := cloneStateLocked(c.evState)
	c.mu.Unlock()
	var skills map[int]int
	var attrs map[string]int
	if snap != nil {
		skills, attrs = snap.Skills, snap.Attrs
	}
	expOf := func(id int) int {
		if attrs == nil {
			return 0
		}
		return attrs[skillExpKey(id)]
	}
	valid := func(id int) bool {
		if setup.tables == nil {
			return true
		}
		_, ok := setup.tables.Skill(uint32(id))
		return ok
	}
	basics, advanced, skipped := splitSkillRows(skills, expOf, valid)

	if len(advanced) > maxAdvancedSlots {
		c.log.Infof("[#%d] 进阶武学 %d 门超过客户端 %d 槽，只下发前 %d 门（按等级降序）",
			c.id, len(advanced), maxAdvancedSlots, maxAdvancedSlots)
		advanced = advanced[:maxAdvancedSlots]
	}
	if len(basics) > maxBasicSlots {
		c.log.Infof("[#%d] 基本武学 %d 门超过客户端 %d 槽，只下发前 %d 门",
			c.id, len(basics), maxBasicSlots, maxBasicSlots)
		basics = basics[:maxBasicSlots]
	}

	if len(advanced) > 0 {
		if err := c.send(cmdSkillListAA, buildSkillListAA(advanced)); err != nil {
			c.log.Errorf("[#%d] 发 0xAA 武学列表失败: %v", c.id, err)
		}
	}
	// 0x70 的 @0/@2 会被客户端直接写进学点/精字段，必须带当前真实值。
	study, jing := c.skill70PanelState()
	for _, r := range basics {
		if err := c.send(0x70, buildSkill70(r.ID, study, jing, r.Level, r.Exp)); err != nil {
			c.log.Errorf("[#%d] 发 0x70 技能 %d 失败: %v", c.id, r.ID, err)
			break
		}
	}
	if len(advanced) > 0 || len(basics) > 0 {
		c.log.Debugf("[#%d] 已下发已学武学：进阶 %d 门（0xAA，%d 字节）、基本 %d 门（0x70）",
			c.id, len(advanced), len(buildSkillListAA(advanced)), len(basics))
	}
	if len(skipped) > 0 {
		c.log.Infof("[#%d] 武学列表跳过 %d 个非武学键：%v", c.id, len(skipped), skipped)
	}
}
