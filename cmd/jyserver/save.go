package main

import (
	"strconv"

	"jyserver/internal/jyevents"
	"jyserver/internal/jystore"
)

// 学点只有一个账本：「学习点数」= DB 的 study_count，映射到 0x7B 的 0x28。
const (
	attrStudyPoints = "学习点数"

	// studyPointsCap 是学点上限，抄私服 DFD8.ecode（结算分支 `学点 > 65200 ⇒ 65200`）。
	// 客户端把学点存在 u16 字段里（运行时 obj+0x86），超过 65535 会回绕成小数，
	// 所以必须在上限处夹住，不能让它自然增长。
	studyPointsCap = 65200
)

// studyPointsOf 取消点余额；存档没有该键时用初始值。
func studyPointsOf(attrs map[string]int) int {
	if v, ok := attrs[attrStudyPoints]; ok {
		return v
	}
	return studyPoints
}

// addStudyPoints 给权威学点账本加 gain，夹到 studyPointsCap；返回实际增加量。
//
// 客户端的学点槽是 u16 但只认到 65200：到顶后新增一律不生效。
// 所有「获得学点」路径都必须走这里，并且用返回值记日志，
// 免得账面没涨却打出「学点 +300」。
func addStudyPoints(attrs map[string]int, gain int) int {
	if attrs == nil || gain == 0 {
		return 0
	}
	if gain < 0 {
		attrs[attrStudyPoints] += gain
		return gain
	}
	room := studyPointsCap - attrs[attrStudyPoints]
	if room <= 0 {
		return 0
	}
	if gain > room {
		gain = room
	}
	attrs[attrStudyPoints] += gain
	return gain
}

// ─────────────────────────────────────────────────────────────
// 增量存档入口
//
// 存档不再做「全量快照覆盖」：每个变更域只写自己的 kind/key。
// 调用方必须在 c.mu 外调用这些函数，传进来的 map 已经是锁内取好的副本。
// 这样既不会把别的域覆盖掉，也不会在持锁时做 SQLite IO 造成死锁。
// ─────────────────────────────────────────────────────────────

func (c *Conn) saveAccountID() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.account
}

func (c *Conn) saveError(domain string, err error) {
	if err == nil || c.log == nil {
		return
	}
	c.log.Errorf("[#%d] 增量存档失败（%s）: %v", c.id, domain, err)
}

// intKVChanges 把 int 键的状态变更转成存储层变更；val<=0 视为删除。
func intKVChanges(kind string, m map[int]int) []jystore.KVChange {
	if len(m) == 0 {
		return nil
	}
	out := make([]jystore.KVChange, 0, len(m))
	for k, v := range m {
		out = append(out, jystore.KVChange{Kind: kind, Key: itoa(k), Val: v, Delete: v <= 0})
	}
	return out
}

// strKVChanges 把字符串键的状态变更转成存储层变更（属性 0 是合法值，不删除）。
func strKVChanges(kind string, m map[string]int) []jystore.KVChange {
	if len(m) == 0 {
		return nil
	}
	out := make([]jystore.KVChange, 0, len(m))
	for k, v := range m {
		out = append(out, jystore.KVChange{Kind: kind, Key: k, Val: v})
	}
	return out
}

func (c *Conn) writeKVChanges(domain string, changes []jystore.KVChange) {
	store := setup.store
	if store == nil || len(changes) == 0 {
		return
	}
	acc := c.saveAccountID()
	if acc == 0 {
		return
	}
	c.saveError(domain, store.UpsertKVs(acc, changes))
}

func (c *Conn) saveMarks(m map[int]int) { c.writeKVChanges("mark", intKVChanges("mark", m)) }
func (c *Conn) saveMark2s(m map[int]int) {
	c.writeKVChanges("mark2", intKVChanges("mark2", m))
}
func (c *Conn) saveItems(m map[int]int) { c.writeKVChanges("item", intKVChanges("item", m)) }
func (c *Conn) saveSkills(m map[int]int) {
	c.writeKVChanges("skill", intKVChanges("skill", m))
}
func (c *Conn) saveAttrs(m map[string]int) { c.writeKVChanges("attr", strKVChanges("attr", m)) }

func (c *Conn) saveMark(id, val int) { c.saveMarks(map[int]int{id: val}) }
func (c *Conn) saveItem(id, val int) { c.saveItems(map[int]int{id: val}) }
func (c *Conn) saveAttr(key string, val int) {
	c.saveAttrs(map[string]int{key: val})
}
func (c *Conn) saveSkill(id, lv int) { c.saveSkills(map[int]int{id: lv}) }

