package main

// 吃药 / 吃东西：C→S 的使用物品请求。
//
// 私服抓包与文档里都没留下这条请求的样本，所以这里做「宽容解析」：
// 依次尝试 偏移 0/1/2 × 宽度 4/2，取第一个能在 药品.csv 里查到的 id。
// 药品 id 都是 5 位数（u16 范围），所以 u16/u32 两种写法都能命中。
//
// 只要命中就按 药品.csv 的 44 列执行：
//
//	精/气/神/内 的当前与上限、饱食、饮水 → vitals（0x7B 下发）
//	学点/实战/名声/杀气 → evState.Attrs（0x7B 下发）
//	毒/内伤/流血等状态位 → 暂不实现（没有对应的状态机，宁可不动）
//
// 注意：客户端物品栏本身没有可靠下发（0x1E 物品区未定案），
// 所以「背包里有没有」默认不校验（config: item_use_check=0），
// 免得测试时因为服务端账本对不上而吃不了药。

import (
	"encoding/binary"
	"fmt"
	"strings"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
)

// 礼盒类物品：目前只落地传家礼盒 37682（0x9332）。
//
// 2026-12-07 官服宝盒抓包定案（同类宝盒 37619）：
//
//	C→S 0x0B len=11 <u32 itemID> <u16 参数> <4B 其他> <checksum>
//	S→C 0x0B len=6  原样回请求前 6 字节
//	S→C 0x77 len=6  <u32 itemID> <u8 耐久> <u8 数量=1>   × N
//
// 注意 0x77 的 `3C 01` 是「耐久 60 + 数量 1」，不是 16 位耐久 316；
// 装备数据.csv 里传家宝耐久是 20，所以帧尾应为 `14 01`。
const (
	giftBoxHeirloom      = 37682
	giftBoxBlessed       = 37746 // 神佑套装组（0x9372），一套 13 件
	giftBoxSkillKit      = 37683 // 技能工具包（0x9333），一套 9 件生活工具
	giftBoxMartialSecret = 37132 // 武学秘宝（0x910C），20 本武学秘本(满)
)

// bagReopenHint 是「物品栏不会自己重排」的说明，**只写进服务端日志、不下发客户端**。
//
// 为什么需要它（2026-12-09 反汇编定案，详见 itemrefresh.go 文件头）：
// 客户端物品窗口的格子是**开窗那一刻**按当时的物品条数建出来的，
// 之后没有任何服务端帧能让已打开的窗口重排：
//   - 0x77 的 FUN_0080c34c 只写记录数组，函数体内零界面调用；
//   - 0x1B 的 FUN_00668b9c 只给已有记录打「新物品」位（rec+6 |= 0x80），
//     不新建记录也不重画。
//
// 私服同样无解：辅助.ecode:4052 的 `物品保存加发封包` 只发 0x77 不带 0x1B，
// 窗口1程序集.ecode 的批量购买分支里还留着注释「批量购买，需重登后显示！」。
//
// 2026-12-09 官服抓包补证（jy_capture/bagscroll_20261209_1805.pcapng）：
// 用户在物品窗口静止 + 反复拖动滚动条 43 秒，C→S **0 帧**、S→C 只有
// 0xA9 周期包和周围玩家实体广播，没有任何刷新命令。即拖动滚动条引发的
// 重绘是纯客户端 UI 事件，不产生网络流量，服务端更无从触发。
// 所以玩家可选择的恢复手段有两个：**关窗重开** 或 **拖动滚动条**。
//
// 用户定案：**不要发系统文本**（实测官服/私服都不发，游戏里突然冒一句
// 「请关窗重开」很出戏），只在日志里留一条 info 给运维/排查时看。
const bagReopenHint = "客户端物品栏不会自动重排，需玩家关窗重开或拖动滚动条才能看到新物品"

// bagReopenHintMinItems 是往日志里追加上面那句说明的件数门槛。
// 单件入包时不必每次都提（吃药、捡一件掉落都会走批量路径），取 5 件起。
const bagReopenHintMinItems = 5

// heirloomGearIDs 是传家礼盒下发的 8 件传家宝，顺序照私服装备表/礼盒清单。
var heirloomGearIDs = []uint32{
	11047, // 传家宝刀
	12130, // 传家宝剑
	13066, // 传家宝棍
	14056, // 传家宝枪
	15080, // 传家宝鞭
	18072, // 传家宝爪
	27058, // 传家宝衣
	26028, // 传家宝鞋
}

