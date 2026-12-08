package main

// 0x61 —— 武功灯笼「指定使用 / 切换武功」（2026-11-29 实测定案，见逆向分析-51）
//
// 真实样本（用户 2026-11-29 的 Go 服日志）：
//
//	11:36:07  C->S cmd=0x61 len=3 args=05 51 0F
//	12:00:00  C->S cmd=0x61 len=3 args=00 54 0F
//	12:00:04  C->S cmd=0x61 len=3 args=05 51 0F
//	12:00:08  C->S cmd=0x61 len=3 args=0D 54 0F
//
//	<第 1 字节> = 装备槽索引（0..15）
//	<后 2 字节> = u16 小端武功 id
//	  51 0F = 0x0F51 = 3921 = 蔣家心法（武学系数.csv EquipPos={心;}）
//	  54 0F = 0x0F54 = 3924 = 中鋒刀法（EquipPos={刀;格;}）
//
// 槽位语义（2026-11-29 13:19 真服 0x1E 整表 + 2026-12-08 16:47 客户端灯笼分页实测**终确认**）：
//   - 私服登录 SQL `SELECT eq_kf_0,eq_kf_1,...,eq_kf_15 FROM char_equip`
//     （D:/JY 服务端/MySQL5.5/data/mysql/general_log.CSV:66）——**正好 16 个槽**；
//   - 实测首字节 00 / 05 / 0D 全落在 0..15；
//   - 真服 0x1E 里槽 5 = i=940 = i=930+5*2，与 C→S 首字节 0x05 精确对应。
//
// ✅ **槽号 ↔ 装备位置是固定映射**（2026-12-08 16:47 客户端灯笼 UI 截图 + 内存互证）：
//
//	0刀 1枪 2剑 3鞭 4棍 5心(内) 6刺 7轻 8毒 9医 10阵 11拳 12闪 13格 14镖(暗器) 15未用
//
// 依据：① 私服 `窗口1程序集.ecode:2868` 的登录包逐槽赋值就是这张表；
// ② 客户端灯笼按「刀/枪/剑/…/格」分页，用户实测截图里「剑 内 格」三页各勾一门；
// ③ 内存实测（PID 7432）：槽2=3937 氣化劍術{剑;格;}、槽5=3921 蔣家心法{心;}、
// 槽13=3937 → 剑/内/格 三页各自对得上；
// ④ 旧结论「槽号不绑定装备位置」是误读：`3924 中鋒刀法{刀;格;}` 同时出现在槽 0 与槽 13，
// 不是「同一槽能放不同类别」，而是同一门武功在「刀」「格」两个分页里各勾了一次。
// 真服 0x1E 样本也全部吻合：槽0=3504 金烏刀法、槽4=1015 普渡杖法、槽5=1000 少林心法、
// 槽6=1021 一指禪、槽7/12=1305 淩波微步(轻/闪)、槽11=1054 寂滅爪精要(拳)、槽13 同为 1054(格)。
//
// ⚠️ 服务端仍**不做**「槽号 ↔ 武学系数.csv 装备位置」的校验（客户端自己就限制了），
// 但**读**的时候必须按这张表取，不能靠装备位置反查 —— 一门 {剑;格;} 的武功
// 会同时出现在槽 2 和槽 13，按位置反查会先命中槽 2，拿到的是「剑」页而不是「格」页。
//
// 截图互证：灯笼「内」页勾选「✓ 蔣家心法 2級」，与登录时 0xAA 下发的
// `51 0F 02 00 17 00 00 00`（id=3921 / 等级 2 / 熟练度 23）完全对应。
//
// 静态互证：
//   - `_re/out/jy_cmdrefs.csv:751`  `61,2,610F,FUN_0065c7b0` —— 客户端硬编码 0x61 发包模板
//   - `逆向分析-06-静态接口清单.md` §命令 0x61 —— 标注「抓包未出现」，本次是首次实测
//   - `_re/out/decomp2/s2c_61_FUN_00661afc.c` —— S→C 0x61 是**实体外观/装备块**，
//     循环读 `u32 实体id + u16 值` 并查名字表；它不是 3 字节回声，
//     所以绝不能把上行 args 原样当服务端确认帧的正式实现（echo 仅供实验）。
//
// ✅ 服务端确认帧已定案（2026-11-29 13:03 真服抓包，文档 51 §1.5）：
//
//	13:03:36  C->S 0x61 05 E9 03  →  13:03:36  S->C 0x6E 05 E9 03  (+0.000s)
//	13:03:59  C->S 0x61 05 E8 03  →  13:03:59  S->C 0x6E 05 E8 03  (+0.001s)
//
// 即：确认帧命令字是 **0x6E**（不是 0x61），载荷就是上行 args 的 3 字节原样回声。
// 静态互证 `_re/out/decomp2/s2c_6e_FUN_006652c4.c`：取第 1 字节 slot（边界 0..14）、
// 从偏移 2 读 u16 武功 id，写进 `DAT_018c7054 + 0x71E0 + slot*2` 的 u16 表 ——
// 正是客户端的灯笼装备槽表。关窗重开和「請在武功燈籠先指定使用內功」读的都是它，
// 所以缺这一帧会同时造成「勾选回退」和「修炼内功无反应」，两个症状同源。
//
// ✅ 登录回填也已定案（2026-11-29 13:19 第二次登录抓包，文档 51 §1.6）：
//
// 真服「装备前 / 装备后」两份 0x1E（都是 1965 字节）距包尾 byte-diff 只有 10 字节，
// 其中唯一与装备有关的是 k=1025（绝对偏移 i=940）的 u16：
//
//	4024 (0x0FB8 易筋經 {心;})  →  1000 (0x03E8 少林心法 {心;})
//
// 往上展开就是 16 槽 u16 小端整表（i=930 起，槽 0..15，i=930+slot*2）：
//
//	[3504 金烏刀法, 0, 0, 0, 1015 普渡杖法, 1000 少林心法, 1021 一指禪,
//	 1305 淩波微步, 0, 0, 0, 1054 寂滅爪精要, 1305 淩波微步, 1054 寂滅爪精要, 0, 0]
//
// 槽 5 = i=930+5*2 = i=940，与 C→S 0x61 的首字节 0x05 精确对应；
// 每个非零值都能在 武学系数.csv 查到。
// ⚠️ 不要从这份表反推「槽号 ↔ 装备位置」以外的规律：槽号就是分页序号，
// 一门 {拳;格;} 的武功可以同时在「拳」页和「格」页各勾一次（两个槽各存一份）。
// 服务端不校验，只按槽号读。
//
// ⚠️ 但这个偏移**不能套到 Go 服**：Go 服下发的 0x1E 是 1413 字节模板
// （char_1e_1413.bin，官服样本），真服这份是 1965 字节，前部变长物品区长度不同；
// 实测 1413 模板里 k=1035 处还是 5 字节物品记录（E3 00 00 00 C8），
// 整包也**搜不到任何 16 槽武功表**，连名字/金钱的距尾偏移都对不上。
// 所以登录回填不写 0x1E，改用已定案的 S→C 0x6E 逐槽下发（效果等价：客户端
// s2c_6e 直接把 <slot><u16 id> 写进 角色+0x71E0+slot*2，正是 0x1E 要填的那张表）。

