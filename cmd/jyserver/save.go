package main

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"jyserver/internal/jyevents"
	"jyserver/internal/jystore"
)

// Save 是一个账号的独立存档。
//
// 设计目标（多用户）：
//   - 以**账号**为主键，一人一份文件，互不影响
//   - 只存"必须跨会话保留"的东西：名字/称号/位置/标记/物品/属性/武学/剧情进度
//   - 全是纯文本 JSON，崩了也能手改；写入用「临时文件 + rename」保证原子性
type Save struct {
	Account uint32 `json:"account"`
	Name    string `json:"name_hex"`  // Big5 原始字节的十六进制
	Title   string `json:"title_hex"` // 同上
	Map     uint32 `json:"map"`
	X       uint32 `json:"x"`
	Y       uint32 `json:"y"`

	DramaSeqIdx int `json:"drama_seq_idx"` // 「点一次播一组」的进度

	Marks  map[string]int `json:"marks"`
	Marks2 map[string]int `json:"marks2"`
	Items  map[string]int `json:"items"`
	Attrs  map[string]int `json:"attrs"`
	Skills map[string]int `json:"skills"`

	UpdatedAt time.Time `json:"updated_at"`
}

var saveMu sync.Mutex // 同一账号并发写保护（同账号只允许一个连接，这里只做保险）

// 学点只有一个权威账本：「学习点数」= DB 的 study_count。
//
// 历史上曾同时存在「学点」（战斗/药品加成，初值 300）和「学习点数」（消点，
// 初值 45000），两者都映射到 0x7B 的 0x28，面板看起来像「结算后又倒扣学点」。
// 现在统一写 attrStudyPoints；attrStudyLegacy 只用于读旧档并一次性迁移。
const (
	attrStudyPoints = "学习点数"
	attrStudyLegacy = "学点"
	attrStudyMerged = "学点已合并"

	// studyPointsCap 是学点上限，抄私服 DFD8.ecode（结算分支 `学点 > 65200 ⇒ 65200`）。
	// 客户端把学点存在 u16 字段里（运行时 obj+0x86），超过 65535 会回绕成小数，
	// 所以必须在上限处夹住，不能让它自然增长。
	studyPointsCap = 65200
)

// mergeLegacyStudyPoints 把旧档里的「学点」并入「学习点数」，返回是否发现旧键。
//
// 幂等：attrStudyMerged 标记存在时不再累加旧键，避免旧 DB 行没删干净导致
// 每次登录都重复加一次。合并后旧键从内存移除，调用方负责把它从 DB 删掉。
func mergeLegacyStudyPoints(attrs map[string]int) bool {
	if attrs == nil {
		return false
	}
	legacy, hasLegacy := attrs[attrStudyLegacy]
	if !hasLegacy {
		return false
	}
	if attrs[attrStudyMerged] == 0 {
		attrs[attrStudyPoints] += legacy
		attrs[attrStudyMerged] = 1
	}
	delete(attrs, attrStudyLegacy)
	return true
}

// studyPointsOf 取消点余额：优先权威字段，旧档没有时退回旧字段，都没有用初始值。
func studyPointsOf(attrs map[string]int) int {
	if v, ok := attrs[attrStudyPoints]; ok {
		return v
	}
	if v, ok := attrs[attrStudyLegacy]; ok {
		return v
	}
	return studyPoints
}

// savePath 返回某账号的存档路径。
func savePath(dir string, account uint32) string {
	return filepath.Join(dir, fmt.Sprintf("%d.json", account))
}

// loadSave 读存档；不存在或损坏都返回 ok=false（不影响登录）。
func loadSave(dir string, account uint32) (*Save, bool) {
	if dir == "" || account == 0 {
		return nil, false
	}
	b, err := os.ReadFile(savePath(dir, account))
	if err != nil {
		return nil, false
	}
	var sv Save
	if err := json.Unmarshal(b, &sv); err != nil {
		return nil, false
	}
	return &sv, true
}

// writeSave 原子写入存档。
func writeSave(dir string, sv *Save) error {
	if dir == "" || sv == nil || sv.Account == 0 {
		return nil
	}
	saveMu.Lock()
	defer saveMu.Unlock()

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	sv.UpdatedAt = time.Now()
	b, err := json.MarshalIndent(sv, "", "  ")
	if err != nil {
		return err
	}
	path := savePath(dir, sv.Account)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path) // rename 是原子的，避免写一半崩溃留下坏档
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
	c.log.Printf("[#%d] 增量存档失败（%s）: %v", c.id, domain, err)
}