// 神佑套装组 37746 的图标描述：
// 「含神佑武器+神佑披风+神佑护腕+神佑戒指+神佑项链+神佑冠+神佑靴+神佑袍。
// 组合及内容物皆不可交易。」
// 2026-12-08 用户实测截图：「神佑武器」是一整套 6 把（刀剑杖枪鞭爪各一把），
// 不是随机一件。所以整套共 13 件 = 6 武器 + 7 防具饰品，全部下发。
var blessedGearIDs = []uint32{
	11171, // 神佑刀   攻110
	12168, // 神佑剑   攻110
	13098, // 神佑杖   攻110
	14088, // 神佑枪   攻110
	15112, // 神佑鞭   攻110
	18109, // 神佑爪   攻110
	20082, // 神佑披风 防40
	22091, // 神佑护腕 防60
	23043, // 神佑戒指 防15
	24040, // 神佑项炼 防25（原表用「炼」）
	25080, // 神佑冠   防45
	26095, // 神佑靴   防55
	27169, // 神佑袍   防90
}

// 技能工具包 37683 的图标描述（用户按客户端录入）：
// 「开启后可获得钓竿、锅子、线轴、梭子、斧头、锯子、打铁锤、针线包、十字镐各 1」。
// 9 件都在 装备数据.csv 里（itemtype2=231，耐久 60），0x77 的耐久字节因此是 60。
// 顺序照客户端描述文案，不按 itemID 排序 —— 帧序与文案一致才好对抓包。
// 武学秘宝 37132 的客户端描述：「打开可获得20本武学秘本（满）」。
// 武学秘本(满) = 63576（装备数据.csv itemtype2=235），空本 63575 不发。
// 真机 0x0B：0C 91 00 00 C8 01 04 00 00 00 8A（2026-12-09 14:25）。
var martialSecretBookIDs = func() []uint32 {
	out := make([]uint32, 20)
	for i := range out {
		out[i] = 63576
	}
	return out
}()

var skillKitIDs = []uint32{
	45001, // 钓竿
	45003, // 锅子
	45005, // 线轴
	45009, // 梭子
	45010, // 斧头
	45011, // 锯子
	45013, // 打铁锤
	45006, // 针线包
	45007, // 十字镐
}

// giftBoxContents 是硬编码兜底表，只在 宝盒内容.csv 未加载时用（测试/老部署）。
// 正常运行时内容全部来自 setup.tables.GiftBoxes —— 加新宝盒只改 CSV，不改代码。
var giftBoxContents = map[int][]uint32{
	giftBoxHeirloom:      heirloomGearIDs,
	giftBoxBlessed:       blessedGearIDs,
	giftBoxSkillKit:      skillKitIDs,
	giftBoxMartialSecret: martialSecretBookIDs,
}

// giftBoxItemsOf 取宝盒的固定内容列表。
// 表里有就用表（顺序 = CSV 行序），没加载才回退硬编码；两者都没有返回 nil。
func giftBoxItemsOf(boxID int) []jydata.GiftBoxItem {
	if setup.tables != nil {
		if items, ok := setup.tables.GiftBoxes[uint32(boxID)]; ok && len(items) > 0 {
			return items
		}
	}
	if ids, ok := giftBoxContents[boxID]; ok {
		out := make([]jydata.GiftBoxItem, 0, len(ids))
		for _, id := range ids {
			out = append(out, jydata.GiftBoxItem{ItemID: id, Count: 1})
		}
		return out
	}
	return nil
}

// isGiftBoxID 判断一个物品 ID 是不是已配置的宝盒。
func isGiftBoxID(id int) bool {
	if id <= 0 {
		return false
	}
	if setup.tables != nil {
		if items := setup.tables.GiftBoxes[uint32(id)]; len(items) > 0 {
			return true
		}
	}
	_, ok := giftBoxContents[id]
	return ok
}

// findGiftBoxID 在 0x0B 载荷里找礼盒物品 ID。
// 复用药品的宽容解析：先按 u32，再按 u16，避免客户端把 ID 放在不同偏移。
func findGiftBoxID(args []byte) int {
	for _, off := range []int{0, 1, 2, 3} {
		if off+4 <= len(args) {
			if id := int(binary.LittleEndian.Uint32(args[off:])); isGiftBoxID(id) {
				return id
			}
		}
		if off+2 <= len(args) {
			if id := int(binary.LittleEndian.Uint16(args[off:])); isGiftBoxID(id) {
				return id
			}
		}
	}
	return 0
}

// giftItemDurability 从装备表取 0x77 的耐久字节；表里没有就退回 1。
// 0x77 的耐久只有一个字节，超过 255 按 255 钳住。
func giftItemDurability(itemID uint32) byte {
	if setup.tables != nil && setup.tables.Equipment != nil {
		if eq := setup.tables.Equipment[itemID]; eq != nil && eq.Durability > 0 {
			if eq.Durability > 255 {
				return 255
			}
			return byte(eq.Durability)
		}
	}
	return 1
}

