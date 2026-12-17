package main

// 钱庄 / 保险箱管理员（地图 2827）。
//
// 官服抓包（bank_official3.pcapng + bank_all.pcapng，2026-12-13，密钥 0xBA 解码）：
//
//	C→S 0x21 len=10  00 32 00 00 00 02 00 00 00 6A   （存 50；@0=00）
//	S→C 0x26 len=9   00 32 00 00 00 31 FA 02 00      （95ms 后；尾部 u32=0x2FA31=195121）
//	C→S 0x21 len=10  01 14 00 00 00 06 00 00 00 08   （取 20；@0=01）
//	S→C 0x26 len=9   01 14 00 00 00 45 FA 02 00      （尾部 u32=0x2FA45=195141，比存钱后多 20）
//	S→C 0x05 len=5   14 F2 04 00 40                  （取钱时额外一帧，两次抓包字节完全相同）
//
//	C→S 0x71 len=5   62 92 00 00 C8                  （存物品前问保管费：<u32 物品id><u8 耐久>）
//	S→C 0x88 len=9   62 92 00 00 C8 14 00 00 00      （尾部 u32=20：费用；与点实体共用命令字）
//
//	C→S 0x22 len=13  00 62 92 00 00 C8 01 00 0A 00 00 00 9D  （存物品 权杖兑换券37474）
//	S→C 0x7B len=6   3C 01 31 FA 02 00                       （扣费后现金刷新，比存钱前正好少 20）
//	S→C 0x27 len=12  00 62 92 00 00 01 00 31 FA 02 00 C8
//	C→S 0x22 len=13  01 62 92 00 00 C8 01 00 0F 00 00 00 28  （取物品）
//	S→C 0x27 len=11  01 62 92 00 00 01 00 31 FA 02 00
//
//	C→S 0x23 len=0   （查询钱庄）→ S→C 0x28：`<u32 存款余额>` + N×7B <u32 id><u8 耐久><u16 数量>
//
// 关键定案（2026-12-13 复抓后修正）：
//   - 0x26/0x27 尾部 u32 是**玩家当前现金**，不是钱庄存款余额。
//     私服 `钱庄程序集.ecode:424` 的 0x27 对应字段就是 `角色[索引].金钱`；官服
//     存钱 195121 → 取钱 195141（+20）也只可能对上现金。旧实现回存款，客户端
//     缓存了错误现金，表现为「存钱成功但取钱没反应」。
//   - 5B 的 0x71 是钱庄问价，不是点实体。旧实现回 6B 0x88，客户端从越界内存读
//     费用，显示 -341573632 元。
//   - 0x28 头 4B 是钱庄存款余额（存 50→头 50；取 20→头 30），不是保留字段；
//     私服写 0 是因为私服没有 0x21 金钱存取分支。
//   - 私服 `钱庄程序集.ecode` 的命令字 71/22/23 是 F4 44 私服格式，且 71 分支
//     只回一帧、不记账（SQL 版本注释掉）。官服是另一套协议。
//
// 保管费 20 两来自上面唯一一组官服真帧（37474，耐久 200），暂按每件固定值；
// 更多物品的真值待补抓后调整。

import (
	"encoding/binary"
	"sort"
	"strconv"
	"strings"

	"jyserver/internal/jyevents"
)

const (
	cmdBankMoney21 = 0x21 // C→S 存/取钱
	cmdBankItem22  = 0x22 // C→S 存/取物品
	cmdBankQuery23 = 0x23 // C→S 查询钱庄
	cmdBankFee71   = 0x71 // C→S 存物品前问保管费（与 cmdClick71 同号）
	cmdBankMoney26 = 0x26 // S→C 存/取钱回执
	cmdBankItem27  = 0x27 // S→C 存/取物品回执
	cmdBankList28  = 0x28 // S→C 钱庄物品列表
	cmdBankFee88   = 0x88 // S→C 保管费答复
	cmdBankNote05  = 0x05 // S→C 取钱附带的提示帧

	bankSubDeposit  = 0x00 // @0 = 00：存入
	bankSubWithdraw = 0x01 // @0 = 01：取出

	attrBankDeposit    = "钱庄存款"  // 持久化键，走 evState.Attrs 的 KV 机制
	attrBankItemPrefix = "钱庄物品_" // + 物品 id → 该物品在钱庄的数量
	bankStoreFee       = 20      // 官服单样本保管费
)

