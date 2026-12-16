package jystore

// 存档库结构（第三范式）。
//
// 旧结构是一张 `player_kv(account, kind, key, val)`：标记、标记2、物品、属性、
// 武学全塞进同一张表，靠 `kind` 切换谓词、`key` 里混着数字 id 与中文名，
// 属性键还带 `物品装备_1` / `熟练度_8006` 这种把谓词和下标编进字符串的写法。
// 那是「一条关系里装了好几种互不相干的事实」，改起来处处要解析字符串。
//
// 现在按实体拆开，每条关系只表达一个谓词，主键即候选键，没有传递依赖：
//
//	accounts(account_id)                 账号与口令（口令只依赖账号）
//	players(account_id)                  角色：名字/称号/位置/剧情进度
//	player_vitals(account_id)            精气神/饱食/饮水，固定 12 列（1:1）
//	attribute_def(attribute_id, name)    属性字典（中文名唯一）
//	player_attribute(account_id, attribute_id)   其余标量属性
//	player_mark(account_id, mark_id)     标记
//	player_mark2(account_id, mark_id)    标记2（另一个命名空间，故单独成表）
//	player_item(account_id, item_id)     背包数量
//	player_skill(account_id, skill_id)   武学等级 + 熟练度（同一行，避免两处失步）
//	player_equipment(account_id, slot)   装备槽：物品 id + 耐久
//	player_equipped_skill(account_id, slot)  灯笼里装备的武学
//	npc_master_click(map_id, client_id)  点击 id → 师傅
//	npc_event_click(map_id, client_id)   点击 id → 事件
//	tombstone(id)                        全局白骨：死者/死亡点/挂骨物品/授权
//
// 物品/武学/师傅的名字与价格留在 `cmd/jyserver/data/*.csv`，库里只存 id，
// 不复制一份会成为第二事实来源。
//
// 对外 API（Player 的 5 张 map、KVChange 的 kind/key）保持不变：那是运行期
// 的内存模型，也是存档域的分界；存储层负责把结构化键拆到各自的表。

