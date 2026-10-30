package jystore

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // 纯 Go SQLite 驱动（不需要 CGO）
)

// Player 是一个账号的全部持久化状态。
//
// 名字/称号用 Big5 原始字节（[]byte），因为客户端 0x1E 里就是定宽 Big5 槽。
type Player struct {
	Account  uint32
	Name     []byte // Big5
	Title    []byte // Big5
	Map      uint32
	X, Y     uint32
	DramaSeq int

	Marks  map[string]int
	Marks2 map[string]int
	Items  map[string]int
	Attrs  map[string]int
	Skills map[string]int

	UpdatedAt time.Time
}

// Store 是 SQLite 存储。
//
// 为什么用 SQLite 而不是每账号一个 JSON：
//   - 位置要**实时**写（每走一步都可能更新），JSON 每次重写整个文件太浪费
//   - 多人并发时 SQLite 有行级锁 + WAL，不会互相踩
//   - 以后加物品/标记表、查询统计都方便
type Store struct {
	db *sql.DB
}

const schema = `
PRAGMA journal_mode=WAL;
PRAGMA synchronous=NORMAL;

CREATE TABLE IF NOT EXISTS players (
    account    INTEGER PRIMARY KEY,
    name       BLOB,
    title      BLOB,
    map        INTEGER NOT NULL DEFAULT 0,
    x          INTEGER NOT NULL DEFAULT 0,
    y          INTEGER NOT NULL DEFAULT 0,
    drama_seq  INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT
);

-- 事件状态：标记/标记2/物品/属性/武学
CREATE TABLE IF NOT EXISTS player_kv (
    account INTEGER NOT NULL,
    kind    TEXT    NOT NULL,
    key     TEXT    NOT NULL,
    val     INTEGER NOT NULL,
    PRIMARY KEY (account, kind, key)
);

CREATE INDEX IF NOT EXISTS idx_kv_account_kind ON player_kv(account, kind);

-- 点击映射：客户端 0x6B 的实体 id 是它自己的编号（Npc.Dat 顺序），
-- 同一 id 同一地图永远指同一个 NPC，所以见过一次就能记住，之后按 id 认人。
CREATE TABLE IF NOT EXISTS npc_click (
    map        INTEGER NOT NULL,
    client_id  INTEGER NOT NULL,
    kind       TEXT    NOT NULL,   -- master / event
    target_id  INTEGER NOT NULL,   -- 师傅ID 或 事件ID
    label      TEXT,               -- 名字，便于人看
    hits       INTEGER NOT NULL DEFAULT 1,
    updated_at TEXT,
    PRIMARY KEY (map, client_id)
);

`

// Open 打开（必要时创建）数据库。
func Open(path string) (*Store, error) {
	if path == "" {
		return nil, fmt.Errorf("数据库路径为空")
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // modernc 驱动 + 单写者，串行更稳
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("建表失败: %w", err)
	}
	return &Store{db: db}, nil
}

// Close 关闭数据库。
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Load 读一个账号；不存在返回 ok=false。
func (s *Store) Load(account uint32) (*Player, bool, error) {
	row := s.db.QueryRow(
		`SELECT name, title, map, x, y, drama_seq, updated_at FROM players WHERE account = ?`, account)
	var (
		name, title []byte
		mp, x, y    int64
		drama       int64
		updatedAt   sql.NullString
	)
	if err := row.Scan(&name, &title, &mp, &x, &y, &drama, &updatedAt); err != nil {
		if err == sql.ErrNoRows {
			return nil, false, nil
		}
		return nil, false, err
	}
	p := &Player{
		Account: account, Name: name, Title: title,
		Map: uint32(mp), X: uint32(x), Y: uint32(y), DramaSeq: int(drama),
		Marks: map[string]int{}, Marks2: map[string]int{},
		Items: map[string]int{}, Attrs: map[string]int{}, Skills: map[string]int{},
	}
	if updatedAt.Valid {
		if t, e := time.Parse(time.RFC3339Nano, updatedAt.String); e == nil {
			p.UpdatedAt = t
		}
	}
	rows, err := s.db.Query(`SELECT kind, key, val FROM player_kv WHERE account = ?`, account)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, k string
		var v int64
		if err := rows.Scan(&kind, &k, &v); err != nil {
			return nil, false, err
		}
		switch kind {
		case "mark":
			p.Marks[k] = int(v)
		case "mark2":
			p.Marks2[k] = int(v)
		case "item":
			p.Items[k] = int(v)
		case "attr":
			p.Attrs[k] = int(v)
		case "skill":
			p.Skills[k] = int(v)
		}
	}
	return p, true, rows.Err()
}

