package main

// 新号建角色流程：0x01 首包应答 / 0x76 摇属性 / 0x19 建角提交。
//
// 协议全部来自私服 E 语言源码 `窗口1程序集.ecode`，不是猜的：
//
//	0x01 首包应答   启动登录1 (:3684)   —— 新号一条帧、老号一条帧，两条都是写死的
//	0x76 摇属性     摇属性   (:4600)   —— 7 项各 15~25，循环到和恰为 140，回 0x5A
//	0x20 名字查重   名字查重 (:4534)   —— 已有回 0x25 01 / 空闲回 0x25 00（本服恒 00）
//	0x19 建角提交   启动登录 (:1030)   —— 24 字节载荷的字段顺序全在这里
//
// 客户端（登录器(双).exe → maina\loginp.exe）只发 0x01 → 0x74×2 → 0x18 → 0x19，
// 不发官服那套 0x58/0x14。所以「这个账号有没有角色」只能靠 0x01 应答告诉它：
// 私服新号帧的外号段是三个点 `...`，老号帧是真名真外号。

import (
	"math/rand"

	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
	"jyserver/internal/jystore"
)

const (
	cmdRoll76    = 0x76 // C→S 摇属性请求（载荷 `03`）
	cmdRollAck5A = 0x5A // S→C 摇属性结果：`03` + 七维 7 字节
)

// 客户端换钥是关于 0x01 应答前 4 字节的严格仿射（受控实验定案）：
//
//	v   = 199 + 138*b0 + 307*b1 + 93*b2 + 78*b3
//	key = (v + 0xA3) mod 0xD9
//	    = (145 + 138*b0 + 90*b1 + 93*b2 + 78*b3) mod 217
//
// 客户端不校验这 4 字节的语义，所以服务端可以按目标 key 反解它们。
// 这里固定 b0..b2；78 在 mod 217 下的逆元是 64，b3 唯一落在 0..216。
var loginRekeyPrefix = [3]byte{0xA2, 0xBC, 0x28}

func clientKeyFromRekeyBytes(b [4]byte) int {
	v := 199 + 138*int(b[0]) + 307*int(b[1]) + 93*int(b[2]) + 78*int(b[3])
	return (v + 0xA3) % 0xD9
}

// rekeyBytesForSessionKey 按目标 key 生成 0x01 应答前 4 字节（key 可为 0..216）。
// config 的 0 表示自动识别，由 buildLoginReply* 改用历史默认 key=0x7D。
func rekeyBytesForSessionKey(key int) [4]byte {
	target := ((key % 0xD9) + 0xD9) % 0xD9
	var b [4]byte
	copy(b[:], loginRekeyPrefix[:])
	base := (145 + 138*int(b[0]) + 90*int(b[1]) + 93*int(b[2])) % 0xD9
	b[3] = byte((64 * (target - base + 0xD9)) % 0xD9)
	return b
}

// targetSessionKey 给应答生成用：config=0（自动识别）时仍发历史默认 key=0x7D，
// 由 GuessKey 兜底；非零值（含 D9=217 表示 key 0）直接作为目标。
func targetSessionKey() int {
	if setup.sessionKey == 0 {
		return 0x7D
	}
	return int(setup.sessionKey)
}

// buildLoginReplyNewChar 是「账号下还没有角色」时的 0x01 应答。
// 结构照私服 `窗口1程序集.ecode:3745`（29 字节）= 01 结果 + u32
// + <长度 0C><12B 会话令牌> + <长度 03>“...” + 七维；u32 由目标 key 反解。
// 七维 `17 12 15 14 12 13 15` = [23 18 21 20 18 19 21]，和恰为 140。
func buildLoginReplyNewChar() []byte {
	rk := rekeyBytesForSessionKey(targetSessionKey())
	out := make([]byte, 0, 29)
	out = append(out, 0x01, rk[0], rk[1], rk[2], rk[3])
	out = append(out, 0x0C, 0x25, 0x26, 0x77, 0x65, 0x6E, 0x21, 0x65, 0x6C, 0x6F, 0x72, 0x2A, 0x32) // "%&wen!elor*2"
	out = append(out, 0x03, 0x2E, 0x2E, 0x2E)                                                       // "..."
	out = append(out, 0x17, 0x12, 0x15, 0x14, 0x12, 0x13, 0x15)                                     // 七维
	return out
}

