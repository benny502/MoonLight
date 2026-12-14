package main

// 押镖 / 运镖：已实现前三类「镖局包裹」(02)、「镖局镖车」(03)、「护送 NPC」(04)。
//
// 官服抓包四轮（2026-12-13）确定的帧序：
//
//	C→S 0x40 <u8 工作类型>
//	S→C 0x4D <u8 工作类型> <u32×5 报酬表>
//	C→S 0x43 <u8 类型><u32 报酬额><u32 不透明值><u8 校验>
//	S→C 0x4C <u16 镖车> 00 00 20 <u32 金钱>
//	S→C 0x86 <u32 账号><u16 镖车>
//	C→S 0x41 <u16 镖车><u16 0><u32 客户端物品ID><u8 0><u8 校验>
//	S→C 0x48 <u32 金钱><u32 历练累计><u32 名声累计>
//	S→C 0x86 <u32 账号> 00 00
//
// 关键取舍（用户定案）：
//   - 官服 0x43 @5:9 与 0x41 物品ID 每单随机（样本 3/5/49/181、0x361F/0x2C20/
//     0x6D1F/0xB11E/0x11B），是客户端侧值，服务端**不校验**。
//   - 官服档位表每次询问会变；按用户要求简化为**固定表**，服务端只按报酬额
//     匹配自己发出的表。
//   - 名声/历练按用户要求固定每单 +500（像私服一样），0x48 回累计绝对值。
//   - 交镖当下官服只发 0x48 → 0x86；0x89 是别的对话帧，不再发。
//
// 注意 C→S 0x40 与 S→C 0x40（场景实体名册 cmdSceneEnts）同号不同向。

import (
	"encoding/binary"

	"jyserver/internal/jyevents"
)

const (
	cmdEscortStart40 = 0x40 // C→S 开始押镖
	cmdEscortTake41  = 0x41 // C→S 交镖
	cmdEscortPick43  = 0x43 // C→S 选档接镖

	cmdEscortFee4D    = 0x4D // S→C 报酬档位表
	cmdEscortCart4C   = 0x4C // S→C 接镖成功
	cmdEscortReward48 = 0x48 // S→C 交镖结算
	cmdEscortState86  = 0x86 // S→C 镖车状态广播

	cmdEscortParty2A = 0x2A // S→C 护送建组（与 C→S 的槽位表同号不同向）
	cmdEscortJoin2F  = 0x2F // S→C 护送加队

	escortWorkParcel = 0x02 // 第一类：镖局包裹
	escortWorkCart   = 0x03 // 第二类：镖局镖车
	escortWorkNPC    = 0x04 // 第三类：护送 NPC

	escortOtherReward = 500 // 名声/历练每单固定增量（用户定案）

	// escortNPCEnabled 护送（第三类）开关。
	//
	// 2026-12-14 复查 escort6 官服抓包后改判：接护送（0x43 在 23:47:55.141）后
	// 179ms 出现 0x2A、232ms 后连发 6 条 0x2F，而换图要到 23:48:00 才发生 ——
	// 0x2A/0x2F 是**接镖触发**，不是换图触发的通用编组（上一轮判断错了）。
	// 配合 0x2F 的客户端文案「加入你方隊伍」，护送 NPC 走的是组队机制：
	// 0x86 只负责提示文字，实体靠 0x2A 建组 + 0x2F 加成员带出来。
	escortNPCEnabled = true

	// escortPartyReplay 照抄回放开关：接镖时把官服 escort6 那 7 帧原样发一遍
	// （0x2A 组 0x00038344 + 6 条 0x2F 成员）。先用死值确认机制，
	// 有效后再换成本服自己的实体 ID 规则。
	escortPartyReplay = true

	attrEscortWork    = "押镖类型"
	attrEscortCart    = "押镖车"   // 0 = 无镖车
	attrEscortReward  = "押镖报酬"  // 接镖时选中的报酬额
	attrEscortTier    = "押镖档位"  // 客户端报的档位，仅记录不校验
	attrEscortDestMap = "押镖目的地" // 按出发地图与档位决定，避免路线反向
)

