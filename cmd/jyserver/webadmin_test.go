package main

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"jyserver/internal/jystore"
)

func withWebTestStore(t *testing.T) {
	t.Helper()
	st, err := jystore.Open(filepath.Join(t.TempDir(), "jy.db"))
	if err != nil {
		t.Fatal(err)
	}
	tables, err := loadTables("data")
	if err != nil {
		t.Fatal(err)
	}
	oldStore, oldTables := setup.store, setup.tables
	setup.store, setup.tables = st, tables
	t.Cleanup(func() {
		setup.store, setup.tables = oldStore, oldTables
		_ = st.Close()
	})
}

// 游戏登录首次登记口令，之后必须一致；Web 登录只比对不登记。
func TestAccountPasswordFlow(t *testing.T) {
	withWebTestStore(t)
	const acc = uint32(987654)

	ok, registered, err := checkAccountPassword(acc, "abc123")
	if err != nil || !ok || registered {
		t.Fatalf("首次登录应登记并放行，实际 ok=%v registered=%v err=%v", ok, registered, err)
	}
	hash, has, err := setup.store.AuthPassword(acc)
	if err != nil || !has || hash != passwordHash("abc123") {
		t.Fatalf("口令摘要写入失败：hash=%q has=%v err=%v", hash, has, err)
	}

	ok, registered, err = checkAccountPassword(acc, "wrong")
	if err != nil || ok || !registered {
		t.Fatalf("错误口令应被拒，实际 ok=%v registered=%v err=%v", ok, registered, err)
	}
	ok, err = verifyAccountPassword(acc, "abc123")
	if err != nil || !ok {
		t.Fatalf("Web 校验正确口令失败：ok=%v err=%v", ok, err)
	}
	ok, err = verifyAccountPassword(acc, "wrong")
	if err != nil || ok {
		t.Fatalf("Web 校验错误口令应失败：ok=%v err=%v", ok, err)
	}
	ok, err = verifyAccountPassword(acc+1, "abc123")
	if err != nil || ok {
		t.Fatalf("没注册过的账号不能登录网页：ok=%v err=%v", ok, err)
	}
}

