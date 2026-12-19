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

	"jyserver/internal/jyevents"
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

	// 物品栏：列出当前账号所持物品，带配置表名（传家宝刀 11047）。
	code, out = get("/api/items/owned")
	if code != http.StatusOK {
		t.Fatalf("列出物品栏失败：%d / %v", code, out)
	}
	owned := out["data"].([]any)
	foundInBag := false
	for _, v := range owned {
		it := v.(map[string]any)
		if uint32(it["id"].(float64)) == 11047 {
			foundInBag = true
			if it["count"].(float64) != 2 || it["name"] != "传家宝刀" {
				t.Fatalf("物品栏 11047 = %v，期望 数量2 名字传家宝刀", it)
			}
		}
	}
	if !foundInBag {
		t.Fatalf("物品栏里没有 11047：%v", owned)
	}

	// 按数量删除：删 1 件应剩 1；再删 5 件（超过持有）应删到 0 并清掉 KV。
	code, out = post("/api/items/delete", `{"itemID":11047,"count":1}`)
	if code != http.StatusOK || out["data"].(map[string]any)["removed"].(float64) != 1 {
		t.Fatalf("删除 1 件失败：%d / %v", code, out)
	}
	p, _, _ = setup.store.Load(acc)
	if p.Items["11047"] != 1 {
		t.Fatalf("删 1 件后应剩 1，实际 %v", p.Items)
	}
	code, out = post("/api/items/delete", `{"itemID":11047,"count":5}`)
	if code != http.StatusOK || out["data"].(map[string]any)["removed"].(float64) != 1 {
		t.Fatalf("超量删除应删到 0 并回报 1：%d / %v", code, out)
	}
	p, _, _ = setup.store.Load(acc)
	if _, ok := p.Items["11047"]; ok {
		t.Fatalf("删到 0 后 KV 应被清掉，实际 %v", p.Items)
	}
	if code, out = post("/api/items/delete", `{"itemID":11047,"count":1}`); code != http.StatusBadRequest {
		t.Fatalf("删不存在的物品应 400，实际 %d / %v", code, out)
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

// 查不到名字时（不在装备/药品/宝盒表里）用 ID 当名字，用户 2026-12-09 定案。
func TestWebItemNameFallback(t *testing.T) {
	withWebTestStore(t)
	if got := webItemName(99999999); got != "99999999" {
		t.Fatalf("未知物品应回退到 ID，实际 %q", got)
	}
	if got := webItemName(11047); got != "传家宝刀" {
		t.Fatalf("已知物品应显示表名，实际 %q", got)
	}
}

// 物品栏/删除：离线玩家（无在线连接）走存档读写，名字走 ID 兜底。
func TestOwnedItemsOfflineDelete(t *testing.T) {
	withWebTestStore(t)
	const acc = uint32(777001)
	if err := setup.store.UpsertKVs(acc, []jystore.KVChange{
		{Kind: "item", Key: "99999998", Val: 3},
		{Kind: "item", Key: "99999999", Val: 1},
	}); err != nil {
		t.Fatal(err)
	}

	items, err := ownedWebItems(acc)
	if err != nil || len(items) != 2 {
		t.Fatalf("物品栏应为 2 件，实际 %v err=%v", items, err)
	}
	if items[0].ID != 99999998 || items[0].Name != "99999998" || items[0].Count != 3 {
		t.Fatalf("第一件应 ID 兜底名，实际 %+v", items[0])
	}

	removed, err := deleteWebItem(acc, 99999998, 2)
	if err != nil || removed != 2 {
		t.Fatalf("离线删 2 件失败：removed=%d err=%v", removed, err)
	}
	p, _, _ := setup.store.Load(acc)
	if p.Items["99999998"] != 1 {
		t.Fatalf("离线删 2 件后应剩 1，实际 %v", p.Items)
	}
	removed, err = deleteWebItem(acc, 99999999, 5)
	if err != nil || removed != 1 {
		t.Fatalf("离线超量删应删到 0：removed=%d err=%v", removed, err)
	}
	p, _, _ = setup.store.Load(acc)
	if _, ok := p.Items["99999999"]; ok {
		t.Fatalf("删到 0 应清 KV，实际 %v", p.Items)
	}
}

// 离线删除正在穿着的装备：必须同步卸下装备槽，否则重登后幽灵装备。
func TestDeleteWebItemOfflineUnequips(t *testing.T) {
	withWebTestStore(t)
	const acc = uint32(777003)
	const itemID = uint32(22006) // 强效护手：防+55、臂力-4（流血列）

	if err := setup.store.UpsertKVs(acc, []jystore.KVChange{
		{Kind: "item", Key: "22006", Val: 1},
		{Kind: "attr", Key: itemEquipAttrKey(1), Val: int(itemID)},
		{Kind: "attr", Key: itemEquipDuraAttrKey(1), Val: 100},
		{Kind: "attr", Key: attrTotalArmorStrength, Val: 55},
		{Kind: "attr", Key: "臂力", Val: -4},
	}); err != nil {
		t.Fatal(err)
	}

	removed, err := deleteWebItem(acc, itemID, 1)
	if err != nil || removed != 1 {
		t.Fatalf("离线删装备失败：removed=%d err=%v", removed, err)
	}
	p, _, _ := setup.store.Load(acc)
	if _, ok := p.Items["22006"]; ok {
		t.Fatalf("物品 KV 应删掉，实际 %v", p.Items)
	}
	if got := p.Attrs[itemEquipAttrKey(1)]; got != 0 {
		t.Fatalf("装备槽应清空，实际 %d", got)
	}
	if got := p.Attrs[itemEquipDuraAttrKey(1)]; got != 0 {
		t.Fatalf("装备耐久应清空，实际 %d", got)
	}
	if got := p.Attrs[attrTotalArmorStrength]; got != 0 {
		t.Fatalf("总防具强度应扣回 55 变 0，实际 %d", got)
	}
	if got := p.Attrs["臂力"]; got != 0 {
		t.Fatalf("臂力应把 -4 扣回变 0，实际 %d", got)
	}
}

// 在线玩家 Web 删除必须像事件那样逐件发 S→C 0x6B，否则客户端背包不减。
func TestDeleteWebItemOnlineSends6B(t *testing.T) {
	withWebTestStore(t)
	const acc = uint32(777002)

	sock := &captureSock{}
	c := &Conn{id: 99001, log: &Logger{}, sock: sock, account: acc, authed: true, entered: true}
	c.evState = jyevents.NewState()
	c.evState.Items[33433] = 2
	onlineAdd(c)
	t.Cleanup(func() { onlineRemove(c) })

	removed, err := deleteWebItem(acc, 33433, 2)
	if err != nil || removed != 2 {
		t.Fatalf("在线删 2 件失败：removed=%d err=%v", removed, err)
	}
	if got := c.evState.Items[33433]; got != 0 {
		t.Fatalf("账本应扣到 0，实际 %d", got)
	}
	if n := len(framesByCmd(sock, cmdItemDel6B)); n != 2 {
		t.Fatalf("应发 2 帧 0x6B，实际 %d（全部帧 %v）", n, sock.frames)
	}
	for _, p := range framesByCmd(sock, cmdItemDel6B) {
		if len(p) < 6 {
			t.Fatalf("0x6B 载荷太短：%v", p)
		}
		id := uint32(p[0]) | uint32(p[1])<<8 | uint32(p[2])<<16 | uint32(p[3])<<24
		if id != 33433 {
			t.Fatalf("0x6B 应删 33433，实际 %d", id)
		}
		if p[5] != 1 {
			t.Fatalf("0x6B 逐件发数量应为 1，实际 %d", p[5])
		}
	}
}

// 登录自愈：装备槽里的物品已不在账本（被删过）→ 清槽并落盘。
func TestPruneStaleEquippedItems(t *testing.T) {
	withWebTestStore(t)
	const acc = uint32(777005)
	const itemID = uint32(22006)

	sock := &captureSock{}
	c := &Conn{id: 99003, log: &Logger{}, sock: sock, account: acc}
	c.evState = jyevents.NewState()
	// 槽 1 穿着 22006，但账本里没有这件物品（模拟被删后残留）
	c.evState.Attrs[itemEquipAttrKey(1)] = int(itemID)
	c.evState.Attrs[itemEquipDuraAttrKey(1)] = 100
	c.evState.Attrs[attrTotalArmorStrength] = 55
	c.evState.Attrs["臂力"] = -4

	c.pruneStaleEquippedItems()

	if got := c.evState.Attrs[itemEquipAttrKey(1)]; got != 0 {
		t.Fatalf("残留槽应被清空，实际 %d", got)
	}
	if got := c.evState.Attrs[attrTotalArmorStrength]; got != 0 {
		t.Fatalf("总防具强度应扣回 0，实际 %d", got)
	}
	// 落盘验证
	p, _, err := setup.store.Load(acc)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Attrs[itemEquipAttrKey(1)]; got != 0 {
		t.Fatalf("存档里残留槽应被清空，实际 %d", got)
	}

	// 正常穿着的装备（账本里有）不该被清
	c2 := &Conn{id: 99004, log: &Logger{}, sock: &captureSock{}, account: acc}
	c2.evState = jyevents.NewState()
	c2.evState.Items[int(itemID)] = 1
	c2.evState.Attrs[itemEquipAttrKey(1)] = int(itemID)
	c2.pruneStaleEquippedItems()
	if got := c2.evState.Attrs[itemEquipAttrKey(1)]; got != int(itemID) {
		t.Fatalf("正常穿着的装备不该被清，实际 %d", got)
	}
}

// 在线删正穿着的装备：只发 0x6B，**不抢先清槽、不发 0x18** ——
// 客户端收到 0x6B 后会自己发 0x16，由 handleUnequipItem16 清槽
// （2026-12-09 23:31:44 实测：服务端抢跑会让客户端 0x16 空转报「未找到已穿装备的槽」）。
func TestDeleteWebItemOnlineLeavesUnequipToClient(t *testing.T) {
	withWebTestStore(t)
	const acc = uint32(777004)
	const itemID = uint32(22006) // 强效护手：防+55、臂力-4

	sock := &captureSock{}
	c := &Conn{id: 99002, log: &Logger{}, sock: sock, account: acc, authed: true, entered: true}
	c.evState = jyevents.NewState()
	c.evState.Items[int(itemID)] = 1
	c.evState.Attrs[itemEquipAttrKey(1)] = int(itemID)
	c.evState.Attrs[itemEquipDuraAttrKey(1)] = 100
	c.evState.Attrs[attrTotalArmorStrength] = 55
	c.evState.Attrs["臂力"] = -4
	onlineAdd(c)
	t.Cleanup(func() { onlineRemove(c) })

	removed, err := deleteWebItem(acc, itemID, 1)
	if err != nil || removed != 1 {
		t.Fatalf("在线删装备失败：removed=%d err=%v", removed, err)
	}
	// 账本清掉、0x6B 已发
	if got := c.evState.Items[int(itemID)]; got != 0 {
		t.Fatalf("账本应扣到 0，实际 %d", got)
	}
	if n := len(framesByCmd(sock, cmdItemDel6B)); n != 1 {
		t.Fatalf("应发 1 帧 0x6B，实际 %d", n)
	}
	// 但不该抢先清槽、不该发 0x18（留给客户端 0x16）
	if got := c.evState.Attrs[itemEquipAttrKey(1)]; got != int(itemID) {
		t.Fatalf("服务端不该抢先清槽，槽应仍为 %d，实际 %d", itemID, got)
	}
	if n := len(framesByCmd(sock, cmdUnequipAck18)); n != 0 {
		t.Fatalf("不该发 0x18（由客户端 0x16 触发），实际 %d 帧", n)
	}
}

// VIP 由 Web 端按角色设置：GET/POST 落存档，配置不再参与。
func TestWebVipAPI(t *testing.T) {
	withWebTestStore(t)
	const acc = uint32(777201)
	if err := setup.store.SetAuthPassword(acc, passwordHash("pw")); err != nil {
		t.Fatal(err)
	}

	jar, _ := cookiejar.New(nil)
	cli := &http.Client{Jar: jar}
	srv := httptest.NewServer(newWebMux())
	defer srv.Close()

	post := func(body string) (int, map[string]any) {
		t.Helper()
		res, err := cli.Post(srv.URL+"/api/vip", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}
	get := func() (int, map[string]any) {
		t.Helper()
		res, err := cli.Get(srv.URL + "/api/vip")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}
	dataOf := func(out map[string]any) map[string]any {
		t.Helper()
		return out["data"].(map[string]any)
	}

	if code, _ := get(); code != http.StatusUnauthorized {
		t.Fatalf("未登录访问 /api/vip 应 401，实际 %d", code)
	}
	if code, out := post(`{"enabled":true,"level":6}`); code != http.StatusUnauthorized {
		t.Fatalf("未登录 POST 应 401，实际 %d / %v", code, out)
	}
	res, err := cli.Post(srv.URL+"/api/login", "application/json", strings.NewReader(`{"account":777201,"password":"pw"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("Web 登录失败：%d", res.StatusCode)
	}

	code, out := get()
	if code != http.StatusOK || dataOf(out)["enabled"] != false || dataOf(out)["level"] != float64(0) {
		t.Fatalf("初始应关闭/0：%d / %v", code, out)
	}
	code, out = post(`{"enabled":true,"level":6}`)
	if code != http.StatusOK || dataOf(out)["effectiveLevel"] != float64(6) {
		t.Fatalf("保存 VIP6 失败：%d / %v", code, out)
	}
	code, out = get()
	if code != http.StatusOK || dataOf(out)["enabled"] != true || dataOf(out)["level"] != float64(6) {
		t.Fatalf("回读 VIP6 失败：%d / %v", code, out)
	}
	p, _, err := setup.store.Load(acc)
	if err != nil || p.Attrs[attrVipEnabled] != 1 || p.Attrs[attrVipLevel] != 6 {
		t.Fatalf("VIP 未落角色存档：%v err=%v", p.Attrs, err)
	}

	if code, out := post(`{"enabled":true,"level":300}`); code != http.StatusBadRequest {
		t.Fatalf("超界等级应 400，实际 %d / %v", code, out)
	}
	if code, out := post(`{"enabled":false,"level":6}`); code != http.StatusOK || dataOf(out)["effectiveLevel"] != float64(0) {
		t.Fatalf("关闭 VIP 失败：%d / %v", code, out)
	}
	p, _, err = setup.store.Load(acc)
	if err != nil || p.Attrs[attrVipEnabled] != 0 {
		t.Fatalf("关闭状态未落盘：%v err=%v", p.Attrs, err)
	}
}

// 在线角色改 VIP：只发 0xA9，不发 0x1E（中途重发会崩客户端）。
func TestWebVipOnlineApply(t *testing.T) {
	withWebTestStore(t)
	const acc = uint32(777202)
	sock := &captureSock{}
	c := &Conn{id: 1, account: acc, authed: true, entered: true, log: &Logger{}, sock: sock,
		evState: jyevents.NewState(), ground: map[uint16]uint16{}}
	onlineAdd(c)
	t.Cleanup(func() { onlineRemove(c) })

	if err := changeWebVip(acc, vipState{Enabled: true, Level: 6}); err != nil {
		t.Fatal(err)
	}
	if frames := framesByCmd(sock, 0xA9); len(frames) != 1 || frames[0][10] != 6 {
		t.Fatalf("在线角色应收到一条等级 6 的 0xA9，实际 % X", frames)
	}
	if n := len(framesByCmd(sock, 0x1E)); n != 0 {
		t.Fatalf("在线改 VIP 不该发 0x1E，实际 %d 帧", n)
	}
	if !c.autoPickupOn() || c.effectiveVipLevel() != 6 {
		t.Fatalf("在线会话未同步：等级 %d 自动拾取 %v", c.effectiveVipLevel(), c.autoPickupOn())
	}

	if err := changeWebVip(acc, vipState{Enabled: false, Level: 6}); err != nil {
		t.Fatal(err)
	}
	frames := framesByCmd(sock, 0xA9)
	if len(frames) != 2 || frames[1][10] != 0 {
		t.Fatalf("关闭时应发等级 0 的 0xA9，实际 % X", frames)
	}
	if c.effectiveVipLevel() != 0 {
		t.Fatalf("关闭后生效等级应为 0，实际 %d", c.effectiveVipLevel())
	}
}