// 固定档位表，取官服抓包样本值；镖车号固定，客户端按服务端下发值回显。
var (
	escortRewards = map[byte][5]uint32{
		escortWorkParcel: {400, 300, 1200, 400, 800},
		escortWorkCart:   {3200, 1200, 1600, 4000, 3200},
		escortWorkNPC:    {800, 800, 600, 1600, 3000},
	}
	escortCarts = map[byte]uint16{
		escortWorkParcel: 0xB7FD,
		escortWorkCart:   0xB821,
		escortWorkNPC:    0xC873, // 京城護衛到西夏的少婦（兜底，与兜底目的地 1312 一致）
	}
)

// buildEscortFee4D = `<u8 工作类型> <u32×5 报酬>`（21B）。
func buildEscortFee4D(workType byte) []byte {
	rewards := escortRewards[workType]
	p := make([]byte, 1+4*len(rewards))
	p[0] = workType
	for i, v := range rewards {
		binary.LittleEndian.PutUint32(p[1+i*4:5+i*4], v)
	}
	return p
}

// escortTierIndex 返回报酬额在本类型档位表里的下标（0 起），不在表里返回 -1。
// 这个下标同时是「第几档」，用来选该档对应的目的地路线。
func escortTierIndex(workType byte, reward uint32) int {
	for i, v := range escortRewards[workType] {
		if v == reward {
			return i
		}
	}
	return -1
}

// escortRoute 一条押镖路线：目的地地图 + 本工作类型的镖车号。
//
// 镖车号不是随便填的：它是**客户端押镖任务表的序号**，公式为
//
//	镖车号 = 0xB7BD + 序号
//	记录地址 = 0x011EB2DE + 序号 × 0x12B   （loginp.exe 模块数据区）
//
// 记录布局：+0x03 u8 里程、+0x04 u32 报酬系数、+0x08 u32 载荷模板
// （0xB799=包裹 / 0xB7BD=鏢車 / 0x9C72=信）、+0x11 u8 名字长度、+0x12 Big5 名字。
// 客户端拿号反查记录 → 既得到路线文字，也得到该生成包裹还是镖车。
// **号和路线、类别三者绑死**，发错号就会既显示错路线、又刷错实体
// （三类都发護送号 → 包裹/镖车全变成护送 NPC）。
//
// 已用 6 条实测反算校验公式（序号 → 名字）：0 西夏運到大理的鏢車、
// 3 大理運到西夏的鏢車、56 京城到西夏的小包裹、64 京城到西夏的中包裹、
// 80 京城到西夏的鏢車、100 西夏到京城的鏢車大隊，全部精确命中。
//
// 表里各段序号：
//
//	0-11   鏢車      西夏/大理/華山小茶店/衡山小茶店 × 3 目的地
//	12-23  鏢車隊    同上
//	24-35  鏢車大隊  同上
//	36-47  信        同上
//	54-61  小包裹    京城↔華山/衡山/西夏/大理
//	62-69  中包裹    同上
//	70-77  大包裹    同上
//	78-85  鏢車      京城↔華山/衡山/西夏/大理
//	86-93  鏢車隊    同上
//	94-101 鏢車大隊  同上
//	102-109 信件     同上
//	110-117 護衛鏢車大隊 京城→四地 / 四地→京城
//	124-126 揚州：護衛到京城 / 信件 / 大包裹（揚州只有这三条）
//
// 地图号：2804=京城、1312=西夏、3312=大理、8107=揚州（官服行进序列确定）。
type escortRoute struct {
	dest int
	cart uint16
}

// escortCartOf 按序号算镖车号，方便对着上表核对。
func escortCartOf(index int) uint16 { return uint16(0xB7BD + index) }