// handleGiftBoxUse 处理礼盒：先回声 0x0B，再逐件发 0x77。
// 顺序照官服抓包，不能把 0x77 排在 0x0B 前面。
//
// 物品入账在 sendItemIn 里完成（第 4 个参数 stateDelta=1），本函数不再单独写
// evState.Items —— 否则会重复记两遍。
func handleGiftBoxUse(c *Conn, args []byte, boxID int) {
	if len(args) >= 6 {
		if err := c.send(cmdUseItem0B, args[:6]); err != nil {
			c.log.Errorf("[#%d] 礼盒 %d 回 0x0B 确认失败: %v", c.id, boxID, err)
			return
		}
	}

	items := giftBoxItemsOf(boxID)
	if len(items) == 0 {
		c.log.Errorf("[#%d] 礼盒 %d 没有配置内容（宝盒内容.csv 缺失或 boxID 未登记）", c.id, boxID)
		return
	}
	total := 0
	given := make([]itemRefreshEntry, 0, 8)
	for _, item := range items {
		dura := giftItemDurability(item.ItemID)
		for i := 0; i < item.Count; i++ {
			if err := c.sendItemIn(uint16(item.ItemID), dura, 1, 1); err != nil {
				c.log.Errorf("[#%d] 礼盒 %d 下发物品 %d 失败: %v", c.id, boxID, item.ItemID, err)
				return
			}
			// 刷新帧的耐久必须与上面 0x77 发出去的那个字节一致：
			// 客户端是按 id + 耐久 逐字段匹配已有记录的，对不上就静默不刷新。
			given = append(given, itemRefreshEntry{
				ItemID: item.ItemID,
				Dura:   dura,
				Extra:  itemRefreshExtraDefault,
			})
			total++
		}
	}

	// 0x77 只把物品塞进客户端的背包数组，不会重画物品窗口：
	// 一次开盒拿到几十上百件时，超出可视区的那些必须关窗再开才看得到。
	// 补一帧 0x1B 只是把这几件标成「新物品」（私服购买成功后的同款帧），
	// 它不重排格子；这一层客户端没给服务端任何入口，所以只在日志里留一句提醒。
	if err := c.sendItemRefresh(given); err != nil {
		c.log.Errorf("[#%d] 礼盒 %d 后发 0x1B 新物品标记失败: %v", c.id, boxID, err)
	}

	c.sendSysMsg(fmt.Sprintf("你打开了礼盒，获得 %d 件物品。", total))
	if total >= bagReopenHintMinItems {
		c.log.Infof("[#%d] 使用礼盒 %d：下发 %d 件物品（%d 种）—— %s",
			c.id, boxID, total, len(items), bagReopenHint)
	} else {
		c.log.Infof("[#%d] 使用礼盒 %d：下发 %d 件物品（%d 种）", c.id, boxID, total, len(items))
	}
}

// findMedicine 在请求载荷里找出一个药品。
// 返回 药品、id、数量（数量找不到时返回 1）。
func findMedicine(args []byte) (*jydata.Medicine, int, int) {
	if setup.tables == nil {
		return nil, 0, 0
	}
	for _, off := range []int{0, 1, 2, 3} {
		if off+2 > len(args) {
			continue
		}
		// 先按 u32（有些客户端把 itemID 放在 u32 槽里）
		if off+4 <= len(args) {
			if id := int(binary.LittleEndian.Uint32(args[off:])); id > 0 && id <= 0xFFFF {
				if m := setup.tables.Medicine[uint32(id)]; m != nil {
					return m, id, countAfter(args, off+4)
				}
			}
		}
		if id := int(binary.LittleEndian.Uint16(args[off:])); id > 0 {
			if m := setup.tables.Medicine[uint32(id)]; m != nil {
				return m, id, countAfter(args, off+2)
			}
		}
	}
	return nil, 0, 0
}

// countAfter 取「物品 id 之后」的数量字段（u16 或 u32），不像就返回 1。
func countAfter(args []byte, off int) int {
	if off+2 <= len(args) {
		if n := int(binary.LittleEndian.Uint16(args[off:])); n > 0 && n <= 99 {
			return n
		}
	}
	return 1
}