// bankReq 0x21 / 0x22 共用的请求结构。
type bankReq struct {
	Sub    byte   // 00 存 / 01 取
	ID     uint32 // 0x21=金额；0x22=物品 id
	Field2 uint32 // 0x21 @5:8 字段2（官服 2 / 本服 4,8）
	Field5 byte   // 0x22=耐久，0x21 时等于 Field2 低字节
	Field6 uint16 // 0x22 @6:8 数量；0x21 时为 0
	Tail   byte   // 0x21 @9 校验
}

func parseBankReq(args []byte, minLen int) (bankReq, bool) {
	if len(args) < minLen {
		return bankReq{}, false
	}
	r := bankReq{
		Sub:    args[0],
		ID:     binary.LittleEndian.Uint32(args[1:5]),
		Field2: binary.LittleEndian.Uint32(args[5:9]),
		Field5: args[5],
		Field6: binary.LittleEndian.Uint16(args[6:8]),
	}
	if minLen >= 10 {
		r.Tail = args[9]
	}
	return r, true
}

// buildBankMoneyReply26 = `00/01 <u32 金额> <u32 玩家现金>`（9B）。
func buildBankMoneyReply26(req bankReq, money int) []byte {
	p := make([]byte, 9)
	p[0] = req.Sub
	binary.LittleEndian.PutUint32(p[1:5], req.ID)
	binary.LittleEndian.PutUint32(p[5:9], uint32(money))
	return p
}

// buildBankItemReply27 = `00/01 <u32 物品id> <u8 01> <u8 00> <u32 玩家现金> [<u8 耐久>]`。
// 存物品（@0=00）带耐久尾字节，取物品（@0=01）不带 —— 与官服真帧逐字节一致。
func buildBankItemReply27(req bankReq, money int) []byte {
	n := 11
	if req.Sub == bankSubDeposit {
		n = 12
	}
	p := make([]byte, n)
	p[0] = req.Sub
	binary.LittleEndian.PutUint32(p[1:5], req.ID)
	p[5] = 0x01
	p[6] = 0x00
	binary.LittleEndian.PutUint32(p[7:11], uint32(money))
	if n == 12 {
		p[11] = req.Field5 // 耐久
	}
	return p
}

// buildBankFeeReply88 = `<u32 物品id><u8 耐久><u32 保管费>`（9B）。
func buildBankFeeReply88(itemID uint32, durability, fee byte) []byte {
	p := make([]byte, 9)
	binary.LittleEndian.PutUint32(p[0:4], itemID)
	p[4] = durability
	p[5] = fee
	return p
}

// handleBankFeeQuery71 处理钱庄 5B 的 0x71（存物品前问价）。
func handleBankFeeQuery71(c *Conn, args []byte) {
	itemID := binary.LittleEndian.Uint32(args[0:4])
	durability := args[4]
	fee := byte(bankStoreFee)
	if err := c.send(cmdBankFee88, buildBankFeeReply88(itemID, durability, fee)); err != nil {
		c.log.Errorf("[#%d] 0x88 钱庄费用答复下发失败: %v", c.id, err)
		return
	}
	c.log.Debugf("[#%d] 钱庄问价 0x71：物品 %d 耐久 %d → 费用 %d", c.id, itemID, durability, fee)
}

