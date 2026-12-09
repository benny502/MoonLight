package main

// 内置 Web 管理工具（Vue 前端 + Go REST API）。
//
// 设计约束：
//   - 和游戏服同一个进程、同一份存档、同一套账号口令；Web 登录不另建账号体系。
//   - 前端用 Vue 3 的 global build（本地 vendor，离线可用），不引 npm 构建链。
//   - 端口默认 80，[web] web_port / web_enabled / web_bind 可配；游戏端口走 game_port。
//   - 目前只做两个功能：派发物品、标记管理。后续功能照 /api/... 继续加。
//
// 口令：游戏登录包本来带明文口令（jyproto.ParseLogin），以前只校验 checksum，
// 任何人都能按算法重算。现在账号第一次登录时把 SHA-256 摘要写进 account_auth，
// 之后游戏登录和 Web 登录都用同一份摘要比对。老账号第一次升级后登录即登记。

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"jyserver/internal/jyevents"
	"jyserver/internal/jystore"
)

//go:embed web/index.html web/app.js web/style.css web/vendor/vue.global.prod.js
var webAssets embed.FS

// ── 口令 ─────────────────────────────────────────────────────────────

func passwordHash(pw string) string {
	sum := sha256.Sum256([]byte(pw))
	return hex.EncodeToString(sum[:])
}

// verifyAccountPassword 只比对，不登记。Web 登录和游戏登录的后续校验都走它。
func verifyAccountPassword(account uint32, pw string) (bool, error) {
	if setup.store == nil || account == 0 {
		return false, nil
	}
	stored, ok, err := setup.store.AuthPassword(account)
	if err != nil || !ok {
		return false, err
	}
	want := passwordHash(pw)
	return subtle.ConstantTimeCompare([]byte(stored), []byte(want)) == 1, nil
}

// checkAccountPassword 是游戏登录用的版本：没有登记过就当作注册，写入当前口令。
// 返回 registered=false 表示这次是首次登记（调用方打日志用）。
func checkAccountPassword(account uint32, pw string) (ok bool, registered bool, err error) {
	if setup.store == nil || account == 0 {
		return false, false, nil
	}
	stored, has, err := setup.store.AuthPassword(account)
	if err != nil {
		return false, false, err
	}
	if has {
		want := passwordHash(pw)
		return subtle.ConstantTimeCompare([]byte(stored), []byte(want)) == 1, true, nil
	}
	if err := setup.store.SetAuthPassword(account, passwordHash(pw)); err != nil {
		return false, false, err
	}
	return true, false, nil
}

// ── 会话 ─────────────────────────────────────────────────────────────

const webSessionCookie = "jy_admin"

var webSessions = struct {
	mu sync.Mutex
	m  map[string]webSession
}{m: map[string]webSession{}}

type webSession struct {
	account uint32
	expires time.Time
}

func newWebSession(account uint32) string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	token := hex.EncodeToString(b)
	webSessions.mu.Lock()
	webSessions.m[token] = webSession{account: account, expires: time.Now().Add(12 * time.Hour)}
	webSessions.mu.Unlock()
	return token
}

func webSessionAccount(r *http.Request) (uint32, bool) {
	ck, err := r.Cookie(webSessionCookie)
	if err != nil || ck.Value == "" {
		return 0, false
	}
	webSessions.mu.Lock()
	s, ok := webSessions.m[ck.Value]
	if ok && time.Now().After(s.expires) {
		delete(webSessions.m, ck.Value)
		ok = false
	}
	webSessions.mu.Unlock()
	return s.account, ok
}

func withWebAuth(next func(http.ResponseWriter, *http.Request, uint32)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		acc, ok := webSessionAccount(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "未登录或会话已过期"})
			return
		}
		next(w, r, acc)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// ── 物品目录 ─────────────────────────────────────────────────────────

type webItem struct {
	ID         uint32   `json:"id"`
	Name       string   `json:"name"`
	Source     string   `json:"source"`  // 展示用：可同时属于多张表，如「装备/药品」
	Sources    []string `json:"sources"` // 分类筛选用的标签列表
	Durability int      `json:"durability"`
}