// handleUseItem 处理「使用物品」。主命令字是 C→S 0x0B（文档 49 抓包定案，需回声帧），
// 另外 0x0C / 0x0E 也挂着同一个处理器作兜底，
// 哪个是真的，看日志里哪条先出现即可（另外两条不会命中药品表，只是记一行日志）。
func handleUseItem(c *Conn, args []byte) {
	// 只收短包：使用物品的载荷就是「物品 id + 数量」这种量级。
	// 长包多半是别的命令借用了同号，别乱吃药。
	if len(args) == 0 || len(args) > 16 {
		c.log.Debugf("[#%d] 0x0B/0x0C/0x0E 长包（%d 字节），不当使用物品处理", c.id, len(args))
		return
	}
	// 礼盒分支要在药品之前：它的载荷里可能夹着能被药品解析命中的字节。
	if boxID := findGiftBoxID(args); boxID != 0 {
		handleGiftBoxUse(c, args, boxID)
		return
	}
	// 记忆天书(空) 58181：itemtype2=235，不在药品表，必须先拦下。
	// 学点满 65200 时消耗一本空天书，给一本记忆天书(满) 58182，并把学点清零。
	if isMemoryBookEmptyUse(args) {
		c.handleMemoryBookUse(args)
		return
	}
	// 记忆天书(满) 58182：与存入相反，学点为 0 时消耗一本满天书并恢复学点。
	// 客户端本地扣书、加学点，服务端只记账，不再补发空天书。
	if isMemoryBookFullUse(args) {
		c.handleMemoryBookWithdrawUse(args)
		return
	}
	// 小记忆天书(空) 58264：itemtype2=235，不在药品表，必须先拦下。
	// 学点 >= 10000 时消耗一本空书、扣 10000 学点，给一本小记忆天书(满) 58265。
	// 注意 58265(满) 在药品表里（学点 +10000），走 findMedicine 的取出路径，不能在这里拦。
	if isSmallMemoryBookEmptyUse(args) {
		c.handleSmallMemoryBookUse(args)
		return
	}
	// 中记忆天书(空) 63523：同小记忆天书，学点 >= 25000 时存 25000 换一本 63524(满)。
	// 63524(满) 已在药品表（学点 +25000），走 findMedicine 取出，不能在这里拦。
	if isMediumMemoryBookEmptyUse(args) {
		c.handleMediumMemoryBookUse(args)
		return
	}
	// 追魂令 63585 不是药品、也不是 itemtype2=219/220 的消耗品，
	// 不先拦下来就会掉进「未匹配到药品」日志里，右键毫无效果（2026-12-16 真机）。
	if isSoulRecallCharmUse(args) {
		c.handleSoulRecallCharm(args)
		return
	}

	med, id, count := findMedicine(args)
	if med == nil {
		// 药品表没命中，但装备表里标着「可消耗」（itemtype2 = 219/220）的物品同样要记账。
		// 装备表里 779 件可消耗品中有 29 件不在药品表（天王保命丹 31255 就是其一），
		// 客户端自己会把它们消耗掉；服务端若不扣账，重登又会被补发回来。
		if cid, cname := findConsumableEquipmentID(args); cid != 0 {
			c.handlePlainConsume(args, cid, cname)
			return
		}
		c.log.Infof("[#%d] 使用物品请求（未匹配到药品）：%s", c.id, jyproto.Hex(args))
		return
	}
	if count <= 0 {
		count = 1
	}
	if count > 99 {
		count = 99
	}

	if cfg.ItemUseCheck {
		c.mu.Lock()
		have := 0
		if c.evState != nil {
			have = c.evState.Items[id]
		}
		c.mu.Unlock()
		if have < count {
			c.log.Infof("[#%d] 使用 %s：背包只有 %d 个，拒绝", c.id, med.Name, have)
			c.sendSysMsg("你身上没有" + med.Name + "。")
			return
		}
	}
	// 扣账**无条件**执行，不受 item_use_check 控制。
	//
	// 早期这里把「校验」和「扣账」一起塞在 if cfg.ItemUseCheck 里，而默认配置就是 0，
	// 于是吃药从来不记账；下线重登时 sendBackpackOnLogin 按账本补发，
	// 刚吃掉的药就整批回来了 —— 用户看到的现象就是「药吃了会复活」（2026-12-09 实测）。
	// 开关只决定「不够时是否拒绝」，不能决定「是否记账」。
	if left, ok := c.consumeItems(id, count); !ok {
		c.log.Infof("[#%d] 使用 %s：背包只有 %d 个，拒绝", c.id, med.Name, left)
		c.sendSysMsg("你身上没有" + med.Name + "。")
		return
	}

	// 药品效果一律按「药品.csv 的回复量」加到**服务端记账的当前值**上，
	// 再把这个绝对值用 0x7B 推下去；不按客户端的表现去猜，也不整包刷满。
	// 当前值会被操作扣精（cost_*）与状态tick改变，所以这里天然是相对回复。
	before := c.vSnapshot()
	d := vitalsDelta{
		Jing: int(med.Jing) * count, JingMax: int(med.MaxJing) * count,
		Qi: int(med.Qi) * count, QiMax: int(med.MaxQi) * count,
		Shen: int(med.Shen) * count, ShenMax: int(med.MaxShen) * count,
		Nei: int(med.Nei) * count, NeiMax: int(med.MaxNei) * count,
		Food: int(med.Food) * count, Water: int(med.Water) * count,
	}
	v, vChanged := c.addVitals(d)
	c.log.Infof("[#%d] 吃药按回复量结算：精 %d→%d、气 %d→%d、神 %d→%d、内 %d→%d、饱食 %d→%d、饮水 %d→%d",
		c.id, before.Jing, v.Jing, before.Qi, v.Qi, before.Shen, v.Shen,
		before.Nei, v.Nei, before.Food, v.Food, before.Water, v.Water)

	// 学点/实战/名声/杀气 走原有的属性刷新通道
	extra := map[string]int{}
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	if med.Study != 0 {
		addStudyPoints(c.evState.Attrs, int(med.Study)*count)
		extra[attrStudyPoints] = c.evState.Attrs[attrStudyPoints]
	}
	if med.Combat != 0 {
		c.evState.Attrs["实战经验"] += int(med.Combat) * count
		extra["实战经验"] = c.evState.Attrs["实战经验"]
	}
	if med.Fame != 0 {
		c.evState.Attrs["名声"] += int(med.Fame) * count
		extra["名声"] = c.evState.Attrs["名声"]
	}
	if med.Killing != 0 {
		c.evState.Attrs["杀气"] += int(med.Killing) * count
		extra["杀气"] = c.evState.Attrs["杀气"]
	}
	c.mu.Unlock()
	c.saveAttrs(extra)

	// 0x7B 必须**无条件**下发，不能看 vChanged。
	//
	// 真服抓包（文档 49 §2）吃大还丹时精气神本来就满（56210→56210），
	// 服务端照样连发三条 0x7B；客栈结算也是「不看变化，一律全发」（§3）。
	// 原因：客户端本地扣精不上报，服务端账本与客户端面板并不一致 ——
	// 0x7B 是绝对值覆盖，只有把它推出去才能把客户端拉回服务端真值。
	// 早期这里用 if vChanged 守着，满值吃药被 clamp 成无变化 → 一帧不发，
	// 客户端面板就一直停在扣过精的旧值上，看起来像「吃药没恢复」。
	if err := c.sendVitals(v); err != nil {
		c.log.Errorf("[#%d] 吃药后下发 0x7B 失败: %v", c.id, err)
	} else {
		c.log.Infof("[#%d] 吃药后强制同步 0x7B（账本%s变化）：%s",
			c.id, map[bool]string{true: "有", false: "无"}[vChanged], describeVitals(v))
	}
	if len(extra) > 0 {
		if err := c.sendAttrRefresh(extra); err != nil {
			c.log.Errorf("[#%d] 吃药后属性刷新失败: %v", c.id, err)
		}
	}

	text := describeMedicine(med, count)

	// 回 0x0B 确认帧。真服抓包（2026-11-28 21:48）：
	//
	//	C→S 0x0B 8C 6D 00 00 C8 01 03 00 00 00 0E   （大还丹 id=28044 在前 4 字节）
	//	S→C 0x0B 8C 6D 00 00 C8 01                  （原样回前 6 字节）
	//
	// 后面的 456(0x01C8) 语义未定，所以不自己编，直接把客户端报的 6 字节抄回去。
	if len(args) >= 6 {
		if err := c.send(cmdUseItem0B, args[:6]); err != nil {
			c.log.Errorf("[#%d] 吃药回 0x0B 确认失败: %v", c.id, err)
		}
	}

	c.sendSysMsg(fmt.Sprintf("你服下 %s%s。", med.Name, text))
	c.log.Infof("[#%d] 使用物品 %d（%s）×%d%s → %s",
		c.id, id, med.Name, count, text, describeVitals(v))
}