// 镖局所在地图。前四张由官服抓包的行进序列与交镖地确认，后两张取自
// 客户端 `share/dat/cartsta.dat`（19 个站点、每条 36 字节、名字后 u16 就是地图号）：
//
//	1 京城 5000   2 衡山山腳小茶店 4000   3 大理 9351   4 西夏 6000
//	5 華山 2000   10 揚州 8000
//
// 那些是城市大地图；镖局在子图上，所以这里用的是子图号（2804/1312/3312/8107），
// 而華山、衡山两处茶店站点本身就是子图（2000/4000）。
const (
	mapJing     = 2804 // 京城（官服 B821 交镖地）
	mapXixia    = 1312 // 西夏（官服 B7FD/B80D/C86B 交镖地）
	mapDali     = 3312 // 大理（私服 B7C0 交镖地）
	mapYangzhou = 8107 // 揚州
	mapHuashan  = 2000 // 華山
	mapHengshan = 4000 // 衡山山腳小茶店
)

// escortRoutes 出发地图 → 工作类型 → **5 个档位各一条路线**。
//
// 为什么按档位分：客户端表里「同一座城到不同目的地」是不同的记录、不同的号，
// 而客户端只按号显示路线。所以要让五个档位分别送不同城市，就必须给每一档
// 准备一个指向对应目的地的号。
//
// 可用目的地受客户端表限制（只能送到有镖师的地方）：
//   - 京城 → 西夏 / 大理 / 華山 / 衡山：三类都有
//   - 西夏 / 大理 → 京城：三类都有；→ 其余三地：只有镖车（包裹只走京城↔四地）
//   - 華山 / 衡山 → 京城：三类都有；→ 其余：只有镖车 / 护送
//   - 揚州 → 京城：表里只有護衛/信件/大包裹三条，没有普通镖车
var escortRoutes = map[uint16]map[byte][5]escortRoute{
	mapJing: { // 京城
		escortWorkParcel: { // 中包裹（第 5 档换大包裹）
			{mapHuashan, escortCartOf(62)},  // 京城到華山的中包裹
			{mapHengshan, escortCartOf(63)}, // 京城到衡山的中包裹
			{mapXixia, escortCartOf(64)},    // 京城到西夏的中包裹（官服实测 B7FD）
			{mapDali, escortCartOf(65)},     // 京城到大理的中包裹
			{mapXixia, escortCartOf(72)},    // 京城到西夏的大包裹
		},
		escortWorkCart: { // 鏢車 / 鏢車隊 / 鏢車大隊
			{mapHuashan, escortCartOf(78)},  // 京城到華山的鏢車
			{mapHengshan, escortCartOf(79)}, // 京城到衡山的鏢車
			{mapXixia, escortCartOf(80)},    // 京城到西夏的鏢車（官服实测 B80D）
			{mapDali, escortCartOf(81)},     // 京城到大理的鏢車
			{mapXixia, escortCartOf(88)},    // 京城到西夏的鏢車隊
		},
		escortWorkNPC: { // 护送认单号（客户端任务表 C853~C878）：号本身决定路线文字与身份
			{mapHuashan, 0xC871},  // 京城護衛到華山的少婦
			{mapHengshan, 0xC872}, // 京城護衛到衡山的少婦
			{mapXixia, 0xC873},    // 京城護衛到西夏的少婦
			{mapDali, 0xC874},     // 京城護衛到大理的少婦
			{mapHuashan, 0xC869},  // 京城護衛到華山的富豪（第 5 档复用華山）
		},
	},
	mapXixia: { // 西夏
		escortWorkParcel: { // 包裹只走京城方向
			{mapJing, escortCartOf(60)}, // 西夏到京城的小包裹
			{mapJing, escortCartOf(68)}, // 西夏到京城的中包裹
			{mapJing, escortCartOf(76)}, // 西夏到京城的大包裹
			{mapJing, escortCartOf(68)},
			{mapJing, escortCartOf(76)},
		},
		escortWorkCart: {
			{mapJing, escortCartOf(84)},    // 西夏到京城的鏢車
			{mapJing, escortCartOf(92)},    // 西夏到京城的鏢車隊
			{mapDali, escortCartOf(0)},     // 西夏運到大理的鏢車（私服原值 B7BD）
			{mapHuashan, escortCartOf(1)},  // 西夏運到華山的鏢車
			{mapHengshan, escortCartOf(2)}, // 西夏運到衡山的鏢車
		},
		escortWorkNPC: {
			{mapDali, 0xC804},     // 西夏護衛到大理的官紳
			{mapHuashan, 0xC805},  // 西夏護衛到華山的官紳
			{mapHengshan, 0xC806}, // 西夏護衛到衡山的官紳
			{mapJing, 0xC877},     // 西夏護衛到京城的少婦
			{mapJing, 0xC86F},     // 西夏護衛到京城的富豪（第 5 档复用京城）
		},
	},
	mapDali: { // 大理
		escortWorkParcel: {
			{mapJing, escortCartOf(61)}, // 大理到京城的小包裹
			{mapJing, escortCartOf(69)}, // 大理到京城的中包裹
			{mapJing, escortCartOf(77)}, // 大理到京城的大包裹
			{mapJing, escortCartOf(69)},
			{mapJing, escortCartOf(77)},
		},
		escortWorkCart: {
			{mapJing, escortCartOf(85)},    // 大理到京城的鏢車
			{mapJing, escortCartOf(93)},    // 大理到京城的鏢車隊
			{mapXixia, escortCartOf(3)},    // 大理運到西夏的鏢車（私服原值 B7C0）
			{mapHuashan, escortCartOf(4)},  // 大理運到華山的鏢車
			{mapHengshan, escortCartOf(5)}, // 大理運到衡山的鏢車
		},
		escortWorkNPC: {
			{mapXixia, 0xC809},    // 大理護衛到西夏的官紳
			{mapHuashan, 0xC807},  // 大理護衛到華山的官紳
			{mapHengshan, 0xC808}, // 大理護衛到衡山的官紳
			{mapJing, 0xC878},     // 大理護衛到京城的少婦
			{mapJing, 0xC870},     // 大理護衛到京城的富豪（第 5 档复用京城）
		},
	},
	mapHuashan: { // 華山
		escortWorkParcel: {
			{mapJing, escortCartOf(58)}, // 華山到京城的小包裹
			{mapJing, escortCartOf(66)}, // 華山到京城的中包裹
			{mapJing, escortCartOf(74)}, // 華山到京城的大包裹
			{mapJing, escortCartOf(66)},
			{mapJing, escortCartOf(74)},
		},
		escortWorkCart: {
			{mapJing, escortCartOf(82)},    // 華山到京城的鏢車
			{mapJing, escortCartOf(90)},    // 華山到京城的鏢車隊
			{mapDali, escortCartOf(6)},     // 華山運到大理的鏢車
			{mapXixia, escortCartOf(7)},    // 華山運到西夏的鏢車
			{mapHengshan, escortCartOf(8)}, // 華山運到衡山的鏢車
		},
		escortWorkNPC: {
			{mapDali, 0xC85C},     // 華山護衛到大理的官紳
			{mapXixia, 0xC85B},    // 華山護衛到西夏的官紳
			{mapHengshan, 0xC85D}, // 華山護衛到衡山的官紳
			{mapJing, 0xC875},     // 華山護衛到京城的少婦
			{mapJing, 0xC86D},     // 華山護衛到京城的富豪（第 5 档复用京城）
		},
	},
	mapHengshan: { // 衡山山腳小茶店
		escortWorkParcel: {
			{mapJing, escortCartOf(59)}, // 衡山到京城的小包裹
			{mapJing, escortCartOf(67)}, // 衡山到京城的中包裹
			{mapJing, escortCartOf(75)}, // 衡山到京城的大包裹
			{mapJing, escortCartOf(67)},
			{mapJing, escortCartOf(75)},
		},
		escortWorkCart: {
			{mapJing, escortCartOf(83)},    // 衡山到京城的鏢車
			{mapJing, escortCartOf(91)},    // 衡山到京城的鏢車隊
			{mapDali, escortCartOf(9)},     // 衡山運到大理的鏢車
			{mapXixia, escortCartOf(10)},   // 衡山運到西夏的鏢車
			{mapHuashan, escortCartOf(11)}, // 衡山運到華山的鏢車
		},
		escortWorkNPC: {
			{mapDali, 0xC85F},    // 衡山護衛到大理的官紳
			{mapXixia, 0xC85E},   // 衡山護衛到西夏的官紳
			{mapHuashan, 0xC860}, // 衡山護衛到華山的官紳
			{mapJing, 0xC876},    // 衡山護衛到京城的少婦
			{mapJing, 0xC86E},    // 衡山護衛到京城的富豪（第 5 档复用京城）
		},
	},
	mapYangzhou: { // 揚州：表里只有「護衛到京城 / 信件 / 大包裹」三条
		escortWorkParcel: {
			{mapJing, escortCartOf(126)}, // 揚州到京城的大包裹
			{mapJing, escortCartOf(126)},
			{mapJing, escortCartOf(126)},
			{mapJing, escortCartOf(126)},
			{mapJing, escortCartOf(126)},
		},
		escortWorkCart: {
			{mapJing, escortCartOf(124)}, // 揚州護衛到京城的鏢車大隊（揚州无普通镖车路线）
			{mapJing, escortCartOf(124)},
			{mapJing, escortCartOf(124)},
			{mapJing, escortCartOf(124)},
			{mapJing, escortCartOf(124)},
		},
		escortWorkNPC: { // 表里揚州護送只有「到京城」这一条
			{mapJing, 0xC92D}, // 揚州護衛到京城的官紳
			{mapJing, 0xC92D},
			{mapJing, 0xC92D},
			{mapJing, 0xC92D},
			{mapJing, 0xC92D},
		},
	},
}