// 端到端：登录 → 派发物品 → 添加/删除标记。
func TestWebAdminAPI(t *testing.T) {
	withWebTestStore(t)
	const acc = uint32(123456)
	if err := setup.store.SetAuthPassword(acc, passwordHash("pw")); err != nil {
		t.Fatal(err)
	}

	jar, _ := cookiejar.New(nil)
	cli := &http.Client{Jar: jar}
	srv := httptest.NewServer(newWebMux())
	defer srv.Close()

	post := func(path string, body string) (int, map[string]any) {
		t.Helper()
		res, err := cli.Post(srv.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}
	get := func(path string) (int, map[string]any) {
		t.Helper()
		res, err := cli.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}

	if code, _ := get("/api/session"); code != http.StatusUnauthorized {
		t.Fatalf("未登录访问 /api/session 应 401，实际 %d", code)
	}
	if code, out := post("/api/login", `{"account":123456,"password":"bad"}`); code != http.StatusUnauthorized {
		t.Fatalf("错误口令应 401，实际 %d / %v", code, out)
	}
	if code, out := post("/api/login", `{"account":123456,"password":"pw"}`); code != http.StatusOK || out["ok"] != true {
		t.Fatalf("登录失败：%d / %v", code, out)
	}
	if code, out := get("/api/session"); code != http.StatusOK {
		t.Fatalf("会话应保持：%d / %v", code, out)
	} else {
		data := out["data"].(map[string]any)
		if uint32(data["account"].(float64)) != acc {
			t.Fatalf("会话账号 = %v，期望 %d", data["account"], acc)
		}
	}

	// 物品目录来自三张真表，至少要有传家宝刀 11047。
	code, out := get("/api/items")
	if code != http.StatusOK {
		t.Fatalf("物品目录失败：%d / %v", code, out)
	}
	found := false
	both := false
	medCount := 0
	boxCount := 0
	boxNames := map[uint32]string{}
	wantBoxNames := map[uint32]string{
		37132: "武学秘宝", 37682: "传家礼盒", 37683: "技能工具包", 37746: "神佑套装组",
		48631: "答题属性丹组合", 48629: "感恩庆回馈超值礼盒",
		37958: "天王保命丹组合", 28290: "武曲祝福丹", 37895: "鱼子酱礼盒",
	}
	for _, v := range out["data"].([]any) {
		it := v.(map[string]any)
		id := uint32(it["id"].(float64))
		if id == 11047 {
			found = true
		}
		// 药品表 936 件里 929 件与装备表同 ID，必须两条标签都在。
		if id == 31167 {
			hasEquip, hasMed := false, false
			for _, s := range it["sources"].([]any) {
				if s == "装备" {
					hasEquip = true
				}
				if s == "药品" {
					hasMed = true
				}
			}
			both = hasEquip && hasMed
		}
		for _, s := range it["sources"].([]any) {
			if s == "药品" {
				medCount++
			}
			if s == "宝盒" {
				boxCount++
				boxNames[id], _ = it["name"].(string)
			}
		}
	}
	if !found {
		t.Fatal("物品目录里没有传家宝刀 11047")
	}
	if !both || medCount != 936 || boxCount != 9 {
		t.Fatalf("目录标签统计错误：31167 双标签=%v 药品=%d 宝盒=%d（期望 936/9）", both, medCount, boxCount)
	}
	for id, want := range wantBoxNames {
		if got := boxNames[id]; got != want {
			t.Errorf("宝盒 %d 显示名 = %q，期望 %q", id, got, want)
		}
	}

	code, out = post("/api/items/give", `{"itemID":11047,"count":2}`)
	if code != http.StatusOK {
		t.Fatalf("派发失败：%d / %v", code, out)
	}
	p, exists, err := setup.store.Load(acc)
	if err != nil || !exists || p.Items["11047"] != 2 {
		t.Fatalf("存档物品 = %v exists=%v err=%v，期望 11047→2", p.Items, exists, err)
	}

	// 标记：取配置表里第一个有效 ID，加进去再删掉。
	var markID uint32
	for id := range setup.tables.Marks {
		if id > 0 {
			markID = id
			break
		}
	}
	if markID == 0 {
		t.Fatal("标记表为空")
	}
	code, out = post("/api/marks/change", `{"markID":`+jsonNumber(markID)+`,"add":true}`)
	if code != http.StatusOK {
		t.Fatalf("添加标记失败：%d / %v", code, out)
	}
	p, _, _ = setup.store.Load(acc)
	if p.Marks[strconv.FormatUint(uint64(markID), 10)] != 1 {
		t.Fatalf("标记 %d 未写入存档：%v", markID, p.Marks)
	}
	code, out = get("/api/marks/owned")
	if code != http.StatusOK {
		t.Fatalf("列出已有标记失败：%d / %v", code, out)
	}

	code, out = post("/api/marks/change", `{"markID":`+jsonNumber(markID)+`,"add":false}`)
	if code != http.StatusOK {
		t.Fatalf("删除标记失败：%d / %v", code, out)
	}
	p, _, _ = setup.store.Load(acc)
	if _, ok := p.Marks[strconv.FormatUint(uint64(markID), 10)]; ok {
		t.Fatalf("标记 %d 没被删掉：%v", markID, p.Marks)
	}

	if code, _ := post("/api/logout", `{}`); code != http.StatusOK {
		t.Fatalf("登出失败：%d", code)
	}
	if code, _ := get("/api/items"); code != http.StatusUnauthorized {
		t.Fatalf("登出后应 401，实际 %d", code)
	}
}

func jsonNumber(id uint32) string {
	b, _ := json.Marshal(id)
	return string(b)
}