// describeMedicine 把药品效果压成一句短文本（只列非零项）。
func describeMedicine(m *jydata.Medicine, count int) string {
	var parts []string
	add := func(label string, v int32) {
		if v == 0 {
			return
		}
		if count > 1 {
			parts = append(parts, fmt.Sprintf("%s%+d", label, v*int32(count)))
			return
		}
		parts = append(parts, fmt.Sprintf("%s%+d", label, v))
	}
	add("精", m.Jing)
	add("精上限", m.MaxJing)
	add("气", m.Qi)
	add("气上限", m.MaxQi)
	add("神", m.Shen)
	add("神上限", m.MaxShen)
	add("内力", m.Nei)
	add("内力上限", m.MaxNei)
	add("饱食", m.Food)
	add("饮水", m.Water)
	add("学点", m.Study)
	add("实战", m.Combat)
	add("名声", m.Fame)
	add("杀气", m.Killing)
	if len(parts) == 0 {
		return ""
	}
	return "（" + strings.Join(parts, "、") + "）"
}

// itemBaoMingDan 是天王保命丹(绑)。
//
// 它在 装备数据.csv（itemtype2=220 可消耗品）里，**不在 药品.csv**，
// 所以 findMedicine 永远匹配不到它 —— 这也是「吃了重登又回来」的直接原因。
// 行为照私服 使用物品程序集.ecode:2148：扣 1 件 → 精/气/神/内 全部回满。
// （私服那句 `当前血 < 1 就返回` 依赖服务端血账本，本服 vitals 没有血字段，跳过。）
const (
	itemBaoMingDan = 31255

	memoryBookEmptyID = 58181 // 记忆天书(空)
	memoryBookFullID  = 58182 // 记忆天书(满)

	// 小记忆天书：入口是「空」58264（itemtype2=235，不在药品表）；
	// 「满」58265 在 药品.csv 里配成 学点+10000，所以取出走普通药品路径（见 findMedicine）。
	smallMemoryBookEmptyID = 58264 // 小记忆天书(空)
	smallMemoryBookFullID  = 58265 // 小记忆天书(满)
	smallMemoryBookStudy   = 10000 // 存/取一本小记忆天书转移的学点数（= 药品.csv 58265 的学点列）

	mediumMemoryBookEmptyID = 63523 // 中记忆天书(空)
	mediumMemoryBookFullID  = 63524 // 中记忆天书(满)
	mediumMemoryBookStudy   = 25000 // 存/取一本中记忆天书转移的学点数（= 药品.csv 63524 的学点列）
)