import (
	"database/sql"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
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
//   - 关系结构便于按域增量写与统计查询
type Store struct {
	db *sql.DB
}

// 属性键里「带下标」的几种结构化键。存储层按前缀把它们拆进各自的表，
// 读回来时再拼成同样的键，调用方不需要知道表结构。
const (
	keyPrefixEquipItem  = "物品装备_"   // + 槽位 → 物品 id
	keyPrefixEquipDura  = "物品装备耐久_" // + 槽位 → 耐久
	keyPrefixEquipSkill = "装备武功_"   // + 槽位 → 武学 id
	keyPrefixProf       = "熟练度_"    // + 武学 id → 熟练度
)

// vitColumns 是「生理状态」12 个固定属性 → player_vitals 的列名。
// 它们是一组 1:1 的标量，用真实列而不是键值行，读的时候一次查询就拿全。
var vitColumns = map[string]string{
	"vit.jing":      "jing",
	"vit.jing_max":  "jing_max",
	"vit.qi":        "qi",
	"vit.qi_max":    "qi_max",
	"vit.shen":      "shen",
	"vit.shen_max":  "shen_max",
	"vit.nei":       "nei",
	"vit.nei_max":   "nei_max",
	"vit.food":      "food",
	"vit.food_max":  "food_max",
	"vit.water":     "water",
	"vit.water_max": "water_max",
}

// vitColumnOrder 固定查询/写入顺序，避免 map 迭代顺序带来的不确定性。
var vitColumnOrder = []string{
	"jing", "jing_max", "qi", "qi_max", "shen", "shen_max",
	"nei", "nei_max", "food", "food_max", "water", "water_max",
}

// schema 是 v2 结构。所有子表都用 ON DELETE CASCADE 挂到 players 上，
// 删角色即清空它的全部状态，不会留孤儿行。
const schema = `
CREATE TABLE IF NOT EXISTS accounts (
    account_id    INTEGER PRIMARY KEY,
    password_hash TEXT NOT NULL DEFAULT '',
    created_at    TEXT
);

CREATE TABLE IF NOT EXISTS players (
    account_id INTEGER PRIMARY KEY REFERENCES accounts(account_id) ON DELETE CASCADE,
    name       BLOB,
    title      BLOB,
    map_id     INTEGER NOT NULL DEFAULT 0,
    x          INTEGER NOT NULL DEFAULT 0,
    y          INTEGER NOT NULL DEFAULT 0,
    drama_seq  INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT
);

CREATE TABLE IF NOT EXISTS player_vitals (
    account_id INTEGER PRIMARY KEY REFERENCES players(account_id) ON DELETE CASCADE,
    jing       INTEGER NOT NULL DEFAULT 0,
    jing_max   INTEGER NOT NULL DEFAULT 0,
    qi         INTEGER NOT NULL DEFAULT 0,
    qi_max     INTEGER NOT NULL DEFAULT 0,
    shen       INTEGER NOT NULL DEFAULT 0,
    shen_max   INTEGER NOT NULL DEFAULT 0,
    nei        INTEGER NOT NULL DEFAULT 0,
    nei_max    INTEGER NOT NULL DEFAULT 0,
    food       INTEGER NOT NULL DEFAULT 0,
    food_max   INTEGER NOT NULL DEFAULT 0,
    water      INTEGER NOT NULL DEFAULT 0,
    water_max  INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS attribute_def (
    attribute_id INTEGER PRIMARY KEY,
    name         TEXT NOT NULL UNIQUE
);

CREATE TABLE IF NOT EXISTS player_attribute (
    account_id   INTEGER NOT NULL REFERENCES players(account_id) ON DELETE CASCADE,
    attribute_id INTEGER NOT NULL REFERENCES attribute_def(attribute_id),
    value        INTEGER NOT NULL,
    PRIMARY KEY (account_id, attribute_id)
);

CREATE TABLE IF NOT EXISTS player_mark (
    account_id INTEGER NOT NULL REFERENCES players(account_id) ON DELETE CASCADE,
    mark_id    INTEGER NOT NULL,
    value      INTEGER NOT NULL,
    PRIMARY KEY (account_id, mark_id)
);

CREATE TABLE IF NOT EXISTS player_mark2 (
    account_id INTEGER NOT NULL REFERENCES players(account_id) ON DELETE CASCADE,
    mark_id    INTEGER NOT NULL,
    value      INTEGER NOT NULL,
    PRIMARY KEY (account_id, mark_id)
);

CREATE TABLE IF NOT EXISTS player_item (
    account_id INTEGER NOT NULL REFERENCES players(account_id) ON DELETE CASCADE,
    item_id    INTEGER NOT NULL,
    quantity   INTEGER NOT NULL,
    PRIMARY KEY (account_id, item_id)
);

CREATE TABLE IF NOT EXISTS player_skill (
    account_id  INTEGER NOT NULL REFERENCES players(account_id) ON DELETE CASCADE,
    skill_id    INTEGER NOT NULL,
    level       INTEGER NOT NULL DEFAULT 0,
    proficiency INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (account_id, skill_id)
);

CREATE TABLE IF NOT EXISTS player_equipment (
    account_id INTEGER NOT NULL REFERENCES players(account_id) ON DELETE CASCADE,
    slot       INTEGER NOT NULL,
    item_id    INTEGER,
    durability INTEGER,
    PRIMARY KEY (account_id, slot)
);

CREATE TABLE IF NOT EXISTS player_equipped_skill (
    account_id INTEGER NOT NULL REFERENCES players(account_id) ON DELETE CASCADE,
    slot       INTEGER NOT NULL,
    skill_id   INTEGER NOT NULL,
    PRIMARY KEY (account_id, slot)
);

CREATE TABLE IF NOT EXISTS npc_master_click (
    map_id     INTEGER NOT NULL,
    client_id  INTEGER NOT NULL,
    master_id  INTEGER NOT NULL,
    hits       INTEGER NOT NULL DEFAULT 1,
    updated_at TEXT,
    PRIMARY KEY (map_id, client_id)
);

CREATE TABLE IF NOT EXISTS npc_event_click (
    map_id     INTEGER NOT NULL,
    client_id  INTEGER NOT NULL,
    event_id   INTEGER NOT NULL,
    hits       INTEGER NOT NULL DEFAULT 1,
    updated_at TEXT,
    PRIMARY KEY (map_id, client_id)
);

-- 白骨是全局实体：死者账号只是 owner，捡骨的可能另有其人，所以不挂在 players 下。
-- items 每 3 字节一件 <u16 item_id><u8 状态>（与客户端 0x0D 的字段一致）；
-- permits 每 4 字节一个被授权账号（u32）。
CREATE TABLE IF NOT EXISTS tombstone (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    owner      INTEGER NOT NULL,
    name       BLOB,
    map_id     INTEGER NOT NULL,
    x          INTEGER NOT NULL,
    y          INTEGER NOT NULL,
    born       TEXT NOT NULL,
    anonymous  INTEGER NOT NULL DEFAULT 0,
    items      BLOB NOT NULL DEFAULT X'',
    permits    BLOB NOT NULL DEFAULT X''
);
`

// Open 打开（必要时创建并迁移）数据库。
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
	if _, err := db.Exec(`PRAGMA journal_mode=WAL`); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(`PRAGMA synchronous=NORMAL`); err != nil {
		db.Close()
		return nil, err
	}
	// 外键必须显式打开：SQLite 默认不校验，CASCADE 也就不会生效。
	if _, err := db.Exec(`PRAGMA foreign_keys=ON`); err != nil {
		db.Close()
		return nil, err
	}
	if err := migrateLegacy(db); err != nil {
		db.Close()
		return nil, err
	}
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

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func tableExists(q interface {
	QueryRow(string, ...any) *sql.Row
}, name string) (bool, error) {
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n)
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// ensureAccount 保证 accounts 行存在（players 有外键指向它）。
//
// password_hash 留空表示「还没登记口令」，登录时按首次注册处理。
func ensureAccount(tx *sql.Tx, account int64) error {
	_, err := tx.Exec(`INSERT OR IGNORE INTO accounts(account_id, password_hash) VALUES(?, '')`, account)
	return err
}

// ensurePlayer 保证 accounts + players 行都存在（只有位置/名字的写入也要能落地）。
func ensurePlayer(tx *sql.Tx, account int64) error {
	if err := ensureAccount(tx, account); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT OR IGNORE INTO players(account_id) VALUES(?)`, account)
	return err
}

// ─────────────────────────────────────────────────────────────
// 增量写：把一个 (域, 键, 值) 拆到对应的表
// ─────────────────────────────────────────────────────────────

// KVChange 是一条增量事件状态变更。
//
// 存档按变更域增量写：一个事件同时改了标记、物品、属性时，调用方分别按域提交，
// 每个 KVChange 只影响自己那一格。
type KVChange struct {
	Kind   string // mark / mark2 / item / attr / skill
	Key    string
	Val    int
	Delete bool // true 时删除这一项（数量归零的武器/物品、等级归零的武功）
}

// writeKVChange 是唯一的写入口：按域路由到对应的表。
func writeKVChange(tx *sql.Tx, account int64, ch KVChange) error {
	if ch.Kind == "" || ch.Key == "" {
		return nil
	}
	switch ch.Kind {
	case "mark":
		return writeMark(tx, "player_mark", account, ch)
	case "mark2":
		return writeMark(tx, "player_mark2", account, ch)
	case "item":
		return writeItem(tx, account, ch)
	case "skill":
		return writeSkill(tx, account, ch)
	case "attr":
		return writeAttr(tx, account, ch)
	}
	return fmt.Errorf("未知的状态域 %q", ch.Kind)
}

// idOf 把数字键解析成 id；中文键出现在这里说明域用错了。
func idOf(kind, key string) (int64, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(key), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s 的键 %q 不是数字: %w", kind, key, err)
	}
	return id, nil
}

func writeMark(tx *sql.Tx, table string, account int64, ch KVChange) error {
	id, err := idOf(ch.Kind, ch.Key)
	if err != nil {
		return err
	}
	if ch.Delete {
		_, err = tx.Exec(`DELETE FROM `+table+` WHERE account_id=? AND mark_id=?`, account, id)
		return err
	}
	_, err = tx.Exec(
		`INSERT INTO `+table+`(account_id, mark_id, value) VALUES(?,?,?)
		 ON CONFLICT(account_id, mark_id) DO UPDATE SET value=excluded.value`,
		account, id, ch.Val)
	return err
}

func writeItem(tx *sql.Tx, account int64, ch KVChange) error {
	id, err := idOf(ch.Kind, ch.Key)
	if err != nil {
		return err
	}
	if ch.Delete || ch.Val <= 0 {
		_, err = tx.Exec(`DELETE FROM player_item WHERE account_id=? AND item_id=?`, account, id)
		return err
	}
	_, err = tx.Exec(
		`INSERT INTO player_item(account_id, item_id, quantity) VALUES(?,?,?)
		 ON CONFLICT(account_id, item_id) DO UPDATE SET quantity=excluded.quantity`,
		account, id, ch.Val)
	return err
}

func writeSkill(tx *sql.Tx, account int64, ch KVChange) error {
	id, err := idOf(ch.Kind, ch.Key)
	if err != nil {
		return err
	}
	if ch.Delete || ch.Val <= 0 {
		// 只清等级：熟练度是同一行上的另一列，等级归零不代表熟练度作废，
		// 但整行删掉更干净（等级 0 的武学本来就不该留在存档里）。
		_, err = tx.Exec(`DELETE FROM player_skill WHERE account_id=? AND skill_id=?`, account, id)
		return err
	}
	_, err = tx.Exec(
		`INSERT INTO player_skill(account_id, skill_id, level) VALUES(?,?,?)
		 ON CONFLICT(account_id, skill_id) DO UPDATE SET level=excluded.level`,
		account, id, ch.Val)
	return err
}

// writeAttr 处理属性域：结构化键拆到专表，其余进属性字典。
func writeAttr(tx *sql.Tx, account int64, ch KVChange) error {
	k := ch.Key
	if col, ok := vitColumns[k]; ok {
		_, err := tx.Exec(
			`INSERT INTO player_vitals(account_id, `+col+`) VALUES(?,?)
			 ON CONFLICT(account_id) DO UPDATE SET `+col+`=excluded.`+col,
			account, ch.Val)
		return err
	}
	if slot, ok := slotOf(k, keyPrefixEquipDura); ok {
		_, err := tx.Exec(
			`INSERT INTO player_equipment(account_id, slot, durability) VALUES(?,?,?)
			 ON CONFLICT(account_id, slot) DO UPDATE SET durability=excluded.durability`,
			account, slot, ch.Val)
		return err
	}
	if slot, ok := slotOf(k, keyPrefixEquipItem); ok {
		_, err := tx.Exec(
			`INSERT INTO player_equipment(account_id, slot, item_id) VALUES(?,?,?)
			 ON CONFLICT(account_id, slot) DO UPDATE SET item_id=excluded.item_id`,
			account, slot, ch.Val)
		return err
	}
	if slot, ok := slotOf(k, keyPrefixEquipSkill); ok {
		if ch.Delete || ch.Val <= 0 {
			_, err := tx.Exec(`DELETE FROM player_equipped_skill WHERE account_id=? AND slot=?`, account, slot)
			return err
		}
		_, err := tx.Exec(
			`INSERT INTO player_equipped_skill(account_id, slot, skill_id) VALUES(?,?,?)
			 ON CONFLICT(account_id, slot) DO UPDATE SET skill_id=excluded.skill_id`,
			account, slot, ch.Val)
		return err
	}
	if id, ok := slotOf(k, keyPrefixProf); ok {
		_, err := tx.Exec(
			`INSERT INTO player_skill(account_id, skill_id, proficiency) VALUES(?,?,?)
			 ON CONFLICT(account_id, skill_id) DO UPDATE SET proficiency=excluded.proficiency`,
			account, id, ch.Val)
		return err
	}
	return writeAttribute(tx, account, k, ch.Val)
}

// slotOf 解析「前缀+数字」的结构化键，返回数字部分。
func slotOf(key, prefix string) (int64, bool) {
	if !strings.HasPrefix(key, prefix) {
		return 0, false
	}
	rest := key[len(prefix):]
	if rest == "" {
		return 0, false
	}
	n, err := strconv.ParseInt(rest, 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func writeAttribute(tx *sql.Tx, account int64, name string, val int) error {
	if _, err := tx.Exec(`INSERT OR IGNORE INTO attribute_def(name) VALUES(?)`, name); err != nil {
		return err
	}
	var id int64
	if err := tx.QueryRow(`SELECT attribute_id FROM attribute_def WHERE name=?`, name).Scan(&id); err != nil {
		return err
	}
	_, err := tx.Exec(
		`INSERT INTO player_attribute(account_id, attribute_id, value) VALUES(?,?,?)
		 ON CONFLICT(account_id, attribute_id) DO UPDATE SET value=excluded.value`,
		account, id, val)
	return err
}

// UpsertKVs 增量写事件状态。
//
// 只影响各自的表/行，不会把同账号的其它域覆盖掉；全部变更在一个事务里完成。
func (s *Store) UpsertKVs(account uint32, changes []KVChange) error {
	if s == nil || s.db == nil || account == 0 || len(changes) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := ensurePlayer(tx, int64(account)); err != nil {
		return err
	}
	for _, ch := range changes {
		if err := writeKVChange(tx, int64(account), ch); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UpsertKV 写入单个 kind/key。
func (s *Store) UpsertKV(account uint32, kind, key string, val int) error {
	return s.UpsertKVs(account, []KVChange{{Kind: kind, Key: key, Val: val}})
}

// DeleteKV 删除单个 kind/key（归零项不留在表里）。
func (s *Store) DeleteKV(account uint32, kind, key string) error {
	return s.UpsertKVs(account, []KVChange{{Kind: kind, Key: key, Delete: true}})
}

// ─────────────────────────────────────────────────────────────
// 读
// ─────────────────────────────────────────────────────────────

// Load 读一个账号；不存在返回 ok=false。
//
// 各子表按域分别查询，读回来拼成运行期用的 5 张 map（键空间与旧版一致）。
func (s *Store) Load(account uint32) (*Player, bool, error) {
	acc := int64(account)
	row := s.db.QueryRow(
		`SELECT name, title, map_id, x, y, drama_seq, updated_at FROM players WHERE account_id = ?`, acc)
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
	if err := s.loadVitals(acc, p); err != nil {
		return nil, false, err
	}
	if err := s.loadAttributes(acc, p); err != nil {
		return nil, false, err
	}
	if err := s.loadMarks(acc, "player_mark", p.Marks); err != nil {
		return nil, false, err
	}
	if err := s.loadMarks(acc, "player_mark2", p.Marks2); err != nil {
		return nil, false, err
	}
	if err := s.loadItems(acc, p); err != nil {
		return nil, false, err
	}
	if err := s.loadSkills(acc, p); err != nil {
		return nil, false, err
	}
	if err := s.loadEquipment(acc, p); err != nil {
		return nil, false, err
	}
	return p, true, nil
}

func (s *Store) loadVitals(acc int64, p *Player) error {
	cols := strings.Join(vitColumnOrder, ", ")
	row := s.db.QueryRow(`SELECT `+cols+` FROM player_vitals WHERE account_id=?`, acc)
	vals := make([]int64, len(vitColumnOrder))
	dest := make([]any, len(vitColumnOrder))
	for i := range vals {
		dest[i] = &vals[i]
	}
	if err := row.Scan(dest...); err != nil {
		if err == sql.ErrNoRows {
			return nil // 还没写过生理状态
		}
		return err
	}
	for i, col := range vitColumnOrder {
		for k, c := range vitColumns {
			if c == col {
				p.Attrs[k] = int(vals[i])
				break
			}
		}
	}
	return nil
}

func (s *Store) loadAttributes(acc int64, p *Player) error {
	rows, err := s.db.Query(
		`SELECT d.name, a.value FROM player_attribute a
		 JOIN attribute_def d ON d.attribute_id = a.attribute_id
		 WHERE a.account_id = ?`, acc)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var v int64
		if err := rows.Scan(&name, &v); err != nil {
			return err
		}
		p.Attrs[name] = int(v)
	}
	return rows.Err()
}

func (s *Store) loadMarks(acc int64, table string, dst map[string]int) error {
	rows, err := s.db.Query(`SELECT mark_id, value FROM `+table+` WHERE account_id=?`, acc)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, v int64
		if err := rows.Scan(&id, &v); err != nil {
			return err
		}
		dst[strconv.FormatInt(id, 10)] = int(v)
	}
	return rows.Err()
}

func (s *Store) loadItems(acc int64, p *Player) error {
	rows, err := s.db.Query(`SELECT item_id, quantity FROM player_item WHERE account_id=?`, acc)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, q int64
		if err := rows.Scan(&id, &q); err != nil {
			return err
		}
		p.Items[strconv.FormatInt(id, 10)] = int(q)
	}
	return rows.Err()
}

func (s *Store) loadSkills(acc int64, p *Player) error {
	rows, err := s.db.Query(`SELECT skill_id, level, proficiency FROM player_skill WHERE account_id=?`, acc)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, lv, prof int64
		if err := rows.Scan(&id, &lv, &prof); err != nil {
			return err
		}
		key := strconv.FormatInt(id, 10)
		if lv > 0 {
			p.Skills[key] = int(lv)
		}
		// 熟练度是属性域里的键，读回来要拼成 `熟练度_<id>`。
		p.Attrs[keyPrefixProf+key] = int(prof)
	}
	return rows.Err()
}

func (s *Store) loadEquipment(acc int64, p *Player) error {
	rows, err := s.db.Query(
		`SELECT slot, COALESCE(item_id, 0), COALESCE(durability, 0) FROM player_equipment WHERE account_id=?`, acc)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var slot, item, dura int64
		if err := rows.Scan(&slot, &item, &dura); err != nil {
			return err
		}
		pos := strconv.FormatInt(slot, 10)
		p.Attrs[keyPrefixEquipItem+pos] = int(item)
		p.Attrs[keyPrefixEquipDura+pos] = int(dura)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	srows, err := s.db.Query(`SELECT slot, skill_id FROM player_equipped_skill WHERE account_id=?`, acc)
	if err != nil {
		return err
	}
	defer srows.Close()
	for srows.Next() {
		var slot, id int64
		if err := srows.Scan(&slot, &id); err != nil {
			return err
		}
		p.Attrs[keyPrefixEquipSkill+strconv.FormatInt(slot, 10)] = int(id)
	}
	return srows.Err()
}

// ─────────────────────────────────────────────────────────────
// 全量写
// ─────────────────────────────────────────────────────────────

// Save 全量写入（断线时用）：先清空该账号的全部子表，再按 5 张 map 重灌。
func (s *Store) Save(p *Player) error {
	if p == nil || p.Account == 0 {
		return nil
	}
	acc := int64(p.Account)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := ensureAccount(tx, acc); err != nil {
		return err
	}
	if _, err := tx.Exec(
		`INSERT INTO players(account_id,name,title,map_id,x,y,drama_seq,updated_at)
		 VALUES(?,?,?,?,?,?,?,?)
		 ON CONFLICT(account_id) DO UPDATE SET
		   name=excluded.name, title=excluded.title, map_id=excluded.map_id,
		   x=excluded.x, y=excluded.y, drama_seq=excluded.drama_seq,
		   updated_at=excluded.updated_at`,
		acc, p.Name, p.Title, p.Map, p.X, p.Y, p.DramaSeq, now()); err != nil {
		return err
	}

	for _, t := range []string{
		"player_vitals", "player_attribute", "player_mark", "player_mark2",
		"player_item", "player_skill", "player_equipment", "player_equipped_skill",
	} {
		if _, err := tx.Exec(`DELETE FROM `+t+` WHERE account_id=?`, acc); err != nil {
			return err
		}
	}

	writeAll := func(kind string, m map[string]int) error {
		for k, v := range m {
			if err := writeKVChange(tx, acc, KVChange{Kind: kind, Key: k, Val: v}); err != nil {
				return err
			}
		}
		return nil
	}
	for kind, m := range map[string]map[string]int{
		"mark": p.Marks, "mark2": p.Marks2, "item": p.Items,
		"attr": p.Attrs, "skill": p.Skills,
	} {
		if err := writeAll(kind, m); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SaveNameTitle 只更新名字/称号，不碰位置与事件状态。
func (s *Store) SaveNameTitle(account uint32, name, title []byte) error {
	if s == nil || s.db == nil || account == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	acc := int64(account)
	if err := ensurePlayer(tx, acc); err != nil {
		return err
	}
	if _, err := tx.Exec(
		`UPDATE players SET name=?, title=?, updated_at=? WHERE account_id=?`,
		name, title, now(), acc); err != nil {
		return err
	}
	return tx.Commit()
}

// SaveMap 只更新当前地图，不动 x/y 与事件状态。
//
// 换图落地时调用；战斗地图不要写这里，否则会把大世界的出生点改成战斗场景。
func (s *Store) SaveMap(account uint32, mapID uint32) error {
	if s == nil || s.db == nil || account == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	acc := int64(account)
	if err := ensurePlayer(tx, acc); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE players SET map_id=?, updated_at=? WHERE account_id=?`,
		mapID, now(), acc); err != nil {
		return err
	}
	return tx.Commit()
}

