package main

import (
	"encoding/binary"
	"testing"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
)

// 官服抓包 bank_official3.pcapng（2026-12-13，密钥 0xBA）真帧。
var officialBankDepositFrame = []byte{
	0x00, 0x32, 0x00, 0x00, 0x00, 0x02, 0x00, 0x00, 0x00, 0x6A, // 存 50
}

func bankTestConn(t *testing.T, money int) (*Conn, *captureSock, func()) {
	t.Helper()
	c, sock, done := withEquipConn(t)
	c.moneyInit = true
	c.moneyNow = money
	c.evState = jyevents.NewState()
	c.evState.Attrs["金钱"] = money
	return c, sock, done
}

// 解析官服真帧：00 <u32 50> <u32 2> <u8 6A>。
func TestParseBankDeposit21OfficialFrame(t *testing.T) {
	req, ok := parseBankReq(officialBankDepositFrame, 10)
	if !ok {
		t.Fatal("官服 10 字节帧应解析成功")
	}
	if req.Sub != bankSubDeposit || req.ID != 50 || req.Field2 != 2 || req.Tail != 0x6A {
		t.Fatalf("解析错: %+v", req)
	}
	if _, ok := parseBankReq(officialBankDepositFrame[:9], 10); ok {
		t.Fatal("短于 10 字节应解析失败")
	}
}

// 本服日志里的两帧（金额 100，字段2 = 4 / 8）也要能解析。
func TestParseBankDeposit21LocalFrames(t *testing.T) {
	for _, tc := range []struct {
		frame  []byte
		amount uint32
		field2 uint16
	}{
		{[]byte{0x00, 0x64, 0, 0, 0, 0x04, 0, 0, 0, 0xA6}, 100, 4},
		{[]byte{0x00, 0x64, 0, 0, 0, 0x08, 0, 0, 0, 0x02}, 100, 8},
	} {
		req, ok := parseBankReq(tc.frame, 10)
		if !ok || req.ID != tc.amount || req.Field2 != uint32(tc.field2) {
			t.Fatalf("帧 % X 解析错: %+v ok=%v", tc.frame, req, ok)
		}
	}
}

// 存钱：扣现金、加存款，回 0x26 + 0x7B 金钱刷新。
func TestHandleBankDeposit21(t *testing.T) {
	c, sock, done := bankTestConn(t, 500)
	defer done()

	handleBankMoney21(c, officialBankDepositFrame)

	if c.moneyNow != 450 {
		t.Fatalf("现金应 500-50=450，实际 %d", c.moneyNow)
	}
	if got := c.evState.Attrs[attrBankDeposit]; got != 50 {
		t.Fatalf("存款应 50，实际 %d", got)
	}

	frames := framesByCmd(sock, cmdBankMoney26)
	if len(frames) != 1 {
		t.Fatalf("应回 1 帧 0x26，实际 %d", len(frames))
	}
	// 尾部 u32 是玩家现金 450，不是存款 50。
	want := []byte{0x00, 0x32, 0x00, 0x00, 0x00, 0xC2, 0x01, 0x00, 0x00}
	if string(frames[0]) != string(want) {
		t.Fatalf("0x26 = % X，want % X", frames[0], want)
	}
	if len(framesByCmd(sock, cmdAttr7B)) != 1 {
		t.Fatal("存钱后应有一帧 0x7B 金钱刷新")
	}
}

// 连续两次存钱：余额累加，现金逐次扣。
func TestBankDepositAccumulates(t *testing.T) {
	c, sock, done := bankTestConn(t, 500)
	defer done()

	frame100 := []byte{0x00, 0x64, 0, 0, 0, 0x04, 0, 0, 0, 0xA6}
	handleBankMoney21(c, frame100)
	handleBankMoney21(c, officialBankDepositFrame)

	if c.moneyNow != 350 {
		t.Fatalf("现金应 500-100-50=350，实际 %d", c.moneyNow)
	}
	if got := c.evState.Attrs[attrBankDeposit]; got != 150 {
		t.Fatalf("存款应 100+50=150，实际 %d", got)
	}
	frames := framesByCmd(sock, cmdBankMoney26)
	if len(frames) != 2 {
		t.Fatalf("应回 2 帧 0x26，实际 %d", len(frames))
	}
	// 第二帧尾部 u32 应是扣完两次后的现金 350 = 0x15E。
	if frames[1][5] != 0x5E || frames[1][6] != 0x01 || frames[1][7] != 0 || frames[1][8] != 0 {
		t.Fatalf("第二帧现金字段应是 350，实际 % X", frames[1][5:9])
	}
}