// memoryBookDeposit 是三种「空书存学点」的共用配置：
// 大/中/小三档只是空满 ID 与转移学点不同，存入流程完全一致，统一走 depositMemoryBook。
// 满书取出不在表里：58182 走专用 handler，58265/63524 已在药品表走普通药品路径。
type memoryBookDeposit struct {
	emptyID, fullID uint32
	study           int
	name            string // 空书中文名，用于日志
	shortageText    string // 学点不足时的系统提示（%d 填门槛）
}

var memoryBookDeposits = []memoryBookDeposit{
	{memoryBookEmptyID, memoryBookFullID, studyPointsCap, "记忆天书(空)", "学点未满 %d，不能使用记忆天书(空)。"},
	{smallMemoryBookEmptyID, smallMemoryBookFullID, smallMemoryBookStudy, "小记忆天书(空)", "学点不足 %d，不能使用小记忆天书(空)。"},
	{mediumMemoryBookEmptyID, mediumMemoryBookFullID, mediumMemoryBookStudy, "中记忆天书(空)", "学点不足 %d，不能使用中记忆天书(空)。"},
}

// consumeItems 从账本里扣掉 count 件并落盘，返回剩余数量。
//
// 语义分两层：
//   - cfg.ItemUseCheck = 1：账本不够就拒绝（ok=false），一件不扣；
//   - cfg.ItemUseCheck = 0：不校验，照扣，但最多扣到 0，绝不让账本变负数。
//
// 无论如何**扣账本身一定会发生**——否则客户端已经消耗掉的东西会在重登时被补发回来。
func (c *Conn) consumeItems(id, count int) (left int, ok bool) {
	if count <= 0 {
		count = 1
	}
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	have := c.evState.Items[id]
	if have < count {
		if cfg.ItemUseCheck {
			c.mu.Unlock()
			return have, false
		}
		count = have // 不校验时最多扣到 0
	}
	c.evState.Items[id] = have - count
	left = c.evState.Items[id]
	if left <= 0 {
		delete(c.evState.Items, id)
		left = 0
	}
	c.mu.Unlock()
	c.saveItem(id, left)
	return left, true
}

// findConsumableEquipmentID 在 0x0B 载荷里找一个「装备表里标着可消耗」的物品。
//
// 判据是 itemtype2 ∈ {219, 220}：这两类是药丸/食物，客户端自己会吃掉。
// 只查装备表、不查药品表——药品表命中会先走 handleUseItem 的正常分支。
// 宽容解析与 findMedicine 同款（偏移 0/1/2/3 × u32/u16）。
func findConsumableEquipmentID(args []byte) (uint32, string) {
	if setup.tables == nil || setup.tables.Equipment == nil {
		return 0, ""
	}
	for _, off := range []int{0, 1, 2, 3} {
		var cands []int
		if off+4 <= len(args) {
			cands = append(cands, int(binary.LittleEndian.Uint32(args[off:])))
		}
		if off+2 <= len(args) {
			cands = append(cands, int(binary.LittleEndian.Uint16(args[off:])))
		}
		for _, v := range cands {
			if v <= 0 || v > 0xFFFF {
				continue
			}
			eq := setup.tables.Equipment[uint32(v)]
			if eq == nil {
				continue
			}
			if eq.Type2 == 219 || eq.Type2 == 220 {
				return uint32(v), eq.Name
			}
		}
	}
	return 0, ""
}