// handleBankMoney21 处理 C→S 0x21 —— 存钱 / 取钱。
func handleBankMoney21(c *Conn, args []byte) {
	req, ok := parseBankReq(args, 10)
	if !ok {
		c.log.Debugf("[#%d] 0x21 帧太短（%d 字节），忽略", c.id, len(args))
		return
	}
	if req.Sub != bankSubDeposit && req.Sub != bankSubWithdraw {
		c.log.Debugf("[#%d] 0x21 子命令 0x%02X 未知，忽略", c.id, req.Sub)
		return
	}
	amount := int(req.ID)
	if amount == 0 {
		c.log.Debugf("[#%d] 0x21 金额为 0，忽略", c.id)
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
	deposit := c.evState.Attrs[attrBankDeposit]
	if req.Sub == bankSubDeposit {
		if c.moneyNow < amount {
			c.mu.Unlock()
			c.sendSysText("金钱不足。")
			c.log.Infof("[#%d] 钱庄存钱失败：现金 %d < 金额 %d", c.id, c.moneyNow, amount)
			return
		}
		c.moneyNow -= amount
		deposit += amount
	} else {
		if deposit < amount {
			c.mu.Unlock()
			c.sendSysText("钱庄存款不足。")
			c.log.Infof("[#%d] 钱庄取钱失败：存款 %d < 金额 %d", c.id, deposit, amount)
			return
		}
		c.moneyNow += amount
		deposit -= amount
	}
	c.evState.Attrs["金钱"] = c.moneyNow
	c.evState.Attrs[attrBankDeposit] = deposit
	money := c.moneyNow
	c.mu.Unlock()

	c.saveAttrs(map[string]int{"金钱": money, attrBankDeposit: deposit})

	if err := c.send(cmdBankMoney26, buildBankMoneyReply26(req, money)); err != nil {
		c.log.Errorf("[#%d] 0x26 钱庄回执下发失败: %v", c.id, err)
	}
	if err := c.sendAttrRefresh(map[string]int{"金钱": money}); err != nil {
		c.log.Errorf("[#%d] 钱庄 0x7B 金钱刷新失败: %v", c.id, err)
	}
	verb := "存"
	if req.Sub == bankSubWithdraw {
		verb = "取"
		// 官服两次抓包的 0x05 载荷完全相同，固定下发。
		if err := c.send(cmdBankNote05, []byte{0x14, 0xF2, 0x04, 0x00, 0x40}); err != nil {
			c.log.Errorf("[#%d] 取钱 0x05 提示下发失败: %v", c.id, err)
		}
	}
	c.log.Infof("[#%d] 钱庄%s钱：金额 %d 字段2 %d 校验 %02X → 存款 %d 现金 %d",
		c.id, verb, req.ID, req.Field2, req.Tail, deposit, money)
}

// bankItemAttr 是钱庄独立账本的键；背包仍用 evState.Items，两者不能混。
func bankItemAttr(itemID int) string { return attrBankItemPrefix + strconv.Itoa(itemID) }

// bankItemStorable 判断物品能否存钱庄（装备表「存放」列，0 = 不可）。
//
// 客户端 loginp.exe 会在存之前先按运行时物品表拦截（0x74A158 edx=1 类别 ∈ {4,5,8,12}，
// 以及 0x64B204 的 30 个硬编码 ID），所以正常客户端根本发不出不可存物品的 0x22。
// 但服务端仍要自查，防止改包绕过；判定表已在 2026-12-17 按客户端表重填回
// data/装备数据.csv 的「存放」列，这里只读列。药品表没有这一列，按可存处理。
func bankItemStorable(itemID uint32) bool {
	if setup.tables == nil || setup.tables.Equipment == nil {
		return true
	}
	e := setup.tables.Equipment[itemID]
	if e == nil {
		return true
	}
	return e.Store != 0
}

// handleBankItem22 处理 C→S 0x22 —— 存物品 / 取物品。
func handleBankItem22(c *Conn, args []byte) {
	req, ok := parseBankReq(args, 13)
	if !ok {
		c.log.Debugf("[#%d] 0x22 帧太短（%d 字节），忽略", c.id, len(args))
		return
	}
	if req.Sub != bankSubDeposit && req.Sub != bankSubWithdraw {
		c.log.Debugf("[#%d] 0x22 子命令 0x%02X 未知，忽略", c.id, req.Sub)
		return
	}
	itemID := int(req.ID)
	n := int(req.Field6)
	if n <= 0 {
		n = 1
	}
	// 存物品：先查「不可存储」——与客户端提示一致（此物品不可儲存），
	// 命中直接拒绝，不扣保管费、不动背包和账本。
	if req.Sub == bankSubDeposit && itemID > 0 && itemID <= 0xFFFF && !bankItemStorable(uint32(itemID)) {
		c.sendSysText("此物品不可储存。")
		c.log.Infof("[#%d] 存物品被拒：物品 %d 的「存放」列为 0（客户端不可存）", c.id, itemID)
		return
	}
	key := bankItemAttr(itemID)

	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	if !c.moneyInit {
		c.moneyNow = int(setup.money)
		c.moneyInit = true
	}
	inBank := c.evState.Attrs[key]
	if req.Sub == bankSubDeposit {
		if c.moneyNow < bankStoreFee {
			c.mu.Unlock()
			c.sendSysText("金钱不足，无法支付保管费。")
			c.log.Infof("[#%d] 存物品失败：现金 %d < 保管费 %d", c.id, c.moneyNow, bankStoreFee)
			return
		}
		if c.evState.Items[itemID] < n {
			c.mu.Unlock()
			c.sendSysText("物品数量不足。")
			c.log.Infof("[#%d] 存物品失败：背包 %d 个 %d，要存 %d", c.id, c.evState.Items[itemID], itemID, n)
			return
		}
		c.evState.Items[itemID] -= n
		inBank += n
		c.moneyNow -= bankStoreFee
	} else {
		if inBank < n {
			c.mu.Unlock()
			c.sendSysText("钱庄内物品数量不足。")
			c.log.Infof("[#%d] 取物品失败：钱庄 %d 个 %d，要取 %d", c.id, inBank, itemID, n)
			return
		}
		inBank -= n
		c.evState.Items[itemID] += n
	}
	c.evState.Attrs[key] = inBank
	c.evState.Attrs["金钱"] = c.moneyNow
	left := c.evState.Items[itemID]
	money := c.moneyNow
	c.mu.Unlock()

	c.saveItems(map[int]int{itemID: left})
	c.saveAttrs(map[string]int{key: inBank, "金钱": money})

	// 官服存物品：先 0x7B 刷现金（扣保管费），再 0x27 回执。
	if req.Sub == bankSubDeposit {
		if err := c.sendAttrRefresh(map[string]int{"金钱": money}); err != nil {
			c.log.Errorf("[#%d] 钱庄存物品 0x7B 刷新失败: %v", c.id, err)
		}
	}
	if err := c.send(cmdBankItem27, buildBankItemReply27(req, money)); err != nil {
		c.log.Errorf("[#%d] 0x27 钱庄物品回执下发失败: %v", c.id, err)
	}
	verb := "存"
	if req.Sub == bankSubWithdraw {
		verb = "取"
		// 0x27 取物回执已由客户端本地入包（FUN_006750f4 cVar1==1 分支直接调用入包），
		// 不能再补发 0x77，否则取一件会在客户端显示两件（2026-12-17 真机重复）。
	}
	c.log.Infof("[#%d] 钱庄%s物品：id=%d 数量=%d 耐久=%d → 背包 %d 钱庄 %d 现金 %d",
		c.id, verb, itemID, n, req.Field5, left, inBank, money)
}

// handleBankQuery23 处理 C→S 0x23 —— 查询钱庄。
// 官服 0x28 = `<u32 钱庄存款余额>` + N×7B <u32 物品id><u8 耐久><u16 数量>。
//
// 头 4B 是存款余额的定案证据（bank_all.pcapng 同一账号连续三次查询）：
//
//	存 50 后 19:55:08 查询 → 头 0x32=50
//	取 20 后 19:55:25 查询 → 头 0x1E=30
//	之后取物品、再查询仍是 30（存物品的 20 两保管费扣的是现金，不扣存款）
//
// 私服 `钱庄程序集.ecode:111` 这里写死 4 个 0，是因为私服分发器根本不处理
// C→S 0x21（只转 71/22/23），没有金钱存取这一套；不能照搬那份 0。
// 客户端从 0x28 头读存款，回 0 会表现为「取钱按钮没反应」。
func handleBankQuery23(c *Conn, args []byte) {
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	deposit := c.evState.Attrs[attrBankDeposit]
	ids := make([]int, 0, len(c.evState.Attrs))
	for k, v := range c.evState.Attrs {
		if v <= 0 || !strings.HasPrefix(k, attrBankItemPrefix) {
			continue
		}
		if id, err := strconv.Atoi(strings.TrimPrefix(k, attrBankItemPrefix)); err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	sort.Ints(ids)
	p := make([]byte, 4)
	binary.LittleEndian.PutUint32(p, uint32(deposit))
	for _, id := range ids {
		rec := make([]byte, 7)
		binary.LittleEndian.PutUint32(rec[0:4], uint32(id))
		rec[4] = c.itemDurabilityLocked(uint32(id))
		binary.LittleEndian.PutUint16(rec[5:7], uint16(c.evState.Attrs[bankItemAttr(id)]))
		p = append(p, rec...)
	}
	c.mu.Unlock()

	if err := c.send(cmdBankList28, p); err != nil {
		c.log.Errorf("[#%d] 0x28 钱庄列表下发失败: %v", c.id, err)
	}
	c.log.Debugf("[#%d] 钱庄查询 0x23 → 0x28 %d 件物品", c.id, len(ids))
}