import (
	"encoding/binary"
	"fmt"
	"strings"

	"jyserver/internal/jyevents"
)

const (
	cmdEquip61      = 0x61
	cmdEquipAck6E   = 0x6E    // S→C 确认帧：真服实测把上行 3 字节原样回给客户端
	equipSlotCount  = 16      // 私服 char_equip.eq_kf_0..15，实测首字节 00/05/0D
	equipAckMaxSlot = 14      // s2c_6e_FUN_006652c4：`if (0xe < slot) 抛异常`
	equipAttrPrefix = "装备武功_" // evState.Attrs 键前缀 → player_kv(kind='attr')
)

// 灯笼分页槽号（= 0x61 首字节）。见文件头那张映射表。
//
// 读的时候必须用这些常量，不要用「装备位置」反查：一门 {剑;格;} 的武功
// 会同时出现在槽 2 和槽 13，按位置反查会先命中槽 2（剑页）而不是槽 13（格页）。
const (
	equipSlotDao   byte = 0  // 刀
	equipSlotQiang byte = 1  // 枪
	equipSlotJian  byte = 2  // 剑
	equipSlotBian  byte = 3  // 鞭
	equipSlotGun   byte = 4  // 棍
	equipSlotXin   byte = 5  // 内（心法）
	equipSlotCi    byte = 6  // 刺
	equipSlotQing  byte = 7  // 轻
	equipSlotDu    byte = 8  // 毒
	equipSlotYi    byte = 9  // 医
	equipSlotZhen  byte = 10 // 阵
	equipSlotQuan  byte = 11 // 拳
	equipSlotShan  byte = 12 // 闪
	equipSlotGe    byte = 13 // 格（格挡武学，防御唯一来源）
	equipSlotBiao  byte = 14 // 镖（暗器）
)