// saveVitals 把 12 个精气神/饱食/饮水字段按属性域写回。
func (c *Conn) saveVitals(v vitals) {
	c.saveAttrs(map[string]int{
		kVitJing: v.Jing, kVitJingMax: v.JingMax,
		kVitQi: v.Qi, kVitQiMax: v.QiMax,
		kVitShen: v.Shen, kVitShenMax: v.ShenMax,
		kVitNei: v.Nei, kVitNeiMax: v.NeiMax,
		kVitFood: v.Food, kVitFoodMax: v.FoodMax,
		kVitWater: v.Water, kVitWaterMax: v.WaterMax,
	})
}

// saveEventChanges 把一次事件的结构化变更拆到各自域。
//
// 「同时改了物品/标记/属性」不会被塞进一次全量覆盖，而是分三次只写自己那格。
func (c *Conn) saveEventChanges(changes []jyevents.Change) {
	marks := map[int]int{}
	marks2 := map[int]int{}
	items := map[int]int{}
	attrs := map[string]int{}
	skills := map[int]int{}
	for _, ch := range changes {
		v := ch.Val
		if ch.Delete {
			v = 0
		}
		switch ch.Domain {
		case "mark":
			id, err := strconv.Atoi(ch.Key)
			if err == nil {
				marks[id] = v
			}
		case "mark2":
			id, err := strconv.Atoi(ch.Key)
			if err == nil {
				marks2[id] = v
			}
		case "item":
			id, err := strconv.Atoi(ch.Key)
			if err == nil {
				items[id] = v
			}
		case "skill", "basicskill":
			id, err := strconv.Atoi(ch.Key)
			if err == nil {
				skills[id] = v
			}
		case "attr":
			attrs[ch.Key] = v
		}
	}
	c.saveMarks(marks)
	c.saveMark2s(marks2)
	c.saveItems(items)
	c.saveSkills(skills)
	c.saveAttrs(attrs)
}

// ensureAccountSave 是建号/首次进入游戏时的兜底：只建 players 主记录，
// 之后所有变更都走增量 KV/字段更新。
func (c *Conn) ensureAccountSave() {
	acc := c.saveAccountID()
	if acc == 0 || setup.store == nil {
		return
	}
	c.mu.Lock()
	name := append([]byte(nil), c.charName...)
	title := append([]byte(nil), c.charTitle...)
	c.mu.Unlock()
	c.saveError("account init", setup.store.SaveNameTitle(acc, name, title))
}

// saveNameTitle 只写建号时确定的名字/称号；之后不再由定时器回写。
func (c *Conn) saveNameTitle(name, title []byte) {
	store := setup.store
	if store == nil {
		return
	}
	acc := c.saveAccountID()
	if acc == 0 {
		return
	}
	c.saveError("name/title", store.SaveNameTitle(acc, name, title))
}

// savePosition 无节流地写一次坐标（换图落地用）。
func (c *Conn) savePosition(mapID, x, y uint16) {
	store := setup.store
	if store == nil {
		return
	}
	acc := c.saveAccountID()
	if acc == 0 {
		return
	}
	c.saveError("position", store.SavePos(acc, uint32(mapID), uint32(x), uint32(y)))
}

// saveMap 只写大世界地图（换图落地时），不碰 x/y 和事件状态。
func (c *Conn) saveMap(mapID uint16) {
	store := setup.store
	if store == nil {
		return
	}
	acc := c.saveAccountID()
	if acc == 0 {
		return
	}
	c.saveError("map", store.SaveMap(acc, uint32(mapID)))
}

// cloneStateLocked 深拷贝事件状态（调用方必须已持 c.mu）。
//
// 存档只在变更点按域增量写，不再遍历 5 张 map 做全量快照；保留这个函数
// 用于导出一次性快照（如 stateToPlayer / 技能同步），坚持锁内复制、
// 锁外使用，避免与状态 tick 撞出 concurrent map iteration and map write。
func cloneStateLocked(st *jyevents.State) *jyevents.State {
	if st == nil {
		return nil
	}
	out := jyevents.NewState()
	for k, v := range st.Marks {
		out.Marks[k] = v
	}
	for k, v := range st.Marks2 {
		out.Marks2[k] = v
	}
	for k, v := range st.Items {
		out.Items[k] = v
	}
	for k, v := range st.Attrs {
		out.Attrs[k] = v
	}
	for k, v := range st.Skills {
		out.Skills[k] = v
	}
	return out
}
