package main

import (
	"time"

	"jyserver/internal/jyevents"
	"jyserver/internal/jystore"
)

// SQLite 存档接入：位置实时写、状态按域增量写，账号之间互不覆盖。
// SQLite 里没有记录时，账号保持空状态，由建角/初始物品流程填充。

// posSaveInterval 是实时存位置的最小间隔（客户端 0.6 秒报一次，没必要每次都落库）。
const posSaveInterval = 2 * time.Second

// kvToState 把存储层的字典还原成事件状态。
func kvToState(p *jystore.Player) *jyevents.State {
	st := jyevents.NewState()
	for k, v := range p.Marks {
		if id, ok := parseKey(k); ok {
			st.Marks[id] = v
		}
	}
	for k, v := range p.Marks2 {
		if id, ok := parseKey(k); ok {
			st.Marks2[id] = v
		}
	}
	for k, v := range p.Items {
		if id, ok := parseKey(k); ok {
			st.Items[id] = v
		}
	}
	for k, v := range p.Attrs {
		// 历史遗留的「学点」键不再迁移，直接丢弃（测试账号数据可承受）。
		if k == "学点" {
			continue
		}
		st.Attrs[k] = v
	}
	for k, v := range p.Skills {
		if id, ok := parseKey(k); ok {
			st.Skills[id] = v
		}
	}
	return st
}

// playerFromSnapshot 把「一次状态快照」导出成存储层对象。
//
// 纯函数：不加锁、不读 Conn，可以在锁外安全遍历 snap（见 cloneStateLocked）。
func playerFromSnapshot(account uint32, name, title []byte,
	mapID, x, y uint16, st *jyevents.State) *jystore.Player {
	p := &jystore.Player{
		Account: account,
		Name:    append([]byte(nil), name...),
		Title:   append([]byte(nil), title...),
		Map:     uint32(mapID),
		X:       uint32(x),
		Y:       uint32(y),
		Marks:   map[string]int{},
		Marks2:  map[string]int{},
		Items:   map[string]int{},
		Attrs:   map[string]int{},
		Skills:  map[string]int{},
	}
	if st == nil {
		return p
	}
	for k, v := range st.Marks {
		p.Marks[itoa(k)] = v
	}
	for k, v := range st.Marks2 {
		p.Marks2[itoa(k)] = v
	}
	for k, v := range st.Items {
		p.Items[itoa(k)] = v
	}
	for k, v := range st.Attrs {
		p.Attrs[k] = v
	}
	for k, v := range st.Skills {
		p.Skills[itoa(k)] = v
	}
	return p
}

// stateToPlayer 是给非存档路径 / 测试用的便捷入口：自己加锁取一次快照。
func stateToPlayer(c *Conn) *jystore.Player {
	c.mu.Lock()
	defer c.mu.Unlock()
	return playerFromSnapshot(c.account, c.charName, c.charTitle,
		c.lastMap, c.lastX, c.lastY, cloneStateLocked(c.evState))
}

// parseKey 把 "50528" 这样的字符串键解析成 int。
func parseKey(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	n := 0
	for _, ch := range s {
		if ch < '0' || ch > '9' {
			return 0, false
		}
		n = n*10 + int(ch-'0')
	}
	return n, true
}

// loadPlayerState 在发 0x1E **之前**把该账号的状态读进来。
//
// 顺序很关键：0x1E 是根据 c.charName / c.lastMap 打补丁的，
// 如果先发再读，上次存的位置就白存了。
func (c *Conn) loadPlayerState() {
	if c.account == 0 {
		return
	}
	if setup.store != nil {
		pl, ok, err := setup.store.Load(c.account)
		if err != nil {
			c.log.Errorf("[#%d] 读 SQLite 失败: %v", c.id, err)
		} else if ok {
			c.mu.Lock()
			c.evState = kvToState(pl)
			// 金钱以存档为准（2026-12-09）：旧实现每次都从 moneyDefault 重来，
			// 于是商店买东西扣掉的银子重登就回来了。负数（历史上被事件扣穿过）
			// 直接丢弃，回退 moneyDefault —— 这是当初不用存档值的唯一理由。
			c.adoptSavedMoneyLocked()
			if pl.Map != 0 {
				c.lastMap = uint16(pl.Map)
				c.lastX, c.lastY = uint16(pl.X), uint16(pl.Y)
			}
			if len(pl.Name) > 0 {
				c.charName = pl.Name
			}
			if len(pl.Title) > 0 {
				c.charTitle = pl.Title
			}
			c.mu.Unlock()
			c.log.Infof("[#%d] 载入 SQLite 存档：地图 %d 坐标 (%d,%d) 标记 %d 物品 %d 武学 %d",
				c.id, pl.Map, pl.X, pl.Y, len(pl.Marks), len(pl.Items), len(pl.Skills))
			return
		}
	}
}

// persistPos 实时保存位置（0x06 移动报点触发，带节流）。
func (c *Conn) persistPos(mapID, x, y uint16) {
	if setup.store == nil || c.account == 0 {
		return
	}
	now := time.Now()
	c.mu.Lock()
	if now.Sub(c.lastPosSave) < posSaveInterval {
		c.mu.Unlock()
		return
	}
	c.lastPosSave = now
	c.mu.Unlock()
	if err := setup.store.SavePos(c.account, uint32(mapID), uint32(x), uint32(y)); err != nil {
		c.log.Errorf("[#%d] 实时存位置失败: %v", c.id, err)
	}
}