// handlePlainConsume 处理「不在药品表、但确实是可消耗品」的使用请求。
//
// 这类物品没有 药品.csv 的回复量列，所以**效果一律不猜**：
// 只扣账 + 回声 0x0B + 记一行日志，避免凭空造数值。
// 唯一例外是天王保命丹 31255，它的效果在私服源码里是确证的，单独实现。
func (c *Conn) handlePlainConsume(args []byte, itemID uint32, name string) {
	left, ok := c.consumeItems(int(itemID), 1)
	if !ok {
		c.log.Infof("[#%d] 使用 %s：背包只有 %d 个，拒绝", c.id, name, left)
		c.sendSysMsg("你身上没有" + name + "。")
		return
	}

	// 回声 0x0B，与药品/礼盒路径一致（客户端按前 6 字节认账）。
	if len(args) >= 6 {
		if err := c.send(cmdUseItem0B, args[:6]); err != nil {
			c.log.Errorf("[#%d] 使用 %s 回 0x0B 确认失败: %v", c.id, name, err)
		}
	}

	if itemID == itemBaoMingDan {
		// 私服：扣 1 件后 当前血/精/神/内 全部回满。
		// 本服 vitals 只有精/气/神/内（没有血），回满这四项后强制下发 0x7B。
		v, _ := c.setVitalsFull()
		if err := c.sendVitals(v); err != nil {
			c.log.Errorf("[#%d] 使用 %s 后下发 0x7B 失败: %v", c.id, name, err)
		}
		c.log.Infof("[#%d] 使用 %s ×1 → 精/气/神/内 回满（%s），剩余 %d",
			c.id, name, describeVitals(v), left)
		c.sendSysMsg("你服下" + name + "，精、气、神、内力尽复。")
		return
	}

	c.log.Infof("[#%d] 使用 %s ×1：装备表可消耗品，效果未确证，只扣账（剩余 %d）",
		c.id, name, left)
	c.sendSysMsg("你使用了" + name + "。")
}

// isMemoryBookEmptyUse 在 0x0B 载荷里找记忆天书(空) 58181 的 ID。
// 口径与礼盒/药品一致：偏移 0..3 各试 u32/u16。
func isMemoryBookEmptyUse(args []byte) bool {
	for off := 0; off <= 3; off++ {
		if off+4 <= len(args) && binary.LittleEndian.Uint32(args[off:]) == memoryBookEmptyID {
			return true
		}
		if off+2 <= len(args) && binary.LittleEndian.Uint16(args[off:]) == memoryBookEmptyID {
			return true
		}
	}
	return false
}

// handleMemoryBookUse 处理记忆天书(空) 58181 存入（存满 65200 学点）。
// 与大/中/小三档共用 depositMemoryBook，见该函数说明。
func (c *Conn) handleMemoryBookUse(args []byte) { c.depositMemoryBook(args, memoryBookDeposits[0]) }

// isMemoryBookFullUse 在 0x0B 载荷里找记忆天书(满) 58182 的 ID。
func isMemoryBookFullUse(args []byte) bool {
	for off := 0; off <= 3; off++ {
		if off+4 <= len(args) && binary.LittleEndian.Uint32(args[off:]) == memoryBookFullID {
			return true
		}
		if off+2 <= len(args) && binary.LittleEndian.Uint16(args[off:]) == memoryBookFullID {
			return true
		}
	}
	return false
}

// handleMemoryBookWithdrawUse 处理记忆天书(满) 58182 的取出：
// 学点为 0 才准使用 → 消耗 1 本满天书 → 学点恢复为上限 65200。
//
// 客户端右键使用时已在本地扣掉满天书并补上学点，所以服务端成功后只记账：
// 不再回 0x0B 删除帧，也不再下发 0x7B，也不补发记忆天书(空) 58181。
// 条件不满足时客户端不会扣除，服务端只拒绝即可。
func (c *Conn) handleMemoryBookWithdrawUse(args []byte) {
	if len(args) < 6 {
		return
	}
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	have := c.evState.Items[memoryBookFullID]
	study := studyPointsOf(c.evState.Attrs)
	c.mu.Unlock()

	if have <= 0 {
		c.sendSysMsg("你身上没有记忆天书(满)。")
		c.log.Infof("[#%d] 记忆天书(满)：背包没有物品，拒绝", c.id)
		return
	}
	if study != 0 {
		// 客户端自身会校验学点，非 0 时不会扣除；服务端这里只作保险拒绝。
		c.sendSysMsg("学点不为 0，不能取出记忆天书(满)。")
		c.log.Infof("[#%d] 记忆天书(满)被拒：学点 %d != 0", c.id, study)
		return
	}

	if left, ok := c.consumeItems(memoryBookFullID, 1); !ok {
		c.log.Errorf("[#%d] 记忆天书(满)扣账失败：余 %d", c.id, left)
		return
	}

	// 学点只记账恢复；客户端已本地补满，不再发 0x7B。
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	c.evState.Attrs[attrStudyPoints] = studyPointsCap
	c.mu.Unlock()
	c.saveAttr(attrStudyPoints, studyPointsCap)
	// 不补发空天书，除系统提示外不下发任何帧。
	c.log.Infof("[#%d] 记忆天书(满)取出：学点 0 → %d，58182 已消耗", c.id, studyPointsCap)
}

