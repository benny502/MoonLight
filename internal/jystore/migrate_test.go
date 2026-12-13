package jystore

// 旧结构（一张 player_kv）→ 第三范式结构的一次性迁移回归。
//
// 用 raw SQL 造一个 v1 库，塞进各种键形态（数字 id、中文属性、带下标的
// 物品装备_/装备武功_/熟练度_、vit.*），然后 Open 触发迁移，逐项比对
// 读回来的值是否与旧库一致。迁移是存档库唯一不可重来的操作，必须有测试兜着。

import (
	"database/sql"
	"path/filepath"
	"testing"
)

const legacySchema = `
CREATE TABLE players (
    account    INTEGER PRIMARY KEY,
    name       BLOB,
    title      BLOB,
    map        INTEGER NOT NULL DEFAULT 0,
    x          INTEGER NOT NULL DEFAULT 0,
    y          INTEGER NOT NULL DEFAULT 0,
    drama_seq  INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT
);
CREATE TABLE player_kv (
    account INTEGER NOT NULL,
    kind    TEXT    NOT NULL,
    key     TEXT    NOT NULL,
    val     INTEGER NOT NULL,
    PRIMARY KEY (account, kind, key)
);
CREATE TABLE account_auth (
    account       INTEGER PRIMARY KEY,
    password_hash TEXT    NOT NULL,
    created_at    TEXT
);
CREATE TABLE npc_click (
    map        INTEGER NOT NULL,
    client_id  INTEGER NOT NULL,
    kind       TEXT    NOT NULL,
    target_id  INTEGER NOT NULL,
    label      TEXT,
    hits       INTEGER NOT NULL DEFAULT 1,
    updated_at TEXT,
    PRIMARY KEY (map, client_id)
);
`