// intKVChanges 把 int 键的状态变更转成存储层变更；val<=0 视为删除。
func intKVChanges(kind string, m map[int]int) []jystore.KVChange {
	if len(m) == 0 {
		return nil
	}
	out := make([]jystore.KVChange, 0, len(m))
	for k, v := range m {
		out = append(out, jystore.KVChange{Kind: kind, Key: saveItoa(k), Val: v, Delete: v <= 0})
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
		case "skill":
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

// ensureAccountSave 是建号/首次进入游戏时的兜底。
//
// 数据库可用：只建 players 主记录（之后全走增量 KV/字段更新）。
// 数据库不可用：写一次 JSON；下次登录读到 JSON 且库已恢复时会迁移到 SQLite，
// 之后不再回写 JSON。
func (c *Conn) ensureAccountSave() {
	acc := c.saveAccountID()
	if acc == 0 {
		return
	}
	if setup.store != nil {
		c.mu.Lock()
		name := append([]byte(nil), c.charName...)
		title := append([]byte(nil), c.charTitle...)
		c.mu.Unlock()
		c.saveError("account init", setup.store.SaveNameTitle(acc, name, title))
		return
	}
	if setup.saveDir == "" {
		return
	}
	if _, ok := loadSave(setup.saveDir, acc); ok {
		return // 旧 JSON 已存在，等库恢复后迁移，不覆盖
	}
	c.mu.Lock()
	sv := &Save{
		Account: acc,
		Map:     uint32(c.lastMap),
		X:       uint32(c.lastX),
		Y:       uint32(c.lastY),
	}
	if len(c.charName) > 0 {
		sv.Name = hex.EncodeToString(c.charName)
	}
	if len(c.charTitle) > 0 {
		sv.Title = hex.EncodeToString(c.charTitle)
	}
	sv.fromState(cloneStateLocked(c.evState))
	c.mu.Unlock()
	if err := writeSave(setup.saveDir, sv); err != nil {
		c.saveError("account init JSON", err)
	}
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

// toState 还原成事件状态。
func (sv *Save) toState() *jyevents.State {
	st := jyevents.NewState()
	for k, v := range sv.Marks {
		if id, ok := atoiKey(k); ok {
			st.Marks[id] = v
		}
	}
	for k, v := range sv.Marks2 {
		if id, ok := atoiKey(k); ok {
			st.Marks2[id] = v
		}
	}
	for k, v := range sv.Items {
		if id, ok := atoiKey(k); ok {
			st.Items[id] = v
		}
	}
	for k, v := range sv.Attrs {
		st.Attrs[k] = v
	}
	mergeLegacyStudyPoints(st.Attrs)
	for k, v := range sv.Skills {
		if id, ok := atoiKey(k); ok {
			st.Skills[id] = v
		}
	}
	return st
}

// fromState 把事件状态写进存档。
func (sv *Save) fromState(st *jyevents.State) {
	if st == nil {
		return
	}
	sv.Marks = map[string]int{}
	sv.Marks2 = map[string]int{}
	sv.Items = map[string]int{}
	sv.Attrs = map[string]int{}
	sv.Skills = map[string]int{}
	for k, v := range st.Marks {
		sv.Marks[saveItoa(k)] = v
	}
	for k, v := range st.Marks2 {
		sv.Marks2[saveItoa(k)] = v
	}
	for k, v := range st.Items {
		sv.Items[saveItoa(k)] = v
	}
	for k, v := range st.Attrs {
		sv.Attrs[k] = v
	}
	for k, v := range st.Skills {
		sv.Skills[saveItoa(k)] = v
	}
}

// nameBytes 取存档里的名字 Big5 字节。
func (sv *Save) nameBytes() []byte  { return mustHex(sv.Name) }
func (sv *Save) titleBytes() []byte { return mustHex(sv.Title) }

func mustHex(s string) []byte {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	b, err := hex.DecodeString(s)
	if err != nil {
		return nil
	}
	return b
}

func atoiKey(s string) (int, bool) {
	n := 0
	if s == "" {
		return 0, false
	}
	for _, ch := range s {
		if ch < '0' || ch > '9' {
			return 0, false
		}
		n = n*10 + int(ch-'0')
	}
	return n, true
}

func saveItoa(n int) string { return fmt.Sprintf("%d", n) }

// cloneStateLocked 深拷贝事件状态（调用方必须已持 c.mu）。
//
// 现在存档只在变更点按域增量写，不再遍历 5 张 map 做全量快照；保留这个函数
// 仅用于「旧 JSON 存档迁移到 SQLite」这类一次性全量搬运，仍坚持锁内复制、
// 锁外序列化，避免与状态 tick 撞出 concurrent map iteration and map write。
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
	mergeLegacyStudyPoints(out.Attrs)
	for k, v := range st.Skills {
		out.Skills[k] = v
	}
	return out
}