// 护送队伍帧的官服原值（escort6 抓包 23:47:55.320 起）。
//
// 6 个成员 ID 在整份抓包里**只出现在 0x2F**，没有 0x60 创建帧 ——
// 说明客户端不需要服务端新建实体，收到 0x2F 自己把队友挂出来。
var (
	escortPartyGroup   uint32 = 0x00038344
	escortPartyMembers        = []uint32{0x0004E796, 0x0001E643, 0x00048D06, 0x000499C6, 0x000329C6, 0x0001A72A}
)

// escortPartyName 是 0x2A 尾部的组名（官服抓包为 ASCII "X2"，无长度前缀，到包尾为止）。
const escortPartyName = "X2"

// sendEscortParty 下发护送队伍：0x2A 建组 + 每条 0x2F 加一名成员。
// 0x2A = <u32 组ID><u16 成员数><组名>，成员数含玩家自己（6 名 NPC + 1 = 7）。
// 0x2F = 01 <u32 成员ID><u32 组ID>。
func (c *Conn) sendEscortParty() {
	if !escortPartyReplay {
		return
	}
	p := make([]byte, 6+len(escortPartyName))
	binary.LittleEndian.PutUint32(p[0:4], escortPartyGroup)
	binary.LittleEndian.PutUint16(p[4:6], uint16(len(escortPartyMembers)+1))
	copy(p[6:], escortPartyName)
	if err := c.send(cmdEscortParty2A, p); err != nil {
		c.log.Errorf("[#%d] 护送 0x2A 下发失败: %v", c.id, err)
		return
	}
	for _, id := range escortPartyMembers {
		q := make([]byte, 9)
		q[0] = 0x01
		binary.LittleEndian.PutUint32(q[1:5], id)
		binary.LittleEndian.PutUint32(q[5:9], escortPartyGroup)
		if err := c.send(cmdEscortJoin2F, q); err != nil {
			c.log.Errorf("[#%d] 护送 0x2F 下发失败: %v", c.id, err)
			return
		}
	}
	c.log.Infof("[#%d] 护送队伍已下发：组 %08X 成员 %d 名（含自己）",
		c.id, escortPartyGroup, len(escortPartyMembers)+1)
}

