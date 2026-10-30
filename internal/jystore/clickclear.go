package jystore

// ClearClicks 清空点击映射（返回删除条数）。
func (s *Store) ClearClicks() (int, error) {
	res, err := s.db.Exec(`DELETE FROM npc_click`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}