// buildLoginReplyExisting 拼老号的 0x01 应答。
//
// 结构与私服 `启动登录1` 的老号帧一致（`F4 44 22 01 01 A2 BC 28 37 06 <名字> 0A <外号> <七维>`）：
//
//	01 + u32 + <长度><名字 Big5> + <长度><外号 Big5> + 七维 7 字节
//
// 与官服抓包同构：老号 27 字节
// `01 DD 39 43 D7 09 A4 70 C2 CE 31 30 30 38 36 04 A4 70 C2 CE 14 12 11 17 15 13 16`
// （名字 9B「小蟲10086」、外号 4B「小蟲」、七维和 140）。
// 私服那条末尾多一个 0x9F，落在自己声明的长度之外，客户端读不到，这里不发。
func buildLoginReplyExisting(name, title []byte, attrs [7]byte) []byte {
	if len(name) > 0xFF {
		name = name[:0xFF]
	}
	if len(title) > 0xFF {
		title = title[:0xFF]
	}
	rk := rekeyBytesForSessionKey(targetSessionKey())
	out := make([]byte, 0, 1+4+1+len(name)+1+len(title)+7)
	out = append(out, 0x01, rk[0], rk[1], rk[2], rk[3])
	out = append(out, byte(len(name)))
	out = append(out, name...)
	out = append(out, byte(len(title)))
	out = append(out, title...)
	out = append(out, attrs[:]...)
	return out
}

// lookupCharacter 判断这个账号在存档里有没有角色。
//
// 「有角色」= players 表里有记录**且名字非空**。只看记录存不存在是不够的：
// 首次登录就会建一条空记录（ensureAccountSave），那条记录仍要算新号，
// 否则玩家摇完点没走完建角、重登一次就永远进不了建角页了。
func lookupCharacter(account uint32) (*jystore.Player, bool) {
	if setup.store == nil || account == 0 {
		return nil, false
	}
	pl, ok, err := setup.store.Load(account)
	if err != nil || !ok || len(pl.Name) == 0 {
		return nil, false
	}
	return pl, true
}

// baseAttrsOf 从存档的 evState.Attrs 里取七维，键名与顺序见 jyproto.AttrNames。
func baseAttrsOf(attrs map[string]int) [7]byte {
	var a [7]byte
	for i, n := range jyproto.AttrNames {
		if v, ok := attrs[n]; ok && v > 0 && v <= 255 {
			a[i] = byte(v)
		}
	}
	return a
}

// handleRoll76 处理 C→S 0x76：建角页的摇属性请求。
//
// 真帧载荷只有 1 字节 `03`，客户端在摇点页每 ~0.5 秒发一次（官服抓包连发 24 次）。
// 注意 **S→C 0x76 是修炼内功进度块**（见 neigong.go），同号不同义，方向不同不冲突。
func handleRoll76(c *Conn, args []byte) {
	if len(args) == 0 || args[0] != 0x03 {
		c.log.Debugf("[#%d] 0x76 非摇属性请求（%d 字节）：%s", c.id, len(args), jyproto.Hex(args))
		return
	}
	a := rollSevenAttrs()
	payload := make([]byte, 0, 8)
	payload = append(payload, 0x03)
	payload = append(payload, a[:]...)
	if err := c.send(cmdRollAck5A, payload); err != nil {
		c.log.Errorf("[#%d] 回 0x5A 失败: %v", c.id, err)
		return
	}
	c.log.Infof("[#%d] 0x76 摇属性 → 0x5A %v（和 %d）", c.id, a, attrSum(a))
}

func attrSum(a [7]byte) int {
	s := 0
	for _, v := range a {
		s += int(v)
	}
	return s
}

// rollSevenAttrs 照私服 `摇属性`：7 项各 15~25，循环到和恰为 140。
//
// 私服是「整组重摇」而不是「摇到 140 就停」，所以每一项都落在 15~25 内；
// 官方真帧也满足这条（新号 [16 22 30 21 17 18 21] 不满足，那是玩家在页面上
// 手动加减过的结果，服务端只负责摇）。
func rollSevenAttrs() [7]byte {
	for {
		var a [7]byte
		for i := range a {
			a[i] = byte(15 + rand.Intn(11)) // 15..25
		}
		if attrSum(a) == 140 {
			return a
		}
	}
}

