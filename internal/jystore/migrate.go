package jystore

// 旧存档（v1：一张 player_kv）到第三范式结构的一次性迁移。
//
// 触发条件：库里存在 player_kv 且不存在 player_attribute。迁移在一个事务里
// 完成：旧表先改名留底 → 建新表 → 逐行搬运 → 删掉留底。中途失败整体回滚，
// 旧表原样还在，不会出现半迁移的库。

import (
	"database/sql"
	"fmt"
)

type legacyPlayer struct {
	account     int64
	name, title []byte
	mapID       int64
	x, y        int64
	drama       int64
	updatedAt   sql.NullString
}

type legacyKV struct {
	account int64
	kind    string
	key     string
	val     int64
}

type legacyAuth struct {
	account int64
	hash    string
	created sql.NullString
}

type legacyClick struct {
	mapID    int64
	clientID int64
	kind     string
	targetID int64
	hits     int64
	updated  sql.NullString
}

// migrateLegacy 在 Open 里调用；没有旧结构时什么也不做。
func migrateLegacy(db *sql.DB) error {
	hasOld, err := tableExists(db, "player_kv")
	if err != nil {
		return err
	}
	if !hasOld {
		return nil
	}
	hasNew, err := tableExists(db, "player_attribute")
	if err != nil {
		return err
	}
	if hasNew {
		return fmt.Errorf("存档里同时存在旧表 player_kv 与新表 player_attribute，" +
			"拒绝自动迁移；请先确认该用哪一份数据")
	}
	for _, name := range []string{"legacy_players", "legacy_kv", "legacy_auth", "legacy_click"} {
		if ok, err := tableExists(db, name); err != nil {
			return err
		} else if ok {
			return fmt.Errorf("上次迁移留下了 %s，请先人工处理", name)
		}
	}

	players, kvs, auths, clicks, err := readLegacy(db)
	if err != nil {
		return err
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// 外键开着的时候改不了父表名，先临时关掉（事务内 PRAGMA 无效，用外层会话级）。
	for _, sqlStmt := range []string{
		`ALTER TABLE players RENAME TO legacy_players`,
		`ALTER TABLE player_kv RENAME TO legacy_kv`,
	} {
		if _, err := tx.Exec(sqlStmt); err != nil {
			return fmt.Errorf("迁移：%w", err)
		}
	}
	for _, opt := range []struct{ from, to string }{
		{"account_auth", "legacy_auth"},
		{"npc_click", "legacy_click"},
	} {
		if ok, err := tableExists(tx, opt.from); err != nil {
			return err
		} else if ok {
			if _, err := tx.Exec(`ALTER TABLE ` + opt.from + ` RENAME TO ` + opt.to); err != nil {
				return fmt.Errorf("迁移：%w", err)
			}
		}
	}
	if _, err := tx.Exec(schema); err != nil {
		return fmt.Errorf("迁移建表失败: %w", err)
	}

	// 账号：口令表与角色表取并集（可能注册了还没建号，也可能老号没登记口令）。
	hashes := map[int64]string{}
	for _, a := range auths {
		hashes[a.account] = a.hash
		if _, err := tx.Exec(`INSERT OR IGNORE INTO accounts(account_id,password_hash,created_at) VALUES(?,?,?)`,
			a.account, a.hash, a.created); err != nil {
			return err
		}
	}
	for _, p := range players {
		if err := ensureAccount(tx, p.account); err != nil {
			return err
		}
		if h, ok := hashes[p.account]; ok && h != "" {
			if _, err := tx.Exec(`UPDATE accounts SET password_hash=? WHERE account_id=?`, h, p.account); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(
			`INSERT INTO players(account_id,name,title,map_id,x,y,drama_seq,updated_at)
			 VALUES(?,?,?,?,?,?,?,?)`,
			p.account, p.name, p.title, p.mapID, p.x, p.y, p.drama, p.updatedAt); err != nil {
			return err
		}
	}

	// 事件状态：逐条走同一个写入口，键的拆解规则与运行期完全一致。
	for _, kv := range kvs {
		ch := KVChange{Kind: kv.kind, Key: kv.key, Val: int(kv.val)}
		if err := writeKVChange(tx, kv.account, ch); err != nil {
			return fmt.Errorf("迁移账号 %d 的 %s/%s: %w", kv.account, kv.kind, kv.key, err)
		}
	}

	// 点击映射：按 kind 分表，label 丢弃（名字在师傅表/事件表里）。
	for _, c := range clicks {
		switch c.kind {
		case ClickKindMaster:
			if _, err := tx.Exec(
				`INSERT OR REPLACE INTO npc_master_click(map_id,client_id,master_id,hits,updated_at)
				 VALUES(?,?,?,?,?)`, c.mapID, c.clientID, c.targetID, c.hits, c.updated); err != nil {
				return err
			}
		case ClickKindEvent:
			if _, err := tx.Exec(
				`INSERT OR REPLACE INTO npc_event_click(map_id,client_id,event_id,hits,updated_at)
				 VALUES(?,?,?,?,?)`, c.mapID, c.clientID, c.targetID, c.hits, c.updated); err != nil {
				return err
			}
		}
	}

	for _, name := range []string{"legacy_kv", "legacy_players", "legacy_auth", "legacy_click"} {
		if ok, err := tableExists(tx, name); err != nil {
			return err
		} else if ok {
			if _, err := tx.Exec(`DROP TABLE ` + name); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// readLegacy 把旧表读进内存（行数很小，先读后改表更安全）。
func readLegacy(db *sql.DB) ([]legacyPlayer, []legacyKV, []legacyAuth, []legacyClick, error) {
	var players []legacyPlayer
	rows, err := db.Query(`SELECT account, name, title, map, x, y, drama_seq, updated_at FROM players`)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	for rows.Next() {
		var p legacyPlayer
		if err := rows.Scan(&p.account, &p.name, &p.title, &p.mapID, &p.x, &p.y, &p.drama, &p.updatedAt); err != nil {
			rows.Close()
			return nil, nil, nil, nil, err
		}
		players = append(players, p)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, nil, nil, nil, err
	}

	var kvs []legacyKV
	rows, err = db.Query(`SELECT account, kind, key, val FROM player_kv`)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	for rows.Next() {
		var kv legacyKV
		if err := rows.Scan(&kv.account, &kv.kind, &kv.key, &kv.val); err != nil {
			rows.Close()
			return nil, nil, nil, nil, err
		}
		kvs = append(kvs, kv)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, nil, nil, nil, err
	}

	var auths []legacyAuth
	if ok, _ := tableExists(db, "account_auth"); ok {
		rows, err = db.Query(`SELECT account, password_hash, created_at FROM account_auth`)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		for rows.Next() {
			var a legacyAuth
			if err := rows.Scan(&a.account, &a.hash, &a.created); err != nil {
				rows.Close()
				return nil, nil, nil, nil, err
			}
			auths = append(auths, a)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, nil, nil, nil, err
		}
	}

	var clicks []legacyClick
	if ok, _ := tableExists(db, "npc_click"); ok {
		rows, err = db.Query(`SELECT map, client_id, kind, target_id, hits, updated_at FROM npc_click`)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		for rows.Next() {
			var c legacyClick
			if err := rows.Scan(&c.mapID, &c.clientID, &c.kind, &c.targetID, &c.hits, &c.updated); err != nil {
				rows.Close()
				return nil, nil, nil, nil, err
			}
			clicks = append(clicks, c)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, nil, nil, nil, err
		}
	}
	return players, kvs, auths, clicks, nil
}