// equipAttrKey 把槽位字节转成存档键。沿用原有键名，避免升级后旧存档丢失。
func equipAttrKey(slot byte) string {
	return fmt.Sprintf("%s%d", equipAttrPrefix, slot)
}

// equippedSkillOf 读回某个槽位当前指定的武功（供登录回填/测试用）。
// 返回 0 表示该槽为空。
func equippedSkillOf(c *Conn, slot byte) uint16 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return equippedSkillLocked(c, slot)
}

func equippedSkillLocked(c *Conn, slot byte) uint16 {
	if c.evState == nil {
		return 0
	}
	return uint16(c.evState.Attrs[equipAttrKey(slot)])
}

// equippedSlots 返回 16 槽整表，供日志与将来的 0x1E 回填使用。
// 索引即 0x61 首字节，值 0 = 空槽。
func equippedSlots(c *Conn) [equipSlotCount]uint16 {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out [equipSlotCount]uint16
	for i := range out {
		out[i] = equippedSkillLocked(c, byte(i))
	}
	return out
}

// formatEquipSlots 把 16 槽整表打成「0:3924 5:3921 13:3924」这种紧凑形式。
func formatEquipSlots(slots [equipSlotCount]uint16) string {
	parts := make([]string, 0, equipSlotCount)
	for i, id := range slots {
		if id != 0 {
			parts = append(parts, fmt.Sprintf("%d:%d", i, id))
		}
	}
	if len(parts) == 0 {
		return "(全空)"
	}
	return strings.Join(parts, " ")
}

// sendEquipSlotsOnLogin 在客户端场景初始化完成后，把存档里的灯笼装备表
// 用 S→C 0x6E 逐槽补发给客户端，实现「重登后仍保持勾选」。
//
// 为什么不写 0x1E：真服确实把 16 槽塞在登录 0x1E 里（文档 51 §1.6），
// 但那是 1965 字节布局；Go 服下发的 1413 字节模板是另一套布局，
// 距包尾偏移不通用，硬写会破坏其他字段。0x6E 是已实测、且客户端
// s2c_6e 直接写同一张 角色+0x71E0+slot*2 表的等价通道。
//
// 空槽不下发（真服从未下发过 id=0 的 0x6E，且客户端初始就是 0）。
// 静态解析器 s2c_6e 的槽位上界是 14（0xe < slot 即抛异常），
// 所以槽 15 只落库、不补发，并打日志提醒。
func (c *Conn) sendEquipSlotsOnLogin() {
	if !cfg.EquipLoginResend {
		c.log.Infof("[#%d] 登录回填已关闭（equip_login_resend=off），保留存档但不下发 0x6E", c.id)
		return
	}
	slots := equippedSlots(c)
	sent, empty, skipped := 0, 0, 0
	for i, id := range slots {
		if id == 0 {
			empty++
			continue
		}
		if i > equipAckMaxSlot {
			skipped++
			c.log.Infof("[#%d] 登录回填跳过槽 %d（武功 %d）：s2c_6e 槽位上界为 %d，"+
				"下发可能触发客户端异常；存档仍保留", c.id, i, id, equipAckMaxSlot)
			continue
		}
		args := make([]byte, 3)
		args[0] = byte(i)
		binary.LittleEndian.PutUint16(args[1:3], id)
		if err := c.send(cmdEquipAck6E, args); err != nil {
			c.log.Errorf("[#%d] 登录回填 0x6E 槽 %d 武功 %d 失败: %v", c.id, i, id, err)
			continue
		}
		sent++
	}
	// 旧文案「跳过 0 槽」会被误读成「跳过槽位 0」，实际槽 0 的帧确实下发了。
	// 明确写出「空槽」与「越界跳过」两个计数，排查时不产生歧义。
	c.log.Debugf("[#%d] 登录回填灯笼装备表：%s（下发 %d 帧 0x6E，空槽 %d 个不下发，越界跳过 %d 槽）",
		c.id, formatEquipSlots(slots), sent, empty, skipped)
}