// 钱不够：整单拒绝，不回 0x26，现金和存款不变。
func TestBankDepositInsufficientMoney(t *testing.T) {
	c, sock, done := bankTestConn(t, 30)
	defer done()

	handleBankMoney21(c, officialBankDepositFrame) // 存 50

	if c.moneyNow != 30 || c.evState.Attrs[attrBankDeposit] != 0 {
		t.Fatalf("钱不够不应改动账面: money=%d deposit=%d", c.moneyNow, c.evState.Attrs[attrBankDeposit])
	}
	if len(framesByCmd(sock, cmdBankMoney26)) != 0 {
		t.Fatal("钱不够不应回 0x26")
	}
}

// 官服取钱真帧（bank_all.pcapng）：01 14 00 00 00 06 00 00 00 08（取 20）。
var officialBankWithdrawFrame = []byte{
	0x01, 0x14, 0x00, 0x00, 0x00, 0x06, 0x00, 0x00, 0x00, 0x08,
}

// 取钱：现金增加、存款减少，回 0x26 + 0x7B + 0x05。
func TestHandleBankWithdraw(t *testing.T) {
	c, sock, done := bankTestConn(t, 500)
	defer done()
	c.evState.Attrs[attrBankDeposit] = 100

	handleBankMoney21(c, officialBankWithdrawFrame)

	if c.moneyNow != 520 || c.evState.Attrs[attrBankDeposit] != 80 {
		t.Fatalf("取钱后现金/存款 = %d/%d，want 520/80", c.moneyNow, c.evState.Attrs[attrBankDeposit])
	}
	frames := framesByCmd(sock, cmdBankMoney26)
	if len(frames) != 1 {
		t.Fatalf("应回 1 帧 0x26，实际 %d", len(frames))
	}
	// 尾部 u32 是取钱后的现金 520 = 0x208。
	if frames[0][5] != 0x08 || frames[0][6] != 0x02 || frames[0][7] != 0 || frames[0][8] != 0 {
		t.Fatalf("0x26 现金字段 = % X，want 08 02 00 00", frames[0][5:9])
	}
	if frames[0][0] != 0x01 {
		t.Fatalf("取钱回执 @0 应为 01，实际 %02X", frames[0][0])
	}
	if len(framesByCmd(sock, cmdBankNote05)) != 1 {
		t.Fatal("取钱应多发一帧 0x05")
	}
}

// 存款不足：整单拒绝。
func TestBankWithdrawInsufficientDeposit(t *testing.T) {
	c, sock, done := bankTestConn(t, 500)
	defer done()
	c.evState.Attrs[attrBankDeposit] = 10

	handleBankMoney21(c, officialBankWithdrawFrame)

	if c.moneyNow != 500 || c.evState.Attrs[attrBankDeposit] != 10 {
		t.Fatalf("存款不足不应改动账面: money=%d deposit=%d", c.moneyNow, c.evState.Attrs[attrBankDeposit])
	}
	if len(framesByCmd(sock, cmdBankMoney26)) != 0 {
		t.Fatal("存款不足不应回 0x26")
	}
}

// 官服存/取物品真帧（bank_all.pcapng）：权杖兑换券 37474 耐久 200 数量 1。
var officialBankStoreItemFrame = []byte{
	0x00, 0x62, 0x92, 0x00, 0x00, 0xC8, 0x01, 0x00, 0x0A, 0x00, 0x00, 0x00, 0x9D,
}
var officialBankTakeItemFrame = []byte{
	0x01, 0x62, 0x92, 0x00, 0x00, 0xC8, 0x01, 0x00, 0x0F, 0x00, 0x00, 0x00, 0x28,
}

