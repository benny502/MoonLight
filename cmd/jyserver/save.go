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
func (c *Conn) persist() {
	if c.account == 0 {
		return
	}
	if setup.saveDir == "" && setup.store == nil {
		return
	}
	c.mu.Lock()
	sv := &Save{
		Account:     c.account,
		Map:         uint32(c.lastMap),
		X:           uint32(c.lastX),
		Y:           uint32(c.lastY),
		DramaSeqIdx: c.dramaSeqIdx,
	}
	if setup.rawCharTemplate != nil && c.charName != nil {
		sv.Name = hex.EncodeToString(c.charName)
	}
	if c.charTitle != nil {
		sv.Title = hex.EncodeToString(c.charTitle)
	}
	st := c.evState
	c.mu.Unlock()

	sv.fromState(st)

	// SQLite 优先生效（全量状态）
	if setup.store != nil {
		if err := setup.store.Save(stateToPlayer(c)); err != nil {
			c.log.Printf("[#%d] 写 SQLite 失败: %v", c.id, err)
		} else {
			c.log.Printf("[#%d] 已写入 SQLite：地图 %d 坐标 (%d,%d)", c.id, sv.Map, sv.X, sv.Y)
		}
	}
	if setup.saveDir == "" {
		return
	}
	if err := writeSave(setup.saveDir, sv); err != nil {
		c.log.Printf("[#%d] 保存存档失败: %v", c.id, err)
		return
	}
	c.log.Printf("[#%d] 已存档 → %s（地图 %d 坐标 %d,%d 标记 %d 物品 %d）",
		c.id, savePath(setup.saveDir, c.account), sv.Map, sv.X, sv.Y, len(sv.Marks), len(sv.Items))
}