// handleEquip61 处理灯笼勾选 / 取消 / 切换。
//
// 三种动作都是同一个 3 字节形态 `<u8 槽位 0..15><u16 武功id>`，已全部实测
// （真服抓包见文档 51 §1.5，Go 服实机见 §1.7）：
//
//	勾选       id = 武功 id，如 `00 54 0F`（槽0 / 中鋒刀法 3924）
//	同槽切换   id 换成另一门，如 `05 E9 03` → `05 E8 03`
//	取消       id = 0，如 `00 00 00`、`05 00 00` —— 删掉该槽并原样回 0x6E
//
// 短包（<3 字节）从未在真机出现过，只记日志、不写状态、不回帧。
// 更长的包也照样解析前 3 字节并把多余部分打进日志。
func handleEquip61(c *Conn, args []byte) {
	raw := fmt.Sprintf("% X", args)

	if len(args) < 3 {
		c.log.Debugf("[#%d] 0x61 灯笼请求（短包 %d 字节）：%s —— 真机未见过；"+
			"取消已定案为 3 字节 `<槽位> 00 00`，此包只记录不处理",
			c.id, len(args), raw)
		return
	}

	slot := args[0]
	id := binary.LittleEndian.Uint16(args[1:3])
	extra := ""
	if len(args) > 3 {
		extra = fmt.Sprintf(" 额外=% X", args[3:])
	}

	name := skillNameOf(uint32(id))
	equipPos := ""
	if id != 0 && setup.tables != nil {
		if sc, ok := setup.tables.Skill(uint32(id)); ok && sc != nil {
			equipPos = sc.EquipPos
		}
	}

	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	if c.evState.Attrs == nil {
		c.evState.Attrs = map[string]int{}
	}
	level := c.evState.Skills[int(id)]
	attrKey, attrVal := equipAttrKey(slot), int(id)
	if id == 0 {
		delete(c.evState.Attrs, attrKey)
	} else {
		c.evState.Attrs[attrKey] = attrVal
	}
	c.mu.Unlock()
	c.saveAttr(attrKey, attrVal)

	c.log.Debugf("[#%d] 0x61 指定使用武功：槽位=0x%02X 武功=%d(%s) 装备位置=%s 已学等级=%d%s 原始=%s",
		c.id, slot, id, name, equipPos, level, extra, raw)
	if slot >= equipSlotCount {
		c.log.Errorf("[#%d] 0x61 警告：槽位 0x%02X 超出 16 槽约定（char_equip.eq_kf_0..15）；"+
			"仍记账落库，但不下发确认帧（s2c_6e 上界 %d，文档 51 §1.8）",
			c.id, slot, equipAckMaxSlot)
	} else if slot > equipAckMaxSlot {
		c.log.Debugf("[#%d] 0x61 槽位 0x%02X（槽 15）：已落库但**未下发 0x6E** —— "+
			"s2c_6e_FUN_006652c4 的 `if (0xe < slot) 抛异常`，回帧会让客户端崩；"+
			"真服该槽确认帧无样本，不臆测（文档 51 §1.8）", c.id, slot)
	}
	c.log.Infof("[#%d] 当前灯笼装备表（16 槽）：%s", c.id, formatEquipSlots(equippedSlots(c)))

	// 装备槽是属性域的一项，已在上面按 attr 增量落库（文档 50）。

	// ⚠️ 静态边界（文档 51 §1.8）：客户端 s2c_6e 解析器 `if (0xe < slot) 抛异常`。
	// 槽 >14（槽 15、以及 >=16 的越界值）下发任何确认帧都会触发客户端异常；
	// 登录回填已经跳过这些槽，运行时也统一不回帧 —— 只记账落库，等真服样本再定案。
	if slot > equipAckMaxSlot {
		return
	}

	// 真服实测（文档 51 §1.5）：确认帧是 S→C 0x6E + 上行 3 字节原样回声。
	// 客户端 s2c_6e handler 据此写灯笼装备槽表；缺帧就会关窗回退 / 修炼无效。
	switch cfg.EquipReplyMode {
	case "none":
		c.log.Debugf("[#%d] 0x61 已落库但**未下发确认帧**（equip_reply_mode=none）："+
			"客户端重开灯笼会回退", c.id)
	case "echo":
		// 旧实验：回 S→C 0x61。真服抓包已证伪（0x61 是实体外观块，不是确认帧），
		// 保留仅供对照，不要在生产配置里用。
		if err := c.send(cmdEquip61, append([]byte(nil), args...)); err != nil {
			c.log.Errorf("[#%d] 0x61 实验回声下发失败: %v", c.id, err)
		} else {
			c.log.Infof("[#%d] 实验模式 echo：回了 0x61（真服实测应为 0x6E，仅作对照）", c.id)
		}
	default: // "6e" —— 定案实现
		if err := c.send(cmdEquipAck6E, append([]byte(nil), args...)); err != nil {
			c.log.Errorf("[#%d] 0x6E 装备确认帧下发失败: %v", c.id, err)
		} else {
			c.log.Debugf("[#%d] 0x6E 装备确认帧：槽位=%d 武功=%d 原样回声 % X",
				c.id, slot, id, args)
		}
	}
}