// webItemCatalog 汇总装备、药品、宝盒三张表。
//
// 关键：三张表的 ID **大量重叠** —— 药品.csv 936 件里有 929 件也在 装备数据.csv
// 里（装备表记基础属性，药品表记食用效果），宝盒 37746 也同时在装备表。
// 所以同 ID 只保留一条记录，但要把它出现过的表名都记进 Sources，
// 否则「药品」页签只剩 7 件独有 ID、「宝盒」只剩 2 个（2026-12-09 用户实测）。
//
// 展示名/耐久优先取装备表（信息更全），药品表只在装备表没有该 ID 时提供。
func webItemCatalog() []webItem {
	byID := map[uint32]*webItem{}
	addTag := func(id uint32, tag string) {
		it, ok := byID[id]
		if !ok {
			it = &webItem{ID: id}
			byID[id] = it
		}
		for _, s := range it.Sources {
			if s == tag {
				return
			}
		}
		it.Sources = append(it.Sources, tag)
	}
	if t := setup.tables; t != nil {
		for id, eq := range t.Equipment {
			if eq == nil || id == 0 {
				continue
			}
			addTag(id, "装备")
			byID[id].Name = eq.Name
			byID[id].Durability = int(eq.Durability)
		}
		for id, med := range t.Medicine {
			if med == nil || id == 0 {
				continue
			}
			addTag(id, "药品")
			it := byID[id]
			if it.Name == "" {
				it.Name = med.Name
				it.Durability = int(med.Durability)
			}
		}
		for id := range t.GiftBoxes {
			if id == 0 {
				continue
			}
			addTag(id, "宝盒")
			it := byID[id]
			if it.Name == "" {
				// 宝盒名优先取 宝盒内容.csv 的「宝盒名称」列（传家礼盒/技能工具包）；
				// 没填才退回「宝盒 <id>」。37746 在装备表里已有「神佑套装组」，
				// 走装备表那条分支，不会被这里覆盖。
				it.Name = t.GiftBoxNames[id]
				if it.Name == "" {
					it.Name = fmt.Sprintf("宝盒 %d", id)
				}
				it.Durability = 200
			}
		}
	}
	// 固定展示顺序，保证三条标签的文案稳定。
	order := map[string]int{"装备": 0, "药品": 1, "宝盒": 2}
	for _, it := range byID {
		sort.Slice(it.Sources, func(i, j int) bool { return order[it.Sources[i]] < order[it.Sources[j]] })
		it.Source = strings.Join(it.Sources, "/")
	}
	out := make([]webItem, 0, len(byID))
	for _, it := range byID {
		out = append(out, *it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func webItemByID(id uint32) (webItem, bool) {
	for _, it := range webItemCatalog() {
		if it.ID == id {
			return it, true
		}
	}
	return webItem{}, false
}

// ── 在线连接 ─────────────────────────────────────────────────────────

// onlineConnOfAccount 找这个账号当前进游戏的连接；没有就返回 nil（走离线存档写入）。
// 锁顺序与 online.go 的广播保持一致：先 online.mu，再短暂取 c.mu，绝不持 c.mu 调它。
func onlineConnOfAccount(account uint32) *Conn {
	online.mu.Lock()
	defer online.mu.Unlock()
	for _, c := range online.conns {
		c.mu.Lock()
		match := c.authed && c.entered && c.account == account
		c.mu.Unlock()
		if match {
			return c
		}
	}
	return nil
}

// ── 业务操作 ─────────────────────────────────────────────────────────

func giveWebItem(account uint32, itemID uint32, count int) error {
	it, ok := webItemByID(itemID)
	if !ok {
		return fmt.Errorf("物品 %d 不在装备/药品/宝盒表里", itemID)
	}
	if count < 1 || count > 1000 {
		return fmt.Errorf("数量必须在 1..1000 之间")
	}
	dura := it.Durability
	if dura < 1 {
		dura = 1
	}
	if dura > 255 {
		dura = 255
	}

	if c := onlineConnOfAccount(account); c != nil {
		c.mu.Lock()
		if c.evState == nil {
			c.evState = jyevents.NewState()
		}
		total := c.evState.Items[int(itemID)] + count
		c.evState.Items[int(itemID)] = total
		c.mu.Unlock()
		c.saveItem(int(itemID), total) // stateDelta 已经在账本里加过，这里只落盘
		for i := 0; i < count; i++ {
			if err := c.sendItemIn(uint16(itemID), byte(dura), 1, 0); err != nil {
				return fmt.Errorf("发给在线客户端失败（第 %d 件）: %w", i+1, err)
			}
		}
		// 与礼盒同理：0x77 只进数组不重画窗口，派发大批物品后补一帧 0x1B
		// 把这几件标成「新物品」（它不重排格子，别指望它刷新界面）。
		// 耐久沿用上面 0x77 实际发的那个字节，客户端才能匹配到记录。
		if err := c.sendItemRefresh(itemRefreshEntries(itemID, byte(dura), count)); err != nil {
			return fmt.Errorf("物品已入包，但打新物品标记失败: %w", err)
		}
		c.sendSysMsg(fmt.Sprintf("获得 %s ×%d", it.Name, count))
		if count >= bagReopenHintMinItems {
			c.log.Infof("[#%d] Web 派发 %s ×%d —— %s", c.id, it.Name, count, bagReopenHint)
		}
		return nil
	}

	// 离线：只改存档，玩家下次登录由 sendBackpackOnLogin 补发 0x77。
	if setup.store == nil {
		return fmt.Errorf("存档未初始化")
	}
	p, exists, err := setup.store.Load(account)
	if err != nil {
		return err
	}
	if !exists {
		p = &jystore.Player{
			Account: account, Marks: map[string]int{}, Marks2: map[string]int{},
			Items: map[string]int{}, Attrs: map[string]int{}, Skills: map[string]int{},
		}
		if err := setup.store.Save(p); err != nil {
			return err
		}
	}
	key := strconv.FormatUint(uint64(itemID), 10)
	total := p.Items[key] + count
	return setup.store.UpsertKVs(account, []jystore.KVChange{{Kind: "item", Key: key, Val: total}})
}

type webMark struct {
	ID   uint32 `json:"id"`
	Name string `json:"name"`
}

func markName(id uint32) string {
	if setup.tables != nil && setup.tables.Marks != nil {
		if m := setup.tables.Marks[id]; m != nil {
			return m.Name
		}
	}
	return fmt.Sprintf("标记 %d", id)
}

func ownedWebMarks(account uint32) ([]webMark, error) {
	if setup.store == nil {
		return nil, fmt.Errorf("存档未初始化")
	}
	p, _, err := setup.store.Load(account)
	if err != nil {
		return nil, err
	}
	out := make([]webMark, 0, len(p.Marks))
	for k, v := range p.Marks {
		if v <= 0 {
			continue
		}
		id, e := strconv.ParseUint(k, 10, 32)
		if e != nil || id == 0 {
			continue
		}
		out = append(out, webMark{ID: uint32(id), Name: markName(uint32(id))})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func allWebMarks() []webMark {
	out := []webMark{}
	if setup.tables != nil {
		for id, m := range setup.tables.Marks {
			if m == nil || id == 0 {
				continue
			}
			out = append(out, webMark{ID: id, Name: m.Name})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func changeWebMark(account, markID uint32, add bool) error {
	if setup.tables == nil || setup.tables.Marks[markID] == nil {
		return fmt.Errorf("标记 %d 不在 标记.csv 里", markID)
	}
	key := strconv.FormatUint(uint64(markID), 10)
	if c := onlineConnOfAccount(account); c != nil {
		c.mu.Lock()
		if c.evState == nil {
			c.evState = jyevents.NewState()
		}
		if add {
			c.evState.Marks[int(markID)] = 1
		} else {
			delete(c.evState.Marks, int(markID))
		}
		c.mu.Unlock()
		c.saveMarks(map[int]int{int(markID): map[bool]int{true: 1, false: 0}[add]})
		if add {
			c.sendMarkGain(markID)
		}
		return nil
	}
	if setup.store == nil {
		return fmt.Errorf("存档未初始化")
	}
	return setup.store.UpsertKVs(account, []jystore.KVChange{{
		Kind: "mark", Key: key, Val: 1, Delete: !add,
	}})
}

// ── HTTP 接口 ────────────────────────────────────────────────────────

func handleWebLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "只支持 POST"})
		return
	}
	var req struct {
		Account  uint32 `json:"account"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
		return
	}
	if req.Account == 0 || req.Password == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "账号和密码不能为空"})
		return
	}
	ok, err := verifyAccountPassword(req.Account, req.Password)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "账号或密码错误"})
		return
	}
	token := newWebSession(req.Account)
	if token == "" {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "生成会话失败"})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: webSessionCookie, Value: token, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, MaxAge: 12 * 3600,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"account": req.Account}})
}

func handleWebLogout(w http.ResponseWriter, r *http.Request) {
	if ck, err := r.Cookie(webSessionCookie); err == nil {
		webSessions.mu.Lock()
		delete(webSessions.m, ck.Value)
		webSessions.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: webSessionCookie, Value: "", Path: "/", MaxAge: -1})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func handleWebSession(w http.ResponseWriter, r *http.Request, account uint32) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"account": account}})
}

func handleWebItems(w http.ResponseWriter, r *http.Request, _ uint32) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "data": webItemCatalog()})
}

func handleWebGiveItem(w http.ResponseWriter, r *http.Request, account uint32) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "只支持 POST"})
		return
	}
	var req struct {
		ItemID uint32 `json:"itemID"`
		Count  int    `json:"count"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
		return
	}
	if req.Count == 0 {
		req.Count = 1
	}
	if err := giveWebItem(account, req.ItemID, req.Count); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "data": map[string]any{"itemID": req.ItemID, "count": req.Count},
	})
}

func handleWebOwnedMarks(w http.ResponseWriter, r *http.Request, account uint32) {
	marks, err := ownedWebMarks(account)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "data": marks})
}