func buildLegacyDB(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("打开旧库失败: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(legacySchema); err != nil {
		t.Fatalf("建旧表失败: %v", err)
	}
	if _, err := db.Exec(
		`INSERT INTO players(account,name,title,map,x,y,drama_seq,updated_at)
		 VALUES(123456,?,?,2802,493,445,7,'2026-12-13T00:00:00Z')`,
		[]byte{0xB4, 0xFA}, []byte{0xA4, 0x6A}); err != nil {
		t.Fatalf("写旧 players 失败: %v", err)
	}
	kvs := [][4]any{
		{123456, "mark", "50505", 1},
		{123456, "mark2", "60046", 2},
		{123456, "item", "12048", 3},
		{123456, "skill", "8006", 5},
		{123456, "attr", "熟练度_8006", 23},
		{123456, "attr", "物品装备_1", 22006},
		{123456, "attr", "物品装备耐久_1", 100},
		{123456, "attr", "装备武功_13", 8015},
		{123456, "attr", "金钱", 87705},
		{123456, "attr", "悟性", 20},
		// 生理状态在旧库里是 12 个 vit.* 键，一起写（运行期 saveVitals 也是整组写）
		{123456, "attr", "vit.jing", 260},
		{123456, "attr", "vit.jing_max", 260},
		{123456, "attr", "vit.qi", 108},
		{123456, "attr", "vit.qi_max", 108},
		{123456, "attr", "vit.shen", 308},
		{123456, "attr", "vit.shen_max", 308},
		{123456, "attr", "vit.nei", 1},
		{123456, "attr", "vit.nei_max", 1},
		{123456, "attr", "vit.food", 100},
		{123456, "attr", "vit.food_max", 100},
		{123456, "attr", "vit.water", 92},
		{123456, "attr", "vit.water_max", 100},
		{123456, "attr", "伐木", 3},
	}
	for _, kv := range kvs {
		if _, err := db.Exec(`INSERT INTO player_kv(account,kind,key,val) VALUES(?,?,?,?)`,
			kv[0], kv[1], kv[2], kv[3]); err != nil {
			t.Fatalf("写旧 kv %v 失败: %v", kv, err)
		}
	}
	if _, err := db.Exec(`INSERT INTO account_auth(account,password_hash,created_at) VALUES(123456,'h1','2026-12-01T00:00:00Z')`); err != nil {
		t.Fatalf("写旧口令失败: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO npc_click(map,client_id,kind,target_id,label,hits,updated_at)
		VALUES(2824,5,'master',39023,'王虎',3,'2026-12-02T00:00:00Z')`); err != nil {
		t.Fatalf("写旧师傅映射失败: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO npc_click(map,client_id,kind,target_id,label,hits,updated_at)
		VALUES(2824,9,'event',119,'某事件',1,'2026-12-02T00:00:00Z')`); err != nil {
		t.Fatalf("写旧事件映射失败: %v", err)
	}
}

func TestMigrateLegacySchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jy.db")
	buildLegacyDB(t, path)

	st, err := Open(path)
	if err != nil {
		t.Fatalf("迁移失败: %v", err)
	}
	defer st.Close()

	p, ok, err := st.Load(123456)
	if err != nil || !ok {
		t.Fatalf("迁移后读不到账号: ok=%v err=%v", ok, err)
	}
	if p.Map != 2802 || p.X != 493 || p.Y != 445 || p.DramaSeq != 7 {
		t.Fatalf("位置/进度搬运错: %+v", p)
	}
	if string(p.Name) != string([]byte{0xB4, 0xFA}) || string(p.Title) != string([]byte{0xA4, 0x6A}) {
		t.Fatalf("名字/称号搬运错: %x / %x", p.Name, p.Title)
	}

	wantMarks := map[string]int{"50505": 1}
	wantMarks2 := map[string]int{"60046": 2}
	wantItems := map[string]int{"12048": 3}
	wantSkills := map[string]int{"8006": 5}
	wantAttrs := map[string]int{
		"熟练度_8006":      23,
		"物品装备_1":        22006,
		"物品装备耐久_1":      100,
		"装备武功_13":       8015,
		"金钱":            87705,
		"悟性":            20,
		"vit.jing":      260,
		"vit.jing_max":  260,
		"vit.qi":        108,
		"vit.qi_max":    108,
		"vit.shen":      308,
		"vit.shen_max":  308,
		"vit.nei":       1,
		"vit.nei_max":   1,
		"vit.food":      100,
		"vit.food_max":  100,
		"vit.water":     92,
		"vit.water_max": 100,
		"伐木":            3,
	}
	for name, want := range map[string]struct {
		got  map[string]int
		want map[string]int
	}{
		"标记":  {p.Marks, wantMarks},
		"标记2": {p.Marks2, wantMarks2},
		"物品":  {p.Items, wantItems},
		"武学":  {p.Skills, wantSkills},
		"属性":  {p.Attrs, wantAttrs},
	} {
		for k, v := range want.want {
			if want.got[k] != v {
				t.Errorf("%s %q = %d，期望 %d（全部：%v）", name, k, want.got[k], v, want.got)
			}
		}
		if len(want.got) != len(want.want) {
			t.Errorf("%s 条数 = %d，期望 %d（%v）", name, len(want.got), len(want.want), want.got)
		}
	}

	if hash, ok, err := st.AuthPassword(123456); err != nil || !ok || hash != "h1" {
		t.Fatalf("口令搬运错: hash=%q ok=%v err=%v", hash, ok, err)
	}

	clicks, err := st.Clicks()
	if err != nil {
		t.Fatalf("读点击映射失败: %v", err)
	}
	if len(clicks) != 2 {
		t.Fatalf("点击映射应 2 条，实际 %d: %+v", len(clicks), clicks)
	}
	for _, c := range clicks {
		switch c.Kind {
		case ClickKindMaster:
			if c.TargetID != 39023 || c.Hits != 3 {
				t.Errorf("师傅映射错: %+v", c)
			}
		case ClickKindEvent:
			if c.TargetID != 119 || c.Hits != 1 {
				t.Errorf("事件映射错: %+v", c)
			}
		}
	}

	// 旧表必须清干净，否则下次 Open 会以为还要迁移。
	for _, name := range []string{"player_kv", "npc_click", "account_auth", "legacy_players", "legacy_kv"} {
		if ok, err := tableExists(st.db, name); err != nil {
			t.Fatal(err)
		} else if ok {
			t.Errorf("迁移后不该留下表 %s", name)
		}
	}

	// 再开一次：不该重复迁移，也不该报错。
	st.Close()
	st2, err := Open(path)
	if err != nil {
		t.Fatalf("二次打开失败: %v", err)
	}
	defer st2.Close()
	if p2, ok, _ := st2.Load(123456); !ok || p2.Marks["50505"] != 1 {
		t.Fatalf("二次打开后数据丢失: %+v", p2)
	}
}
