package main

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
)

// 2026-12-09 官服真帧三次样本（jy_capture/feitian_final.log）：
//
//	C→S 0x99 2D <u32 序号>  →  S→C 0x08 <u16 map><u16 x><u16 y>07
//
// 序号是 1-based，指向客户端 cityportals.dat / 本服 data/飞天行空.csv 的记录号。
type feitianSample struct {
	seq     uint32
	name    string
	setPos8 string // 0x08 的 7 字节载荷，逐字节抄自官服
}

var feitianSamples = []feitianSample{
	{1, "張希熙", "f10abd00f90c07"},
	{9, "武術大師", "f00aaa01900607"},
	{38, "柴火商", "f10a1710070707"},
}

func testConnWithFeitianTable(t *testing.T) (*Conn, *captureSock) {
	t.Helper()
	oldTables := setup.tables
	t.Cleanup(func() { setup.tables = oldTables })

	setup.tables = jydata.NewTables()
	for _, s := range feitianSamples {
		raw, err := hex.DecodeString(s.setPos8)
		if err != nil {
			t.Fatal(err)
		}
		if len(raw) != 7 {
			t.Fatalf("样本长度应为 7，实际 %d", len(raw))
		}
		setup.tables.FeitianTargets[s.seq] = &jydata.FeitianTarget{
			Seq:   s.seq,
			Name:  s.name,
			MapID: binary.LittleEndian.Uint16(raw[0:2]),
			X:     binary.LittleEndian.Uint16(raw[2:4]),
			Y:     binary.LittleEndian.Uint16(raw[4:6]),
		}
	}

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	return c, sock
}

// 三次真帧的 0x08 必须逐字节一致，末字节恒为 07（与 0x5D 换图的 01/05 不同）。
func TestFeitianUsesOfficialSetPos08(t *testing.T) {
	for _, s := range feitianSamples {
		t.Run(s.name, func(t *testing.T) {
			c, sock := testConnWithFeitianTable(t)
			args := make([]byte, 5)
			args[0] = feitianSelectSub
			binary.LittleEndian.PutUint32(args[1:], s.seq)
			handleFeitian99(c, args)

			frames := framesByCmd(sock, cmdSetPos08)
			if len(frames) != 1 {
				t.Fatalf("应下发 1 帧 0x08，得到 %d", len(frames))
			}
			want, _ := hex.DecodeString(s.setPos8)
			if !bytes.Equal(frames[0], want) {
				t.Fatalf("序号 %d 的 0x08：得到 % X，期望 % X", s.seq, frames[0], want)
			}
		})
	}
}

// 传送确认应答 B9 必须逐字节对齐官服真帧：`21 <u32 jyid> 04`。
// 20:55 官服登录帧 jyid=0x00018D76(101750)，应答 `21 76 8D 01 00 04`。
// u32 必须是玩家自己的账号——本服曾照抄官服 101750（本服账号 112233）导致关窗。
func TestFeitianAckBytes(t *testing.T) {
	// 官服样本：jyid=101750 → 21 76 8d 01 00 04
	got := buildFeitianAck(101750)
	want, _ := hex.DecodeString("21768d010004")
	if !bytes.Equal(got, want) {
		t.Fatalf("传送确认应答：得到 % X，期望 % X", got, want)
	}
	// 本服账号 112233=0x1B669 → 21 69 b6 01 00 04
	got2 := buildFeitianAck(112233)
	want2, _ := hex.DecodeString("2169b6010004")
	if !bytes.Equal(got2, want2) {
		t.Fatalf("本服账号传送确认应答：得到 % X，期望 % X", got2, want2)
	}
}

// 点传送按钮（22 04）走异步延迟应答：handler 返回当下不应有帧（避免阻塞读循环），
// B9 由 goroutine 延迟 ~120ms 再发。这里只断言"不即时发"，字节内容由上一测试覆盖。
func TestFeitianRequestIsDeferred(t *testing.T) {
	c, sock := testConnWithFeitianTable(t)
	c.account = 112233
	handleFeitian99(c, feitianRequestArgs)
	if len(sock.frames) != 0 {
		t.Fatalf("传送确认应答应延迟发送，handler 返回时不应有帧，实际 %d 帧", len(sock.frames))
	}
	// 不在此处等待异步 goroutine 写 sock（captureSock 非线程安全）；
	// 生产行为由实机抓包验证。
}

// 无效序号不能瞎传，也不能崩。
func TestFeitianUnknownSeq(t *testing.T) {
	c, sock := testConnWithFeitianTable(t)
	args := make([]byte, 5)
	args[0] = feitianSelectSub
	binary.LittleEndian.PutUint32(args[1:], 9999)
	handleFeitian99(c, args)
	if len(sock.frames) != 0 {
		t.Fatalf("无效序号不应下发任何帧，实际 %d 帧", len(sock.frames))
	}
}

// 真表必须能加载，且序号 1/9/38 的坐标与三次官服真帧一致。
func TestFeitianCSVLoadsRealCoordinates(t *testing.T) {
	p := filepath.Join("data", feitianCSVName)
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("缺表 %s: %v", p, err)
	}
	tab := jydata.NewTables()
	if err := loadFeitianTargets(tab, p); err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if len(tab.FeitianTargets) != 886 {
		t.Fatalf("应有 886 条目标，实际 %d", len(tab.FeitianTargets))
	}
	for _, s := range feitianSamples {
		got := tab.FeitianTargets[s.seq]
		if got == nil {
			t.Fatalf("序号 %d 缺失", s.seq)
		}
		want, _ := hex.DecodeString(s.setPos8)
		frame := buildSetPos08(got.MapID, got.X, got.Y, feitianLandingFlag)
		if !bytes.Equal(frame, want) {
			t.Fatalf("序号 %d「%s」：表中坐标为 map=%d (%d,%d)，算出帧 % X，期望 % X",
				s.seq, s.name, got.MapID, got.X, got.Y, frame, want)
		}
	}
}