// SavePos 只更新位置（实时调用，路径最短）。
func (s *Store) SavePos(account uint32, mapID, x, y uint32) error {
	if account == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	acc := int64(account)
	if err := ensurePlayer(tx, acc); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE players SET map_id=?, x=?, y=?, updated_at=? WHERE account_id=?`,
		mapID, x, y, now(), acc); err != nil {
		return err
	}
	return tx.Commit()
}

// Count 返回玩家数（自检/日志用）。
func (s *Store) Count() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM players`).Scan(&n)
	return n, err
}

// ─────────────────────────────────────────────────────────────
// 点击映射
// ─────────────────────────────────────────────────────────────

// 点击映射的两种目标。它们指向不同的表（师傅 / 事件），所以分开建表，
// 不用 kind 列在一个表里切换语义。
const (
	ClickKindMaster = "master"
	ClickKindEvent  = "event"
)

// ClickTarget 是 0x6B 点击 id 对应的目标。
//
// 不再带显示名：名字是 `师傅.csv` / `事件.csv` 的事实，存在这里会变成
// 第二事实来源（也违反第三范式——名字只依赖目标 id，不依赖 (地图, 点击id)）。
type ClickTarget struct {
	Map      uint16
	ClientID uint32
	Kind     string // master / event
	TargetID uint32
	Hits     int
}

