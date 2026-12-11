package main

// C→S 0x82/0x83（2 字节）状态查询与结束：官服抓包定案，见 docs/状态查询.md。
//
// 真实帧序（2026-12-11 官服 6732 抓包）：
//
//	C→S 0x82 12 00
//	S→C 0xA1 12 00 01 <u32 本人账号>
//	S→C 0xA2 12 00
//	...
//	C→S 0x83 12 00
//	S→C 0xA1 12 00 03 <u32 0>
//
// 客户端约每 5 秒重发一次 0x82、每 4 秒重发一次 0x83，直到收到应答。
// 本服此前两个命令都没注册，客户端因此一直重发并刷「未实现」。
//
// 载荷：
//   - C→S 0x82/0x83：u16 状态号（实测 0x12）
//   - S→C 0xA1：u16 状态号 + u8 状态（01=查询应答，03=结束）+ u32 参数
//   - S→C 0xA2：u16 状态号（只跟在 0x82 的 01 应答后）
//
// 注意：S→C 0x82 是另一套「账号 + u16 状态」广播，命令字同号但方向不同，
// 由 handlers.go 的 sendAck82 / battle_scene.go 的 buildStatus82 负责。

import "encoding/binary"

const (
	cmdStatusQuery82 = 0x82 // C→S：2B <u16 状态号>
	cmdStatusEnd83   = 0x83 // C→S：2B <u16 状态号>
	cmdStatusAckA1   = 0xA1 // S→C：7B <u16 状态号><u8 状态><u32 参数>
	cmdStatusAckA2   = 0xA2 // S→C：2B <u16 状态号>
)

const (
	statusQueryStateReply = 0x01
	statusQueryStateEnd   = 0x03
)

// handleStatusQuery82 处理 C→S 0x82：按官服帧序回 0xA1/0xA2。
// 非 2 字节的帧忽略；状态号原样回显，不做语义展开。
func handleStatusQuery82(c *Conn, args []byte) {
	if len(args) < 2 {
		return
	}
	code := binary.LittleEndian.Uint16(args[:2])

	c.mu.Lock()
	account := c.account
	c.mu.Unlock()

	a1 := make([]byte, 7)
	binary.LittleEndian.PutUint16(a1[0:2], code)
	a1[2] = statusQueryStateReply
	binary.LittleEndian.PutUint32(a1[3:7], account)
	if err := c.send(cmdStatusAckA1, a1); err != nil {
		c.log.Errorf("[#%d] 发 0xA1 状态查询应答失败: %v", c.id, err)
	}

	a2 := []byte{byte(code), byte(code >> 8)}
	if err := c.send(cmdStatusAckA2, a2); err != nil {
		c.log.Errorf("[#%d] 发 0xA2 状态查询确认失败: %v", c.id, err)
	}
}

// handleStatusEnd83 处理 C→S 0x83：官服只回一条 0xA1（状态 03，u32=0），不回 0xA2。
// 旧注释把它当「战后静默心跳」是误判；真帧 17:50:18.430→18.477 已证伪。
func handleStatusEnd83(c *Conn, args []byte) {
	if len(args) < 2 {
		return
	}
	code := binary.LittleEndian.Uint16(args[:2])

	a1 := make([]byte, 7)
	binary.LittleEndian.PutUint16(a1[0:2], code)
	a1[2] = statusQueryStateEnd
	// a1[3:7] 保持 0：官服 0x83 应答的 u32 不是账号。
	if err := c.send(cmdStatusAckA1, a1); err != nil {
		c.log.Errorf("[#%d] 发 0xA1 状态结束应答失败: %v", c.id, err)
	}
}