// 存物品：背包扣 1、钱庄加 1、扣保管费 20，回 0x7B + 0x27（12 字节带耐久尾）。
func TestHandleBankStoreItem(t *testing.T) {
	c, sock, done := bankTestConn(t, 500)
	defer done()
	c.evState.Items[37474] = 3

	handleBankItem22(c, officialBankStoreItemFrame)

	if c.evState.Items[37474] != 2 {
		t.Fatalf("存后背包应剩 2，实际 %d", c.evState.Items[37474])
	}
	if got := c.evState.Attrs[bankItemAttr(37474)]; got != 1 {
		t.Fatalf("钱庄账本应有 1 件，实际 %d", got)
	}
	if c.moneyNow != 480 {
		t.Fatalf("扣保管费后现金应 480，实际 %d", c.moneyNow)
	}
	if len(framesByCmd(sock, cmdAttr7B)) != 1 {
		t.Fatal("存物品后应有一帧 0x7B 现金刷新")
	}
	frames := framesByCmd(sock, cmdBankItem27)
	if len(frames) != 1 {
		t.Fatalf("应回 1 帧 0x27，实际 %d", len(frames))
	}
	if len(frames[0]) != 12 || frames[0][11] != 0xC8 || frames[0][0] != 0x00 {
		t.Fatalf("存物品 0x27 = % X", frames[0])
	}
	// 尾部 u32 是扣费后的现金 480 = 0x1E0。
	if frames[0][7] != 0xE0 || frames[0][8] != 0x01 || frames[0][9] != 0 || frames[0][10] != 0 {
		t.Fatalf("存物品 0x27 现金字段 = % X，want E0 01 00 00", frames[0][7:11])
	}
}

// 取物品：钱庄减 1、背包加 1，只回 0x27（11 字节无耐久尾）；
// 客户端 0x27 handler 本地入包，服务端不能再发 0x77（否则多出一件）。
func TestHandleBankTakeItem(t *testing.T) {
	c, sock, done := bankTestConn(t, 500)
	defer done()
	c.evState.Items[37474] = 2
	c.evState.Attrs[bankItemAttr(37474)] = 1

	handleBankItem22(c, officialBankTakeItemFrame)

	if c.evState.Items[37474] != 3 {
		t.Fatalf("取后背包应有 3，实际 %d", c.evState.Items[37474])
	}
	if got := c.evState.Attrs[bankItemAttr(37474)]; got != 0 {
		t.Fatalf("钱庄账本应清零，实际 %d", got)
	}
	frames := framesByCmd(sock, cmdBankItem27)
	if len(frames) != 1 {
		t.Fatalf("应回 1 帧 0x27，实际 %d", len(frames))
	}
	if len(frames[0]) != 11 || frames[0][0] != 0x01 {
		t.Fatalf("取物品 0x27 应 11 字节且 @0=01，实际 % X", frames[0])
	}
	if frames[0][7] != 0xF4 || frames[0][8] != 0x01 {
		t.Fatalf("取物品 0x27 现金字段应是 500，实际 % X", frames[0][7:11])
	}
	if len(framesByCmd(sock, 0x77)) != 0 {
		t.Fatal("客户端 0x27 已本地入包，取物品不该再发 0x77")
	}
}

// 存物品数量不足：整单拒绝。
func TestBankStoreItemInsufficient(t *testing.T) {
	c, sock, done := bankTestConn(t, 500)
	defer done()
	c.evState.Items[37474] = 0

	handleBankItem22(c, officialBankStoreItemFrame)

	if c.evState.Items[37474] != 0 {
		t.Fatalf("数量不足不应改动背包: %d", c.evState.Items[37474])
	}
	if len(framesByCmd(sock, cmdBankItem27)) != 0 {
		t.Fatal("数量不足不应回 0x27")
	}
}

// 官服问价真帧：71 62 92 00 00 C8 → 88 62 92 00 00 C8 14 00 00 00。
func TestBankFeeQuery71(t *testing.T) {
	c, sock, done := bankTestConn(t, 500)
	defer done()

	handleClick71(c, []byte{0x62, 0x92, 0x00, 0x00, 0xC8})

	frames := framesByCmd(sock, cmdBankFee88)
	if len(frames) != 1 {
		t.Fatalf("应回 1 帧 0x88，实际 %d", len(frames))
	}
	want := []byte{0x62, 0x92, 0x00, 0x00, 0xC8, 0x14, 0x00, 0x00, 0x00}
	if string(frames[0]) != string(want) {
		t.Fatalf("问价回包 = % X，want % X", frames[0], want)
	}
}