// PutClick 记住（或刷新）一次点击映射。
func (s *Store) PutClick(mapID uint16, clientID uint32, kind string, targetID uint32) error {
	if s == nil || s.db == nil {
		return nil
	}
	ts := now()
	switch kind {
	case ClickKindMaster:
		_, err := s.db.Exec(
			`INSERT INTO npc_master_click(map_id, client_id, master_id, hits, updated_at)
			 VALUES(?,?,?,1,?)
			 ON CONFLICT(map_id, client_id) DO UPDATE SET
			   master_id=excluded.master_id, hits=hits+1, updated_at=excluded.updated_at`,
			mapID, clientID, targetID, ts)
		return err
	case ClickKindEvent:
		_, err := s.db.Exec(
			`INSERT INTO npc_event_click(map_id, client_id, event_id, hits, updated_at)
			 VALUES(?,?,?,1,?)
			 ON CONFLICT(map_id, client_id) DO UPDATE SET
			   event_id=excluded.event_id, hits=hits+1, updated_at=excluded.updated_at`,
			mapID, clientID, targetID, ts)
		return err
	}
	return fmt.Errorf("未知的点击类型 %q", kind)
}

// Clicks 列出已知映射（排查/导出用）。
func (s *Store) Clicks() ([]ClickTarget, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	var out []ClickTarget
	for _, q := range []struct {
		sql  string
		kind string
	}{
		{`SELECT map_id, client_id, master_id, hits FROM npc_master_click ORDER BY map_id, client_id`, ClickKindMaster},
		{`SELECT map_id, client_id, event_id, hits FROM npc_event_click ORDER BY map_id, client_id`, ClickKindEvent},
	} {
		rows, err := s.db.Query(q.sql)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var ct ClickTarget
			var mp, cid, tid, hits int64
			if err := rows.Scan(&mp, &cid, &tid, &hits); err != nil {
				rows.Close()
				return nil, err
			}
			ct.Map, ct.ClientID = uint16(mp), uint32(cid)
			ct.TargetID, ct.Hits, ct.Kind = uint32(tid), int(hits), q.kind
			out = append(out, ct)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ─────────────────────────────────────────────────────────────
// 白骨（全局实体，不属于某个账号）
// ─────────────────────────────────────────────────────────────

// TombItem 是挂在骨上的一件物品：id 与客户端 0x0D 里的 u16 对齐，state 是耐久/状态。
//
// X/Y 是该件物品下发用的坐标。同物品多件必须逐件不同，否则客户端把重复帧当成
// 同一条记录，捡完可见记录后服务端骨上仍剩一堆看不见的重复件。
type TombItem struct {
	ID       uint16
	State    byte
	X, Y     uint16
	HasCoord bool
}

// Tombstone 是一具白骨的持久化形态。
// ID 为 0 表示尚未落库；PutTombstone 插入后会回填数据库生成的主键。
type Tombstone struct {
	ID        int64
	Owner     uint32
	Name      []byte // Big5 原始字节，写 0xAC 用
	MapID     uint16
	X, Y      uint16
	Born      time.Time
	Anonymous bool
	Items     []TombItem
	Permits   []uint32
}

// tombItemsMagic 标记新版逐件坐标编码；老库里的 3 字节/件格式没有这个前缀。
var tombItemsMagic = []byte{0x54, 0x4F, 0x4D} // "TOM"

// encodeTombItems 新版按 "TOM" + <u16 id><u8 state><u16 x><u16 y> × N 打包。
// 逐件坐标是修复重复件显示所必需的，见 docs/协议字典.md §6。
func encodeTombItems(items []TombItem) []byte {
	b := append([]byte(nil), tombItemsMagic...)
	b = slices.Grow(b, len(items)*7)
	var u [2]byte
	for _, it := range items {
		u[0], u[1] = byte(it.ID), byte(it.ID>>8)
		b = append(b, u[0], u[1], it.State)
		binary.LittleEndian.PutUint16(u[:], it.X)
		b = append(b, u[:]...)
		binary.LittleEndian.PutUint16(u[:], it.Y)
		b = append(b, u[:]...)
	}
	return b
}

func decodeTombItems(b []byte) []TombItem {
	// 老格式：<u16 id><u8 state> × N，没有逐件坐标，取骨坐标兜底。
	newFormat := len(b) >= len(tombItemsMagic) &&
		string(b[:len(tombItemsMagic)]) == string(tombItemsMagic) &&
		(len(b)-len(tombItemsMagic))%7 == 0
	if !newFormat {
		out := make([]TombItem, 0, len(b)/3)
		for i := 0; i+2 < len(b); i += 3 {
			out = append(out, TombItem{
				ID:    uint16(b[i]) | uint16(b[i+1])<<8,
				State: b[i+2],
			})
		}
		return out
	}
	body := b[len(tombItemsMagic):]
	out := make([]TombItem, 0, len(body)/7)
	for i := 0; i+7 <= len(body); i += 7 {
		out = append(out, TombItem{
			ID:       uint16(body[i]) | uint16(body[i+1])<<8,
			State:    body[i+2],
			X:        binary.LittleEndian.Uint16(body[i+3 : i+5]),
			Y:        binary.LittleEndian.Uint16(body[i+5 : i+7]),
			HasCoord: true,
		})
	}
	return out
}

func encodeTombPermits(permits []uint32) []byte {
	b := make([]byte, 0, len(permits)*4)
	var u [4]byte
	for _, acc := range permits {
		binary.LittleEndian.PutUint32(u[:], acc)
		b = append(b, u[:]...)
	}
	return b
}

func decodeTombPermits(b []byte) []uint32 {
	out := make([]uint32, 0, len(b)/4)
	for i := 0; i+3 < len(b); i += 4 {
		out = append(out, binary.LittleEndian.Uint32(b[i:i+4]))
	}
	return out
}

// LoadTombstones 读出全部白骨（启动时重建内存表）。
func (s *Store) LoadTombstones() ([]Tombstone, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT id, owner, name, map_id, x, y, born, anonymous, items, permits FROM tombstone ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Tombstone
	for rows.Next() {
		var t Tombstone
		var owner, mp, x, y, anon int64
		var born string
		var items, permits []byte
		if err := rows.Scan(&t.ID, &owner, &t.Name, &mp, &x, &y, &born, &anon, &items, &permits); err != nil {
			return nil, err
		}
		t.Owner, t.MapID, t.X, t.Y = uint32(owner), uint16(mp), uint16(x), uint16(y)
		t.Anonymous = anon != 0
		t.Born, err = time.Parse(time.RFC3339Nano, born)
		if err != nil {
			return nil, fmt.Errorf("白骨 %d 的时间 %q 无法解析: %w", t.ID, born, err)
		}
		t.Items, t.Permits = decodeTombItems(items), decodeTombPermits(permits)
		out = append(out, t)
	}
	return out, rows.Err()
}

// PutTombstone 新增或更新一具白骨；ID==0 时插入并回填主键。
func (s *Store) PutTombstone(t *Tombstone) error {
	if s == nil || s.db == nil || t == nil {
		return nil
	}
	born := t.Born.UTC().Format(time.RFC3339Nano)
	anon := 0
	if t.Anonymous {
		anon = 1
	}
	items, permits := encodeTombItems(t.Items), encodeTombPermits(t.Permits)
	if t.ID == 0 {
		res, err := s.db.Exec(
			`INSERT INTO tombstone(owner, name, map_id, x, y, born, anonymous, items, permits)
			 VALUES(?,?,?,?,?,?,?,?,?)`,
			t.Owner, t.Name, t.MapID, t.X, t.Y, born, anon, items, permits)
		if err != nil {
			return err
		}
		t.ID, err = res.LastInsertId()
		return err
	}
	_, err := s.db.Exec(
		`UPDATE tombstone SET owner=?, name=?, map_id=?, x=?, y=?, born=?, anonymous=?, items=?, permits=?
		 WHERE id=?`,
		t.Owner, t.Name, t.MapID, t.X, t.Y, born, anon, items, permits, t.ID)
	return err
}

// DeleteTombstone 删除一具白骨（最后一件物品被捡走时调用）。
func (s *Store) DeleteTombstone(id int64) error {
	if s == nil || s.db == nil || id == 0 {
		return nil
	}
	_, err := s.db.Exec(`DELETE FROM tombstone WHERE id=?`, id)
	return err
}

// ─────────────────────────────────────────────────────────────
// 账号口令
// ─────────────────────────────────────────────────────────────

// AuthPassword 读账号已登记的口令摘要。
//
// ok=false 有两种情况：库里没有这个账号，或这是老存档还没登记过口令。
// 调用方（游戏登录）把第一种当新号、第二种当「首次登录即注册」处理。
func (s *Store) AuthPassword(account uint32) (hash string, ok bool, err error) {
	if s == nil || s.db == nil || account == 0 {
		return "", false, nil
	}
	err = s.db.QueryRow(`SELECT password_hash FROM accounts WHERE account_id=?`, account).Scan(&hash)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return hash, hash != "", nil
}

// SetAuthPassword 登记账号口令摘要，已存在时不覆盖。
//
// 「不做复杂度校验」指注册时不检查长度/字符；这里只在摘要为空时写入，
// 避免老号每次登录都把口令改掉。
func (s *Store) SetAuthPassword(account uint32, hash string) error {
	if s == nil || s.db == nil || account == 0 || hash == "" {
		return nil
	}
	_, err := s.db.Exec(
		`INSERT INTO accounts(account_id, password_hash, created_at) VALUES(?,?,?)
		 ON CONFLICT(account_id) DO UPDATE SET password_hash=excluded.password_hash
		 WHERE accounts.password_hash = ''`,
		account, hash, now())
	return err
}
