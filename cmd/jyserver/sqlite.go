package main

import (
	"time"

	"jyserver/internal/jyevents"
	"jyserver/internal/jystore"
)

// SQLite 存档接入。
//
// 为什么不再只用 JSON：
//   - 位置要**实时**写（客户端每 0.6 秒报一次移动），JSON 每次重写整个文件太浪费
//   - 多人同时在线时 SQLite 有事务和行锁，不会互相覆盖
//
// 兼容：SQLite 里没有记录时，会退回读旧的 saves/<账号>.json。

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
		st.Attrs[k] = v
	}
	mergeLegacyStudyPoints(st.Attrs)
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
// 存档路径用它，保证 SQLite 与 JSON 看到的是同一瞬间的状态。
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
	mergeLegacyStudyPoints(p.Attrs)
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
			_, hadLegacyStudy := pl.Attrs[attrStudyLegacy]
			c.mu.Lock()
			c.evState = kvToState(pl)
			studyTotal := c.evState.Attrs[attrStudyPoints]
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
			if hadLegacyStudy {
				// 旧档两账合并：写回权威值 + 合并标记，再删旧键。标记保证删键失败时
				// 下次登录也不会把旧值重复加一遍。
				c.saveAttrs(map[string]int{attrStudyPoints: studyTotal, attrStudyMerged: 1})
				c.saveError("学点旧键迁移", setup.store.DeleteKV(c.account, "attr", attrStudyLegacy))
				c.log.Infof("[#%d] 学点旧账已合并到学习点数：%d", c.id, studyTotal)
			}
			return
		}
	}
	// 退回旧 JSON
	if sv, ok := loadSave(setup.saveDir, c.account); ok {
		_, hadLegacyStudy := sv.Attrs[attrStudyLegacy]
		c.log.Infof("[#%d] 载入 JSON 存档（旧格式）：地图 %d 坐标 (%d,%d)", c.id, sv.Map, sv.X, sv.Y)
		var migratedState *jyevents.State
		c.mu.Lock()
		c.evState = sv.toState()
		c.adoptSavedMoneyLocked()
		if hadLegacyStudy && setup.store == nil {
			migratedState = cloneStateLocked(c.evState)
		}
		if sv.Map != 0 {
			c.lastMap = uint16(sv.Map)
			c.lastX, c.lastY = uint16(sv.X), uint16(sv.Y)
		}
		c.charName = sv.nameBytes()
		c.charTitle = sv.titleBytes()
		c.mu.Unlock()
		if migratedState != nil {
			// 没有数据库可迁时，直接重写 JSON，避免下次登录重复累加旧账。
			sv.fromState(migratedState)
			c.saveError("学点旧键迁移", writeSave(setup.saveDir, sv))
		}
		// JSON 只作旧档兜底：一旦数据库可用就一次性搬进去，
		// 之后的变更全部走 SQLite 的增量入口，不再回写 JSON。
		if setup.store != nil {
			if err := setup.store.Save(stateToPlayer(c)); err != nil {
				c.log.Errorf("[#%d] JSON 存档迁移到 SQLite 失败: %v", c.id, err)
			} else {
				c.log.Infof("[#%d] 旧 JSON 存档已迁移到 SQLite（之后不再写 JSON）", c.id)
			}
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