// buildCharReq 是 C→S 0x19 完整建角载荷解析后的结果。
type buildCharReq struct {
	Map       uint16
	Name      []byte // Big5
	Title     []byte // Big5
	Attrs     [7]byte
	HeadImage byte // 头像：1~4 男，其余女（私服 `启动登录` 就是这么判性别的）
	Model     byte // 造型
	Month     byte // 生日月
	Day       byte // 生日日
}

// buildCharMinLen 是建角载荷的最小长度：3(标记+地图) + 1 + 0 + 1 + 0 + 7 + 4。
const buildCharMinLen = 16

// parseBuildChar 解析 0x19 的**完整建角**载荷；不是建角包就返回 ok=false。
//
// 字段顺序来自私服 `启动登录`（`窗口1程序集.ecode:1146-1240`），逐个 offset 都能对上：
//
//	[0]       01 标记（私服不读）
//	[1:3]     地图 u16 LE —— 出生城市，京城 = F2 0A = 2802
//	[3]       名字长度 n，[4:4+n] 名字（Big5）
//	[4+n]     外号长度 m，[5+n:5+n+m] 外号（Big5）
//	[5+n+m:]  七维 7 字节：臂力 胆识 悟性 富源 定力 机敏 根骨
//	+7 起     头像 造型 月 日
//
// 官服真帧（24 字节）：
//
//	01 F2 0A | 04 A4 70 C2 CE | 04 A4 70 C2 CE | 10 16 1E 15 11 12 15 | 01 01 01 01
//	标记 地图 | 名字「小蟲」    | 外号「小蟲」    | 七维                 | 头像 造型 月 日
//
// 老号登录只发 1 字节 `01`（实测），长度不够，这里直接判否。
func parseBuildChar(args []byte) (*buildCharReq, bool) {
	if len(args) < buildCharMinLen {
		return nil, false
	}
	n := int(args[3])
	if 4+n >= len(args) {
		return nil, false
	}
	name := args[4 : 4+n]
	m := int(args[4+n])
	attrOff := 5 + n + m
	if attrOff+7+4 > len(args) {
		return nil, false
	}
	req := &buildCharReq{
		Map:  uint16(args[1]) | uint16(args[2])<<8,
		Name: append([]byte(nil), name...),
	}
	req.Title = append([]byte(nil), args[5+n:5+n+m]...)
	copy(req.Attrs[:], args[attrOff:attrOff+7])
	req.HeadImage = args[attrOff+7]
	req.Model = args[attrOff+8]
	req.Month = args[attrOff+9]
	req.Day = args[attrOff+10]
	return req, true
}

