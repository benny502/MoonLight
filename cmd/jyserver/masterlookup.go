package main

// masterAtEvent 在师傅表里找「地图相同、事件号 == npcID」的那条记录。
//
// masters_tech 的「事件」列就是这张图上该 NPC 的编号（外挂用它做定位锚点），
// 所以可以直接拿来和 0x6B 的 NPC 编号对齐。
func masterAtEvent(mapID uint16, npcID uint32) *master {
	for i := range setup.masters {
		m := &setup.masters[i]
		if m.Map == mapID && m.EventID == npcID {
			return m
		}
	}
	return nil
}