// Save 全量写入（断线时用）。
func (s *Store) Save(p *Player) error {
	if p == nil || p.Account == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.Exec(
		`INSERT INTO players(account,name,title,map,x,y,drama_seq,updated_at)
		 VALUES(?,?,?,?,?,?,?,?)
		 ON CONFLICT(account) DO UPDATE SET
		   name=excluded.name, title=excluded.title, map=excluded.map,
		   x=excluded.x, y=excluded.y, drama_seq=excluded.drama_seq,
		   updated_at=excluded.updated_at`,
		p.Account, p.Name, p.Title, p.Map, p.X, p.Y, p.DramaSeq, now); err != nil {
		return err
	}

	if _, err := tx.Exec(`DELETE FROM player_kv WHERE account = ?`, p.Account); err != nil {
		return err
	}
	ins, err := tx.Prepare(`INSERT INTO player_kv(account,kind,key,val) VALUES(?,?,?,?)`)
	if err != nil {
		return err
	}
	defer ins.Close()
	add := func(kind string, m map[string]int) error {
		for k, v := range m {
			if _, err := ins.Exec(p.Account, kind, k, v); err != nil {
				return err
			}
		}
		return nil
	}
	for kind, m := range map[string]map[string]int{
		"mark": p.Marks, "mark2": p.Marks2, "item": p.Items, "attr": p.Attrs, "skill": p.Skills,
	} {
		if err := add(kind, m); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SavePos 只更新位置（实时调用，路径最短）。
//
// 若该账号还没有记录，会先插一条占位行（其它字段留空），
// 这样"只有位置"的写入也能生效。
func (s *Store) SavePos(account uint32, mapID, x, y uint32) error {
	if account == 0 {
		return nil
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.db.Exec(
		`INSERT INTO players(account,map,x,y,updated_at) VALUES(?,?,?,?,?)
		 ON CONFLICT(account) DO UPDATE SET map=excluded.map, x=excluded.x,
		   y=excluded.y, updated_at=excluded.updated_at`,
		account, mapID, x, y, now)
	return err
}

// Count 返回玩家数（自检/日志用）。
func (s *Store) Count() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM players`).Scan(&n)
	return n, err
}

// ClickTarget 是 0x6B 点击 id 对应的目标。
type ClickTarget struct {
	Map      uint16
	ClientID uint32
	Kind     string // master / event
	TargetID uint32
	Label    string
	Hits     int
}

// GetClick 查点击映射。
func (s *Store) GetClick(mapID uint16, clientID uint32) (*ClickTarget, bool, error) {
	row := s.db.QueryRow(
		`SELECT kind, target_id, COALESCE(label,''), hits FROM npc_click WHERE map=? AND client_id=?`,
		mapID, clientID)
	var ct ClickTarget
	ct.Map, ct.ClientID = mapID, clientID
	if err := row.Scan(&ct.Kind, &ct.TargetID, &ct.Label, &ct.Hits); err != nil {
		if err == sql.ErrNoRows {
			return nil, false, nil
		}
		return nil, false, err
	}
	return &ct, true, nil
}

// PutClick 记住（或刷新）一次点击映射。
func (s *Store) PutClick(mapID uint16, clientID uint32, kind string, targetID uint32, label string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.db.Exec(
		`INSERT INTO npc_click(map, client_id, kind, target_id, label, hits, updated_at)
		 VALUES(?,?,?,?,?,1,?)
		 ON CONFLICT(map, client_id) DO UPDATE SET
		   kind=excluded.kind, target_id=excluded.target_id,
		   label=excluded.label, hits=hits+1, updated_at=excluded.updated_at`,
		mapID, clientID, kind, targetID, label, now)
	return err
}

// Clicks 列出已知映射（排查/导出用）。
func (s *Store) Clicks() ([]ClickTarget, error) {
	rows, err := s.db.Query(`SELECT map, client_id, kind, target_id, COALESCE(label,''), hits FROM npc_click ORDER BY map, client_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ClickTarget
	for rows.Next() {
		var ct ClickTarget
		if err := rows.Scan(&ct.Map, &ct.ClientID, &ct.Kind, &ct.TargetID, &ct.Label, &ct.Hits); err != nil {
			return nil, err
		}
		out = append(out, ct)
	}
	return out, rows.Err()
}