// escortRouteFor 按出发地图、工作类型、档位取镖车号与目的地。
// 档位越界时取第一档；未收录地图沿用各工作类型的官服抓包样本镖车，目的地按 1312 兜底。
func escortRouteFor(workType byte, mapID uint16, tier int) (uint16, int) {
	if byType, ok := escortRoutes[mapID]; ok {
		if routes, ok := byType[workType]; ok {
			if tier < 0 || tier >= len(routes) {
				tier = 0
			}
			return routes[tier].cart, routes[tier].dest
		}
	}
	return escortCarts[workType], 1312
}

// buildEscortState86 = `<u32 账号><u16 镖车>`（6B）。
func buildEscortState86(account uint32, cart uint16) []byte {
	p := make([]byte, 6)
	binary.LittleEndian.PutUint32(p[0:4], account)
	binary.LittleEndian.PutUint16(p[4:6], cart)
	return p
}

// broadcastEscortState 给自己和同图其他人发 0x86。绝不能持 c.mu 调用。
func (c *Conn) broadcastEscortState(cart uint16) {
	p := buildEscortState86(c.account, cart)
	if err := c.send(cmdEscortState86, p); err != nil {
		c.log.Errorf("[#%d] 押镖 0x86 自己回包失败: %v", c.id, err)
	}
	if n := c.broadcastSameMap(cmdEscortState86, p); n > 0 {
		c.log.Debugf("[#%d] 押镖 0x86 同图广播 %d 人", c.id, n)
	}
}