// isSmallMemoryBookEmptyUse 在 0x0B 载荷里找小记忆天书(空) 58264 的 ID。
// 真机帧（2026-12-18）：98 E3 00 00 C8 01 06 00 00 00 4E —— 58264 = 0xE398 在前 4 字节。
// 注意别把 58265（满，0xE399）也算进来：满本走药品路径取出学点，不能在这里拦下。
func isSmallMemoryBookEmptyUse(args []byte) bool {
	for off := 0; off <= 3; off++ {
		if off+4 <= len(args) && binary.LittleEndian.Uint32(args[off:]) == smallMemoryBookEmptyID {
			return true
		}
		if off+2 <= len(args) && binary.LittleEndian.Uint16(args[off:]) == smallMemoryBookEmptyID {
			return true
		}
	}
	return false
}

// handleSmallMemoryBookUse 处理小记忆天书(空) 58264 存入（存 10000 学点）。
// 与大/中/小三档共用 depositMemoryBook，见该函数说明。
func (c *Conn) handleSmallMemoryBookUse(args []byte) {
	c.depositMemoryBook(args, memoryBookDeposits[1])
}

// isMediumMemoryBookEmptyUse 在 0x0B 载荷里找中记忆天书(空) 63523 的 ID。
// 真机帧（2026-12-18）：23 F8 00 00 C8 01 05 00 00 00 8A —— 63523 = 0xF823 在前 4 字节。
// 注意别把 63524（满，0xF824）也算进来：满本走药品路径取出学点，不能在这里拦下。
func isMediumMemoryBookEmptyUse(args []byte) bool {
	for off := 0; off <= 3; off++ {
		if off+4 <= len(args) && binary.LittleEndian.Uint32(args[off:]) == mediumMemoryBookEmptyID {
			return true
		}
		if off+2 <= len(args) && binary.LittleEndian.Uint16(args[off:]) == mediumMemoryBookEmptyID {
			return true
		}
	}
	return false
}

// handleMediumMemoryBookUse 处理中记忆天书(空) 63523 存入（存 25000 学点）。
// 与大/中/小三档共用 depositMemoryBook，见该函数说明。
func (c *Conn) handleMediumMemoryBookUse(args []byte) {
	c.depositMemoryBook(args, memoryBookDeposits[2])
}

// depositMemoryBook 是记忆天书(空) / 小 / 中三档存入学点的**唯一实现**：
// 学点 >= book.study 才准用 → 扣 1 本空书 → 发 1 本满书(0x77) → 学点扣 book.study 落库。
//
// 客户端右键时已在本地扣掉空书与对应学点，服务端成功后只记账：
// 不回 0x0B 删除帧、不发学点 0x7B；只发 0x77 把满书交给客户端。
// 学点不足时客户端不会扣除，服务端这里只作保险拒绝、不改账本、不发回补帧。
// 满书不是新获得物品（只是把空书存满），不发 0x1B 新物品标记与 0x14 系统通知。
func (c *Conn) depositMemoryBook(args []byte, book memoryBookDeposit) {
	if len(args) < 6 {
		return
	}
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	have := c.evState.Items[int(book.emptyID)]
	study := studyPointsOf(c.evState.Attrs)
	c.mu.Unlock()

	if have <= 0 {
		c.sendSysMsg("你身上没有" + book.name + "。")
		c.log.Infof("[#%d] %s：背包没有物品，拒绝", c.id, book.name)
		return
	}
	if study < book.study {
		// 客户端自身会校验学点，不足时不会扣除；服务端这里只作保险拒绝。
		c.sendSysMsg(fmt.Sprintf(book.shortageText, book.study))
		c.log.Infof("[#%d] %s被拒：学点 %d < %d", c.id, book.name, study, book.study)
		return
	}

	if left, ok := c.consumeItems(int(book.emptyID), 1); !ok {
		c.log.Errorf("[#%d] %s扣账失败：余 %d", c.id, book.name, left)
		return
	}

	dur := c.itemDurability(book.fullID)
	if err := c.sendItemIn(uint16(book.fullID), dur, 1, 1); err != nil {
		c.log.Errorf("[#%d] %s满本入包失败: %v", c.id, book.name, err)
		return
	}

	// 学点只记账扣除；客户端已本地扣除，不再发 0x7B。
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	addStudyPoints(c.evState.Attrs, -book.study)
	newStudy := studyPointsOf(c.evState.Attrs)
	c.mu.Unlock()
	c.saveAttr(attrStudyPoints, newStudy)
	c.log.Infof("[#%d] %s→(满)：学点 %d → %d，%d 耐久 %d", c.id, book.name, study, newStudy, book.fullID, dur)
}