func handleWebAllMarks(w http.ResponseWriter, r *http.Request, _ uint32) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "data": allWebMarks()})
}

func handleWebMarkChange(w http.ResponseWriter, r *http.Request, account uint32) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "只支持 POST"})
		return
	}
	var req struct {
		MarkID uint32 `json:"markID"`
		Add    bool   `json:"add"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
		return
	}
	if err := changeWebMark(account, req.MarkID, req.Add); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func newWebMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/login", handleWebLogin)
	mux.HandleFunc("/api/logout", handleWebLogout)
	mux.HandleFunc("/api/session", withWebAuth(handleWebSession))
	mux.HandleFunc("/api/items", withWebAuth(handleWebItems))
	mux.HandleFunc("/api/items/give", withWebAuth(handleWebGiveItem))
	mux.HandleFunc("/api/marks/owned", withWebAuth(handleWebOwnedMarks))
	mux.HandleFunc("/api/marks/all", withWebAuth(handleWebAllMarks))
	mux.HandleFunc("/api/marks/change", withWebAuth(handleWebMarkChange))
	staticFS, err := fs.Sub(webAssets, "web")
	if err != nil {
		if systemLog != nil {
			systemLog.Errorf("Web 静态目录嵌入失败: %v", err)
		}
		return nil
	}
	mux.Handle("/", http.FileServer(http.FS(staticFS)))
	return mux
}

// startWebAdmin 在游戏服之外另起一道 HTTP 服务。失败只记日志，不影响游戏端口。
func startWebAdmin(addr string) {
	mux := newWebMux()
	if mux == nil {
		return
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		if systemLog != nil {
			systemLog.Errorf("Web 管理工具监听 %s 失败: %v", addr, err)
		}
	}
}

// describeWebConfig 给启动日志用。
func describeWebConfig() string {
	if !cfg.WebEnabled {
		return "Web 管理工具已关闭（web_enabled=0）"
	}
	return fmt.Sprintf("Web 管理工具 http://%s/  (账号即游戏账号，口令为首次登录登记的密码)", strings.Replace(cfg.WebBind, "0.0.0.0", "127.0.0.1", 1)+":"+strconv.Itoa(cfg.WebPort))
}
