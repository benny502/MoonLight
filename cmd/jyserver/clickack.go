package main

// buildClickAck 构造「点 NPC」的 0x7D 回包 —— 2026-10-31 实机固定下来的流程。
//
// 规则（不要改）：
//   - 满足条件：原样回显 0x6B 的 @6 作为 npcId、@21/@23 作为菜单项；
//     传送员靠它拿到 162/170 这类真实菜单 id，师傅的 @21/@23 是 1,1。
//   - 不满足（金钱 < 300）：换成「不满足页」[poorID][19][0]。
//
// 服务端**不判断 npcId**：不查师傅表、不看坐标。poorID 是金钱 <300 时的
// 「不满足页」npcId。
func buildClickAck(args []byte, rich bool, poorID uint16) []byte {
	if !rich {
		return []byte{byte(poorID), byte(poorID >> 8), 19, 0, 0, 0}
	}
	menuID := uint16(0)
	if len(args) >= 8 {
		menuID = uint16(args[6]) | uint16(args[7])<<8
	}
	if menuID == 0 && len(args) >= 12 {
		menuID = uint16(uint32(args[8]) | uint32(args[9])<<8 |
			uint32(args[10])<<16 | uint32(args[11])<<24)
	}
	opts := make([]byte, 0, 8)
	for _, off := range []int{21, 23} {
		if off+1 >= len(args) {
			break
		}
		v := uint16(args[off]) | uint16(args[off+1])<<8
		if v == 0 {
			continue
		}
		opts = append(opts, args[off], args[off+1])
	}
	if len(opts) == 0 {
		opts = []byte{1, 0, 1, 0}
	}
	return append([]byte{byte(menuID), byte(menuID >> 8)}, opts...)
}