// 短 0x71 仍是点实体，不能误走钱庄问价。
func TestClick71ShortStillEntityReply(t *testing.T) {
	c, sock, done := bankTestConn(t, 500)
	defer done()

	handleClick71(c, []byte{0x01, 0x00})

	frames := framesByCmd(sock, cmdReply88)
	if len(frames) != 1 || len(frames[0]) != 6 {
		t.Fatalf("点实体应回 6B 0x88，实际 % X", frames)
	}
}

// 查询：4B 头 + N×7B <u32 id><u8 耐久><u16 数量>，按 id 升序。
func TestBankQuery23List(t *testing.T) {
	c, sock, done := bankTestConn(t, 500)
	defer done()
	c.evState.Attrs[bankItemAttr(37474)] = 2
	c.evState.Attrs[bankItemAttr(11047)] = 3
	c.evState.Attrs[attrBankDeposit] = 100 // 非物品键，不应进列表

	handleBankQuery23(c, nil)

	frames := framesByCmd(sock, cmdBankList28)
	if len(frames) != 1 {
		t.Fatalf("应回 1 帧 0x28，实际 %d", len(frames))
	}
	p := frames[0]
	if len(p) != 4+2*7 {
		t.Fatalf("0x28 长度应 18，实际 %d: % X", len(p), p)
	}
	// 头 4B 是钱庄存款余额 100，不是保留的 0；客户端据此启用取钱。
	if got := binary.LittleEndian.Uint32(p[0:4]); got != 100 {
		t.Fatalf("0x28 存款头应是 100，实际 %d", got)
	}
	if got := binary.LittleEndian.Uint32(p[4:8]); got != 11047 {
		t.Fatalf("第一条应是 11047，实际 %d", got)
	}
	if got := binary.LittleEndian.Uint16(p[9:11]); got != 3 {
		t.Fatalf("第一条数量应 3，实际 %d", got)
	}
	if got := binary.LittleEndian.Uint32(p[11:15]); got != 37474 {
		t.Fatalf("第二条应是 37474，实际 %d", got)
	}
	if got := binary.LittleEndian.Uint16(p[16:18]); got != 2 {
		t.Fatalf("第二条数量应 2，实际 %d", got)
	}
}

// 不可存放物品（装备表「存放」列为 0，对应客户端类别 4/5/8/12 与 0x64B204 硬编码 30 个 ID）：
// 服务端自查拒绝，不扣保管费、不动背包/账本、不回 0x27，只回 0x1A 系统提示。
func TestBankStoreItemBlockedByStoreColumn(t *testing.T) {
	c, sock, done := bankTestConn(t, 500)
	defer done()
	old := setup.tables
	setup.tables = &jydata.Tables{Equipment: map[uint32]*jydata.Equipment{
		40049: {ItemID: 40049, Name: "溪山行旅图", Store: 0},
		37474: {ItemID: 37474, Name: "权杖兑换券", Store: 1},
	}}
	defer func() { setup.tables = old }()

	c.evState.Items[40049] = 2
	frame := append([]byte(nil), officialBankStoreItemFrame...)
	binary.LittleEndian.PutUint32(frame[1:5], 40049)
	handleBankItem22(c, frame)

	if c.evState.Items[40049] != 2 {
		t.Fatalf("被拒后背包应仍 2 件，实际 %d", c.evState.Items[40049])
	}
	if got := c.evState.Attrs[bankItemAttr(40049)]; got != 0 {
		t.Fatalf("被拒后钱庄账本应 0，实际 %d", got)
	}
	if c.moneyNow != 500 {
		t.Fatalf("被拒后不应扣保管费，现金 %d", c.moneyNow)
	}
	if len(framesByCmd(sock, cmdBankItem27)) != 0 {
		t.Fatal("被拒后不应回 0x27")
	}
	if len(framesByCmd(sock, cmdSysText1A)) != 1 {
		t.Fatalf("被拒应回 1 帧 0x1A 提示，实际 %d", len(framesByCmd(sock, cmdSysText1A)))
	}

	// 同表里 Store=1 的物品仍可正常存入（回归）。
	sock.frames = nil
	c.evState.Items[37474] = 1
	handleBankItem22(c, officialBankStoreItemFrame)
	if len(framesByCmd(sock, cmdBankItem27)) != 1 {
		t.Fatal("Store=1 的物品应正常存入并回 0x27")
	}
	if c.moneyNow != 480 {
		t.Fatalf("正常存入应扣 20 保管费，现金 %d", c.moneyNow)
	}
}