// applyBuildChar 把建角载荷落到本连接状态并立刻存档。
//
// 必须在 loadPlayerState() **之后**、sendCharData() **之前**调用：
// 先让存档覆盖一遍（老字段兜底），再用建角值盖掉名字/外号/地图/七维，
// 这样 0x1E 下发的就是玩家刚摇出来的角色。
func (c *Conn) applyBuildChar(req *buildCharReq) {
	var birthUnknown bool
	c.mu.Lock()
	c.charName = req.Name
	c.charTitle = req.Title
	if req.Map != 0 {
		c.lastMap = req.Map
		// 出生坐标由服务端决定：0x19 里只有地图没有坐标，写 (0,0) 会落在房顶
		// 卡死（见 birthpoint.go）。查不到这张图就退回 (0,0) 并打警告。
		if bp, ok := birthPointOf(req.Map); ok {
			c.lastX, c.lastY = bp.X, bp.Y
		} else {
			c.lastX, c.lastY = 0, 0
			birthUnknown = true
		}
	}
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	attrs := make(map[string]int, len(jyproto.AttrNames)+len(appearanceAttrKeys))
	// 出生地图跟着存档走：战败重生要回建角城市，不能拿当前地图当出生点。
	if req.Map != 0 {
		c.evState.Attrs[attrBirthMap] = int(req.Map)
		attrs[attrBirthMap] = int(req.Map)
	}
	for i, n := range jyproto.AttrNames {
		c.evState.Attrs[n] = int(req.Attrs[i])
		attrs[n] = int(req.Attrs[i])
	}
	// 外观：客户端建角页选的头像/造型/生日必须跟着存档走，0x1E 下发时再写回包里
	// （槽位见 attrsend.go 的「头像/造型」段）。不存的话重登一次就变回男角色。
	for k, v := range appearanceOf(req) {
		c.evState.Attrs[k] = v
		attrs[k] = v
	}
	// 模板只在这里充当新号初始物品来源：seed 进账本后立刻落盘，
	// 此后该账号的物品只读自己的存档，不再被模板还原或叠加。
	// 必须在锁内累加，避免与同连接上的入包/使用路径竞争。
	initial := templateInitialItems(jyproto.CharTemplateNew())
	totalInitial := 0
	for id, n := range initial {
		c.evState.Items[id] += n
		totalInitial += n
	}
	items := make(map[int]int, len(c.evState.Items))
	for id, n := range c.evState.Items {
		items[id] = n
	}
	mapID, x, y := c.lastMap, c.lastX, c.lastY
	c.mu.Unlock()

	// 建角这一步丢了就得重摇点，所以四个域都立刻落盘，不等增量写。
	c.saveNameTitle(req.Name, req.Title)
	c.savePosition(mapID, x, y)
	c.saveAttrs(attrs)
	c.saveItems(items)

	c.log.Infof("[#%d] 新号建角：名字=%s 外号=%s 地图=%d 坐标=(%d,%d) 七维=%v 头像=%d 造型=%d 生日=%d/%d 性别=%d，模板初始物品 %d 种（%d 件）",
		c.id, dispStr(string(req.Name)), dispStr(string(req.Title)), mapID, x, y,
		req.Attrs, req.HeadImage, req.Model, req.Month, req.Day, sexOfHead(req.HeadImage),
		len(initial), totalInitial)
	if birthUnknown {
		c.log.Errorf("[#%d] 地图 %d 没有出生点数据，坐标退回 (0,0)，人物可能落在不可达区域 —— "+
			"请照 birthpoint.go 的表补一行（坐标可从客户端 map.txt 的常用点表取）", c.id, mapID)
	}
}

// snapZeroPositionToBirthPoint 把「坐标为 (0,0)」的角色挪到出生点。
//
// (0,0) 是地图角落，不是出生点：建角时写过 (0,0) 的存档会落在房顶/墙里，
// 人物能小范围挪但下不来，表现为「出生在不可到达区域卡死」。
// 每次进图前兜一次，顺手修好早前建角留下的坏档。
func (c *Conn) snapZeroPositionToBirthPoint() {
	c.mu.Lock()
	if c.lastX != 0 || c.lastY != 0 {
		c.mu.Unlock()
		return
	}
	mapID := c.lastMap
	bp, ok := birthPointOf(mapID)
	if !ok {
		c.mu.Unlock()
		return
	}
	c.lastX, c.lastY = bp.X, bp.Y
	c.mu.Unlock()

	c.savePosition(mapID, bp.X, bp.Y)
	c.log.Infof("[#%d] 坐标是 (0,0) → 挪到地图 %d 的出生点 (%d,%d)", c.id, mapID, bp.X, bp.Y)
}

// appearanceOf 把建角载荷里的外观四项转成「属性域」的键值对，供存档与 0x1E 回写。
//
// 性别不在 0x19 载荷里，得按头像推（私服 `启动登录` 就是这么干的）：
// `窗口1程序集.ecode:1223` `.如果 (头像 == 1 || 头像 == 2 || 头像 == 3 || 头像 == 4)` → 性别 1，否则 2。
//
// 客户端建角页给女角色发的是 `头像 = 0x80`、`造型 = 0x80`（实测抓包），
// 落在这个规则里就是「女」，和私服判法一致；具体数值原样回写，不做换算。
func appearanceOf(req *buildCharReq) map[string]int {
	return map[string]int{
		"头像":  int(req.HeadImage),
		"造型":  int(req.Model),
		"性别":  sexOfHead(req.HeadImage),
		"生日月": int(req.Month),
		"生日日": int(req.Day),
	}
}

// sexOfHead 按头像判性别：1~4 男（返回 1），其余女（返回 2）。
func sexOfHead(head byte) int {
	if head >= 1 && head <= 4 {
		return 1
	}
	return 2
}
