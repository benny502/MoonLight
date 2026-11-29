package main

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"jyserver/internal/jyevents"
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

// persist 在连接结束时把本连接的状态写回存档。
func (c *Conn) persist() { c.persistAs("断线") }

// saveNow 立刻落库：学武 / 消点这类「一改就不可丢」的操作之后调用。
//
// 之前只有断线才写，玩家直接关窗口（或 Ctrl+C / 杀进程）时 Go 的 defer 不会执行，
// 这一整局的武学、物品、标记全部丢失——表现就是「学到的武功下线再上线就没了」。
func (c *Conn) saveNow(reason string) { c.persistAs(reason) }

// autosaveInterval 是兜底自动存档间隔：即使进程被强杀，最多也只丢这么久。
const autosaveInterval = 60 * time.Second

// startAutosave 每 60 秒把状态落一次库（连接关闭/未进入游戏时自动退出）。
func (c *Conn) startAutosave() {
	c.mu.Lock()
	if c.autoSaveOn {
		c.mu.Unlock()
		return
	}
	c.autoSaveOn = true
	c.mu.Unlock()

	go func() {
		t := time.NewTicker(autosaveInterval)
		defer t.Stop()
		for range t.C {
			if c.isClosed() {
				return
			}
			c.persistAs("定时")
		}
	}()
}

// cloneStateLocked 深拷贝事件状态（调用方必须已持 c.mu）。
//
// 2026-11-29 真机崩溃：定时存档 goroutine 在 sv.fromState 里遍历 evState.Attrs，
// 同时状态 tick goroutine 在 storeVitalsLocked 里写同一张 map，Go 直接抛
// fatal error: concurrent map iteration and map write —— 不可 recover，整个进程退出。
// evState 的 5 张 map 没有自己的锁，全靠 c.mu 保护；旧实现却把存档遍历放到了
// 锁外，于是「60 秒一次」和「每 tick 一次」撞上就崩（概率性，日志里每 60 秒一次存档）。
//
// 修法：在锁内一次性复制成**私有快照**，之后 JSON / SQLite 的序列化全部在锁外
// 针对这份副本进行，绝不与其他 goroutine 共享 map。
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

// persistAs 把当前状态全量写入 SQLite（主）与 JSON（备）。
//
// reason 只用于日志，便于区分「断线 / 学武 / 消点 / 定时」哪一次真正落了库。
// 定时 / 断线 / saveNow 三条路径可能同时进来，用 persistMu 把「取快照 → 落盘」
// 整段串行化，避免一次慢写入用旧快照盖掉新存档。
func (c *Conn) persistAs(reason string) {
	c.persistMu.Lock()
	defer c.persistMu.Unlock()

	store, saveDir := setup.store, setup.saveDir
	if store == nil && saveDir == "" {
		return
	}

	c.mu.Lock()
	if c.account == 0 {
		c.mu.Unlock()
		return
	}
	if !c.entered {
		c.mu.Unlock()
		c.log.Printf("[#%d] 跳过存档（%s）：本连接没走到 0x19，状态不完整", c.id, reason)
		return
	}
	snap := cloneStateLocked(c.evState)
	sv := &Save{
		Account: c.account,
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
	// SQLite 与 JSON 用**同一次快照**，避免两次加锁之间状态被改写造成两份存档不一致。
	p := playerFromSnapshot(c.account, c.charName, c.charTitle,
		c.lastMap, c.lastX, c.lastY, snap)
	skillN := 0
	if snap != nil {
		skillN = len(snap.Skills)
	}
	c.mu.Unlock()

	// 以下只碰 snap / sv / p 这些私有副本，不需要持锁。
	sv.fromState(snap)

	var where []string
	if store != nil {
		if err := store.Save(p); err != nil {
			c.log.Printf("[#%d] 写 SQLite 失败（%s）: %v", c.id, reason, err)
		} else {
			where = append(where, "SQLite")
		}
	}
	if saveDir != "" {
		if err := writeSave(saveDir, sv); err != nil {
			c.log.Printf("[#%d] 保存存档失败（%s）: %v", c.id, reason, err)
		} else {
			where = append(where, savePath(saveDir, sv.Account))
		}
	}
	if len(where) > 0 {
		c.log.Printf("[#%d] 已存档（%s）→ %s（地图 %d 坐标 %d,%d 标记 %d 物品 %d 武学 %d）",
			c.id, reason, strings.Join(where, " + "), sv.Map, sv.X, sv.Y,
			len(sv.Marks), len(sv.Items), skillN)
	}
}