// syncEscortOnScene 在每次落地后同步押镖状态。
//
// 分两种情形：
//   - 登录后第一次落地（escortResumed 还没置位）：客户端刚启动，本地没有任何
//     「运镖进行中」的记录，只补 0x86 不够——它只会把镖车画出来，任务栏是空的，
//     交镖入口也不会出现（实测重登后客户端一个 0x41 都不发）。所以这一刻要把
//     接镖应答 0x4C 一起重放，让客户端重新拿到「打工物品」条目；包裹类也正是
//     靠这一帧才会在物品栏里重新出现。
//   - 之后的换图：客户端状态还在，只补 0x86（官服 escort6 九次换图都是如此），
//     重发 0x4C 会重复弹出「获得打工物品」。
func (c *Conn) syncEscortOnScene() {
	c.mu.Lock()
	first := !c.escortResumed
	c.escortResumed = true
	cart, work, destMap := 0, 0, 0
	if c.evState != nil {
		cart = c.evState.Attrs[attrEscortCart]
		work = c.evState.Attrs[attrEscortWork]
		destMap = c.evState.Attrs[attrEscortDestMap]
	}
	// 0x4C 里的金钱是客户端算「获得金钱」差值的基准，必须是真实值。
	// 登录时这里可能还没被任何业务入口初始化过，按全服惯例兜底。
	if !c.moneyInit {
		c.moneyNow = int(setup.money)
		c.moneyInit = true
	}
	money := c.moneyNow
	c.mu.Unlock()
	// 只看镖车号：老存档可能只有 cart 没有 work（早期版本没写类型），
	// 那种情况也要把 0x86 补回去，只是不发护送队伍帧。
	if cart == 0 {
		return
	}

	if first {
		// 0x4C：<u16 镖车> 00 00 <u8 0x20> <u32 金钱>，与接镖当场完全同构。
		// 客户端据它重建「获得打工物品」条目（包裹类由此在物品栏重新出现）。
		p := make([]byte, 9)
		binary.LittleEndian.PutUint16(p[0:2], uint16(cart))
		p[4] = 0x20
		binary.LittleEndian.PutUint32(p[5:9], uint32(money))
		if err := c.send(cmdEscortCart4C, p); err != nil {
			c.log.Errorf("[#%d] 重登补发押镖 0x4C 失败: %v", c.id, err)
			return
		}
		c.log.Infof("[#%d] 重登恢复押镖：类型 %d 镖车 %04X 目的地 %d",
			c.id, work, cart, destMap)
	}

	// 官服：包裹(02)接镖当场 0x86 cart=0；镖车(03)/护送NPC(04)带真实镖车号。
	// 首次重放要复刻「接镖当场」，包裹必须发 0，否则客户端会把它画成一辆镖车；
	// 之后换图则与官服一致，包裹也带真实号（escort6 九次换图都是真实号）。
	wire := uint16(cart)
	if first && byte(work) == escortWorkParcel {
		wire = 0
	}
	c.broadcastEscortState(wire)
	// 官服 escort6：接镖 2 分 34 秒后整组（0x2A + 6 条 0x2F）重发过一次，
	// 与 0x86 同时重发，应该是为了让客户端在新地图重建队友。
	if byte(work) == escortWorkNPC {
		c.sendEscortParty()
	}
}

