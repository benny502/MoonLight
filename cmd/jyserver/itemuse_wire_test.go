package main

import (
	"io"
	"net"
	"testing"
	"time"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
)

// captureSock 把 send() 写出的整帧收下来，供单测检查命令字与载荷。
type captureSock struct{ frames [][]byte }

func (s *captureSock) Write(p []byte) (int, error) {
	s.frames = append(s.frames, append([]byte(nil), p...))
	return len(p), nil
}
func (s *captureSock) Read([]byte) (int, error)         { return 0, io.EOF }
func (s *captureSock) Close() error                     { return nil }
func (s *captureSock) LocalAddr() net.Addr              { return nil }
func (s *captureSock) RemoteAddr() net.Addr             { return nil }
func (s *captureSock) SetDeadline(time.Time) error      { return nil }
func (s *captureSock) SetReadDeadline(time.Time) error  { return nil }
func (s *captureSock) SetWriteDeadline(time.Time) error { return nil }

// framesByCmd 取所有指定命令字的载荷（keyOut=0，短包第 4 字节就是 cmd）。
func framesByCmd(s *captureSock, cmd byte) [][]byte {
	var out [][]byte
	for _, f := range s.frames {
		if len(f) >= 4 && f[0] == 0xF4 && f[3] == cmd {
			out = append(out, f[4:])
		}
	}
	return out
}

// TestUseItemAlwaysSends7B 回归：账本已满、吃药效果被 clamp 掉时，
// 仍必须下发 0x7B 把客户端面板刷回服务端真值（文档 49 §2/§3「不看变化，一律全发」）。
// 2026-11-29 实测：旧代码用 if vChanged 守着，吃活力颂后一帧 0x7B 都没有，
// 客户端本地扣的精就一直显示旧值，表现为「吃药没恢复」。
func TestUseItemAlwaysSends7B(t *testing.T) {
	oldCfg, oldTables := cfg, setup.tables
	defer func() { cfg, setup.tables = oldCfg, oldTables }()
	cfg = defaultServerConfig()
	cfg.ItemUseCheck = false
	setup.tables = &jydata.Tables{Medicine: map[uint32]*jydata.Medicine{
		28042: {ID: 28042, Name: "活力颂", Jing: 50, Qi: 50, Shen: 50},
	}}

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	c.initVitals() // 精 260/260、气 108/108、神 308/308 —— 已经满

	// 09:35:19 真机上报的 0x0B：活力颂 id=28042，后 5 字节原样回声
	args := []byte{0x8A, 0x6D, 0x00, 0x00, 0xC8, 0x01, 0x03, 0x00, 0x00, 0x00, 0x13}
	handleUseItem(c, args)

	// 账本确实没有变化（这是复现 bug 的前提）
	if v := c.vSnapshot(); v.Jing != 260 || v.Qi != 108 || v.Shen != 308 {
		t.Fatalf("满值吃药账本不该变：%+v", v)
	}

	acks := framesByCmd(sock, cmdAttr7B)
	if len(acks) == 0 {
		t.Fatal("满值吃药也必须下发 0x7B（客户端本地扣精不上报，靠 0x7B 绝对值覆盖）")
	}
	// 载荷里必须有 0x16 精 = 260
	found := false
	for _, p := range acks {
		for i := 0; i+6 <= len(p); i += 6 {
			if p[i] == AttrIDJing && p[i+1] == 0x01 &&
				p[i+2] == 0x04 && p[i+3] == 0x01 && p[i+4] == 0x00 && p[i+5] == 0x00 { // u32 260
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("0x7B 里没有精=260 的绝对值项：%+v", acks)
	}

	// 回声帧必须还在，且是原样前 6 字节
	echo := framesByCmd(sock, cmdUseItem0B)
	if len(echo) != 1 || len(echo[0]) != 6 {
		t.Fatalf("0x0B 回声应恰好一帧 6 字节，得到 %+v", echo)
	}
	for i := 0; i < 6; i++ {
		if echo[0][i] != args[i] {
			t.Fatalf("0x0B 回声第 %d 字节不一致", i)
		}
	}
}
