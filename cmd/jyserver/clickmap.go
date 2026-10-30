package main

import (
	"jyserver/internal/jystore"
)

// rememberClick 记住「某地图上某个客户端 id 指向谁」。
//
// 客户端 0x6B 里的 id 是它自己的 NPC 编号（Npc.Dat 顺序），
// 我们手里没有那张表，所以第一次靠坐标/地图兜底认出来，
// 认出来之后就把 (地图, id) → 目标 记进 SQLite，
// 以后点同一个 NPC 就完全按 id 走，不再依赖坐标。
func (c *Conn) rememberClick(mapID uint16, clientID uint32, kind string, targetID uint32, label string) {
	if setup.store == nil {
		return
	}
	if err := setup.store.PutClick(mapID, clientID, kind, targetID, label); err != nil {
		c.log.Printf("[#%d] 记点击映射失败: %v", c.id, err)
		return
	}
	c.log.Printf("[#%d] 已记住：地图 %d id %d → %s %d「%s」", c.id, mapID, clientID, kind, targetID, label)
}

// applyClickTarget 按已知映射执行目标动作。
func (c *Conn) applyClickTarget(mapID uint16, kind string, targetID uint32) {
	switch kind {
	case "master":
		name := "师傅"
		if sk := setup.masterSkills[targetID]; len(sk) > 0 {
			name = sk[0].MasterName
		}
		// 从 masters_tech 里找回这条记录（拿 Kind/EventID）
		for i := range setup.masters {
			if setup.masters[i].Map == mapID && setup.masters[i].ItemID == targetID {
				c.applyMasterAction(&setup.masters[i])
				return
			}
		}
		c.applyMasterAction(&master{Name: name, Map: mapID, ItemID: targetID})
	case "event":
		c.runEventOn(int(mapID), targetID)
	default:
		c.log.Printf("[#%d] 未知的点击目标类型 %q", c.id, kind)
	}
}

var _ = jystore.ClickTarget{}

// applyMasterAction 按「主编号」决定这个 NPC 怎么工作。
//
// 这是从数据里验证出来的对应关系：
//
//	主编号 1  学武/消点NPC  → 事件表里那一行是**空的**，功能在服务端代码（师傅.csv）
//	主编号 2  物品类/精要本  → 同上
//	主编号 3  医疗          → 事件表里有 `属:金钱:-800`
//	主编号 4  消杀气        → 事件表里有 `属:杀气:-N;属:金钱:-M`
//
// 例：京城武官医失调 @2824 事件9 → `属:金钱:-800`（看病收 800 两）
//
//	杀气100 @9351 事件66      → `属:杀气:-100;属:金钱:-10`
func (c *Conn) applyMasterAction(m *master) {
	if m == nil {
		return
	}
	switch m.Kind {
	case 3, 4:
		// 医疗 / 消杀气：真的有事件内容，直接跑事件
		if setup.events != nil {
			if _, ok := setup.events.Get(int(m.Map), int(m.EventID)); ok {
				c.log.Printf("[#%d] %s（主编号 %d）走事件表：地图 %d 事件 %d",
					c.id, m.Name, m.Kind, m.Map, m.EventID)
				c.runEventOn(int(m.Map), m.EventID)
				return
			}
		}
		c.log.Printf("[#%d] %s（主编号 %d）在事件表里没有记录，按学武处理", c.id, m.Name, m.Kind)
		c.learnFromMaster(m)
	case 1, 2:
		c.learnFromMaster(m)
	default:
		// 未知类别：先试事件，再退学武
		if setup.events != nil {
			if _, ok := setup.events.Get(int(m.Map), int(m.EventID)); ok {
				c.runEventOn(int(m.Map), m.EventID)
				return
			}
		}
		c.learnFromMaster(m)
	}
}