// handleEscortStart40 处理 C→S 0x40 —— 按工作类型下发档位表。
func handleEscortStart40(c *Conn, args []byte) {
	if len(args) < 1 {
		c.log.Debugf("[#%d] 押镖 0x40 无载荷，忽略", c.id)
		return
	}
	if _, ok := escortRewards[args[0]]; !ok {
		c.sendSysText("此类工作尚未开放。")
		c.log.Debugf("[#%d] 押镖工作类型 0x%02X 尚未实现", c.id, args[0])
		return
	}
	if args[0] == escortWorkNPC && !escortNPCEnabled {
		c.sendSysText("护送任务暂未开放。")
		c.log.Debugf("[#%d] 押镖类型 4（护送）暂时禁用", c.id)
		return
	}
	if err := c.send(cmdEscortFee4D, buildEscortFee4D(args[0])); err != nil {
		c.log.Errorf("[#%d] 押镖 0x4D 下发失败: %v", c.id, err)
		return
	}
	c.log.Debugf("[#%d] 押镖询问类型 %d → 0x4D 五档报酬", c.id, args[0])
}

// handleEscortPick43 处理 C→S 0x43 —— 按报酬额接镖。
// 载荷 `<u8 类型><u32 报酬额><u32 不透明值><u8 校验>`；后两个字段不校验。
func handleEscortPick43(c *Conn, args []byte) {
	if len(args) < 10 {
		c.log.Debugf("[#%d] 接镖 0x43 帧太短（%d 字节），忽略", c.id, len(args))
		return
	}
	workType := args[0]
	if workType == escortWorkNPC && !escortNPCEnabled {
		c.sendSysText("护送任务暂未开放。")
		c.log.Infof("[#%d] 接镖拒绝：护送（类型 4）暂时禁用", c.id)
		return
	}
	reward := binary.LittleEndian.Uint32(args[1:5])
	opaque := binary.LittleEndian.Uint32(args[5:9])
	tierIndex := escortTierIndex(workType, reward)
	if _, ok := escortCarts[workType]; !ok || tierIndex < 0 {
		c.sendSysText("押镖档位无效。")
		c.log.Infof("[#%d] 接镖拒绝：类型 %d 报酬 %d 不在档位表", c.id, workType, reward)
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
	// 档位决定目的地：第几档就走表里第几条路线（玩家选不同任务 = 送不同城市）。
	// 路线表里的号就是客户端认单号（护送类为 C853~C878 / C92D），
	// 号本身决定客户端显示的路线文字与护送身份，0x4C/0x86/交镖校验都用它。
	cart, destMap := escortRouteFor(workType, c.lastMap, tierIndex)
	c.evState.Attrs[attrEscortWork] = int(workType)
	c.evState.Attrs[attrEscortCart] = int(cart)
	c.evState.Attrs[attrEscortReward] = int(reward)
	c.evState.Attrs[attrEscortTier] = int(opaque)
	c.evState.Attrs[attrEscortDestMap] = destMap
	money := c.moneyNow
	c.mu.Unlock()
	c.saveAttrs(map[string]int{
		attrEscortWork: int(workType), attrEscortCart: int(cart),
		attrEscortReward: int(reward), attrEscortTier: int(opaque),
		attrEscortDestMap: destMap,
	})

	p := make([]byte, 9)
	binary.LittleEndian.PutUint16(p[0:2], cart)
	p[4] = 0x20
	binary.LittleEndian.PutUint32(p[5:9], uint32(money))
	if err := c.send(cmdEscortCart4C, p); err != nil {
		c.log.Errorf("[#%d] 押镖 0x4C 下发失败: %v", c.id, err)
		return
	}
	// 官服：包裹(02)接镖当场 0x86 cart=0；镖车(03)/护送NPC(04)当场带镖车号。
	// 客户端靠这个号生成押镖实体，发 0 会导致 NPC 不出现。
	initialCart := cart
	if workType == escortWorkParcel {
		initialCart = 0
	}
	c.broadcastEscortState(initialCart)
	// 护送（04）：官服在 0x86 之后 179ms 发 0x2A、再 232ms 连发 6 条 0x2F。
	// 0x86 只让客户端弹提示文字，实体要靠组队帧带出来。
	if workType == escortWorkNPC {
		c.sendEscortParty()
	}
	c.log.Infof("[#%d] 接镖：类型 %d 档位 %d 报酬 %d 镖车 %04X 目的地 %d 金钱 %d",
		c.id, workType, tierIndex+1, reward, cart, destMap, money)
}

// handleEscortTake41 处理 C→S 0x41 —— 交镖结算。
// 物品 ID 是客户端随机值（样本 5 个互不相同），一律忽略。
func handleEscortTake41(c *Conn, args []byte) {
	if len(args) < 10 {
		c.log.Debugf("[#%d] 交镖 0x41 帧太短（%d 字节），忽略", c.id, len(args))
		return
	}
	cart := binary.LittleEndian.Uint16(args[0:2])

	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	if !c.moneyInit {
		c.moneyNow = int(setup.money)
		c.moneyInit = true
	}
	active := uint16(c.evState.Attrs[attrEscortCart])
	reward := c.evState.Attrs[attrEscortReward]
	destMap := c.evState.Attrs[attrEscortDestMap]
	if destMap == 0 { // 兼容修复前接的镖
		destMap = 1312
	}
	mapID := c.lastMap
	if active == 0 || active != cart {
		c.mu.Unlock()
		c.sendSysText("没有接镖，或镖车不符。")
		c.log.Infof("[#%d] 交镖拒绝：请求 %04X，当前 %04X", c.id, cart, active)
		return
	}
	if int(mapID) != destMap {
		c.mu.Unlock()
		c.sendSysText("未到交镖地点。")
		c.log.Infof("[#%d] 交镖拒绝：地图 %d，应到 %d", c.id, mapID, destMap)
		return
	}
	c.moneyNow += reward
	c.evState.Attrs["金钱"] = c.moneyNow
	c.evState.Attrs["历练"] += escortOtherReward
	c.evState.Attrs["名声"] += escortOtherReward
	c.evState.Attrs[attrEscortWork] = 0
	c.evState.Attrs[attrEscortCart] = 0
	c.evState.Attrs[attrEscortReward] = 0
	c.evState.Attrs[attrEscortTier] = 0
	c.evState.Attrs[attrEscortDestMap] = 0
	money := c.moneyNow
	exp := c.evState.Attrs["历练"]
	fame := c.evState.Attrs["名声"]
	c.mu.Unlock()

	c.saveAttrs(map[string]int{
		"金钱": money, "历练": exp, "名声": fame,
		attrEscortWork: 0, attrEscortCart: 0, attrEscortReward: 0,
		attrEscortTier: 0, attrEscortDestMap: 0,
	})

	// 官服帧序：0x48 → 0x86(清镖车)；全程无 0x7B / 0x89。
	settle := make([]byte, 12)
	binary.LittleEndian.PutUint32(settle[0:4], uint32(money))
	binary.LittleEndian.PutUint32(settle[4:8], uint32(exp))
	binary.LittleEndian.PutUint32(settle[8:12], uint32(fame))
	if err := c.send(cmdEscortReward48, settle); err != nil {
		c.log.Errorf("[#%d] 押镖 0x48 下发失败: %v", c.id, err)
	}
	c.broadcastEscortState(0)
	c.log.Infof("[#%d] 交镖成功：档位报酬 %d 金钱 %d 历练 %d 名声 %d",
		c.id, reward, money, exp, fame)
}
